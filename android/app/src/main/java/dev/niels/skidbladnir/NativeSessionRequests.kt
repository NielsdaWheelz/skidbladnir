package dev.niels.skidbladnir

import android.content.ContentResolver
import android.net.Uri
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.io.File
import java.io.IOException
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable internal sealed interface RequestOutcome {
    @Serializable data object Unchecked : RequestOutcome
    @Serializable data class Observed(val receipt: NativeReceipt) : RequestOutcome
    @Serializable data class NotSent(val reason: String) : RequestOutcome

    val final: Boolean get() = when (this) {
        Unchecked -> false
        is Observed -> receipt.state.terminal
        is NotSent -> true
    }
}

@Serializable internal data class NativeRequestAttempt(val route: SessionLifetime, val handle: String, val action: String,
    val provider: String, val summary: String, val option: WinningOption? = null, val outcome: RequestOutcome = RequestOutcome.Unchecked) {
    fun words(inFlight: Boolean): String = if (inFlight) {
        option?.let { "sending ${it.label}…" } ?: "sending…"
    } else when (outcome) {
        RequestOutcome.Unchecked -> "reply lost · it may have reached $provider"
        is RequestOutcome.Observed -> outcome.receipt.words(provider, option?.label)
        is RequestOutcome.NotSent -> "not sent · ${outcome.reason}"
    }
}

/** One app conversation. The receipt journal contains no field answers or notes. */
internal class NativeSessionRequests(private val api: ReviewGateway, private val pane: PaneRef, draft: File,
    private val attachments: File, private val page: () -> ConversationPage?) {
    private val journal = PrivateFile(File(File(draft.parentFile, "request-receipts"), draft.name))
    private val restored = runCatching {
        journal.read()?.let { requestJson.decodeFromString<Map<String, NativeRequestAttempt>>(it.decodeToString(throwOnInvalidSequence = true)) }
            .orEmpty().also { attempts ->
                require(attempts.all { (action, attempt) -> action == attempt.action && attempt.route == pane.lifetime &&
                    requestUuid.matches(action) && requestUuid.matches(attempt.handle) &&
                    (attempt.outcome as? RequestOutcome.Observed)?.receipt?.let {
                        it.valid() && it.action == action && it.handle == attempt.handle
                    } != false })
            }
    }
    var journalUnavailable by mutableStateOf(restored.isFailure)
        private set
    private var entries by mutableStateOf(restored.getOrDefault(emptyMap()))
    val attempts get() = entries.values
    var inFlight by mutableStateOf<String?>(null)
        private set
    private var picked by mutableStateOf(emptyMap<QuestionAttachment.Native, List<PickedAttachment>>())

    private fun replace(next: Map<String, NativeRequestAttempt>) {
        if (journalUnavailable) throw IOException("request receipts unavailable")
        try { journal.write(requestJson.encodeToString(next).encodeToByteArray()) }
        catch (failure: IOException) {
            journalUnavailable = true
            throw failure
        }
        entries = next
    }

    private fun writablePage(handle: String): ConversationPage? = page()?.takeIf {
        it.session == pane.lifetime && pane.matches(it.target) && it.epoch != null &&
            REQUESTS_CAPABILITY in it.capabilities && it.awaiting.requests.any { request -> request.handle == handle }
    }

    fun files(handle: String, field: String) = picked[QuestionAttachment.Native(handle, field)].orEmpty()

    fun attachmentPick(handle: String, field: String): ReviewAttachmentPick? {
        val current = writablePage(handle) ?: return null
        val question = current.awaiting.requests.first { it.handle == handle }.body as? RequestBody.Question ?: return null
        if (question.fields.none { it.id == field && it.body.files } || picked.filterKeys { it.handle == handle }.values.sumOf { it.size } >= QUESTION_FILE_COUNT)
            return null
        return ReviewAttachmentPick(pane, false, questionAttachmentRoute.types, current.conversation?.provider,
            requireNotNull(current.target), requireNotNull(current.epoch), QuestionAttachment.Native(handle, field), routes = listOf(questionAttachmentRoute))
    }

    suspend fun pickFiles(pick: ReviewAttachmentPick, key: QuestionAttachment.Native, resolver: ContentResolver, uris: List<Uri>) {
        fun current() = attachmentPick(key.handle, key.field)
        if (current() != pick) throw ReviewCallFailure(null, "request changed · select the files again", notSent = true)
        val before = picked.filterKeys { it.handle == key.handle }
        val files = readAttachments(resolver, uris, attachments, pick.routes, before.values.flatten().map { it.descriptor }, question = true)
        if (current() != pick || before != picked.filterKeys { it.handle == key.handle }) {
            files.forEach { File(attachments, it.id).delete() }
            throw ReviewCallFailure(null, "request changed · select the files again", notSent = true)
        }
        picked = picked + (key to (picked[key].orEmpty() + files))
    }

    fun removeFile(handle: String, field: String, file: PickedAttachment) {
        val key = QuestionAttachment.Native(handle, field)
        val before = picked[key].orEmpty()
        if (file !in before) return
        picked = picked + (key to (before - file))
        File(attachments, file.id).delete()
    }

    fun observePage(next: ConversationPage) {
        if (!pane.matches(next.target) || next.epoch == null || next.activity == "offline" || REQUESTS_CAPABILITY !in next.capabilities) return
        val handles = next.awaiting.requests.mapTo(mutableSetOf()) { it.handle }
        val expired = picked.filterKeys { it.handle !in handles && it.handle != inFlight }
        if (expired.isEmpty()) return
        picked = picked - expired.keys
        expired.values.flatten().forEach { File(attachments, it.id).delete() }
    }

    suspend fun submit(handle: String, answer: NativeAnswer) {
        if (journalUnavailable || inFlight != null || attempts.any { it.handle == handle }) return
        val current = writablePage(handle) ?: throw ReviewCallFailure(null, "request changed · review it again", notSent = true)
        val request = current.awaiting.requests.first { it.handle == handle }
        val target = requireNotNull(current.target)
        val epoch = requireNotNull(current.epoch)
        val option = (answer as? NativeAnswer.Option)?.let {
            val options = when (val body = request.body) {
                is RequestBody.Approval -> body.options
                is RequestBody.Question -> body.exits
            }
            val offered = options.firstOrNull { option -> option.id == it.choice.id }
            if (offered == null || !it.note.answerText() || it.note.isNotEmpty() && !offered.note)
                throw ReviewCallFailure(null, "the option changed · review it again", notSent = true)
            WinningOption(offered.id, offered.kind, offered.label)
        }
        val supplied = (answer as? NativeAnswer.Fields)?.values.orEmpty()
        if (answer is NativeAnswer.Fields) {
            val question = request.body as? RequestBody.Question ?: throw ReviewCallFailure(null, "question changed", notSent = true)
            if (supplied.keys.any { id -> question.fields.none { it.id == id } } || question.fields.any { field ->
                val value = supplied[field.id]
                if (value == null) field.required else !field.fits(value)
            }) throw ReviewCallFailure(null, "complete the question fields", notSent = true)
        }
        val staged = supplied.toSortedMap().flatMap { (field, value) -> value.files.map { field to it } }
        val problem = questionAttachmentRoute.problem(staged.map { it.second.descriptor })
        if (problem != null || supplied.values.sumOf { it.textBytes } > REVIEW_PAYLOAD_BYTES ||
            staged.any { (field, file) -> file !in files(handle, field) })
            throw ReviewCallFailure(null, problem ?: "the answer or its files changed", notSent = true)
        val attempt = NativeRequestAttempt(pane.lifetime, handle, reviewId(), current.conversation?.provider.orEmpty().lowercase(), request.display.summary, option)
        inFlight = handle
        try {
            for ((index, part) in staged.withIndex()) {
                val (field, file) = part
                api.uploadAttachment(pane.lifetime.machine, attempt.action, target, epoch, index, file.descriptor,
                    File(attachments, file.id), QuestionAttachment.Native(handle, field))
            }
            if (writablePage(handle)?.let { it.target == target && it.epoch == epoch } != true)
                throw ReviewCallFailure(null, "request changed · review it again", notSent = true)
            replace(entries + (attempt.action to attempt))
            settle(attempt, answer)
        } finally {
            inFlight = null
            page()?.let(::observePage)
        }
    }

    suspend fun check(attempt: NativeRequestAttempt) {
        if (journalUnavailable || entries[attempt.action] != attempt || attempt.outcome.final || inFlight != null) return
        inFlight = attempt.handle
        try { settle(attempt, null) } finally { inFlight = null }
    }

    fun dismiss(attempt: NativeRequestAttempt) {
        if (entries[attempt.action] == attempt && attempt.outcome.final) replace(entries - attempt.action)
    }

    private suspend fun settle(attempt: NativeRequestAttempt, answer: NativeAnswer?) {
        val method = if (answer == null) "request-observe" else "request-answer"
        val body = buildJsonObject {
            put("origin", deviceRequestOrigin())
            if (answer == null) { put("handle", attempt.handle); put("action", attempt.action) }
            else put("answer", answer.wire(attempt.handle, attempt.action))
        }
        val outcome = try {
            val raw = api.request(attempt.route.machine, "POST", listOf("sessions", attempt.route.address, "managed", method), body)
            val receipt = requestJson.decodeFromString<NativeReceipt>(raw)
            if (!receipt.valid() || receipt.action != attempt.action || receipt.handle != attempt.handle) return
            RequestOutcome.Observed(receipt)
        } catch (failure: ReviewCallFailure) {
            if (answer == null || !failure.notSent) return
            RequestOutcome.NotSent(if (failure.wireCode == "RequestsUnsupported")
                "this session predates approvals · restart it to answer" else failure.message.orEmpty())
        } catch (_: IllegalArgumentException) { return }
        replace(entries + (attempt.action to attempt.copy(outcome = outcome)))
    }
}
