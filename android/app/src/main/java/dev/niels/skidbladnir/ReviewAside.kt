package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.util.Base64
import kotlinx.coroutines.delay
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

internal data class ChildProfileChoice(val machine: MachineHandle, val host: String, val profile: ProfileChoice)

/** The child's configured destination, as `api.ReviewAsideSetup` requires it for a context transfer. */
@Serializable internal data class ChildSetup(val machine: MachineHandle, val profile: String, val provider: String, val account: String,
    val model: String, val cwd: String) {
    fun wire(supervisor: SessionLifetime) = buildJsonObject {
        put("machine", machine.encoded); put("provider", provider); put("account", account)
        if (model.isNotBlank()) put("model", model.trim())
        put("profile", profile); put("cwd", cwd); put("supervisor", productJson.encodeToJsonElement(supervisor))
    }
}

/** What will travel, read back from the sealed preparation itself: the same bytes the child receives. */
internal data class ChildPreview(val manifest: JsonObject, val length: Int, val offset: Int, val text: String, val missingBefore: Boolean)
@Serializable internal data class ChildDraft(
    val question: LocalText,
    val aside: String,
    val action: String,
    val setup: ChildSetup? = null,
    val includeChat: Boolean = false,
    val start: JsonObject? = null,
    val manifest: JsonObject? = null,
    val confirmed: Boolean = false,
    val retrySetup: ChildSetup? = null,
)

/**
 * One child question from cited excerpts, optionally with recorded history through the latest selected finished reply.
 * Prepare seals the exact first input at the source; open reserves the turn at the parent's home and walks
 * launch, admission and first input in the order fleetclient/review_aside.go does.
 */
internal class ChildQuestion(private val api: ReviewGateway, val parent: PaneRef, draft: ChildDraft?, citation: ReviewCitation?,
    private val save: (ChildDraft?) -> Unit) {
    val question = DraftField(draft?.question ?: LocalText())
    var includeChat by mutableStateOf(draft?.includeChat ?: false)
    var setup by mutableStateOf(draft?.setup)
    var start by mutableStateOf(draft?.start)
    var preview by mutableStateOf<ChildPreview?>(null)
        private set
    var status by mutableStateOf<String?>(null)
    var child by mutableStateOf<SessionTarget?>(null)
    private var aside = draft?.aside ?: reviewId()
    private var action = draft?.action ?: reviewId()
    private var prepared = draft?.manifest
    private var retrySetup = draft?.retrySetup
    val hasPreparation get() = prepared != null
    var confirmed by mutableStateOf(draft?.confirmed ?: false)
        private set
    var canResume by mutableStateOf(false)
        private set
    var canFinish by mutableStateOf(false)
        private set

    init {
        if (!confirmed) {
            citation?.let { question.insert(listOf(ReviewSegment(citation = it), ReviewSegment(text = "\n"))) }
            if (citation != null && prepared != null) { prepared = null; action = reviewId() }
        }
        persist()
    }

    fun persist() = save(ChildDraft(question.saved(), aside, action, setup, includeChat, start, prepared, confirmed, retrySetup))
    fun finish() { if (canFinish) save(null) }

    fun candidates(): List<JsonObject> = question.segments.mapNotNull { it.citation }
        .flatMap { it.parts }.map { it.source }.filter { !it.word("cutoff").isNullOrEmpty() }.distinct()

    /** A changed form needs a new preparation; the old one is cancelled at its source. */
    fun invalidate(): String? {
        if (confirmed) return null
        val old = prepared
        preview = null
        prepared = null
        if (old != null) action = reviewId()
        persist()
        return old?.word("actionId")
    }

    suspend fun cancelPreparation(id: String) {
        try {
            api.request(parent.lifetime.machine, "DELETE", listOf("review-context", id))
        } catch (_: ReviewCallFailure) { Unit }
    }

    suspend fun prepare(target: JsonObject) {
        val chosen = setup ?: throw ReviewCallFailure(null, "choose an agent")
        val candidates = candidates()
        if (includeChat && candidates.isEmpty()) throw ReviewCallFailure(null, "history needs a finished reply")
        preflight(chosen.machine)
        if (retrySetup != null && retrySetup != chosen) {
            aside = reviewId()
            retrySetup = null
        }
        question.composition = null
        val body = buildJsonObject {
            put("source", productJson.encodeToJsonElement(parent.lifetime))
            if (includeChat) put("range", buildJsonObject {
                put("target", target)
                start?.let { put("start", it) }
                put("candidates", JsonArray(candidates))
            })
            put("destination", chosen.wire(parent.lifetime))
            put("question", productJson.encodeToJsonElement(question.segments))
        }
        val manifest = api.read<JsonObject>(parent.lifetime.machine, "PUT", listOf("review-context", action), body)
        val length = manifest.getValue("length").jsonPrimitive.int
        if (manifest.word("actionId") != action || manifest["source"] != body["source"] ||
            manifest.objectAt("destination") != body.objectAt("destination") || manifest["range"] != body["range"] ||
            manifest.word("sha256")?.matches(Regex("[0-9a-f]{64}")) != true || length <= 0) {
            throw ReviewCallFailure(null, "preparation differs from the form")
        }
        prepared = manifest
        persist()
        showPage(0)
    }

    private suspend fun preflight(destination: MachineHandle) {
        if (destination != parent.lifetime.machine) api.requirePassages(parent.lifetime.machine)
        api.requirePassages(destination, worker = true)
    }

    suspend fun showPage(offset: Int) {
        val manifest = prepared ?: throw ReviewCallFailure(null, "preview first")
        val length = manifest.getValue("length").jsonPrimitive.int
        if (offset !in 0 until length || offset % CONTEXT_PAGE_BYTES != 0) throw ReviewCallFailure(null, "invalid preview page")
        val current = bytes(pageAt(manifest, offset))
        val start = current.indexOfFirst { it.toInt() and 0xc0 != 0x80 }.let { if (it < 0) current.size else it }
        if (offset == 0 && start > 0) throw ReviewCallFailure(null, "context has invalid utf-8")
        val lastLead = current.indexOfLast { it.toInt() and 0xc0 != 0x80 }
        val lead = current[lastLead.coerceAtLeast(0)].toInt() and 0xff
        val runeBytes = when {
            lead and 0xf8 == 0xf0 -> 4
            lead and 0xf0 == 0xe0 -> 3
            lead and 0xe0 == 0xc0 -> 2
            else -> 1
        }
        val need = if (lastLead < 0) 0 else runeBytes - (current.size - lastLead)
        val continuation = if (need > 0 && offset + current.size < length) {
            bytes(pageAt(manifest, offset + current.size)).copyOfRange(0, need)
        } else byteArrayOf()
        val text = try {
            (current.copyOfRange(start, current.size) + continuation).decodeToString(throwOnInvalidSequence = true)
        } catch (_: java.nio.charset.CharacterCodingException) {
            throw ReviewCallFailure(null, "context has invalid utf-8")
        }
        preview = ChildPreview(manifest, length, offset, text, manifest["missingBefore"]?.jsonPrimitive?.boolean == true)
    }

    private suspend fun pageAt(manifest: JsonObject, offset: Int): JsonObject {
        val page = api.read<JsonObject>(parent.lifetime.machine, "GET", listOf("review-context", manifest.word("actionId")!!),
            query = mapOf("offset" to offset.toString()))
        val length = manifest.getValue("length").jsonPrimitive.int
        if (page.objectAt("manifest") != manifest || page.getValue("offset").jsonPrimitive.int != offset ||
            bytes(page).size != minOf(CONTEXT_PAGE_BYTES, length - offset) ||
            (page.objectAt("citationManifest") != null) != (offset == 0 && manifest.word("citationSha256") != null)) {
            throw ReviewCallFailure(null, "context page differs from its preparation")
        }
        return page
    }

    private fun bytes(page: JsonObject): ByteArray = Base64.getDecoder().decode(page.getValue("page").jsonPrimitive.content)

    // Exact pages at their offsets: a reconnect resumes from what the destination already made durable.
    private suspend fun stage(manifest: JsonObject) {
        val length = manifest.getValue("length").jsonPrimitive.int
        val destination = MachineHandle(manifest.getValue("destination").jsonObject.word("machine")!!)
        var offset = 0
        while (offset < length) {
            val page = pageAt(manifest, offset)
            val progress = api.read<JsonObject>(destination, "PUT", listOf("review-asides", aside, "input", manifest.word("actionId")!!),
                buildJsonObject { put("manifest", manifest); put("page", page.getValue("page")) }, mapOf("offset" to offset.toString()))
            val next = progress.getValue("nextOffset").jsonPrimitive.int
            val sealed = progress["sealed"]?.jsonPrimitive?.boolean == true
            if (next < offset + bytes(page).size || next > length || sealed != (next == length) ||
                !sealed && next % CONTEXT_PAGE_BYTES != 0) throw ReviewCallFailure(null, "staging stopped")
            offset = next
        }
    }

    private val home get() = parent.lifetime
    private val turnPath get() = listOf("reviews", home.reviewHandle, "asides", aside, "turns", action)

    /** Reserve the turn at the parent's home, then launch the child and submit exactly one first input. */
    suspend fun open(observed: suspend (SessionLifetime) -> TmuxSession?) {
        val prepared = preview ?: throw ReviewCallFailure(null, "preview first")
        val machine = MachineHandle(prepared.manifest.getValue("destination").jsonObject.word("machine")!!)
        preflight(machine)
        val citations = if (prepared.manifest.word("citationSha256") != null)
            pageAt(prepared.manifest, 0).objectAt("citationManifest") else null
        confirmed = true
        canResume = false
        persist()
        var turn = api.read<JsonObject>(home.machine, "PUT", turnPath,
            buildJsonObject { put("context", prepared.manifest); put("mode", "direct"); citations?.let { put("citationManifest", it) } })
        turn = resume(turn, prepared.manifest)
        val launched = turn.objectAt("launchReceipt")?.objectAt("child")
        val receipt = turn.objectAt("receipt")?.word("state")
        child = launched?.let { ref -> observed(SessionLifetime(machine, ref.word("tmuxId")!!, ref.word("identityToken")!!)) }
            ?.let { SessionTarget(machine, it) }
        if (reopenRefusedQuestion(turn, machine)) return
        status = when {
            launched == null -> turn.objectAt("launchReceipt")?.word("reason") ?: "child not opened · ${turn.objectAt("launchReceipt")?.word("state") ?: "launching"}"
            child == null -> "child opened · waiting for inventory"
            receipt in setOf("accepted", "steered", "queued") -> null
            receipt == "claimed" -> "child opened · checking delivery"
            receipt == "unknown" -> "child opened · delivery unknown · inspect the child"
            else -> "child opened · question not sent"
        }
    }

    suspend fun checkResult(observed: suspend (SessionLifetime) -> TmuxSession?) {
        if (!confirmed) return
        val retained = try {
            api.read<JsonObject>(home.machine, "GET", turnPath)
        } catch (failure: ReviewCallFailure) {
            if (!failure.missing) throw failure
            canResume = true
            status = "no reservation · resume to open this child"
            return
        }
        if (retained.word("asideId") != aside || retained.word("actionId") != action) throw ReviewCallFailure(null, "child question changed")
        val host = retained.objectAt("launch")?.objectAt("setup")?.word("machine")?.let(::MachineHandle) ?: return
        val turn = reconcileInput(retained, host, null)
        val target = turn.objectAt("launchReceipt")?.objectAt("child")
        child = target?.let { ref -> observed(SessionLifetime(host, ref.word("tmuxId")!!, ref.word("identityToken")!!)) }
            ?.let { SessionTarget(host, it) }
        if (!reopenRefusedQuestion(turn, host)) {
            val receipt = turn.objectAt("receipt")
            val launch = turn.objectAt("launchReceipt")?.word("state")
            canResume = receipt == null && launch !in setOf("unknown", "refused")
            canFinish = receipt?.word("state") in setOf("accepted", "steered", "queued")
            status = when {
                receipt?.word("state") == "claimed" -> "child opened · checking delivery"
                receipt?.word("state") == "unknown" -> "child opened · delivery unknown · inspect the child"
                receipt?.word("state") == "refused" -> "child opened · question not sent"
                target != null -> "child opened"
                else -> "child opening pending"
            }
        }
    }

    private suspend fun reopenRefusedQuestion(turn: JsonObject, host: MachineHandle): Boolean {
        val launch = turn.objectAt("launchReceipt")
        val receipt = turn.objectAt("receipt")
        val currentRoot = receipt?.word("actualRoot")
        var reason = turn.objectAt("result")?.word("reason")
        if (reason == null && !currentRoot.isNullOrEmpty()) {
            val result = try {
                api.read<JsonObject>(host, "GET", listOf("review-input", action, "result"), query = mapOf("offset" to "0"))
            } catch (failure: ReviewCallFailure) {
                if (failure.wireCode !in setOf("JobPending", "JobAcknowledged")) throw failure
                null
            }
            if (result?.word("job_id") == action && result.word("actualRoot") == currentRoot && result.word("state") == "failed") {
                reason = result.word("reason")
            }
        }
        val capacity = reason == "capacity_refused"
        val launchRefused = launch?.word("state") == "refused"
        val inputRefused = receipt?.word("state") == "refused"
        if (!capacity && !launchRefused && !inputRefused) return false
        if (!capacity && !launchRefused && launch?.objectAt("child") != null && setup != null) {
            retrySetup = setup
        } else {
            aside = reviewId()
            retrySetup = null
        }
        action = reviewId()
        prepared = null
        preview = null
        confirmed = false
        canResume = false
        canFinish = false
        persist()
        status = when {
            capacity -> "model refused the length · shorten the saved question"
            launchRefused -> "child launch refused · ${launch?.word("reason").orEmpty()}"
            else -> "child opened · question not sent · ${receipt?.word("reason").orEmpty()}"
        }
        return true
    }

    private suspend fun resume(start: JsonObject, manifest: JsonObject): JsonObject {
        var turn = start
        if (turn.word("asideId") != aside || turn.word("actionId") != action) throw ReviewCallFailure(null, "turn differs")
        val setup = turn.getValue("launch").jsonObject.getValue("setup").jsonObject
        val host = MachineHandle(setup.word("machine")!!)
        if (turn.objectAt("input") == null) {
            if (turn.objectAt("receipt")?.word("state") == "refused") return turn
            turn = bind(turn, manifest, setup, host)
        }
        return reconcileInput(turn, host, manifest)
    }

    private suspend fun reconcileInput(turn: JsonObject, host: MachineHandle, submit: JsonObject?): JsonObject {
        val input = turn.objectAt("input") ?: return turn
        val receipt = turn.objectAt("receipt")
        val state = receipt?.word("state")
        if (state != null && state !in setOf("claimed", "queued", "unknown") &&
            (state != "accepted" || !receipt.word("acceptedItem").isNullOrEmpty())) return turn
        val inputPath = listOf("review-input", action)
        val observed = try { api.read<JsonObject>(host, "GET", inputPath) } catch (failure: ReviewCallFailure) {
            if (!failure.missing) throw failure
            if (submit == null || receipt != null) return turn
            stage(submit)
            api.read<JsonObject>(host, "PUT", inputPath, input)
        }
        return if (observed == receipt) turn else api.read(home.machine, "PUT", turnPath + "receipt", observed)
    }

    private suspend fun bind(turn: JsonObject, manifest: JsonObject, setup: JsonObject, host: MachineHandle): JsonObject {
        val supervisor = productJson.decodeFromJsonElement<SessionLifetime>(setup.getValue("supervisor"))
        val launchPath = listOf("review-asides", aside)
        val admission = aside.replace("-", "")
        val retained = turn.objectAt("launchReceipt")
        val pendingAdmission = turn["admissionPending"]?.jsonPrimitive?.boolean == true
        if (retained != null && (retained.word("state") == "refused" && !pendingAdmission || retained.word("state") == "unknown")) return turn
        var child = if (pendingAdmission && retained != null) retained else try { api.read<JsonObject>(host, "GET", launchPath) }
            catch (e: ReviewCallFailure) { if (e.missing) null else throw e }
        if (child == null) {
            if (retained != null) return turn
            stage(manifest)
            val reservation = api.read<JsonObject>(supervisor.machine, "POST", listOf("sessions", supervisor.tmuxId, "branch"), buildJsonObject {
                put("protocol", BRANCH_PROTOCOL); put("action", "reserve"); put("identityToken", supervisor.identityToken)
                put("machine", host.encoded); put("id", admission)
            })
            child = if (reservation.word("disposition") == "reserved") api.read<JsonObject>(host, "PUT", launchPath, turn.getValue("launch").jsonObject)
                else api.read<JsonObject>(host, "GET", launchPath)
        }
        if (child.word("digest") != turn.word("launchDigest") || child.word("asideId") != aside) throw ReviewCallFailure(null, "child launch differs")
        suspend fun complete(born: JsonObject?) = api.request(supervisor.machine, "POST", listOf("sessions", supervisor.tmuxId, "branch"), buildJsonObject {
            put("protocol", BRANCH_PROTOCOL); put("action", "complete"); put("identityToken", supervisor.identityToken); put("id", admission)
            if (born != null) put("registration", buildJsonObject {
                put("revision", admission)
                put("child", buildJsonObject { put("machine", host.encoded); put("tmuxId", born.getValue("tmuxId")); put("identityToken", born.getValue("identityToken")) })
            })
        })
        suspend fun bound(observed: JsonObject, admissionPending: Boolean = false) = api.read<JsonObject>(home.machine, "PUT", turnPath + "binding", buildJsonObject {
            put("launch", observed)
            if (admissionPending) put("admissionPending", true)
            observed.objectAt("ready")?.let { put("target", it) }
        })
        when (child.word("state")) {
            "launching" -> return turn
            "unknown" -> Unit // keep the supervisor admission pending for an ambiguous birth
            "refused" -> try { complete(child.objectAt("child")) } catch (e: ReviewCallFailure) { bound(child, admissionPending = true); throw e }
            "created" -> complete(child.objectAt("child") ?: throw ReviewCallFailure(null, "child missing from launch"))
            else -> throw ReviewCallFailure(null, "unknown launch state")
        }
        var out = bound(child)
        if (child.word("state") != "created" || child.objectAt("ready") != null) return out
        // Wait briefly for the exact child socket; a slower launch stays discoverable for an explicit resume.
        repeat(34) {
            delay(350)
            val observed = api.read<JsonObject>(host, "GET", launchPath)
            if (observed.word("state") !in setOf("created", "refused") || observed.objectAt("child") != child.objectAt("child") ||
                observed.word("digest") != turn.word("launchDigest")) throw ReviewCallFailure(null, "child launch changed")
            if (observed.objectAt("ready") != null || observed.word("state") == "refused") { out = bound(observed); return out }
        }
        return out
    }
}
