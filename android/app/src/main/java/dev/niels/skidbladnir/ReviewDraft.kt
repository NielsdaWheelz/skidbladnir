package dev.niels.skidbladnir

import android.content.ContentResolver
import android.net.Uri
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import java.io.File
import java.io.IOException
import java.security.DigestInputStream
import java.security.MessageDigest
import java.util.UUID
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNames
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

/** A citation occupies one placeholder character in a text field and moves, replaces and deletes as one unit. */
internal const val CHIP = '￼'

internal fun List<ReviewSegment>.fieldText() = joinToString("") { it.text ?: CHIP.toString() }

/** Server editor units: graphemes of text, one per citation. */
private fun List<ReviewSegment>.units(): List<Any> = flatMap { s -> s.text?.let(::graphemes) ?: listOf(s) }

private fun List<Any>.joined(): List<ReviewSegment> = buildList {
    val text = StringBuilder()
    fun appendText() {
        if (text.isNotEmpty()) {
            add(ReviewSegment(text = text.toString()))
            text.clear()
        }
    }
    for (unit in this@joined) {
        if (unit is String) text.append(unit) else {
            appendText()
            add(unit as ReviewSegment)
        }
    }
    appendText()
}

private fun sameUnit(a: Any, b: Any) = if (a is ReviewSegment && b is ReviewSegment && a.citation != null && b.citation != null) a.citation.id == b.citation.id else a == b

/** The unit index of a utf-16 offset in [fieldText]. */
private fun List<ReviewSegment>.unitAt(offset: Int): Int {
    var utf16 = 0
    var units = 0
    for (s in this) {
        val length = s.text?.length ?: 1
        if (offset <= utf16 + length) {
            return units + if (s.text == null) (offset - utf16) else graphemes(s.text.substring(0, offset - utf16)).size
        }
        utf16 += length
        units += s.text?.let { graphemes(it).size } ?: 1
    }
    return units
}

internal fun List<ReviewSegment>.slice(start: Int, end: Int): List<ReviewSegment> = buildList {
    var offset = 0
    for (segment in this@slice) {
        val length = segment.text?.length ?: 1
        val from = (start - offset).coerceIn(0, length)
        val to = (end - offset).coerceIn(0, length)
        if (from < to) add(if (segment.text == null) segment else ReviewSegment(text = segment.text.substring(from, to)))
        offset += length
    }
}

internal fun List<ReviewSegment>.replaced(start: Int, end: Int, insert: List<ReviewSegment>): List<ReviewSegment> =
    (slice(0, start) + insert + slice(end, fieldText().length)).filter { it.text != "" }.flatMap { it.text?.let(::graphemes) ?: listOf(it) }.joined()

/** One replacement that turns [base] into [local], in server units, or null when they agree. */
private data class UnitDiff(val start: Int, val end: Int, val insert: List<ReviewSegment>)
private fun diff(base: List<ReviewSegment>, local: List<ReviewSegment>,
    threads: List<ReviewThreadReference> = emptyList()): UnitDiff? {
    val a = base.units()
    val b = local.units()
    var prefix = 0
    while (prefix < minOf(a.size, b.size) && sameUnit(a[prefix], b[prefix])) prefix++
    var suffix = 0
    while (suffix < minOf(a.size, b.size) - prefix && sameUnit(a[a.size - 1 - suffix], b[b.size - 1 - suffix])) suffix++
    if (prefix == a.size && prefix == b.size) return null
    if (threads.isNotEmpty()) {
        val ids = threads.map { it.contextId }.toSet()
        for (link in threadReferenceLinks(local.fieldText())) {
            if (link.groupValues[1] !in ids) continue
            val first = local.unitAt(link.range.first)
            val end = local.unitAt(link.range.last + 1)
            // A common prefix or suffix can extend inside a link. Include the full
            // link in the inserted text whenever the edit touches it.
            if (prefix > first && prefix < end) prefix = first
            if (b.size - suffix > first && b.size - suffix < end) suffix = b.size - end
        }
    }
    return UnitDiff(prefix, a.size - suffix, b.subList(prefix, b.size - suffix).joined())
}

@Serializable internal data class LocalText(val segments: List<ReviewSegment> = emptyList(), val anchor: Int = 0, val focus: Int = 0)
@Serializable internal data class PendingEdit(val id: String, val request: ReviewEditorEdit, val localFiles: List<String> = emptyList())
@Serializable internal data class LostWords(val baseRevision: Long, val segments: List<ReviewSegment>,
    val references: DraftThreadReferences? = null)
@Serializable internal data class PendingSend(val id: String, val request: JsonObject, val freshArm: String? = null)
/** The phone owns these bytes until the host acknowledges this exact delivery. */
@Serializable internal data class OutboxMessage(
    val send: PendingSend, val words: List<ReviewSegment>, val files: List<PickedAttachment>,
    val editorId: String? = null, val submitted: Boolean = false, val failure: String? = null,
) {
    val note get() = send.request.word("scope") == "note"
}

internal sealed interface PhoneQueueFeedback {
    val actionId: String

    data class Pending(override val actionId: String) : PhoneQueueFeedback

    data class Observed(val receipt: ReviewReceipt, val preview: String?) : PhoneQueueFeedback {
        override val actionId get() = receipt.actionId
    }
}

@OptIn(ExperimentalSerializationApi::class)
@Serializable internal data class QueuedAttachments(
    val action: String, val digest: String, val target: JsonObject, val epoch: String,
    val scope: String, val files: List<PickedAttachment>, val refused: Boolean = false, val recalled: Boolean = false,
    @JsonNames("recalledNote") val originalNote: List<ReviewSegment>? = null,
    val threadReferences: List<ReviewThreadReference> = emptyList(),
    val freshContext: Boolean = false,
) {
    val recoverable get() = (refused || recalled) && (scope != "note" || originalNote != null)
}

/** The host reserves this expanded text, alongside the original citation anchors. */
private fun List<ReviewSegment>.deliveryText() = buildString {
    var number = 0
    for (segment in this@deliveryText) {
        if (segment.text != null) append(segment.text) else if (segment.pullRequest != null) append(segment.pullRequest.prompt())
        else if (segment.reviewComment != null) append(segment.reviewComment.prompt()) else {
            if (isNotEmpty()) append('\n')
            val citation = requireNotNull(segment.citation)
            append("[${++number}]")
            val source = citation.parts.firstOrNull()?.source
            if (source?.word("kind") == "terminal") append(" terminal ${citation.route.reviewHandle} pane ${source.word("paneId")}")
            append("\n> ").append(citation.text.replace("\n", "\n> ")).append('\n')
        }
    }
}

private fun List<ReviewSegment>.checkPrompt() {
    promptProblem(deliveryText())?.let { throw ReviewCallFailure(413, it, notSent = true) }
}

private val recalledActionId = Regex("[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}")
private val recalledDigest = Regex("[0-9a-f]{64}")

internal fun JsonObject.sameComposerAs(other: JsonObject) =
    listOf("session", "paneId", "profile", "account", "thread").all { this[it] == other[it] } &&
        objectAt("foreground")?.word("provider") == other.objectAt("foreground")?.word("provider")

@Serializable internal data class QuestionDraft(
    val prompt: ReviewInteraction, val target: JsonObject, val epoch: String,
    val choice: String? = null, val words: String = "", val note: String = "", val files: List<PickedAttachment> = emptyList(),
    val fields: Map<Int, QuestionFieldDraft> = emptyMap(),
) {
    val allFiles get() = files + prompt.fields.flatMap { fields[it.ordinal]?.files.orEmpty() }
    fun filesFor(ordinal: Int?) = if (ordinal == null) files else fields[ordinal]?.files.orEmpty()
    fun withFiles(ordinal: Int?, selected: List<PickedAttachment>): QuestionDraft {
        if (ordinal == null) return copy(files = selected)
        val field = fields[ordinal] ?: QuestionFieldDraft()
        return copy(fields = fields + (ordinal to field.copy(files = selected)))
    }

    fun messageAnswers(): List<ReviewQuestionAnswer>? {
        if (prompt.fields.isEmpty()) return null
        return prompt.fields.map { field ->
            val draft = fields[field.ordinal] ?: return null
            val text = draft.choice?.takeIf { it in field.choices } ?: draft.words.takeIf { it.isNotBlank() }
            if (text == null && draft.files.isEmpty() || draft.files.isNotEmpty() && !field.allowsAttachments ||
                text?.contains('\u0000') == true) return null
            ReviewQuestionAnswer(field.ordinal, listOfNotNull(text), draft.files.map { it.descriptor })
        }
    }
}

@Serializable internal data class QuestionFieldDraft(val choice: String? = null, val words: String = "",
    val files: List<PickedAttachment> = emptyList())

@Serializable internal data class InteractionAnswerAttempt(
    val id: String, val requestId: String?, val actionId: String, val target: JsonObject,
    val epoch: String, val answer: String, val note: String, val label: String = "", val recorded: Boolean = false,
    val attachments: List<ReviewAttachment> = emptyList(),
    val decision: String? = null, val mode: String? = null, val fields: List<ReviewQuestionAnswer> = emptyList(),
    val status: String? = null, val winnerActionId: String? = null, val reason: String? = null,
) {
    fun belongsTo(actor: JsonObject?) = actor != null && !actor.word("thread").isNullOrEmpty() && target.sameComposerAs(actor)
}

@Serializable private data class InteractionAnswerReceipt(
    val interactionId: String, val actionId: String, val epoch: String, val state: String,
    val nativeId: String? = null, val reason: String? = null,
    val responseMode: String? = null, val winnerActionId: String? = null,
    val actualRoot: String? = null, val acceptedItem: String? = null,
)

internal data class InteractionAnswerFeedback(val id: String, val target: JsonObject, val text: String, val resolved: Boolean) {
    fun belongsTo(actor: JsonObject?) = actor != null && target.sameComposerAs(actor)
}

/** The private journal: everything this device has not seen acknowledged, in one atomic file per pane. */
@Serializable internal data class DraftJournal(
    val providerSwitch: ProviderSwitch? = null,
    val receivedSwitch: String? = null,
    val predecessorAdopted: Boolean = false,
    val epoch: String? = null,
    val target: JsonObject? = null, // the actor that owned [base], so a revived draft can flush before its first read
    val base: ReviewEditor? = null,
    val main: LocalText = LocalText(),
    val edit: PendingEdit? = null,
    val lost: List<LostWords> = emptyList(),
    val note: LocalText = LocalText(),
    val child: ChildDraft? = null,
    val queueContext: ConversationPage? = null,
    val outbox: List<OutboxMessage> = emptyList(),
    val mainSend: PendingSend? = null,
    val noteSend: PendingSend? = null,
    val work: WorkControl? = null,
    val fork: PassageFork? = null,
    val mainAttachments: List<PickedAttachment> = emptyList(),
    val noteAttachments: List<PickedAttachment> = emptyList(),
    val queuedAttachments: List<QueuedAttachments> = emptyList(),
    val handledRecalledNotes: List<String> = emptyList(),
    val mainThreadReferences: List<ReviewThreadReference> = emptyList(),
    val noteThreadReferences: DraftThreadReferences? = null,
    val answers: Map<String, InteractionAnswerAttempt> = emptyMap(),
    val questions: Map<String, QuestionDraft> = emptyMap(),
    val sideChat: SideChatAttempt? = null,
    val importedShare: String? = null,
)

/** One editable field over segments. Compose reads [value]; the IME's composition stays with the IME. */
internal class DraftField(text: LocalText) {
    var segments by mutableStateOf(text.segments)
    var selection by mutableStateOf(TextRange(text.anchor, text.focus))
    var composition by mutableStateOf<TextRange?>(null)
    val value get() = TextFieldValue(segments.fieldText(), selection, composition)
    fun saved() = LocalText(segments, selection.start, selection.end)

    fun edit(next: TextFieldValue, threads: List<ReviewThreadReference> = emptyList()) {
        val before = segments.fieldText()
        composition = next.composition
        val typed = next.text
        var delta = 0
        if (before != typed) {
            // IMEs report the new text and caret. Bound the common suffix by the new caret so
            // deleting one of two adjacent citations keeps the right one.
            var oldEnd = before.length
            var newEnd = typed.length
            while (newEnd > next.selection.max && oldEnd > 0 && before[oldEnd - 1] == typed[newEnd - 1]) { oldEnd--; newEnd-- }
            var start = 0
            while (start < minOf(oldEnd, newEnd) && before[start] == typed[start]) start++
            val inserted = typed.substring(start, newEnd).replace(CHIP.toString(), "")
            if (threads.isNotEmpty()) {
                // The IME edits the underlying text. If it touches any part of a thread chip,
                // replace that whole link so a partial URI cannot survive a keyboard deletion.
                val touched = threadReferenceLinks(before).filter { link ->
                    start <= link.range.last && oldEnd > link.range.first &&
                        threads.any { it.contextId == link.groupValues[1] }
                }
                if (touched.isNotEmpty()) {
                    val first = minOf(start, touched.first().range.first)
                    val last = maxOf(oldEnd, touched.last().range.last + 1)
                    delta = first - start
                    start = first
                    oldEnd = last
                    composition = null
                }
            }
            segments = segments.replaced(start, oldEnd, listOf(ReviewSegment(text = inserted)))
        }
        val length = segments.fieldText().length
        selection = TextRange((next.selection.start + delta).coerceIn(0, length), (next.selection.end + delta).coerceIn(0, length))
    }

    fun insert(insert: List<ReviewSegment>) {
        val at = selection.min
        segments = segments.replaced(at, selection.max, insert)
        selection = TextRange(at + insert.fieldText().length)
        composition = null
    }

    fun reset(next: List<ReviewSegment>) {
        segments = next
        val length = next.fieldText().length
        selection = TextRange(selection.start.coerceAtMost(length), selection.end.coerceAtMost(length))
        composition = null
    }

    fun restore(saved: LocalText, composing: TextRange?) {
        reset(saved.segments)
        selection = TextRange(saved.anchor, saved.focus)
        composition = composing
    }
}

internal data class FreshThreadState(val arm: String? = null, val recalledFrom: String? = null)

/**
 * This device's view of one managed session's shared main draft and its private note.
 * The worker owns the main draft; edits travel one at a time as compare-and-set replacements.
 */
internal data class TerminalDraftTarget(val pane: PaneRef, val conversation: ReviewConversation, val epoch: String, val editor: String, val revision: Long)

internal class SessionDrafts(private val api: ReviewGateway, val pane: PaneRef, private val file: File,
    private val freshContexts: MutableMap<Pair<String, String>, FreshThreadState>,
    private val keepFullHistory: MutableMap<Pair<String, String>, Boolean>,
    private val draftsAt: (PaneRef) -> SessionDrafts) {
    private val store = PrivateFile(file)
    private val original = store.read()?.decodeToString(throwOnInvalidSequence = true)
    val referenceDrainRequired = original?.let(::requiresReferenceDrain) == true ||
        file.parentFile?.resolve("draft-recovery")?.resolve(file.name)?.isFile == true
    private var journal by mutableStateOf(original?.takeUnless { referenceDrainRequired }
        ?.let { productJson.decodeFromString<DraftJournal>(it) } ?: DraftJournal())
    private val attachmentDir = draftAttachmentsDirectory(file)
    val main = DraftField(journal.main)
    val note = DraftField(journal.note)
    var lost by mutableStateOf(journal.lost)
        private set
    var page by mutableStateOf<ConversationPage?>(null)
        private set
    var childDraft by mutableStateOf(journal.child)
        private set
    val hasSavedDraft get() = file.isFile
    val base get() = journal.base
    val outbox get() = journal.outbox
    val queuedMain get() = outbox.firstOrNull { !it.note }
    val mainOnPhone get() = queuedMain != null
    val hasPrivateWordsOrFiles get() = note.segments.isNotEmpty() || attachments(true).isNotEmpty() ||
        lost.isNotEmpty() || main.segments != base?.segments.orEmpty() || attachments(false).isNotEmpty()
    val mainPending get() = journal.mainSend != null || mainOnPhone
    // An unanswered write holds its original target, editor, files and payload for receipt recovery.
    val priorVisitDraft: RecoveredDraft? get() {
        val live = page?.takeIf { pane.lifetime.conversationId != null } ?: return null
        val actor = live.target ?: return null
        val source = journal.target ?: journal.queueContext?.target ?: return null
        if (source.sameComposerAs(actor) && (journal.epoch ?: journal.queueContext?.epoch) == live.epoch) return null
        val unresolved = journal.edit != null || mainPending || notePending || journal.outbox.isNotEmpty() ||
            workPending != null || journal.answers.isNotEmpty() || journal.questions.isNotEmpty() ||
            journal.queuedAttachments.any { !it.recoverable } || journal.child?.confirmed == true || journal.sideChat != null || journal.fork != null
        return if (unresolved) RecoveredDraft(file, journal) else null
    }
    val composerPage get() = if (priorVisitDraft != null) null else page ?: journal.queueContext
    var sendingOnPhone by mutableStateOf<String?>(null)
        private set
    var phoneQueueFeedback by mutableStateOf<Map<Boolean, PhoneQueueFeedback>>(
        journal.outbox.associate { it.note to PhoneQueueFeedback.Pending(it.send.id) }
    )
        private set
    fun clearPhoneQueueFeedback(note: Boolean) {
        phoneQueueFeedback = phoneQueueFeedback - note
    }
    val notePending get() = journal.noteSend != null
    val sideChatPending get() = journal.sideChat != null
    private val freshKey get() = composerPage?.let { p -> p.environmentId?.let { env -> p.conversation?.let { env to it.thread } } }
    val freshArm get() = freshKey?.let(freshContexts::get)?.arm
    val keepingHistory get() = freshKey?.let(keepFullHistory::get) == true
    fun chooseKeepHistory(keep: Boolean) {
        freshKey?.let { if (keep) keepFullHistory[it] = true else keepFullHistory.remove(it) }
    }
    fun plainComposer(note: Boolean): String? {
        val field = if (note) this.note else main
        return field.value.text.takeIf {
            attachments(note).isEmpty() && threadReferences(note).isEmpty() && field.segments.all { part -> part.citation == null && part.reviewComment == null }
        }
    }

    fun explicitCompactCommand(note: Boolean): Boolean =
        plainComposer(note)?.trimStart(Char::isPromptSpace)?.takeWhile { !it.isPromptSpace() }.equals("/compact", ignoreCase = true)

    fun goalCommand(note: Boolean): Boolean =
        plainComposer(note)?.trimStart(Char::isPromptSpace)?.takeWhile { !it.isPromptSpace() } == "/goal"

    suspend fun conversationLimits(note: Boolean, typed: String): ProfileQuota {
        val current = page ?: throw ReviewCallFailure(null, "Usage limits unavailable")
        val target = current.target ?: throw ReviewCallFailure(null, "Usage limits unavailable")
        val report = api.read<ConversationPage>(pane.lifetime.machine, "POST", listOf("review-pages"), buildJsonObject {
            put("target", pane.wire())
            put("kind", "conversation")
            put("latest", true)
            put("usageLimits", true)
            put("conversation", productJson.encodeToJsonElement(current.conversation))
            put("epoch", current.epoch ?: throw ReviewCallFailure(null, "Usage limits unavailable"))
        })
        val profile = report.usageLimits
        if (profile == null || report.session != pane.lifetime || report.conversation != current.conversation ||
            report.target != target || report.epoch != current.epoch || page?.target != target || page?.epoch != current.epoch ||
            profile.key.encoded != target.word("profile") || !profile.provider.name.equals(current.conversation?.provider, ignoreCase = true)) {
            throw ReviewCallFailure(null, "Usage limits unavailable for this account")
        }
        if (profile.state == QuotaReadState.Ready && plainComposer(note) == typed) clearShortcut(note)
        return profile
    }

    private suspend fun clearShortcut(note: Boolean) {
        if (note) editNote(TextFieldValue("")) else {
            editMain(TextFieldValue(""))
            flush(emptyList())
        }
    }

    fun resumeCompaction(note: Boolean): ResumeCompaction? {
        val current = composerPage ?: return null
        if (freshKey == null || !note && freshArm != null) return null
        if (explicitCompactCommand(note) || goalCommand(note)) return null
        return current.resumeCompaction
    }
    val providerSwitch get() = journal.providerSwitch
    var workPending by mutableStateOf(journal.work)
        private set
    var workNotice by mutableStateOf<String?>(null)
    val fork get() = journal.fork
    val answerAttempts get() = journal.answers.values
    var returnedQuestion by mutableStateOf<ReviewAttachmentPick?>(null)
        private set
    var answerFeedback by mutableStateOf<InteractionAnswerFeedback?>(null)
        private set
    var submittingQuestion by mutableStateOf<String?>(null)
        private set
    private var flushing = false
    var readingAttachment by mutableStateOf(false)
        private set

    init {
        val retained = (journal.mainAttachments + journal.noteAttachments +
            journal.outbox.flatMap { it.files } + journal.queuedAttachments.flatMap { it.files } + journal.questions.values.flatMap { it.allFiles }).mapTo(mutableSetOf()) { it.id }
        // A draft upgrade can have moved the attachments before it could publish their journal.
        if (file.isFile && !referenceDrainRequired) attachmentDir.listFiles()?.filter { it.name !in retained }?.forEach { it.delete() }
    }

    private fun persist(change: DraftJournal.() -> DraftJournal = { this }) {
        if (referenceDrainRequired) throw IOException("check the saved draft with the previous client")
        if (priorVisitDraft != null) throw IOException("the original provider visit still owns this action")
        val updated = journal.change()
        val retained = updated.base?.threadReferences.orEmpty().map { it.contextId }.toSet()
        val next = updated.copy(main = main.saved(), note = note.saved(), lost = lost, child = childDraft,
            mainThreadReferences = updated.mainThreadReferences.usedIn(main.value.text).filter { it.contextId !in retained })
        store.write(productJson.encodeToString(next).encodeToByteArray())
        journal = next
    }

    private fun preserve(revision: Long, oldBase: List<ReviewSegment>) {
        val threads = mainThreadReferences()
        val words = diff(oldBase, main.segments, threads)?.insert.orEmpty()
        if (words.isEmpty()) return
        val target = journal.target
        val epoch = journal.epoch
        val refs = threads.usedIn(words.fieldText())
        val selection = if (target != null && epoch != null && refs.isNotEmpty()) {
            DraftThreadReferences(target, epoch, refs, null, null)
        } else null
        lost = lost + LostWords(revision, words, selection)
    }

    /** Adopt a newer editor from a conversation read unless local words still await acknowledgement. */
    fun observe(next: ConversationPage) {
        page = next
        if (referenceDrainRequired || priorVisitDraft != null) return
        if (next.target != null && !next.epoch.isNullOrEmpty() && MANAGED_SESSION_PROTOCOL in next.capabilities && next.activity != "offline") {
            val expired = journal.questions.filterValues { draft ->
                if (draft.prompt.isMessageQuestion) draft.target.sameComposerAs(next.target) &&
                    next.pendingInteractions.none { it == draft.prompt }
                else draft.epoch != next.epoch || draft.target != next.target || next.interactions().none { it.id == draft.prompt.id }
            }
            if (expired.isNotEmpty()) {
                persist { copy(questions = questions - expired.keys) }
                expired.values.flatMap { it.allFiles }.forEach { File(attachmentDir, it.id).delete() }
            }
        }
        val target = next.target
        if (target != null && next.conversation != null && !next.epoch.isNullOrBlank() &&
            target.objectAt("foreground")?.word("provider") == next.conversation.provider &&
            target.word("account") == next.conversation.account && target.word("thread") == next.conversation.thread &&
            pane.matches(target) && next.session == pane.lifetime &&
            MANAGED_SESSION_PROTOCOL in next.capabilities) {
            // Keep only the facts needed to compose for this account and thread after a cold start.
            val context = ConversationPage(next.session, target = target, epoch = next.epoch,
                conversation = next.conversation, environmentId = next.environmentId, capabilities = next.capabilities,
                modes = next.modes, attachmentTypes = next.attachmentTypes, attachmentLimits = next.attachmentLimits, currentRoot = next.currentRoot,
                resumeCompaction = next.resumeCompaction)
            if (context != journal.queueContext) persist { copy(queueContext = context) }
        }
        val editor = next.editor ?: return
        if (journal.mainSend == null && !flushing && journal.edit?.request?.attach == null) {
            val files = editorFiles(editor, journal.mainAttachments)
            if (files != journal.mainAttachments) persist { copy(mainAttachments = files) }
        }
        val recalled = editor.recalledInput
        if (recalled?.freshContext == true && recalled.actionId.isNotEmpty() && FRESH_CONTEXT_CAPABILITY in next.capabilities) {
            freshKey?.let { key ->
                val state = freshContexts[key]
                if (state?.recalledFrom != recalled.actionId) {
                    freshContexts[key] = FreshThreadState(state?.arm ?: reviewId(), recalled.actionId)
                }
            }
        }
        val old = journal.base
        if (journal.edit != null || flushing) return
        if (old == null || journal.epoch != next.epoch || old.id != editor.id) {
            if (old != null) preserve(old.revision, old.segments)
            main.reset(editor.segments)
            persist { copy(epoch = next.epoch, target = next.target, base = editor, mainThreadReferences = emptyList()) }
            return
        }
        if (editor.revision < old.revision || editor == old) return
        if (diff(old.segments, main.segments) == null) {
            main.reset(editor.segments)
        } else if (old.pending != null && editor.pending == null) {
            // Settlement cleared only the accepted text; the words typed meanwhile are offered back.
            preserve(old.revision, old.segments)
            main.reset(editor.segments)
        } else return // a later flush meets the newer revision as a conflict and preserves the words
        persist { copy(base = editor, mainThreadReferences = emptyList()) }
    }

    fun editMain(value: TextFieldValue) = editComposer(note = false, value)
    fun editNote(value: TextFieldValue) = editComposer(note = true, value)

    fun isClearCommand() = main.segments.singleOrNull()?.let {
        it.citation == null && it.text?.trim().equals("/clear", ignoreCase = true)
    } == true && attachments(false).isEmpty() && threadReferences(false).isEmpty()

    suspend fun submitClear() {
        if (!isClearCommand() || mainPending) throw ReviewCallFailure(null, "the draft changed")
        val current = page ?: throw ReviewCallFailure(null, "conversation unavailable")
        val key = freshKey?.takeIf { FRESH_CONTEXT_CAPABILITY in current.capabilities }
            ?: throw ReviewCallFailure(null, "fresh context unavailable in this conversation")
        if (current.interactions().any { !it.isMessageQuestion } || current.editor?.recalledInput != null) {
            throw ReviewCallFailure(null, "finish the pending question or queue edit first")
        }
        if (current.currentRoot.isNullOrEmpty() && current.olderCursor == null && current.blocks.none { !it.source.word("turn").isNullOrEmpty() }) {
            throw ReviewCallFailure(null, "this conversation already starts fresh")
        }
        val previous = main.saved()
        val composition = main.composition
        main.reset(emptyList())
        try { persist() } catch (failure: IOException) { main.restore(previous, composition); throw failure }
        freshContexts[key] = FreshThreadState(reviewId(), freshContexts[key]?.recalledFrom)
        flush()
    }

    fun cancelFresh() {
        val key = freshKey ?: return
        val state = freshContexts[key] ?: return
        if (state.recalledFrom == null) freshContexts.remove(key) else freshContexts[key] = state.copy(arm = null)
    }

    private fun editComposer(note: Boolean, value: TextFieldValue, paste: PickedAttachment? = null) {
        val field = if (note) this.note else main
        val threads = threadReferences(note)
        val previous = field.saved()
        val composing = field.composition
        field.edit(value, threads)
        if (field.segments != previous.segments) {
            promptEditProblem(field.segments.deliveryText()) { previous.segments.deliveryText() }?.let { problem ->
                field.restore(previous, composing)
                throw ReviewCallFailure(413, problem, notSent = true)
            }
        }
        try {
            persist {
                val updated = when {
                    paste == null -> this
                    note -> copy(noteAttachments = noteAttachments + paste)
                    else -> copy(mainAttachments = mainAttachments + paste)
                }
                val draft = noteThreadReferences
                if (!note || draft == null || threads.isEmpty()) return@persist updated
                val remaining = draft.items.usedIn(field.value.text)
                updated.copy(noteThreadReferences = draft.copy(items = remaining).takeIf {
                    remaining.isNotEmpty() || draft.target != composerPage?.target || draft.epoch != composerPage?.epoch
                })
            }
        } catch (failure: IOException) {
            field.restore(previous, composing)
            throw failure
        }
    }

    suspend fun attachPastedText(note: Boolean, original: List<ReviewSegment>, range: TextRange, bytes: ByteArray,
        pick: ReviewAttachmentPick): String {
        val field = if (note) this.note else main
        val files = attachments(note)
        var number = 1
        var name = "pasted-text.txt"
        while (files.any { it.descriptor.name.equals(name, ignoreCase = true) }) {
            name = "pasted-text-${++number}.txt"
        }
        val id = reviewId()
        val path = File(attachmentDir, id)
        val descriptor = ReviewAttachment("file", FILE_MEDIA_TYPE, name, bytes.size, sha256(bytes))
        if (pick.routes.none { it.problem(files.map { part -> part.descriptor } + descriptor) == null })
            throw ReviewCallFailure(null, "pasted text exceeds this route's attachment limits")
        var published = false
        try {
            withContext(Dispatchers.IO) { PrivateFile(path).write(bytes) }
            if (attachmentPick(note, pick.onPhone) != pick || field.segments != original || attachments(note) != files ||
                (if (note) notePending else mainPending)) throw ReviewCallFailure(null, "draft changed · paste again")
            val next = original.fieldText().removeRange(range.min, range.max)
            editComposer(note, TextFieldValue(next, TextRange(range.min)),
                PickedAttachment(id, descriptor, shareWith = if (note) null else pick.target))
            published = true
            return name
        } finally { if (!published) path.delete() }
    }

    fun attachTerminal(citation: ReviewCitation) {
        val editor = page?.editor
        if (editor == null || base != editor || flushing || journal.edit != null || mainPending || editor.pending != null ||
            editor.unknownAction != null || editor.pendingClaimed || main.composition != null) {
            throw ReviewCallFailure(null, "Finish the pending draft edit before attaching the selection")
        }
        val caret = main.selection.end
        main.segments.replaced(caret, caret, listOf(ReviewSegment(citation = citation))).checkPrompt()
        val old = main.saved()
        main.selection = TextRange(caret)
        try { quoteMain(citation) } catch (failure: IOException) {
            main.restore(old, null)
            throw failure
        }
    }

    fun quoteMain(citation: ReviewCitation) { main.insert(listOf(ReviewSegment(citation = citation))); persist() }
    fun quoteNote(citation: ReviewCitation) { note.insert(listOf(ReviewSegment(citation = citation))); persist() }
    fun reapply(index: Int) {
        val entry = lost[index]
        val selection = entry.references
        if (selection != null && (selection.target != threadReferenceTarget() || selection.epoch != page?.epoch)) {
            throw ReviewCallFailure(null, "The recovered references belong to a different conversation or epoch")
        }
        val previous = main.saved()
        val composition = main.composition
        val entries = lost
        main.insert(entry.segments)
        lost = lost.filterIndexed { i, _ -> i != index }
        try {
            persist {
                copy(mainThreadReferences = (mainThreadReferences + selection?.items.orEmpty())
                    .distinctBy { it.contextId })
            }
        } catch (failure: IOException) {
            main.restore(previous, composition)
            lost = entries
            throw failure
        }
    }
    fun discardLost(index: Int) { lost = lost.filterIndexed { i, _ -> i != index }; persist() }
    fun saveChild(child: ChildDraft?) { childDraft = child; persist() }

    fun sideChatSource(): SideChatSource? {
        val live = page ?: return null
        if (SIDE_CHAT_CAPABILITY !in live.capabilities || MANAGED_SESSION_PROTOCOL !in live.capabilities) return null
        val environment = live.environmentId?.takeIf { it.isNotBlank() } ?: return null
        val epoch = live.epoch?.takeIf { it.isNotBlank() } ?: return null
        val target = live.target?.takeIf { live.session == pane.lifetime && pane.matches(it) } ?: return null
        return SideChatSource(target, epoch, environment)
    }

    fun sideChatCommand(note: Boolean): SideChatCommand {
        val field = if (note) this.note else main
        val text = sideChatQuestion(field.segments.firstOrNull()?.text)
            ?: throw ReviewCallFailure(null, "Side chat command changed")
        if (field.segments.size != 1 || attachments(note).isNotEmpty()) {
            throw ReviewCallFailure(null, "Open the side chat, then add passages or files in its draft")
        }
        val refs = threadReferences(note)
        if (!threadReferencesCurrent(note) || !validThreadReferences(refs, text)) {
            throw ReviewCallFailure(null, "Review the thread references in this draft")
        }
        checkReviewPayload(text)
        return SideChatCommand(note, field.segments, text, refs)
    }

    suspend fun switchProvider(profile: ProfileChoice?): Pair<ProviderSwitch, ProviderSwitchReceipt> {
        val existing = journal.providerSwitch
        val attempt = existing ?: run {
            val current = page ?: throw ReviewCallFailure(null, "Conversation unavailable")
            val target = current.target ?: throw ReviewCallFailure(null, "Conversation changed")
            if (profile?.managed != true || profile.accountScope.isNullOrBlank() || profile.provider == null || current.epoch.isNullOrBlank() ||
                mainPending || notePending || sideChatPending || readingAttachment || outbox.isNotEmpty() || flushing ||
                main.composition != null || journal.edit != null || journal.target != target) {
                throw ReviewCallFailure(null, "Finish the pending edit or delivery before switching")
            }
            flush()
            if (journal.edit != null || journal.base?.segments != main.segments || page?.target != target ||
                page?.epoch != current.epoch) throw ReviewCallFailure(null, "Draft changed · check before switching")
            ProviderSwitch(reviewId(), target, current.epoch, SwitchProfile(profile.key, profile.provider, profile.accountScope)).also { persist { copy(providerSwitch = it) } }
        }
        val path = listOf("agent-sessions", attempt.id, "switch")
        val body = buildJsonObject {
            put("from", attempt.source)
            put("epoch", attempt.epoch)
            put("profile", attempt.profile.key.encoded)
            put("expectedAccount", attempt.profile.accountScope)
            put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
        }
        suspend fun read(method: String): ProviderSwitchReceipt {
            val receipt = try {
                api.read<ProviderSwitchReceipt>(pane.lifetime.machine, method, path, body.takeIf { method == "PUT" })
            } catch (failure: ReviewCallFailure) {
                if (failure.wireCode in setOf("AgentSwitchRefused", "AgentLaunchConflict")) {
                    persist { copy(providerSwitch = null) }
                }
                throw failure
            }
            if (receipt.id != attempt.id || receipt.thread != attempt.source.word("thread") || receipt.request != body) {
                throw ReviewCallFailure(null, "Switch receipt changed · check again")
            }
            return receipt
        }
        var receipt = if (existing == null) read("PUT") else try {
            read("GET")
        } catch (failure: ReviewCallFailure) {
            if (failure.wireCode != "AgentSwitchNotFound" || failure.status != 404) throw failure
            read("PUT")
        }
        withTimeoutOrNull(45_000) {
            while (receipt.state == "unknown") {
                delay(500)
                receipt = read(if (receipt.phase == "starting") "GET" else "PUT")
            }
        }
        if (receipt.state == "refused") {
            persist { copy(providerSwitch = null) }
            throw ReviewCallFailure(null, "Could not switch · " + receipt.reason.orEmpty())
        }
        return attempt to receipt
    }

    private var predecessorCheckedFor: String? = null

    suspend fun receivePredecessor(recovery: DraftRecovery) {
        val current = page ?: return
        val thread = pane.lifetime.conversationId ?: return
        val epoch = current.epoch ?: return
        if (referenceDrainRequired || journal.predecessorAdopted || predecessorCheckedFor == epoch ||
            recovery.drafts.none { it.journal?.target?.word("thread") == thread }) return
        val proof = try {
            api.read<ManagedPredecessor>(pane.lifetime.machine, "GET", listOf("conversations", thread, "predecessor"))
        } catch (failure: ReviewCallFailure) {
            if (failure.status == 404 && failure.wireCode == "ConversationPredecessorUnavailable") {
                predecessorCheckedFor = epoch
                return
            }
            throw failure
        }
        val source = recovery.mappedDraft(proof, current)
        if (source != null && page?.target == current.target && page?.epoch == epoch) {
            val previous = requireNotNull(source.journal)
            receiveDraft(previous, draftAttachmentsDirectory(source.file), switch = null) { true }
        }
        predecessorCheckedFor = epoch
    }

    suspend fun receiveWorktreeHandoff() {
        val next = page ?: return
        if (referenceDrainRequired) return
        val move = next.worktreeHandoff ?: return
        val target = next.target ?: return
        if (move.id == journal.receivedSwitch || move.from.word("thread") != next.conversation?.thread ||
            move.from.word("account") != next.conversation?.account || move.from.word("profile") != target.word("profile") ||
            move.from.objectAt("foreground")?.word("provider") != next.conversation?.provider) return
        val lifetime = productJson.decodeFromJsonElement<SessionLifetime>(move.from["session"] ?: return)
        val from = PaneRef(lifetime, move.from.word("paneId") ?: return)
        if (from == pane || from.lifetime.machine != pane.lifetime.machine) return
        val source = draftsAt(from)
        if (!source.hasSavedDraft) {
            persist { copy(receivedSwitch = move.id) }
        } else if (source.journal.epoch == move.epoch && source.journal.target?.sameComposerAs(move.from) == true &&
            source.journal.base?.id == move.editorId) {
            receiveSwitch(move.id, source)
        } else if (source.note.segments.isNotEmpty() || source.main.segments != source.journal.base?.segments.orEmpty() ||
            source.attachments(false).isNotEmpty() || source.attachments(true).isNotEmpty()) {
            throw ReviewCallFailure(null, "The original pane has a draft from another visit · kept there")
        }
    }

    suspend fun receiveSwitch(attempt: ProviderSwitch, source: SessionDrafts) {
        if (journal.receivedSwitch == attempt.id) return
        val current = requireNotNull(page)
        val actor = requireNotNull(current.target)
        if (current.conversation?.thread != attempt.source.word("thread") ||
            actor.word("profile") != attempt.profile.key.encoded || current.conversation?.account != attempt.profile.accountScope) {
            throw ReviewCallFailure(null, "Receiving session changed")
        }
        receiveSwitch(attempt.id, source)
    }

    private suspend fun receiveSwitch(id: String, source: SessionDrafts) {
        if (journal.receivedSwitch == id) return
        val previous = source.journal
        receiveDraft(previous, source.attachmentDir, id) { source.journal == previous }
    }

    private suspend fun receiveDraft(previous: DraftJournal, sourceDir: File, switch: String?, sourceCurrent: () -> Boolean) {
        val current = requireNotNull(page)
        val actor = requireNotNull(current.target)
        val localFiles = journal.mainAttachments.any { switch != null || it.source?.edit == null }
        if (mainPending || notePending || journal.edit != null || journal.base?.segments != main.segments ||
            note.segments.isNotEmpty() || localFiles || journal.noteAttachments.isNotEmpty())
            throw ReviewCallFailure(null, "Existing local drafts kept in both sessions")
        val dirtyMain = previous.base != null && previous.base.segments != previous.main.segments
        if (previous.edit != null || previous.mainSend != null || previous.noteSend != null || previous.outbox.isNotEmpty() ||
            dirtyMain && previous.base?.segments != current.editor?.segments) {
            throw ReviewCallFailure(null, "Unresolved draft kept in the original pane")
        }
        val receiving = journal
        val files = (previous.mainAttachments + previous.noteAttachments).filter { it.source == null }.distinctBy { it.id }
        if (files.isNotEmpty()) withContext(Dispatchers.IO) {
            for (part in files) copyOwnedAttachment(File(sourceDir, part.id), part)
        }
        if (if (switch == null) journal.predecessorAdopted else journal.receivedSwitch == switch) return
        if (journal != receiving || !sourceCurrent() || page?.target != actor || page?.epoch != current.epoch) {
            throw ReviewCallFailure(null, "Draft changed during the move · check again")
        }
        val oldMain = main.saved()
        val oldNote = note.saved()
        if (dirtyMain || previous.main.segments == main.segments) main.restore(previous.main, null)
        note.restore(previous.note, null)
        val refs = previous.noteThreadReferences?.copy(
            target = actor, epoch = requireNotNull(current.epoch), environmentId = current.environmentId, recalledFrom = null,
        )
        val mainRefs = (previous.base?.threadReferences.orEmpty() + previous.mainThreadReferences).usedIn(previous.main.segments.fieldText())
        val restored = if (switch != null) previous.mainAttachments else editorFiles(requireNotNull(current.editor),
            previous.mainAttachments.map { if (it.source == null) it.copy(shareWith = actor) else it })
        try {
            persist { copy(receivedSwitch = switch ?: receivedSwitch, predecessorAdopted = switch == null || predecessorAdopted,
                mainThreadReferences = mainRefs, noteThreadReferences = refs, mainAttachments = restored, noteAttachments = previous.noteAttachments) }
        } catch (failure: IOException) {
            main.restore(oldMain, null)
            note.restore(oldNote, null)
            throw failure
        }
    }

    fun switched(id: String) {
        if (journal.providerSwitch?.id == id) persist { copy(providerSwitch = null) }
    }

    suspend fun sideChat(source: SideChatSource?, command: SideChatCommand? = null): SideChatReceipt {
        val host = pane.lifetime.machine
        val existing = journal.sideChat
        if (existing != null && command != null) throw ReviewCallFailure(null, "Check the previous side chat")
        val attempt = existing ?: run {
            if (source == null || source.copy(throughTurn = null) != sideChatSource()) throw ReviewCallFailure(null, "Conversation changed · reopen side chat")
            if (command != null && sideChatCommand(command.note) != command) {
                throw ReviewCallFailure(null, "Side chat command changed")
            }
            val authority = api.lifecycleAuthority(host)
            if (source.copy(throughTurn = null) != sideChatSource()) throw ReviewCallFailure(null, "Conversation changed · reopen side chat")
            val operation = LifecycleOperationKey(authority.storeIncarnation, reviewId())
            SideChatAttempt(operation.id, source, command = command, operation = operation).also { persist { copy(sideChat = it) } }
        }
        val path = listOf("review-asides", attempt.id)
        val submit = attempt.operation?.let { listOf("review-asides", it.toString()) }
        val body = buildJsonObject {
            put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
            put("sideChatFrom", productJson.encodeToJsonElement(attempt.source))
        }
        var receipt = try {
            if (existing == null && submit != null) api.read<SideChatReceipt>(host, "PUT", submit, body, lifecycle = true)
            else api.read<SideChatReceipt>(host, "GET", path, lifecycle = true)
        } catch (failure: ReviewCallFailure) {
            if (existing == null && failure.notSent) {
                persist { copy(sideChat = null) }
                throw failure
            }
            if (existing != null && submit == null && failure.missing) {
                persist { copy(sideChat = null) }
                throw ReviewCallFailure(null, "Older side chat receipt unavailable · the question remains in your draft")
            }
            // A lost creation reply is observed under its original id. An authenticated miss
            // can retry that same id and source if the parent still offers it.
            if (existing != null && submit != null && failure.missing && attempt.digest == null &&
                attempt.source.copy(throughTurn = null) == sideChatSource()) {
                api.read<SideChatReceipt>(host, "PUT", submit, body, lifecycle = true)
            } else throw ReviewCallFailure(null, "Side chat outcome unknown · check again")
        }
        fun checkReceipt(observed: SideChatReceipt) {
            if (observed.asideId != attempt.id || observed.operation != attempt.operation ||
                observed.sideChatFrom != attempt.source || !recalledDigest.matches(observed.digest) ||
                attempt.digest != null && attempt.digest != observed.digest) {
                throw ReviewCallFailure(null, "Side chat receipt changed · check again")
            }
        }
        checkReceipt(receipt)
        if (existing != null && submit != null && receipt.state == "launching") {
            receipt = api.read<SideChatReceipt>(host, "PUT", submit, body, lifecycle = true)
            checkReceipt(receipt)
        }
        if (receipt.state in setOf("refused", "ended") || receipt.state == "created" && receipt.ready == null && receipt.reason != null) {
            persist { copy(sideChat = null) }
            throw ReviewCallFailure(null, receipt.reason ?: "Side chat ${receipt.state}")
        }
        if (attempt.digest == null) persist { copy(sideChat = attempt.copy(digest = receipt.digest)) }
        if (receipt.state != "created" || receipt.child == null || receipt.ready == null || receipt.readyEpoch.isNullOrBlank()) {
            throw ReviewCallFailure(null, receipt.reason ?: "Side chat is still opening · check again")
        }
        return receipt
    }

    suspend fun sendSideChatQuestion(receipt: SideChatReceipt, child: SessionDrafts) {
        val attempt = journal.sideChat?.takeIf { it.id == receipt.asideId && it.operation != null && it.operation == receipt.operation } ?: return
        val command = attempt.command?.takeIf { it.text.isNotEmpty() } ?: return
        val ready = requireNotNull(receipt.ready)
        val epoch = requireNotNull(receipt.readyEpoch)
        val existing = attempt.delivery
        if (existing != null && (existing.request.objectAt("target") != ready || existing.request.word("epoch") != epoch)) {
            throw ReviewCallFailure(null, "The side chat changed before the question was confirmed")
        }
        val send = existing ?: PendingSend(reviewId(), buildJsonObject {
            put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
            put("target", ready)
            put("session", productJson.encodeToJsonElement(child.pane.lifetime))
            put("epoch", epoch)
            put("scope", "note")
            put("mode", "direct")
            put("segments", productJson.encodeToJsonElement(listOf(ReviewSegment(text = command.text))))
            if (command.references.isNotEmpty()) put("threadReferences", productJson.encodeToJsonElement(command.references))
        }).also { persist { copy(sideChat = attempt.copy(delivery = it)) } }
        val answer = try {
            child.deliver(send, submit = existing == null, exactText = command.text)
        } catch (failure: ReviewCallFailure) {
            if (existing == null && failure.notSent) persist { copy(sideChat = null) }
            throw failure
        }
        if (answer.state !in setOf("accepted", "steered", "queued")) {
            if (answer.settlesMessage) persist { copy(sideChat = null) }
            throw ReviewCallFailure(null, "Side chat question ${answer.label("the child")}")
        }
    }

    suspend fun finishSideChat(receipt: SideChatReceipt) {
        val attempt = journal.sideChat?.takeIf { it.id == receipt.asideId } ?: return
        val command = attempt.command
        if (command == null || attempt.operation == null || attempt.source.copy(throughTurn = null) != sideChatSource()) {
            persist { copy(sideChat = null) }
            return
        }
        val field = if (command.note) note else main
        if (field.segments != command.original || attachments(command.note).isNotEmpty() ||
            threadReferences(command.note) != command.references) {
            persist { copy(sideChat = null) }
            return
        }
        val previous = field.saved()
        val composition = field.composition
        field.reset(emptyList())
        try {
            persist {
                if (command.note) copy(sideChat = null, noteThreadReferences = null) else copy(sideChat = null, mainThreadReferences = emptyList())
            }
        } catch (failure: IOException) {
            field.restore(previous, composition)
            throw failure
        }
        if (!command.note) flush()
    }

    private fun editorFiles(editor: ReviewEditor, local: List<PickedAttachment>): List<PickedAttachment> {
        val retained = local.associateBy { it.source }
        return local.filter { it.source?.edit == null } + editor.restoredFiles.flatMap { group ->
            group.files.mapIndexedNotNull { index, file ->
                if (index in group.removed) null else {
                    val ref = ReviewAttachmentSource(group.source, index, group.edit)
                    retained[ref]?.takeIf { it.descriptor == file } ?: PickedAttachment(reviewId(), file, ref)
                }
            }
        }
    }

    fun attachments(note: Boolean) = if (note) journal.noteAttachments else journal.mainAttachments

    suspend fun readAttachmentPreview(part: PickedAttachment, binding: ConversationPage?, output: java.io.OutputStream) {
        val source = part.source
        if (source == null) {
            readPrivateAttachment(File(attachmentDir, part.id), part.descriptor, output)
            return
        }
        val target = binding?.target
        val epoch = binding?.epoch
        if (target == null || epoch.isNullOrBlank()) throw IOException("Reconnect to preview")
        api.readRetainedAttachment(pane, target, epoch, source, part.descriptor, output)
    }

    private fun attachmentRoutes(note: Boolean, offline: Boolean): List<AttachmentRoute> {
        val current = composerPage ?: return emptyList()
        val parts = attachments(note).map { it.descriptor }
        return (if (offline) listOf("queue") else listOf("direct", "queue")).mapNotNull { mode ->
            current.attachmentRoute(mode, !note && freshArm != null)
        }.distinct().filter { it.problem(parts) == null && parts.size < it.limits.maxCount }
    }

    fun attachmentTypes(note: Boolean, offline: Boolean = false) = attachmentRoutes(note, offline).flatMap { it.types }.distinct()

    private fun saveAttachments(note: Boolean, files: List<PickedAttachment>) = persist {
        if (note) copy(noteAttachments = files) else copy(mainAttachments = files)
    }

    // Only forms opened from a live writable offer enter the private journal.
    // A disconnected answer keeps that offer's original target and epoch for the host's ownership check.
    fun heldQuestions(target: JsonObject?) = journal.questions.values.filter {
        it.prompt.isMessageQuestion && target != null && it.target.sameComposerAs(target)
    }

    fun openMessageQuestion(prompt: ReviewInteraction) {
        if (!prompt.isMessageQuestion || page?.pendingInteractions?.contains(prompt) != true) return
        val draft = questionDraft(prompt) ?: return
        if (journal.questions[prompt.id] != draft) persist { copy(questions = questions + (prompt.id to draft)) }
    }

    fun questionDraft(prompt: ReviewInteraction): QuestionDraft? {
        if (prompt.id in journal.answers) return null
        val current = page ?: return heldQuestions(composerPage?.target).firstOrNull { it.prompt == prompt }
        val target = current.target ?: return null
        val epoch = current.epoch ?: return null
        if (prompt.isMessageQuestion && (prompt.status != null || prompt.fields.isEmpty())) return null
        if ((!prompt.isMessageQuestion && (!prompt.allowsAttachments || !prompt.allowsText)) || !prompt.answerUnavailableReason.isNullOrEmpty() ||
            prompt !in current.interactions() || MANAGED_SESSION_PROTOCOL !in current.capabilities) return null
        val saved = journal.questions[prompt.id]
        if (saved != null && saved.prompt == prompt && saved.target.sameComposerAs(target) && prompt.isMessageQuestion)
            return saved.copy(target = target, epoch = epoch)
        return saved?.takeIf { it.target == target && it.epoch == epoch && it.prompt == prompt } ?: QuestionDraft(prompt, target, epoch)
    }

    fun editQuestion(prompt: ReviewInteraction, choice: String?, words: String, note: String) {
        val draft = questionDraft(prompt) ?: return
        val next = draft.copy(choice = choice, words = words, note = note)
        if (draft != next) persist { copy(questions = questions + (prompt.id to next)) }
    }

    fun editQuestionField(prompt: ReviewInteraction, ordinal: Int, choice: String?, words: String) {
        val draft = questionDraft(prompt) ?: return
        val field = draft.fields[ordinal] ?: QuestionFieldDraft()
        val next = draft.copy(fields = draft.fields + (ordinal to field.copy(choice = choice, words = words)))
        if (draft != next) persist { copy(questions = questions + (prompt.id to next)) }
    }

    fun returnToQuestion(pick: ReviewAttachmentPick) {
        val draft = pick.question?.let(::questionDraft) ?: return
        if (draft.target == pick.target && draft.epoch == pick.epoch) returnedQuestion = pick
    }

    fun questionShown(pick: ReviewAttachmentPick) {
        if (returnedQuestion == pick) returnedQuestion = null
    }

    fun questionPick(prompt: ReviewInteraction, ordinal: Int? = null): ReviewAttachmentPick? {
        val draft = questionDraft(prompt) ?: return null
        if (prompt.isMessageQuestion && prompt.fields.none { it.ordinal == ordinal && it.allowsAttachments }) return null
        if (draft.allFiles.size >= QUESTION_FILE_COUNT || readingAttachment) return null
        val routes = if (prompt.isMessageQuestion) listOfNotNull(page?.attachmentRoute("direct"), page?.attachmentRoute("queue"))
            else listOf(questionAttachmentRoute)
        if (routes.isEmpty()) return null
        return ReviewAttachmentPick(pane, false, routes.flatMap { it.types }.distinct(), page?.conversation?.provider,
            draft.target, draft.epoch, prompt, routes = routes, questionOrdinal = ordinal)
    }

    fun removeQuestionFile(prompt: ReviewInteraction, file: PickedAttachment, ordinal: Int? = null) {
        val draft = questionDraft(prompt) ?: return
        val files = draft.filesFor(ordinal)
        if (file !in files) return
        persist { copy(questions = questions + (prompt.id to draft.withFiles(ordinal, files - file))) }
        File(attachmentDir, file.id).delete()
    }

    fun attachmentPick(note: Boolean, offline: Boolean = false): ReviewAttachmentPick? {
        val current = composerPage ?: return null
        val routes = attachmentRoutes(note, offline)
        if (routes.isEmpty()) return null
        val types = routes.flatMap { it.types }.distinct()
        return ReviewAttachmentPick(pane, note, types, current.conversation?.provider, current.target ?: return null,
            current.epoch ?: return null, onPhone = offline, routes = routes)
    }

    private fun copyOwnedAttachment(original: File, part: PickedAttachment) {
        val digest = MessageDigest.getInstance("SHA-256")
        PrivateFile(File(attachmentDir, part.id)).write { output ->
            val size = DigestInputStream(original.inputStream(), digest).use { it.copyTo(output) }
            val hash = digest.digest().joinToString("") { "%02x".format(it) }
            if (size != part.descriptor.length.toLong() || hash != part.descriptor.sha256) {
                throw IOException("original attachment changed")
            }
        }
    }

    /** Commit the payload and the import receipt together. A retry can only retire the same inbox item. */
    suspend fun importShare(share: ComposerShare, files: ComposerShares, stillSelected: () -> Boolean) {
        if (journal.importedShare == share.id) return
        val pick = mainEditorPick() ?: throw ReviewCallFailure(null, "The shared draft is not ready to edit")
        val prior = journal.mainAttachments
        val additions = share.attachments.toMutableList()
        val routes = attachmentRoutes(note = false, offline = false)
        if (prior.size + additions.size + share.sources.size > ATTACHMENT_COUNT)
            throw ReviewCallFailure(null, "too many attachments · shared draft kept in inbox")
        val before = main.value.text
        val suffix = when {
            share.text.isEmpty() || before == share.text || before.endsWith("\n\n" + share.text) -> ""
            before.isBlank() -> share.text
            else -> "\n\n" + share.text
        }
        val next = when {
            suffix.isEmpty() -> main.segments
            before.isBlank() -> listOf(ReviewSegment(text = suffix))
            else -> main.segments.replaced(before.length, before.length, listOf(ReviewSegment(text = suffix)))
        }
        next.checkPrompt()
        val paths = mutableListOf<File>()
        var staged = false
        try {
            withContext(Dispatchers.IO) {
                for (part in share.attachments) {
                    paths += File(attachmentDir, part.id)
                    copyOwnedAttachment(files.file(share, part), part)
                }
                for (source in share.sources) {
                    val path = File(attachmentDir, source.id)
                    paths += path
                    additions += prepareAttachment(files.file(share, source), path, source.id, source.name, routes,
                        (prior + additions).map { it.descriptor }, false, source.mime)
                }
            }
            if (!stillSelected() || !mainEditorCurrent(pick) || journal.mainAttachments != prior ||
                share.sources.isNotEmpty() && attachmentRoutes(note = false, offline = false) != routes) {
                throw ReviewCallFailure(null, "The shared draft changed · check its destination again")
            }
            staged = true
        } finally {
            // A failed copy has no journal receipt. Its original is still in the inbox.
            if (!staged) paths.forEach { it.delete() }
        }
        val original = main.saved()
        val composing = main.composition
        if (suffix.isNotEmpty()) {
            main.reset(next)
            main.selection = TextRange(main.value.text.length)
        }
        try {
            persist { copy(mainAttachments = prior + additions.map { it.copy(shareWith = pick.target) }, importedShare = share.id) }
        } catch (failure: IOException) {
            main.restore(original, composing)
            throw failure
        }
    }

    fun inputHistoryPick(): MainEditorPick? =
        mainEditorPick()?.takeIf { INPUT_HISTORY_CAPABILITY in page?.capabilities.orEmpty() }

    fun mainEditorPick(): MainEditorPick? {
        val current = page ?: return null
        val target = current.target ?: return null
        val epoch = current.epoch ?: return null
        val editor = journal.base ?: return null
        val observed = current.editor ?: return null
        if (MANAGED_SESSION_PROTOCOL !in current.capabilities ||
            journal.target?.sameComposerAs(target) != true || epoch != journal.epoch || observed.id != editor.id ||
            observed.revision > editor.revision || editor.pending != null || observed.pending != null ||
            editor.pendingClaimed || observed.pendingClaimed ||
            editor.unknownAction != null || observed.unknownAction != null || mainPending || readingAttachment) return null
        return MainEditorPick(target, epoch, current.workspaceCwd, editor, main.segments)
    }

    fun inputHistoryCurrent(pick: MainEditorPick): Boolean =
        INPUT_HISTORY_CAPABILITY in page?.capabilities.orEmpty() && mainEditorCurrent(pick)

    private fun mainEditorCurrent(pick: MainEditorPick): Boolean {
        val current = mainEditorPick() ?: return false
        if (current.target != pick.target || current.epoch != pick.epoch || current.cwd != pick.cwd ||
            current.editor.id != pick.editor.id || current.words != pick.words) return false
        // A normal draft flush may acknowledge the same words while the history dialog is open.
        return current.editor.revision == pick.editor.revision ||
            pick.editor.segments != pick.words && current.editor.segments == pick.words
    }

    val inputHistoryReady get() = journal.edit == null && journal.base?.segments == main.segments

    /** Recall uses the shared editor's revision but leaves the local draft intact until acknowledgement. */
    suspend fun restoreInputHistory(pick: MainEditorPick, text: String) {
        if (!inputHistoryReady || flushing) throw ReviewCallFailure(null, "Current draft is still saving · try again")
        if (!inputHistoryCurrent(pick)) throw ReviewCallFailure(null, "Conversation or draft changed · reopen history")
        replaceMainText(pick, text)
    }

    suspend fun replaceMainText(pick: MainEditorPick, text: String) {
        if (!inputHistoryReady && !flushing && mainEditorCurrent(pick)) flush(pick.words)
        if (!mainEditorCurrent(pick)) throw ReviewCallFailure(null, "The conversation or draft changed")
        if (!inputHistoryReady || flushing) throw ReviewCallFailure(null, "Current draft is still saving · try again")
        val editor = requireNotNull(journal.base)
        val replacement = listOf(ReviewSegment(text = text))
        val change = diff(editor.segments, replacement) ?: return
        val request = ReviewEditorEdit(pick.target, pick.epoch, editor.id, editor.revision,
            change.start, change.end, caret = graphemes(text).size, segments = change.insert, requireIdle = true)
        flushing = true
        try {
            val result = writeEditor(PendingEdit(reviewId(), request))
            val current = page
            if (result.state != "applied" || result.editor.id != editor.id || result.editor.revision <= editor.revision ||
                result.editor.segments != replacement ||
                current?.target != pick.target || current.epoch != pick.epoch || current.workspaceCwd != pick.cwd ||
                (current.editor?.revision ?: 0) > result.editor.revision || main.segments != pick.words) {
                throw ReviewCallFailure(null, "Conversation or draft changed · reopen history")
            }
            val old = main.saved()
            val composition = main.composition
            main.reset(result.editor.segments)
            main.selection = TextRange(text.length)
            try {
                persist { copy(base = result.editor, target = pick.target) }
            } catch (failure: IOException) {
                main.reset(old.segments)
                main.selection = TextRange(old.anchor, old.focus)
                main.composition = composition
                throw failure
            }
        } finally { flushing = false }
    }

    fun workspaceReferencePick(note: Boolean): WorkspaceReferencePick? {
        val current = page ?: return null
        if (MANAGED_SESSION_PROTOCOL !in current.capabilities || WORKSPACE_REFERENCE_CAPABILITY !in current.capabilities ||
            (if (note) notePending else mainPending)) return null
        val field = if (note) this.note else main
        return WorkspaceReferencePick(current.target ?: return null, current.epoch ?: return null, note, field.saved())
    }

    fun insertWorkspaceReference(pick: WorkspaceReferencePick, token: String) {
        if (workspaceReferencePick(pick.note) != pick) throw ReviewCallFailure(null, "Conversation or draft changed · reopen the picker")
        val field = if (pick.note) note else main
        val draft = field.value.text
        val caret = pick.draft.focus
        val before = if (draft.getOrNull(caret - 1)?.isWhitespace() == false) " " else ""
        val after = if (draft.getOrNull(caret)?.isWhitespace() == false) " " else ""
        field.selection = TextRange(caret)
        field.insert(listOf(ReviewSegment(text = before + token + after)))
        persist()
    }

    private fun recalledInput(note: Boolean) = if (note) null else journal.base?.recalledInput

    private fun mainThreadReferences() = (journal.base?.threadReferences.orEmpty() + journal.mainThreadReferences)
        .usedIn(main.value.text)

    fun threadReferences(note: Boolean) = if (note) journal.noteThreadReferences?.items.orEmpty() else mainThreadReferences()

    private fun threadReferenceTarget(): JsonObject? {
        val current = composerPage ?: return null
        val target = current.target ?: return null
        val account = target.word("account") ?: return null
        val threadId = target.word("thread") ?: return null
        val provider = target.objectAt("foreground")?.word("provider") ?: return null
        return target.takeIf {
            MANAGED_SESSION_PROTOCOL in current.capabilities &&
                !current.epoch.isNullOrEmpty() && current.session == pane.lifetime && pane.matches(it) &&
                !it.word("profile").isNullOrEmpty() && current.conversation == ReviewConversation(provider, account, threadId) &&
                THREAD_REFERENCE_CAPABILITY in current.capabilities && !current.environmentId.isNullOrBlank()
        }
    }

    fun threadReferencesCurrent(note: Boolean): Boolean {
        val source = recalledInput(note)
        if (source != null && (source.threadReferences.isEmpty() && !source.freshContext ||
                source != (page?.editor ?: journal.base)?.recalledInput)) return false
        val draft = if (note) journal.noteThreadReferences else null
        val text = (if (note) this.note else main).value.text
        val threads = threadReferences(note)
        if (threads.isNotEmpty() || THREAD_REFERENCE_CAPABILITY in composerPage?.capabilities.orEmpty()) {
            if (!validThreadReferences(threads, text)) return false
            if (!note && threads.isNotEmpty() && (journal.target != threadReferenceTarget() ||
                    journal.epoch != composerPage?.epoch)) return false
        }
        return draft == null || draft.target == composerPage?.target && draft.epoch == composerPage?.epoch &&
            (threads.isEmpty() || draft.target == threadReferenceTarget() && draft.environmentId == composerPage?.environmentId)
    }

    fun pullRequestPick(note: Boolean): PullRequestPick? {
        val current = composerPage ?: return null
        if ("review-pull-requests/2" !in current.capabilities || (if (note) notePending else mainPending) ||
            !note && journal.base == null) return null
        val target = current.target ?: return null
        val epoch = current.epoch ?: return null
        return PullRequestPick(target, epoch, note, (if (note) this.note else main).saved())
    }

    suspend fun pullRequests(pick: PullRequestPick, query: String, operation: String = "", reference: String? = null, id: String? = null, until: String? = null, history: Boolean = false, cursor: String? = null, selection: PullWatchSelection? = null): PullRequestPage {
        if (pullRequestPick(pick.note)?.target != pick.target || composerPage?.epoch != pick.epoch) {
            throw ReviewCallFailure(null, "Conversation changed · reopen pull requests", notSent = true)
        }
        return api.read(pane.lifetime.machine, "POST", listOf("review-pull-requests"), buildJsonObject {
            put("target", pick.target); put("epoch", pick.epoch); put("query", query)
            if (history) put("history", true)
            if (cursor != null) put("cursor", cursor)
            if (selection != null) put("selection", productJson.encodeToJsonElement(selection))
            if (reference != null) {
                put("operation", operation); put("reference", reference); put("id", requireNotNull(id))
                if (until != null) put("until", until)
            }
        })
    }

    fun attachPullRequests(pick: PullRequestPick, rows: List<PullRequestContext>, range: TextRange) {
        if (pick != pullRequestPick(pick.note)) throw ReviewCallFailure(null, "Draft changed · reopen comments", notSent = true)
        if (rows.isEmpty() || rows.any { !it.valid() }) throw ReviewCallFailure(null, "Comment version unavailable", notSent = true)
        val field = if (pick.note) note else main
        val parts = rows.flatMap { listOf(ReviewSegment(pullRequest = it), ReviewSegment(text = " ")) }
        field.segments.replaced(range.min, range.max, parts).checkPrompt()
        val composition = field.composition
        field.selection = range
        field.insert(parts)
        try { persist() } catch (failure: IOException) { field.restore(pick.draft, composition); throw failure }
    }

    fun codeQuotePick(note: Boolean): CodeQuotePick? {
        val current = composerPage ?: return null
        if ("review-code-quote/1" !in current.capabilities || (if (note) notePending else mainPending) ||
            !note && journal.base == null) return null
        return CodeQuotePick(current.target ?: return null, current.epoch ?: return null, note, (if (note) this.note else main).saved())
    }

    /**
     * Adds verified lines at the caret the pick saw, only while that composer still holds the same words and caret.
     * The quote expands to whole lines for the agent, so it starts on a line of its own.
     */
    fun attachCodeQuote(pick: CodeQuotePick, comment: ReviewComment) {
        if (pick != codeQuotePick(pick.note)) throw ReviewCallFailure(null, "Draft changed · add the lines again", notSent = true)
        val field = if (pick.note) note else main
        val caret = field.selection.end
        val insert = listOfNotNull(ReviewSegment(text = "\n").takeIf { caret > 0 && field.value.text[caret - 1] != '\n' },
            ReviewSegment(reviewComment = comment), ReviewSegment(text = "\n"))
        field.segments.replaced(caret, caret, insert).checkPrompt()
        val composition = field.composition
        field.selection = TextRange(caret)
        field.insert(insert)
        try { persist() } catch (failure: IOException) { field.restore(pick.draft, composition); throw failure }
    }

    fun threadReferencePick(note: Boolean): ThreadReferencePick? {
        if ((!note && journal.base == null) || (if (note) notePending else mainPending) || !threadReferencesCurrent(note)) return null
        val target = threadReferenceTarget() ?: return null
        val environmentId = requireNotNull(page?.environmentId)
        val selected = threadReferences(note)
        if (selected.size >= THREAD_REFERENCE_LIMIT) return null
        return ThreadReferencePick(target, requireNotNull(page?.epoch), note, environmentId, selected,
            recalledInput(note)?.actionId, (if (note) this.note else main).saved())
    }

    suspend fun pasteComposerFragment(note: Boolean, saved: LocalText, range: TextRange, clip: ComposerFragment): Int {
        val field = if (note) this.note else main
        val destination = composerPage?.target
        val epoch = composerPage?.epoch
        fun current() = field.saved() == saved && destination == composerPage?.target && epoch == composerPage?.epoch &&
            !(if (note) notePending else mainPending)
        if (!current()) throw ReviewCallFailure(null, "Draft changed · paste again")
        if (clip.segments.any { it.pullRequest != null } && pullRequestPick(note) == null)
            throw ReviewCallFailure(null, "This conversation cannot receive pull request attachments", notSent = true)
        val scoped = clip.threads.distinctBy { it.scope }
        if (scoped.size > THREAD_REFERENCE_LIMIT) throw ReviewCallFailure(null, "Too many pasted thread references")
        val pick = threadReferencePick(note)
        val imported = mutableMapOf<Pair<String, String>, ReviewThreadReference>()
        if (pick != null) for ((environment, refs) in scoped.groupBy { it.environmentId }) {
            val rows = try { pick.resolve(api, pane.lifetime.machine, environment, refs.map { it.threadId }) }
                catch (_: ReviewCallFailure) { emptyList() }
            for (row in rows) imported[row.scope] = ReviewThreadReference(reviewId(), row.environmentId, row.threadId, row.title)
        }
        if (!current() || threadReferencePick(note) != pick) throw ReviewCallFailure(null, "Draft changed · paste again")
        var skipped = scoped.size - imported.size
        val quotes = "review-code-quote/1" in composerPage?.capabilities.orEmpty()
        val insert = clip.segments.map { segment ->
            val citation = segment.citation
            // A composer that cannot hold a code quote still receives its literal lines and note as text.
            if (segment.reviewComment != null) (if (quotes) segment else ReviewSegment(text = segment.reviewComment.prompt()))
            else if (segment.pullRequest != null) segment else if (citation != null) {
                try { api.paired(citation.route.machine); segment }
                catch (_: ReviewCallFailure) { skipped++; ReviewSegment(text = citation.text) }
            } else ReviewSegment(text = clip.threadLinksAsText(segment.text.orEmpty()) { ref ->
                imported[ref.scope]?.token ?: clip.fallback(ref)
            })
        }
        val body = field.segments.replaced(range.min, range.max, insert)
        promptEditProblem(body.deliveryText()) { field.segments.deliveryText() }?.let { throw ReviewCallFailure(null, it) }
        val text = body.fieldText()
        val next = (threadReferences(note) + imported.values).usedIn(text)
        if (next.size > THREAD_REFERENCE_LIMIT) throw ReviewCallFailure(null, "Remove a thread reference before pasting")
        val composing = field.composition
        field.selection = range
        field.insert(insert)
        try {
            persist {
                if (!note) copy(mainThreadReferences = mainThreadReferences + imported.values)
                else if (imported.isNotEmpty()) copy(noteThreadReferences = DraftThreadReferences(
                    requireNotNull(destination), requireNotNull(epoch), next, pick?.recalledFrom, pick?.environmentId))
                else copy(noteThreadReferences = noteThreadReferences?.copy(items = next))
            }
        } catch (failure: IOException) { field.restore(saved, composing); throw failure }
        return skipped
    }

    fun insertThreadReference(pick: ThreadReferencePick, row: ThreadReferenceOption) {
        if (threadReferencePick(pick.note) != pick || !pick.accepts(row)) {
            throw ReviewCallFailure(null, "Conversation or draft changed · reopen the picker")
        }
        val thread = ReviewThreadReference(reviewId(), row.environmentId, row.threadId, row.title)
        val field = if (pick.note) note else main
        val beforeEdit = field.saved()
        val composition = field.composition
        val caret = field.selection.end
        val text = field.value.text
        val before = if (text.getOrNull(caret - 1)?.isWhitespace() == false) " " else ""
        val after = if (text.getOrNull(caret)?.isWhitespace() == false) " " else ""
        field.selection = TextRange(caret)
        field.insert(listOf(ReviewSegment(text = before + thread.token + after)))
        val next = DraftThreadReferences(pick.target, pick.epoch, pick.selected + thread, pick.recalledFrom, pick.environmentId)
        try {
            persist { if (pick.note) copy(noteThreadReferences = next) else copy(mainThreadReferences = mainThreadReferences + thread) }
        } catch (failure: IOException) {
            field.restore(beforeEdit, composition)
            throw failure
        }
    }

    fun removeThreadReference(note: Boolean, reference: ReviewThreadReference) {
        if (if (note) notePending else mainPending) return
        val draft = journal.noteThreadReferences
        if (reference !in threadReferences(note)) return
        val field = if (note) this.note else main
        val beforeEdit = field.saved()
        val composition = field.composition
        for (link in threadReferenceLinks(field.value.text).filter { it.groupValues[1] == reference.contextId }.asReversed()) {
            val start = link.range.first
            val end = link.range.last + 1
            val savedCaret = field.selection
            fun shifted(caret: Int) = if (caret >= end) caret - (end - start) else caret.coerceAtMost(start)
            field.reset(field.segments.replaced(start, end, emptyList()))
            field.selection = TextRange(shifted(savedCaret.start), shifted(savedCaret.end))
        }
        val remaining = draft?.let {
            val items = it.items - reference
            it.copy(items = items).takeIf { items.isNotEmpty() || it.recalledFrom != null }
        }
        try {
            persist { if (note) copy(noteThreadReferences = remaining) else this }
        } catch (failure: IOException) {
            field.restore(beforeEdit, composition)
            throw failure
        }
    }

    suspend fun addAttachments(pick: ReviewAttachmentPick, resolver: ContentResolver, uris: List<Uri>) {
        if (uris.isEmpty()) return
        val note = pick.note
        val prompt = pick.question
        val ordinal = pick.questionOrdinal
        fun currentPick() = if (prompt == null) attachmentPick(note, pick.onPhone) else questionPick(prompt, ordinal)
        if (pick.pane != pane || readingAttachment || currentPick() != pick ||
            prompt == null && (if (note) notePending else mainPending)) {
            throw ReviewCallFailure(null, "destination changed · select the files again")
        }
        val draft = prompt?.let(::questionDraft)
        val files = draft?.filesFor(ordinal) ?: attachments(note)
        fun groupFiles(): List<PickedAttachment> = when {
            prompt == null -> attachments(note)
            prompt.isMessageQuestion -> questionDraft(prompt)?.allFiles.orEmpty()
            else -> journal.questions.values.filter { it.target == pick.target && it.epoch == pick.epoch &&
                (it.prompt.id == prompt.id || prompt.requestId != null && it.prompt.requestId == prompt.requestId) }.flatMap { it.files }
        }
        val prior = groupFiles()
        readingAttachment = true
        val added = try {
            readAttachments(resolver, uris, attachmentDir, pick.routes, prior.map { it.descriptor },
                question = prompt != null && !prompt.isMessageQuestion)
        } finally { readingAttachment = false }
        var attemptedJournalWrite = false
        try {
            if (currentPick() != pick || groupFiles() != prior || prompt == null && (if (note) notePending else mainPending))
                throw ReviewCallFailure(null, "draft changed · select the files again")
            // A failed directory sync may follow an atomic journal rename. Recovery owns those files.
            attemptedJournalWrite = true
            if (prompt == null) {
                saveAttachments(note, files + if (note) added else added.map { it.copy(shareWith = pick.target) })
                if (!note && !pick.onPhone) flush()
            } else {
                val current = requireNotNull(questionDraft(prompt))
                persist { copy(questions = questions + (prompt.id to current.withFiles(ordinal, files + added))) }
            }
        } finally {
            if (!attemptedJournalWrite) added.forEach { File(attachmentDir, it.id).delete() }
        }
    }

    suspend fun removeAttachment(note: Boolean, attachment: PickedAttachment) {
        if (if (note) notePending else mainPending) return
        if (!note && attachment.source?.edit != null) {
            flush()
            val actor = page?.target ?: throw ReviewCallFailure(null, "Reconnect to remove this shared attachment")
            val editor = journal.base ?: return
            if (flushing || journal.edit != null) throw ReviewCallFailure(null, "Wait for the current edit")
            val edit = ReviewEditorEdit(actor, requireNotNull(journal.epoch), editor.id, editor.revision, 0, 0, 0,
                emptyList(), removeAttachment = attachment.source)
            persist { copy(edit = PendingEdit(reviewId(), edit)) }
            flush()
            return
        }
        if (!note && attachment.id in journal.edit?.localFiles.orEmpty()) {
            throw ReviewCallFailure(null, "Attachment is still being saved")
        }
        saveAttachments(note, attachments(note) - attachment)
        File(attachmentDir, attachment.id).delete()
    }

    fun attachmentRecoveries(note: Boolean): List<QueuedAttachments> {
        val target = page?.target ?: return emptyList()
        val scope = if (note) "note" else "main"
        return journal.queuedAttachments.filter { it.recoverable && it.scope == scope && target.sameComposerAs(it.target) &&
            (note || it.files.isNotEmpty() || recoveryThreadReferences(note, it).isNotEmpty()) }
    }

    fun recoveryThreadReferences(note: Boolean, entry: QueuedAttachments) =
        if (!note || entry.action == recalledInput(note)?.actionId) emptyList() else entry.threadReferences

    fun canRestoreQueuedAttachments(note: Boolean, entry: QueuedAttachments) =
        (!note || this.note.segments.isEmpty()) && attachments(note).isEmpty() &&
            (!note || threadReferences(note).isEmpty() || entry.action == recalledInput(note)?.actionId)

    fun restoreQueuedAttachments(note: Boolean, entry: QueuedAttachments) {
        if (entry !in attachmentRecoveries(note) || readingAttachment || (if (note) notePending else mainPending)) return
        if (!canRestoreQueuedAttachments(note, entry)) {
            val problem = if (note && this.note.segments.isNotEmpty()) "clear the current note first"
                else "Remove current attachments and thread references first"
            throw ReviewCallFailure(null, problem)
        }
        val refs = recoveryThreadReferences(note, entry)
        val restored = if (refs.isEmpty()) null else {
            if (page?.epoch != entry.epoch || threadReferenceTarget() != entry.target) {
                throw ReviewCallFailure(null, "Selected threads belong to a different conversation or epoch")
            }
            DraftThreadReferences(entry.target, entry.epoch, refs, recalledInput(note)?.actionId, requireNotNull(page?.environmentId))
        }
        val previous = this.note.saved()
        entry.originalNote?.let {
            this.note.reset(it)
            this.note.selection = TextRange(it.fieldText().length)
        }
        try {
            persist {
                val next = if (note) copy(noteAttachments = entry.files, noteThreadReferences = restored)
                    else copy(mainAttachments = entry.files)
                next.copy(queuedAttachments = queuedAttachments - entry,
                    handledRecalledNotes = if (note && entry.recalled) handledRecalledNotes + entry.action else handledRecalledNotes)
            }
        } catch (failure: IOException) {
            this.note.reset(previous.segments)
            this.note.selection = TextRange(previous.anchor, previous.focus)
            throw failure
        }
    }

    /**
     * Send local words in order, one edit in flight. An uncertain edit retries under its original id;
     * an active composition stays with the input method until it commits.
     */
    suspend fun flush(expected: List<ReviewSegment>? = null) {
        if (flushing || priorVisitDraft != null) return
        flushing = true
        try {
            while (true) {
                if (MANAGED_SESSION_PROTOCOL !in page?.capabilities.orEmpty() || expected != null && main.segments != expected) return
                val previous = journal.edit
                val pending = previous ?: run {
                    if (main.composition != null) return
                    val base = journal.base ?: return
                    if (base.pending != null) return // a frozen send keeps newly typed words local
                    val threads = mainThreadReferences()
                    main.segments.checkPrompt()
                    val target = journal.target ?: return
                    val epoch = requireNotNull(journal.epoch)
                    val change = diff(base.segments, main.segments, threads)
                    val files = journal.mainAttachments.filter { it.source == null && it.shareWith?.sameComposerAs(target) == true }
                    if (change == null && files.isEmpty()) return
                    val upload = files.takeIf { it.isNotEmpty() }?.let { ReviewEditorUpload(reviewId(), it.map { part -> part.descriptor }) }
                    val insert = change?.insert.orEmpty()
                    val request = ReviewEditorEdit(target, epoch, base.id, base.revision, change?.start ?: 0, change?.end ?: 0,
                        main.segments.unitAt(main.selection.end), insert, threadReferences = threads.usedIn(insert.fieldText()), attach = upload)
                    PendingEdit(reviewId(), request, files.map { it.id }).also { persist { copy(edit = it) } }
                }
                val origin = pending.request.target
                val active = page?.target ?: origin
                val old = requireNotNull(journal.base)
                if (!active.sameComposerAs(origin)) {
                    val editor = page?.editor ?: return
                    preserve(old.revision, old.segments)
                    main.reset(editor.segments)
                    persist { copy(base = editor, target = active, epoch = page?.epoch, edit = null,
                        mainThreadReferences = emptyList()) }
                    return
                }
                // Only the live routing identity changes after a restart. The
                // original worker edit id, epoch, range and body remain frozen.
                val request = pending.request.copy(target = active)
                val result = try {
                    val edit = pending.copy(request = request)
                    val fileEdit = request.attach != null || request.removeAttachment != null
                    val receipt = if (previous != null && fileEdit) writeEditor(edit, observe = true) else null
                    if (receipt != null && receipt.state != "absent") receipt else {
                        request.attach?.let { upload ->
                            require(upload.files.size == pending.localFiles.size)
                            for ((index, id) in pending.localFiles.withIndex()) {
                                api.uploadAttachment(pane.lifetime.machine, upload.upload, active, request.epoch, index,
                                    upload.files[index], File(attachmentDir, id))
                            }
                        }
                        writeEditor(edit)
                    }
                }
                catch (failure: ReviewCallFailure) {
                    if ((request.attach != null || request.removeAttachment != null) && failure.notSent &&
                        failure.status in listOf(400, 413)) {
                        persist { copy(edit = null, mainAttachments = mainAttachments.map {
                            if (it.id in pending.localFiles) it.copy(shareWith = null) else it
                        }) }
                        throw ReviewCallFailure(failure.status, "Shared attachment refused · draft kept on this phone", notSent = true)
                    }
                    if (failure.status == 413 && failure.notSent) {
                        if (previous != null) throw ReviewCallFailure(413, "Earlier edit outcome unconfirmed · checking the original request")
                        persist { copy(edit = null) }
                        throw ReviewCallFailure(413, "Draft saved here · this connection refused the message size", notSent = true)
                    }
                    throw failure
                }
                when (result.state) {
                    "applied" -> {
                        val units = old.segments.units()
                        val applied = (units.take(request.start) + request.segments.units() + units.drop(request.end)).joined()
                        val appliedRefs = (old.threadReferences + request.threadReferences).distinctBy { it.contextId }
                            .usedIn(applied.fieldText())
                        val readNewer = result.appliedRevision?.let { result.editor.revision > it } == true
                        if (!readNewer && result.editor.segments == applied && result.editor.threadReferences != appliedRefs) {
                            throw ReviewCallFailure(null, "Shared editor has not confirmed the selected references")
                        }
                        val changed = result.editor.segments != applied || result.editor.threadReferences != appliedRefs
                        if (changed) {
                            // A durable receipt may be returned alongside a
                            // newer draft. Offer only words typed after this edit.
                            preserve(result.appliedRevision ?: old.revision, applied)
                            main.reset(result.editor.segments)
                        }
                        val local = journal.mainAttachments.filterNot { it.id in pending.localFiles }
                        val files = editorFiles(result.editor, local)
                        persist { copy(base = result.editor, target = active, epoch = page?.epoch ?: epoch, edit = null,
                            mainAttachments = files, mainThreadReferences = if (changed) emptyList() else mainThreadReferences) }
                    }
                    "conflict" -> {
                        preserve(pending.request.expectedRevision, old.segments)
                        main.reset(result.editor.segments)
                        val local = journal.mainAttachments.map { if (it.id in pending.localFiles) it.copy(shareWith = null) else it }
                        persist { copy(base = result.editor, target = active, epoch = page?.epoch ?: epoch, edit = null,
                            mainAttachments = editorFiles(result.editor, local), mainThreadReferences = emptyList()) }
                        if (request.attach != null || request.removeAttachment != null)
                            throw ReviewCallFailure(409, "Shared draft changed · review the attachments")
                        return
                    }
                    "pending" -> return
                    else -> throw ReviewCallFailure(null, "edit acknowledgement is invalid")
                }
            }
        } finally { flushing = false }
    }

    private suspend fun writeEditor(edit: PendingEdit, observe: Boolean = false) = api.read<ReviewEditorResult>(
        pane.lifetime.machine, if (observe) "POST" else "PUT",
        listOf("sessions", pane.lifetime.address, "managed", "editor", edit.id) + if (observe) listOf("receipt") else emptyList(),
        JsonObject((productJson.encodeToJsonElement(edit.request) as JsonObject) +
            ("sessionProtocol" to JsonPrimitive(MANAGED_SESSION_PROTOCOL))), conflictBody = true)

    suspend fun interactionAnswer(attempt: InteractionAnswerAttempt, actor: JsonObject, submit: Boolean, held: QuestionDraft? = null) {
        if (!attempt.belongsTo(actor)) return
        if (submit) {
            if (attempt.id in journal.answers || actor != attempt.target) return
            val offer = page?.pendingInteractions?.singleOrNull { it.id == attempt.id && it.isMessageQuestion }
            val draft = if (attempt.decision == null) journal.questions[attempt.id]
                else if (held != null) held.takeIf { it.prompt.id == attempt.id && it in heldQuestions(actor) }
                else offer?.let(::questionDraft)
            if (attempt.decision != null && (draft == null || draft.target != actor || draft.epoch != attempt.epoch ||
                attempt.decision == "answer" && draft.messageAnswers() != attempt.fields))
                throw ReviewCallFailure(null, "Questions changed · review them again")
            val descriptors = if (attempt.decision == null) attempt.attachments else attempt.fields.flatMap { it.attachments }
            if (descriptors.isNotEmpty()) {
                if (draft == null || held == null && questionDraft(draft.prompt) != draft || draft.target != actor || draft.epoch != attempt.epoch ||
                    draft.allFiles.map { it.descriptor } != descriptors) throw ReviewCallFailure(null, "question files changed · review them again")
                fun checkFiles() {
                    val error = if (held != null) reviewAttachmentLimitError(actor.objectAt("foreground")?.word("provider"), descriptors)
                    else if (attempt.decision == null) questionAttachmentRoute.problem(descriptors) else {
                        val current = page ?: throw ReviewCallFailure(null, "conversation not loaded")
                        val mode = requireNotNull(attempt.mode)
                        val directTypes = current.attachmentTypesFor("direct")
                        val useQueue = mode == "direct" && "queue" in current.modes && ("direct" !in current.modes ||
                            !current.currentRoot.isNullOrEmpty() && descriptors.any { it.mediaType !in directTypes })
                        current.attachmentProblem(if (useQueue) "queue" else mode, false, descriptors)
                    }
                    error?.let { throw ReviewCallFailure(null, it, notSent = true) }
                }
                checkFiles()
                answerFeedback = InteractionAnswerFeedback(attempt.id, actor, "Uploading question files…", false)
                try {
                    for ((index, file) in draft.allFiles.withIndex()) {
                        api.uploadAttachment(pane.lifetime.machine, attempt.actionId, actor, attempt.epoch, index, file.descriptor,
                            File(attachmentDir, file.id), attempt.id)
                    }
                    checkFiles()
                    if (if (held != null) draft !in heldQuestions(actor) else questionDraft(draft.prompt) != draft)
                        throw ReviewCallFailure(null, "question changed during upload · review it again")
                } finally {
                    answerFeedback = null
                }
            }
            persist { copy(answers = answers + (attempt.id to attempt)) }
        } else if (journal.answers[attempt.id] != attempt) return
        answerFeedback = null
        val body = buildJsonObject {
            put("actionId", attempt.actionId)
            put("target", actor)
            put("epoch", attempt.epoch)
            if (submit && actor.objectAt("foreground")?.word("provider") == "Antigravity") put("interactive", true)
            if (attempt.decision != null) {
                put("responseMode", "message")
                if (!submit) put("receiptOnly", true) else {
                    put("decision", attempt.decision)
                    if (attempt.decision == "answer") {
                        put("composer", true)
                        put("mode", attempt.mode)
                        put("fields", productJson.encodeToJsonElement(attempt.fields))
                    }
                }
            } else {
                put("answer", attempt.answer)
                if (attempt.attachments.isNotEmpty()) put("attachments", productJson.encodeToJsonElement(attempt.attachments))
                if (attempt.note.isNotEmpty()) put("note", attempt.note)
            }
            put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
        }
        if (submit && attempt.decision != null) submittingQuestion = attempt.id
        val receipt = try {
            api.read<InteractionAnswerReceipt>(pane.lifetime.machine, if (submit) "PUT" else "POST",
                listOf("sessions", pane.lifetime.address, "managed", "interactions", attempt.id, "answer"), body)
        } catch (failure: ReviewCallFailure) {
            if (submit && failure.notSent) {
                val message = if (failure.wireCode == "ManagedSessionProtocolMismatch") {
                    "Update Skid on the execution host before answering"
                } else "Answer refused · ${failure.message}"
                finishAnswer(attempt, message, resolved = false)
            }
            return
        } catch (_: IllegalArgumentException) {
            return
        } finally {
            if (submittingQuestion == attempt.id) submittingQuestion = null
        }
        if (receipt.interactionId != attempt.id || receipt.actionId != attempt.actionId || receipt.epoch != attempt.epoch) return
        if (attempt.decision != null) {
            if (receipt.responseMode != "message" || !receipt.nativeId.isNullOrEmpty() ||
                receipt.winnerActionId != null && !recalledActionId.matches(receipt.winnerActionId)) return
            val otherWinner = receipt.winnerActionId != null && receipt.winnerActionId != attempt.actionId
            val winner = if (otherWinner) " · another action won" else ""
            val outcome = messageQuestionOutcome(receipt.state, !receipt.actualRoot.isNullOrBlank() && !receipt.acceptedItem.isNullOrBlank())
            val reason = receipt.reason?.takeIf { it.isNotBlank() }?.replace('_', ' ')
            if (outcome != null) finishAnswer(attempt, listOfNotNull(outcome, reason).joinToString(" · ") + winner,
                resolved = receipt.state != "refused" || receipt.winnerActionId != null)
            else {
                val pending = attempt.copy(status = receipt.state.takeIf { it == "claimed" } ?: "unknown",
                    winnerActionId = receipt.winnerActionId, reason = reason)
                if (pending != attempt) persist { copy(answers = answers + (attempt.id to pending)) }
            }
            return
        }
        if (receipt.responseMode == "message") return
        val matchesNative = attempt.requestId == null || receipt.nativeId == attempt.requestId
        val nativeDisposition = matchesNative && !receipt.nativeId.isNullOrEmpty() && receipt.reason.isNullOrEmpty()
        when {
            receipt.state == "recorded" && matchesNative && receipt.reason.isNullOrEmpty() -> {
                if (!attempt.recorded) persist { copy(answers = answers + (attempt.id to attempt.copy(recorded = true))) }
            }
            receipt.state == "submitted" && nativeDisposition ->
                finishAnswer(attempt, "Answer submitted · native response written", resolved = true)
            receipt.state == "closed" && nativeDisposition ->
                finishAnswer(attempt, "Answer recorded · native request closed before submission", resolved = true)
            receipt.state == "refused" && !receipt.reason.isNullOrEmpty() ->
                finishAnswer(attempt, "Answer refused · ${receipt.reason}", resolved = false)
        }
    }

    private fun finishAnswer(attempt: InteractionAnswerAttempt, message: String, resolved: Boolean) {
        val settled = journal.questions[attempt.id]?.takeIf { attempt.decision != null && resolved && it.target.sameComposerAs(attempt.target) }
        persist { copy(answers = answers - attempt.id, questions = if (settled == null) questions else questions - attempt.id) }
        settled?.allFiles?.forEach { File(attachmentDir, it.id).delete() }
        answerFeedback = InteractionAnswerFeedback(attempt.id, attempt.target, message, resolved)
    }

    suspend fun editSelectedPrompt(source: WorkControl, turn: String, restoreFiles: Boolean, cwd: String) {
        flush()
        val editor = journal.base ?: throw IllegalArgumentException("The current draft is unavailable")
        require(page?.target == source.target && page?.epoch == source.epoch && journal.edit == null && journal.mainSend == null)
        require(editor.segments == main.segments)
        val arguments = buildJsonObject {
            put("turnId", turn)
            put("restoreFiles", restoreFiles)
            put("draftRevision", editor.revision)
            put("attachmentCount", journal.mainAttachments.size)
            put("containsFile", journal.mainAttachments.any { it.descriptor.kind == "file" })
            put("inlineBytes", journal.mainAttachments.filter { it.descriptor.kind != "file" }.sumOf { it.descriptor.length.toLong() })
        }
        workControl(source.copy(arguments = arguments), true, cwd)
    }

    suspend fun workControl(control: WorkControl, submit: Boolean, cwd: String) {
        if (submit) {
            if (workPending != null) return
            val receipt = if (control.offer.isMcpCallback) {
                control.copy(offer = control.offer.copy(current = null), arguments = null)
            } else control
            persist { copy(work = receipt) }
            workPending = receipt
        } else if (workPending != control) return
        val machine = pane.lifetime.machine
        val path = listOf("review-input", control.id)
        val submitted = if (submit) {
            workNotice = "Sending control…"
            try {
                api.read<ReviewReceipt>(machine, "PUT", path, control.body())
            } catch (failure: ReviewCallFailure) {
                if (failure.notSent) {
                    workNotice = "Control not sent · ${failure.message}"
                    persist { copy(work = null) }
                    workPending = null
                    return
                }
                null
            } catch (_: IllegalArgumentException) {
                null
            }
        } else null
        val receipt = try {
            submitted ?: run {
                workNotice = "Checking control receipt…"
                api.read<ReviewReceipt>(machine, "GET", path)
            }
        } catch (_: ReviewCallFailure) {
            workNotice = "Control outcome unknown · check receipt"
            return
        } catch (_: IllegalArgumentException) {
            workNotice = "Control receipt unavailable · check receipt"
            return
        }
        if (receipt.actionId != control.id || receipt.target != control.target || receipt.epoch != control.epoch) {
            workNotice = "Control receipt identity changed"
            return
        }
        val operation = if (control.offer.operation == "session.interrupt") "Interrupt current turn" else control.offer.operation
        val reason = when (receipt.reason) {
            "turn_ended_before_stop" -> "the selected turn ended before the stop took effect"
            "native_action_partial" -> "some reviewed items changed · check the native report"
            "native_action_incomplete" -> "no reviewed items changed · check the native report"
            "project_init_file_created" -> "an instructions file was created"
            "project_init_empty_file_created" -> "an empty instructions file was created"
            "project_init_file_appeared" -> "an instructions file is now present"
            "project_init_empty_file_appeared" -> "an empty instructions file is now present"
            "project_init_existing_approved" -> "the approved replacement was written"
            "project_init_existing_declined" -> "the replacement was declined and the file is unchanged"
            "project_init_existing_review_required" -> "an instructions file already exists"
            "project_init_existing_preserved" -> "the existing instructions file is unchanged"
            "project_init_existing_updated" -> "Claude updated the instructions file"
            "project_init_existing_changed" -> "the instructions file differs from its starting contents"
            "project_init_existing_removed" -> "the instructions file is now absent"
            "project_init_write_denied" -> "permission to change the instructions file was denied"
            "project_init_readback_unavailable" -> "the instructions file could not be verified"
            "project_init_no_file" -> "no instructions file was found"
            else -> receipt.reason
        }
        workNotice = if (operation == "message.edit" && receipt.state == "applied") {
            "Chat rewound · prompt in draft"
        } else if (operation == "plan.save" && receipt.state == "applied") {
            "Saved plan to ${receipt.nativeId}"
        } else if (operation == "workspace.open" && !reason.isNullOrBlank()) {
            reason.replaceFirstChar { it.uppercase() }
        } else if (operation == "feedback.upload" && receipt.state == "applied") {
            "Feedback sent to OpenAI · thread ID ${receipt.nativeId}"
        } else if (operation == "feedback.upload" && receipt.reason == "native_action_partial") {
            "Report received · some diagnostics failed · thread ID ${receipt.nativeId}"
        } else if (receipt.state == "applied" && receipt.reason == "claude_diagnostic_started") {
            "Claude diagnostic started · follow the conversation for its result"
        } else {
            "$operation ${receipt.state}" + (reason?.let { " · $it" } ?: "")
        }
        if (operation == "claude.background.fork" && receipt.state == "unknown") {
            val root = receipt.savedForkRoot
            if (root != null && runCatching { UUID.fromString(root).toString() }.getOrNull() == root) {
                val writer = if (receipt.reason == "background_writer_not_started") "writer launch not sent" else "writer unconfirmed"
                workNotice = "Saved fork $root · $writer · Check receipt"
            }
        }
        if (receipt.state in setOf("applied", "refused", "failed", "interrupted", "invalid", "conflict")) {
            val opened = PassageFork.from(control, receipt, cwd)
            persist { copy(work = null, fork = opened ?: fork) }
            control.feedbackDraft?.let { source ->
                if (operation == "feedback.upload" && (receipt.state == "applied" || receipt.reason == "native_action_partial" && !receipt.nativeId.isNullOrBlank()) &&
                    page?.target == control.target && page?.epoch == control.epoch &&
                    (source.note || page?.editor?.revision == source.revision) && plainComposer(source.note) == source.text) {
                    clearShortcut(source.note)
                }
            }
            workPending = null
        }
    }

    suspend fun advanceForkWorkspace(shown: PassageFork) {
        if (shown != fork || shown.opening || shown.conversation.provider != "Claude") return
        val machine = pane.lifetime.machine
        val selection = shown.workspaceSelection(machine)
        val credential = api.paired(machine)
        val decision = shown.workspaceTrust
        val result = when (decision?.phase) {
            null, WorkspaceTrustPhase.Refused -> GatewayClient.inspectWorkspaceTrust(credential, selection, exactCwd = true)
            WorkspaceTrustPhase.Ready -> return
            WorkspaceTrustPhase.AwaitingReceipt, WorkspaceTrustPhase.ApprovalNeeded -> {
                if (decision.selection != selection) return
                val grant = decision.phase == WorkspaceTrustPhase.ApprovalNeeded
                val observation = if (grant) decision.beginGrant() else decision
                if (grant) persist { copy(fork = shown.copy(workspaceTrust = observation)) }
                GatewayClient.checkWorkspaceTrust(credential, observation, grant)
            }
        }
        when (result) {
            is GatewayResult.Success -> {
                if (fork?.id == shown.id) persist { copy(fork = shown.copy(workspaceTrust = result.value)) }
                workNotice = null
            }
            is GatewayResult.Failure -> throw result.failure.reviewCallFailure()
        }
    }

    suspend fun claimFork(shown: PassageFork): LifecycleLiveTarget {
        if (shown != fork) throw ReviewCallFailure(null, "Conversation result changed.")
        return shown.claim(api, pane.lifetime.machine) { pinned ->
            if (shown != fork) throw ReviewCallFailure(null, "Conversation result changed.")
            persist { copy(fork = pinned) }
        }
    }

    private fun deliveryPath(id: String) = listOf("reviews", pane.lifetime.reviewHandle, "deliveries", id)

    suspend fun observeQueuedAttachments() {
        if (priorVisitDraft != null) return
        observeForeignNotes()

        for (entry in journal.queuedAttachments) {
            if (entry.recoverable) continue
            val delivery = try {
                api.read<ReviewDelivery>(pane.lifetime.machine, "GET", deliveryPath(entry.action))
            } catch (_: ReviewCallFailure) { continue }
            catch (_: IllegalArgumentException) { continue }
            val receipt = delivery.receipt ?: continue
            val input = delivery.input
            if (entry !in journal.queuedAttachments || delivery.id != entry.action || receipt.actionId != entry.action ||
                delivery.digest != entry.digest || receipt.digest != entry.digest || receipt.target != entry.target ||
                receipt.epoch != entry.epoch || input.objectAt("target") != entry.target || input.word("epoch") != entry.epoch ||
                input.word("scope") != entry.scope || (input.word("freshContext") == "true") != entry.freshContext ||
                input.word("mode") != "queue" && !(entry.freshContext && input.word("mode") == "direct") ||
                (input["attachments"] ?: JsonArray(emptyList())) != productJson.encodeToJsonElement(entry.files.map { it.descriptor }) ||
                (input["threadReferences"] ?: JsonArray(emptyList())) !=
                    productJson.encodeToJsonElement(entry.threadReferences)) continue
            val refused = receipt.state == "refused" ||
                entry.scope == "note" && receipt.state == "conflict" && receipt.reason == "target_changed" && delivery.refusedNote != null
            val originalNote = if (entry.scope != "note") null else when {
                receipt.queueRecalled -> delivery.recalledNote
                refused && input.word("home") == pane.lifetime.reviewHandle &&
                    receipt.acceptedItem.isNullOrEmpty() && receipt.actualRoot.isNullOrEmpty() -> delivery.refusedNote
                else -> null
            }
            if (entry.scope == "note" && (refused || receipt.queueRecalled) && originalNote == null) continue
            val edited = delivery.editedQueue
            val files = edited?.attachments?.mapIndexed { index, part ->
                PickedAttachment(reviewId(), part, ReviewAttachmentSource(entry.action, index))
            } ?: entry.files
            val sharedMainRecall = edited != null && entry.scope == "main" && receipt.queueRecalled
            when {
                !sharedMainRecall && (receipt.queueRecalled || refused) && (originalNote != null || files.isNotEmpty()) -> {
                    val recovery = entry.copy(refused = refused, recalled = receipt.queueRecalled, originalNote = originalNote,
                        files = files, threadReferences = edited?.threadReferences ?: entry.threadReferences)
                    persist { copy(queuedAttachments = queuedAttachments.map { if (it == entry) recovery else it }) }
                    if (edited != null) entry.files.forEach { File(attachmentDir, it.id).delete() }
                }
                receipt.settlesMessage && receipt.state != "queued" -> {
                    persist { copy(queuedAttachments = queuedAttachments - entry) }
                    entry.files.forEach { File(attachmentDir, it.id).delete() }
                }
            }
        }
    }

    private suspend fun observeForeignNotes() {
        val active = page ?: return
        val target = active.target ?: return
        val epoch = active.epoch ?: return
        val home = pane.lifetime.reviewHandle
        for (id in active.recalledNotes) {
            if (!recalledActionId.matches(id) || journal.queuedAttachments.any { it.action == id } ||
                id in journal.handledRecalledNotes) continue
            val delivery = try {
                api.read<ReviewDelivery>(pane.lifetime.machine, "GET", deliveryPath(id))
            } catch (_: ReviewCallFailure) { continue }
            catch (_: IllegalArgumentException) { continue }
            if (page?.target != target || page?.epoch != epoch || id !in page?.recalledNotes.orEmpty()) break
            val r = delivery.receipt ?: continue
            val note = delivery.recalledNote ?: continue
            val input = delivery.input
            if (id in journal.handledRecalledNotes || journal.queuedAttachments.any { it.action == id } ||
                delivery.id != id || r.actionId != id || r.target != target || r.epoch != epoch ||
                delivery.digest != r.digest || !recalledDigest.matches(delivery.digest) || !r.queueRecalled ||
                !r.acceptedItem.isNullOrEmpty() || !r.actualRoot.isNullOrEmpty() ||
                input.objectAt("target") != target || input.word("epoch") != epoch || input.word("home") != home ||
                input.word("scope") != "note" || input.word("mode") != "queue" ||
                input.word("sessionProtocol") != MANAGED_SESSION_PROTOCOL) continue
            val descriptors = delivery.editedQueue?.attachments ?: try {
                input["attachments"]?.let { productJson.decodeFromJsonElement<List<ReviewAttachment>>(it) }.orEmpty()
            } catch (_: IllegalArgumentException) { continue }
            val threads = delivery.editedQueue?.threadReferences ?: try {
                input["threadReferences"]?.let { productJson.decodeFromJsonElement<List<ReviewThreadReference>>(it) }.orEmpty()
            } catch (_: IllegalArgumentException) { continue }
            if (!validThreadReferences(threads, note.fieldText())) continue
            val files = descriptors.mapIndexed { index, part ->
                PickedAttachment(reviewId(), part, ReviewAttachmentSource(id, index))
            }
            val recovered = QueuedAttachments(id, delivery.digest, target, epoch, "note", files,
                recalled = true, originalNote = note, threadReferences = threads)
            persist { copy(queuedAttachments = queuedAttachments + recovered) }
        }
    }

    private suspend fun deliver(send: PendingSend, submit: Boolean, exactText: String? = null,
        outboxEntry: OutboxMessage? = null): ReviewReceipt {
        val delivery = try {
            api.read<ReviewDelivery>(pane.lifetime.machine, if (submit) "PUT" else "GET",
                deliveryPath(send.id), if (submit) send.request else null)
        } catch (failure: ReviewCallFailure) {
            if (!submit && failure.missing) throw ReviewCallFailure(null, "no receipt · inspect the conversation before starting fresh")
            throw failure
        }
        val receipt = delivery.receipt ?: throw ReviewCallFailure(null, "awaiting receipt · check again")
        if (delivery.id != send.id || receipt.actionId != send.id || receipt.digest.isBlank() ||
            receipt.digest != delivery.digest || receipt.target != send.request.objectAt("target") ||
            send.request.word("sessionProtocol") == MANAGED_SESSION_PROTOCOL && receipt.epoch != send.request.word("epoch")) {
            throw ReviewCallFailure(null, "delivery receipt identity changed · check again")
        }
        val note = send.request.word("scope") == "note"
        val parts = send.request["attachments"]
        val noThreads = JsonArray(emptyList())
        val threads = send.request["threadReferences"] ?: noThreads
        val reservedThreads = delivery.input["threadReferences"] ?: noThreads
        val fresh = send.request.word("freshContext") == "true"
        val goal = send.request.word("goalCommand") == "true"
        if (delivery.input["goalCommand"] != send.request["goalCommand"] ||
            receipt.state == "applied" && (!goal || receipt.nativeId.isNullOrEmpty()) ||
            goal && receipt.state in setOf("accepted", "steered")) throw ReviewCallFailure(null, "goal receipt changed · check again")
        if (delivery.input["compactCommand"] != send.request["compactCommand"] || delivery.input["compactBeforeSend"] != send.request["compactBeforeSend"] ||
            (send.request["compactBeforeSend"] != null || delivery.input.word("compactCommand") == "true") && receipt.state == "steered") {
            throw ReviewCallFailure(null, "compaction receipt changed · check again")
        }
        if ((delivery.input.word("freshContext") == "true") != fresh || fresh && receipt.state == "steered") {
            throw ReviewCallFailure(null, "fresh context receipt changed · check again")
        }
        if (exactText != null && (delivery.input.word("payload") != exactText ||
                delivery.input.word("home") != pane.lifetime.reviewHandle || delivery.input.word("sessionProtocol") != MANAGED_SESSION_PROTOCOL ||
                delivery.input.word("scope") != "note" || delivery.input.word("mode") != "direct")) {
            throw ReviewCallFailure(null, "Side chat question receipt changed · check again")
        }
        if (outboxEntry != null && (delivery.input.word("home") != pane.lifetime.reviewHandle ||
                !recalledDigest.matches(receipt.digest) || delivery.input.word("payload") != outboxEntry.words.deliveryText() ||
                listOf("sessionProtocol", "target", "scope", "mode", "epoch", "editorRevision", "observedRoot").any {
                    delivery.input[it] != send.request[it]
                })) throw ReviewCallFailure(null, "queued message receipt changed · check again")
        if ((outboxEntry != null || parts != null || threads != noThreads || reservedThreads != noThreads ||
                note && receipt.state == "queued") &&
            (listOf("target", "epoch", "scope", "mode", "attachments").any { delivery.input[it] != send.request[it] } ||
                receipt.state == "queued" && send.request.word("mode") != "queue" && !fresh && !goal && delivery.input.word("compactCommand") != "true" ||
                parts != null && parts != productJson.encodeToJsonElement((outboxEntry?.files ?: attachments(note)).map { it.descriptor }) ||
                threads != reservedThreads)) {
            throw ReviewCallFailure(null, "delivery input changed · check again")
        }
        return receipt
    }

    private fun envelope(scope: String, mode: String) = buildJsonObject {
        val current = (if (mode == "queue") composerPage else page) ?: throw ReviewCallFailure(null, "conversation not loaded")
        if (MANAGED_SESSION_PROTOCOL !in current.capabilities) throw ReviewCallFailure(null, "Reconnect to the live conversation to send")
        val compactCommand = explicitCompactCommand(scope == "note")
        val goal = goalCommand(scope == "note")
        if (goal && COMPOSER_GOAL_CAPABILITY !in current.capabilities) throw ReviewCallFailure(null, "this session cannot run a typed /goal command")
        val fresh = scope == "main" && freshArm != null && !compactCommand && !goal
        if (fresh && FRESH_CONTEXT_CAPABILITY !in current.capabilities) throw ReviewCallFailure(null, "fresh context unavailable · cancel it to send")
        if (compactCommand && COMPOSER_COMPACTION_CAPABILITY !in current.capabilities) throw ReviewCallFailure(null,
            "this session cannot run a typed /compact command")
        val operation = if (compactCommand) "queue" else mode
        if (!goal && !current.offersDelivery(operation, fresh)) throw ReviewCallFailure(null,
            current.unavailableModes[operation]?.modeUnavailableLabel() ?: "this agent does not offer $operation now")
        put("session", productJson.encodeToJsonElement(pane.lifetime))
        put("composer", true)
        val target = current.target ?: throw ReviewCallFailure(null, "conversation not loaded")
        put("target", target)
        if (target.objectAt("foreground")?.word("provider") == "Antigravity") put("interactive", true)
        put("scope", scope); put("mode", mode); put("epoch", current.epoch ?: throw ReviewCallFailure(null, "conversation not loaded"))
        put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
        if (fresh) put("freshContext", true)
        if (goal) put("goalCommand", true)
        if (compactCommand) put("compactCommand", true)
        if (!keepingHistory && !goal) resumeCompaction(scope == "note")?.let { put("compactBeforeSend", it.item) }
        current.currentRoot?.let { put("observedRoot", it) }
        val note = scope == "note"
        if (!threadReferencesCurrent(note)) throw ReviewCallFailure(null, "Review the thread references in this draft")
        val threads = threadReferences(note)
        if (threads.isNotEmpty()) {
            put("threadReferences", productJson.encodeToJsonElement(threads))
        }
    }

    private suspend fun stageAttachments(id: String, mode: String, frozen: JsonObject,
        files: List<PickedAttachment>): JsonObject {
        if (files.isEmpty()) return frozen
        fun checkRoute() {
            val current = page ?: throw ReviewCallFailure(null, "conversation not loaded", notSent = true)
            current.attachmentProblem(mode, frozen.word("freshContext") == "true", files.map { it.descriptor })?.let {
                throw ReviewCallFailure(null, it, notSent = true)
            }
        }
        checkRoute()
        val target = requireNotNull(frozen.objectAt("target"))
        val epoch = requireNotNull(frozen.word("epoch"))
        for ((index, file) in files.withIndex()) {
            try {
                val source = file.source
                if (source == null) {
                    api.uploadAttachment(pane.lifetime.machine, id, target, epoch, index, file.descriptor, File(attachmentDir, file.id))
                } else {
                    api.stageRecalledAttachment(pane.lifetime.machine, id, target, epoch, index, file.descriptor, source)
                }
            } catch (_: IOException) {
                throw ReviewCallFailure(422, "could not read ${file.descriptor.name} · select it again", notSent = true)
            }
        }
        checkRoute()
        return JsonObject(frozen + ("attachments" to productJson.encodeToJsonElement(files.map { it.descriptor })))
    }

    private fun settleAttachments(note: Boolean, send: PendingSend, receipt: ReviewReceipt) {
        if (!receipt.settlesMessage) return
        val consumed = receipt.state in setOf("accepted", "steered", "queued")
        val files = if (consumed) attachments(note) else emptyList()
        val threads = if (consumed) {
            send.request["threadReferences"]?.let { productJson.decodeFromJsonElement<List<ReviewThreadReference>>(it) }.orEmpty()
        } else emptyList()
        val queued = if (receipt.state == "queued") {
            QueuedAttachments(receipt.actionId, receipt.digest, receipt.target, requireNotNull(receipt.epoch),
                if (note) "note" else "main", files, threadReferences = threads, freshContext = send.request.word("freshContext") == "true")
        } else null
        persist {
            val next = if (note) copy(noteSend = null, noteAttachments = noteAttachments - files.toSet(),
                noteThreadReferences = noteThreadReferences.takeUnless { consumed })
            else copy(mainSend = null, mainAttachments = mainAttachments - files.toSet(),
                mainThreadReferences = if (consumed) emptyList() else mainThreadReferences)
            if (queued == null) next else next.copy(queuedAttachments = queuedAttachments + queued)
        }
        if (queued == null) files.forEach { File(attachmentDir, it.id).delete() }
    }

    fun queueOnPhone(note: Boolean) {
        val field = if (note) this.note else main
        val files = attachments(note)
        val words = field.segments
        if (readingAttachment || (if (note) notePending else mainPending) ||
            words.fieldText().all(Char::isPromptSpace) && files.isEmpty()) throw ReviewCallFailure(null, "nothing available to queue")
        val body = envelope(if (note) "note" else "main", "queue")
        if (files.isNotEmpty()) {
            val current = composerPage ?: throw ReviewCallFailure(null, "open the saved conversation before queueing")
            current.attachmentProblem("queue", body.word("freshContext") == "true", files.map { it.descriptor })?.let {
                throw ReviewCallFailure(null, it, notSent = true)
            }
        }
        val destination = body.objectAt("target")
        if (destination != journal.queueContext?.target || destination?.word("thread").isNullOrBlank() ||
            !note && (journal.target != destination || journal.epoch != body.word("epoch") || base == null)) {
            throw ReviewCallFailure(null, "open the saved conversation before queueing")
        }
        words.checkPrompt()
        val request = if (note) JsonObject(body + ("segments" to productJson.encodeToJsonElement(words))) else body
        val message = OutboxMessage(PendingSend(reviewId(), request, freshArm?.takeIf { request.word("freshContext") == "true" }), words, files,
            editorId = base?.id.takeUnless { note })
        val saved = field.saved()
        val composing = field.composition
        field.composition = null
        if (note) field.reset(emptyList())
        try {
            persist {
                if (note) copy(outbox = outbox + message, noteAttachments = emptyList(), noteThreadReferences = null)
                else copy(outbox = outbox + message)
            }
        } catch (failure: IOException) {
            field.restore(saved, composing)
            throw failure
        }
        phoneQueueFeedback = phoneQueueFeedback + (note to PhoneQueueFeedback.Pending(message.send.id))
    }

    fun cancelOnPhone(message: OutboxMessage) {
        if (message !in outbox || message.send.id == sendingOnPhone || message.submitted && message.failure == null) return
        persist { copy(outbox = outbox - message) }
        if (phoneQueueFeedback[message.note]?.actionId == message.send.id) clearPhoneQueueFeedback(message.note)
        if (message.note) message.files.forEach { File(attachmentDir, it.id).delete() }
    }

    fun restorePhoneNote(message: OutboxMessage) {
        val req = message.send.request
        if (!message.note || message !in outbox || message.send.id == sendingOnPhone ||
            message.submitted && message.failure == null || notePending || note.segments.isNotEmpty() ||
            attachments(true).isNotEmpty()) throw ReviewCallFailure(null, "restore into an empty note")
        val refs = req["threadReferences"]?.let { productJson.decodeFromJsonElement<List<ReviewThreadReference>>(it) }.orEmpty()
        val target = requireNotNull(req.objectAt("target"))
        val epoch = requireNotNull(req.word("epoch"))
        val owner = DraftThreadReferences(target, epoch, refs, recalledFrom = null,
            environmentId = target.objectAt("session")?.word("machine")).takeIf {
            refs.isNotEmpty() || target != composerPage?.target || epoch != composerPage?.epoch
        }
        val saved = note.saved()
        note.reset(message.words)
        try {
            persist { copy(outbox = outbox - message, noteAttachments = message.files, noteThreadReferences = owner) }
        } catch (failure: IOException) {
            note.restore(saved, null)
            throw failure
        }
        if (phoneQueueFeedback[true]?.actionId == message.send.id) clearPhoneQueueFeedback(true)
    }

    val noteFromAnotherConversation get() = journal.noteThreadReferences?.takeIf {
        it.target != composerPage?.target || it.epoch != composerPage?.epoch
    }

    fun useNoteHere(target: JsonObject, epoch: String) {
        val previous = noteFromAnotherConversation ?: return
        if (composerPage?.target != target || composerPage?.epoch != epoch || previous.items.isNotEmpty() ||
            attachments(true).any { it.source != null }) throw ReviewCallFailure(null, "review the references and files before moving this note")
        persist { copy(noteThreadReferences = null) }
    }

    private suspend fun outboxPage() = api.read<ConversationPage>(pane.lifetime.machine, "POST", listOf("review-pages"), buildJsonObject {
        put("target", pane.wire())
        put("kind", "conversation")
        put("latest", true)
    })

    var outboxWait by mutableStateOf<Pair<String, String>?>(null)
        private set

    /** Uploads may restart at offset zero. After possible submission, only observe the original receipt. */
    suspend fun replayOnPhone() {
        if (priorVisitDraft != null || sendingOnPhone != null) return
        var entry = outbox.firstOrNull { it.failure == null } ?: return
        val id = entry.send.id
        sendingOnPhone = id
        fun record(next: OutboxMessage) {
            persist { copy(outbox = outbox.map { if (it == entry) next else it }) }
            entry = next
        }
        val previouslySubmitted = entry.submitted
        try {
            if (!previouslySubmitted) {
                val request = entry.send.request
                val current = outboxPage()
                if (current.target == null && current.activity == "offline") return
                if (current.session != pane.lifetime || current.target != request.objectAt("target") ||
                    current.epoch != request.word("epoch") || MANAGED_SESSION_PROTOCOL !in current.capabilities) {
                    record(entry.copy(failure = "conversation changed"))
                    return
                }
                if (request.word("goalCommand") == "true" && COMPOSER_GOAL_CAPABILITY !in current.capabilities) {
                    record(entry.copy(failure = "this session cannot run a typed /goal command"))
                    return
                }
                if (request.word("compactCommand") == "true" && COMPOSER_COMPACTION_CAPABILITY !in current.capabilities) {
                    record(entry.copy(failure = "this session cannot run a typed /compact command"))
                    return
                }
                if ("queue" !in current.modes) {
                    outboxWait = id to "waiting for queue availability"
                    if (current.unavailableModes["queue"] == "queue_unverified") record(entry.copy(failure = "queue unavailable for this provider"))
                    return
                }
                observe(current)
                current.attachmentProblem("queue", request.word("freshContext") == "true", entry.files.map { it.descriptor })?.let {
                    record(entry.copy(failure = it))
                    return
                }
                var body = request
                if (!entry.note) {
                    flush(entry.words)
                    if (flushing || journal.edit != null) {
                        outboxWait = id to "waiting for the shared edit"
                        return
                    }
                    val editor = base
                    if (editor == null || editor.id != entry.editorId || journal.target != current.target || journal.epoch != current.epoch ||
                        main.segments != entry.words || editor.segments != entry.words ||
                        editor.threadReferences != mainThreadReferences() || attachments(false) != entry.files) {
                        record(entry.copy(failure = "shared draft changed"))
                        return
                    }
                    if (editor.pending != null || editor.unknownAction != null) {
                        outboxWait = id to "waiting for the shared editor"
                        return
                    }
                    body = JsonObject(body + ("editorRevision" to JsonPrimitive(editor.revision)))
                }
                body = stageAttachments(id, "queue", body, entry.files)
                record(entry.copy(send = entry.send.copy(request = body), submitted = true))
            }
            val receipt = deliver(entry.send, submit = !previouslySubmitted, outboxEntry = entry)
            if (!receipt.settlesMessage) return
            if (outboxWait?.first == id) outboxWait = null
            if (phoneQueueFeedback[entry.note]?.actionId == id) {
                val preview = if (receipt.state == "queued") {
                    entry.words.firstOrNull()?.text?.lineSequence()?.firstOrNull { it.isNotBlank() }
                } else null
                phoneQueueFeedback = phoneQueueFeedback + (entry.note to PhoneQueueFeedback.Observed(receipt, preview))
            }
            if (receipt.state !in setOf("accepted", "queued", "applied")) {
                record(entry.copy(failure = receipt.label("agent")))
                return
            }
            val req = entry.send.request
            // A receipt consumes only the revision it reserved. A later draft can have identical words.
            fun holdsReservedMain() = !entry.note && base?.id == entry.editorId &&
                base?.revision == req.word("editorRevision")?.toLongOrNull() && main.segments == entry.words &&
                journal.target == req.objectAt("target") && journal.epoch == req.word("epoch")
            if (holdsReservedMain()) {
                val latest = try {
                    outboxPage()
                } catch (failure: ReviewCallFailure) {
                    val lifetimeGone = failure.status == 404 && failure.wireCode == "SessionNotFound" ||
                        failure.status == 409 && failure.wireCode == "SessionIdentityMismatch"
                    if (!lifetimeGone) throw failure
                    null
                }
                if (latest == null) {
                    // The original lifetime is gone. Its accepted revision cannot acquire a successor here.
                    if (holdsReservedMain()) {
                        val saved = main.saved()
                        val composing = main.composition
                        main.reset(emptyList())
                        try { persist { copy(base = null, mainThreadReferences = emptyList()) } }
                        catch (failure: IOException) { main.restore(saved, composing); throw failure }
                    }
                } else if (latest.target == req.objectAt("target") && latest.epoch == req.word("epoch")) {
                    observe(latest)
                    if (holdsReservedMain()) {
                        outboxWait = id to "waiting for the shared editor"
                        return
                    }
                }
            }
            val refs = req["threadReferences"]?.let { productJson.decodeFromJsonElement<List<ReviewThreadReference>>(it) }.orEmpty()
            val queued = if (receipt.state == "queued") QueuedAttachments(id, receipt.digest, receipt.target,
                requireNotNull(receipt.epoch), requireNotNull(req.word("scope")), entry.files, threadReferences = refs,
                freshContext = entry.send.freshArm != null) else null
            persist { copy(outbox = outbox - entry, queuedAttachments = queuedAttachments + listOfNotNull(queued),
                mainAttachments = if (entry.note) mainAttachments else mainAttachments - entry.files.toSet()) }
            if (queued == null) entry.files.forEach { File(attachmentDir, it.id).delete() }
            if (entry.send.freshArm != null && freshArm == entry.send.freshArm) cancelFresh()
        } catch (failure: ReviewCallFailure) {
            if (failure.status in setOf(400, 403, 404, 409, 413, 422)) {
                // A PUT can return conflict for a recorded refusal. Look up the receipt before permitting removal.
                if (entry.submitted) {
                    val found = try {
                        api.read<ReviewDelivery>(pane.lifetime.machine, "GET", deliveryPath(id))
                    } catch (lookup: ReviewCallFailure) {
                        if (!lookup.missing) throw lookup
                        null
                    }
                    if (found != null || previouslySubmitted) {
                        outboxWait = id to "checking the original delivery"
                        return
                    }
                }
                record(entry.copy(failure = failure.message ?: "queue refused"))
            } else throw failure
        } finally {
            sendingOnPhone = null
        }
    }

    /** Finish composition, flush, await acknowledgement, then freeze the accepted revision as one message. */
    suspend fun sendMain(mode: String): ReviewReceipt {
        if (mainOnPhone) throw ReviewCallFailure(null, "check the message queued on this phone")
        val retained = journal.mainSend
        val send = retained ?: run {
            val arm = freshArm
            val frozen = envelope("main", mode)
            val words = main.segments
            words.checkPrompt()
            main.composition = null
            flush(words)
            val base = journal.base ?: throw ReviewCallFailure(null, "conversation not loaded")
            if (main.segments != words || envelope("main", mode) != frozen) throw ReviewCallFailure(null, "draft or turn changed · press send again")
            if (journal.edit != null || diff(base.segments, words) != null || base.threadReferences != mainThreadReferences()) {
                throw ReviewCallFailure(null, "draft not yet saved · try again")
            }
            val files = attachments(note = false)
            if (base.segments.isEmpty() && files.isEmpty()) throw ReviewCallFailure(null, "nothing to send")
            if (files.isNotEmpty() && (base.pending != null || base.unknownAction != null)) {
                throw ReviewCallFailure(null, "check the current draft delivery before sending")
            }
            val id = reviewId()
            val body = stageAttachments(id, mode, frozen, files)
            if (freshArm != arm || main.segments != words || envelope("main", mode) != frozen || journal.base != base || journal.edit != null ||
                attachments(note = false) != files || files.any { it.descriptor.mediaType !in page?.attachmentTypesFor(mode, arm != null).orEmpty() }) {
                throw ReviewCallFailure(null, "draft or turn changed · press send again")
            }
            PendingSend(id, JsonObject(body + ("editorRevision" to JsonPrimitive(base.revision))), arm.takeIf { frozen.word("freshContext") == "true" }).also { persist { copy(mainSend = it) } }
        }
        val receipt = deliver(send, submit = retained == null)
        settleAttachments(note = false, send = send, receipt = receipt)
        if (send.freshArm != null && freshArm == send.freshArm && receipt.state in setOf("queued", "accepted")) cancelFresh()
        return receipt
    }

    /** A note to this agent: its own segments, leaving the main draft intact. */
    suspend fun sendNote(mode: String): ReviewReceipt {
        val retained = journal.noteSend
        val send = retained ?: run {
            note.composition = null
            val words = note.segments
            val files = attachments(note = true)
            if (words.fieldText().all(Char::isPromptSpace) && files.isEmpty()) throw ReviewCallFailure(null, "nothing to send")
            words.checkPrompt()
            val id = reviewId()
            val frozen = envelope("note", mode)
            val body = stageAttachments(id, mode, frozen, files)
            if (note.segments != words || envelope("note", mode) != frozen || attachments(note = true) != files ||
                files.any { it.descriptor.mediaType !in page?.attachmentTypesFor(mode).orEmpty() }) {
                throw ReviewCallFailure(null, "draft or turn changed · press send again")
            }
            PendingSend(id, JsonObject(body + ("segments" to productJson.encodeToJsonElement(words)))).also { persist { copy(noteSend = it) } }
        }
        val receipt = deliver(send, submit = retained == null)
        if (receipt.state in setOf("accepted", "steered", "queued", "applied")) {
            val sent = productJson.decodeFromJsonElement<List<ReviewSegment>>(send.request.getValue("segments"))
            note.reset(diff(sent, note.segments)?.insert.orEmpty())
        }
        settleAttachments(note = true, send = send, receipt = receipt)
        return receipt
    }

    /** An unknown effect stays inspectable; abandoning it permits a fresh draft without replay. */
    fun abandon(scopeNote: Boolean) = persist { if (scopeNote) copy(noteSend = null) else copy(mainSend = null) }
}
