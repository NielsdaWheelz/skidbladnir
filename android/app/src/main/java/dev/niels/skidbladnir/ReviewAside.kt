package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.util.Base64
import kotlinx.coroutines.delay
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

internal data class ChildProfileChoice(val machine: MachineHandle, val host: String, val profile: ProfileChoice)

private fun asideWrite(fields: JsonObjectBuilder.() -> Unit = {}) = buildJsonObject {
    fields()
    put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
}

private fun JsonObject.confirmedChild() =
    objectAt("launchReceipt")?.takeIf { it.word("state") == "created" }?.objectAt("child")

private fun JsonObject.asideLifetime(host: MachineHandle, aside: String): SessionLifetime {
    val target = productJson.decodeFromJsonElement<BranchTarget>(this)
    if (target.conversationId != null && (!target.managed || target.conversationId != aside)) {
        throw ReviewCallFailure(null, "child launch address differs")
    }
    return target.lifetime(host)
}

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
    val workspaceTrust: WorkspaceTrustDecision? = null,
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
    var workspaceTrust by mutableStateOf(draft?.workspaceTrust)
        private set
    val selectedWorkspaceTrust get() = workspaceTrust.takeIf { retrySetup == null || retrySetup == setup }
    private var hasExistingChild by mutableStateOf(false)
    val requiresWorkspaceTrust get() = !hasExistingChild && setup?.provider == "Claude" && setup != retrySetup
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
            if (prepared != null && (citation != null || requiresWorkspaceTrust && workspaceTrust?.phase != WorkspaceTrustPhase.Ready)) {
                prepared = null
                action = reviewId()
            }
        }
        persist()
    }

    fun persist() = save(ChildDraft(question.saved(), aside, action, setup, includeChat, start, prepared, confirmed, retrySetup, workspaceTrust))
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
        val decision = workspaceTrust
        if (retrySetup == null && decision != null && setup?.trustSelection() != decision.selection) {
            workspaceTrust = null
            aside = reviewId()
        }
        persist()
        return old?.word("actionId")
    }

    suspend fun cancelPreparation(id: String) {
        try {
            api.request(parent.lifetime.machine, "DELETE", listOf("review-context", id), asideWrite())
        } catch (_: ReviewCallFailure) { Unit }
    }

    private fun ChildSetup.trustSelection() = WorkspaceTrustSelection(machine, profile, account, cwd, aside)

    private fun releasePreviousChild(chosen: ChildSetup) {
        if (retrySetup != null && retrySetup != chosen) {
            aside = reviewId()
            retrySetup = null
            workspaceTrust = null
        }
    }

    suspend fun advanceWorkspaceTrust(shown: WorkspaceTrustDecision?) {
        if (!requiresWorkspaceTrust || selectedWorkspaceTrust !== shown) return
        val chosen = setup ?: return
        releasePreviousChild(chosen)
        val credential = api.paired(chosen.machine)
        val decision = workspaceTrust
        val result = if (decision == null || decision.phase == WorkspaceTrustPhase.Refused) {
            if (decision != null) {
                if (!confirmed) aside = reviewId()
                workspaceTrust = null
                persist()
            }
            GatewayClient.inspectWorkspaceTrust(credential, chosen.trustSelection(), exactCwd = confirmed)
        } else {
            if (decision.selection != chosen.trustSelection() || decision.phase == WorkspaceTrustPhase.Ready) return
            val grant = decision.phase == WorkspaceTrustPhase.ApprovalNeeded
            val observation = if (grant) decision.beginGrant() else decision
            workspaceTrust = observation
            persist()
            GatewayClient.checkWorkspaceTrust(credential, observation, grant)
        }
        when (result) {
            is GatewayResult.Success -> {
                workspaceTrust = result.value
                status = null
                persist()
            }
            is GatewayResult.Failure -> throw result.failure.reviewCallFailure()
        }
    }

    private fun qualifiedSetup(chosen: ChildSetup): ChildSetup {
        if (chosen.provider != "Claude") return chosen
        val decision = workspaceTrust
        if (retrySetup == chosen) {
            // Existing child birth is reused. Retain the canonical setup it was launched under.
            return decision?.takeIf { it.selection == chosen.trustSelection() }
                ?.let { chosen.copy(cwd = it.target.cwd) } ?: chosen
        }
        if (decision?.phase != WorkspaceTrustPhase.Ready || decision.selection != chosen.trustSelection()) {
            throw ReviewCallFailure(null, "Check workspace trust before preparing this question.")
        }
        return chosen.copy(cwd = decision.target.cwd)
    }

    suspend fun prepare(target: JsonObject) {
        val selected = setup ?: throw ReviewCallFailure(null, "choose an agent")
        releasePreviousChild(selected)
        val chosen = qualifiedSetup(selected)
        val candidates = candidates()
        if (includeChat && candidates.isEmpty()) throw ReviewCallFailure(null, "history needs a finished reply")
        preflight(chosen.machine)
        question.composition = null
        val body = asideWrite {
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
        api.requireManagedSession(destination)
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
                asideWrite { put("manifest", manifest); put("page", page.getValue("page")) }, mapOf("offset" to offset.toString()))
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
        val destination = prepared.manifest.getValue("destination").jsonObject
        val machine = MachineHandle(destination.word("machine")!!)
        if (!hasExistingChild) {
            val chosen = qualifiedSetup(setup ?: throw ReviewCallFailure(null, "choose an agent"))
            if (destination != chosen.wire(parent.lifetime)) throw ReviewCallFailure(null, "Question destination changed. Preview it again.")
        }
        preflight(machine)
        val citations = if (prepared.manifest.word("citationSha256") != null)
            pageAt(prepared.manifest, 0).objectAt("citationManifest") else null
        confirmed = true
        canResume = false
        persist()
        var turn = api.read<JsonObject>(home.machine, "PUT", turnPath,
            asideWrite { put("context", prepared.manifest); put("mode", "direct"); citations?.let { put("citationManifest", it) } })
        turn = resume(turn, prepared.manifest)
        val launched = turn.confirmedChild()
        hasExistingChild = launched != null
        val receipt = turn.objectAt("receipt")?.word("state")
        child = launched?.let { ref -> observed(ref.asideLifetime(machine, aside)) }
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
        val turn = resume(retained, null)
        val target = turn.confirmedChild()
        hasExistingChild = target != null
        child = target?.let { ref -> observed(ref.asideLifetime(host, aside)) }
            ?.let { SessionTarget(host, it) }
        if (!reopenRefusedQuestion(turn, host)) {
            val receipt = turn.objectAt("receipt")
            val launch = turn.objectAt("launchReceipt")?.word("state")
            canResume = receipt == null && launch != "refused"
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
            workspaceTrust = null
        }
        action = reviewId()
        prepared = null
        preview = null
        confirmed = false
        hasExistingChild = false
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

    private suspend fun resume(start: JsonObject, manifest: JsonObject?): JsonObject {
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
        return if (observed == receipt) turn else api.read(home.machine, "PUT", turnPath + "receipt",
            asideWrite { put("receipt", observed) })
    }

    private suspend fun bind(turn: JsonObject, manifest: JsonObject?, setup: JsonObject, host: MachineHandle): JsonObject {
        val supervisor = productJson.decodeFromJsonElement<SessionLifetime>(setup.getValue("supervisor"))
        val launchPath = listOf("review-asides", aside)
        val admission = aside.replace("-", "")
        val retained = turn.objectAt("launchReceipt")
        val pendingAdmission = turn["admissionPending"]?.jsonPrimitive?.boolean == true
        if (retained?.word("state") == "refused" && !pendingAdmission) return turn
        val previous = if (pendingAdmission && retained != null) retained else try { api.read<JsonObject>(host, "GET", launchPath) }
            catch (e: ReviewCallFailure) { if (e.missing) null else throw e }
        var child = previous ?: run {
            if (retained != null || manifest == null) return turn
            stage(manifest)
            val reservation = api.read<JsonObject>(supervisor.machine, "POST", listOf("sessions", supervisor.address, "branch"), buildJsonObject {
                put("protocol", BRANCH_PROTOCOL); put("action", "reserve"); put("identityToken", supervisor.identityToken)
                put("machine", host.encoded); put("id", admission)
            })
            if (reservation.word("disposition") == "reserved") {
                val launch = turn.getValue("launch").jsonObject
                api.read<JsonObject>(host, "PUT", launchPath, asideWrite {
                    put("setup", launch.getValue("setup")); put("context", launch.getValue("context"))
                })
            } else api.read<JsonObject>(host, "GET", launchPath)
        }
        fun checkBirth(value: JsonObject) {
            if (value.word("digest") != turn.word("launchDigest") || value.word("asideId") != aside) {
                throw ReviewCallFailure(null, "child launch differs")
            }
        }
        checkBirth(child)
        var pendingReads = 0
        while (child.word("state") in setOf("launching", "unknown")) {
            if (manifest == null || pendingReads == 34) return turn
            delay(350)
            child = api.read<JsonObject>(host, "GET", launchPath)
            checkBirth(child)
            pendingReads++
        }
        suspend fun complete(born: JsonObject?) = api.request(supervisor.machine, "POST", listOf("sessions", supervisor.address, "branch"), buildJsonObject {
            put("protocol", BRANCH_PROTOCOL); put("action", "complete"); put("identityToken", supervisor.identityToken); put("id", admission)
            if (born != null) put("registration", buildJsonObject {
                put("revision", admission)
                put("child", productJson.encodeToJsonElement(born.asideLifetime(host, aside)))
            })
        })
        suspend fun bound(observed: JsonObject, admissionPending: Boolean = false) = api.read<JsonObject>(home.machine, "PUT", turnPath + "binding", asideWrite {
            put("launch", observed)
            if (admissionPending) put("admissionPending", true)
            observed.objectAt("ready")?.let { put("target", it) }
        })
        when (child.word("state")) {
            "refused" -> {
                if (child.objectAt("ready") != null) throw ReviewCallFailure(null, "refused child has a writable target")
                try { complete(child.objectAt("terminal") ?: child.objectAt("child")) }
                catch (e: ReviewCallFailure) { bound(child, admissionPending = true); throw e }
            }
            "created" -> complete(child.objectAt("child") ?: throw ReviewCallFailure(null, "child missing from launch"))
            else -> throw ReviewCallFailure(null, "unknown launch state")
        }
        var out = bound(child)
        if (child.word("state") != "created" || child.objectAt("ready") != null || manifest == null) return out
        // Wait briefly for the exact child socket; a slower launch stays discoverable for an explicit resume.
        repeat(34) {
            delay(350)
            val observed = api.read<JsonObject>(host, "GET", launchPath)
            checkBirth(observed)
            if (observed.word("state") !in setOf("created", "refused") || observed.objectAt("child") != child.objectAt("child")) {
                throw ReviewCallFailure(null, "child launch changed")
            }
            if (observed.objectAt("ready") != null || observed.word("state") == "refused") { out = bound(observed); return out }
        }
        return out
    }
}
