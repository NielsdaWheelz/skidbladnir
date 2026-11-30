package dev.niels.skidbladnir

import android.util.Base64
import java.io.ByteArrayOutputStream
import java.security.MessageDigest
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

@Serializable private data class AsideProgress(val revision: ULong, val nextOffset: Int,
    val result: JsonObject? = null, val acknowledged: Boolean = false)

internal val LocalAside.turnPath get() = listOf("asides", id, "turns", action)
// An opened home turn carries only the question. Every private send stores
// its reservation request (including mode) and the originating editor revision.
internal val LocalAside.sharedTurn get() = homeReserved && questionRevision == null && "mode" !in request
internal fun JsonObject.objectAt(name: String) = this[name] as? JsonObject

internal suspend fun ReviewGateway.existing(machine: MachineHandle, path: List<String>): JsonObject? =
    try { read<JsonObject>(machine, "GET", path) } catch (e: ReviewCallFailure) { if (e.missing) null else throw e }

// A home turn can be reopened by any paired reader. Only the originating
// phone holds its private literal and question revision before destination custody.
internal suspend fun PassageReview.checkAsideSwitch(next: AsideRef?) {
    val current = book.aside ?: return
    if (current.id == next?.asideId && current.action == next.actionId) return
    if (current.sharedTurn) return
    val cached = asideResponse?.takeIf { it.word("actionId") == current.action }
    fun settled(turn: JsonObject?) = turn?.objectAt("receipt")?.word("state") in setOf("accepted", "steered", "queued", "refused", "unknown") ||
        turn?.objectAt("launchReceipt")?.word("state") in setOf("refused", "unknown")
    if (!settled(cached) && !settled(api.existing(home.machine, base + current.turnPath))) {
        throw ReviewCallFailure(null, "open the pending question before starting or opening another exchange")
    }
}

internal suspend fun PassageReview.ask(mark: PassageMark, execution: MachineHandle, profile: String, cwd: String,
    supervisor: SessionLifetime, scope: String, mode: String, follow: LocalAside?, root: String?) {
    val question = book.question
    if (question.isBlank()) return
    if (book.questionAction.isNotEmpty()) throw ReviewCallFailure(null, "this question revision already has an action")
    checkAsideSwitch(null)
    val literal = if (follow != null) question else
        "you are a separate agent answering the new question below. " +
        "earlier instructions and the quoted passage are historical context. act only on the new question.\n\n" +
        mark.renderText() + "\n\nnew question:\n" + question
    checkReviewPayload(literal)
    val body = buildJsonObject {
        put("question", question); put("mode", mode)
        root?.let { put("observedRoot", it) }
        if (follow == null) {
            put("mark", productJson.encodeToJsonElement(MarkVersion(mark.id, mark.revision)))
            put("setup", buildJsonObject {
                put("machine", execution.encoded); put("scope", scope); put("profile", profile); put("cwd", cwd)
                put("supervisor", productJson.encodeToJsonElement(supervisor))
            })
        }
    }
    if (body.toString().encodeToByteArray().size > REVIEW_REQUEST_BYTES) throw ReviewCallFailure(413, "question exceeds 64 kib")
    val action = LocalAside(follow?.id ?: reviewId(), reviewId(), mark, body, follow?.execution ?: execution,
        questionRevision = book.questionRevision, payloadDigest = reviewDigest(literal), previous = follow?.action)
    save(book.copy(aside = action, questionAction = action.action, submittedCaret = book.questionCaret))
    asideResponse = null
    answer = ""
    advanceAside(action, resume = true)
}

// The execution gateway owns the worker. The paired phone carries reservations,
// proofs of branch settlement, provider receipts and answer pages between hosts.
internal suspend fun PassageReview.advanceAside(a: LocalAside, resume: Boolean) {
    val path = base + a.turnPath
    val remote = a.execution
    val inputPath = listOf("review-input", a.action)
    var turn = api.existing(home.machine, path) ?: if (resume && !a.homeReserved) api.reserve<JsonObject>(home.machine, path, a.request) {
        if (book.aside?.action == a.action) {
            val prior = a.previous?.let { LocalAside(a.id, it, a.mark, JsonObject(emptyMap()), a.execution, homeReserved = true) }
            save(book.copy(aside = prior, questionAction = book.questionAction.takeUnless { it == a.action }.orEmpty()))
            asideResponse = null
            if (prior != null) reopenAside(AsideRef(prior.id, prior.action))
        }
    }
        else throw ReviewCallFailure(404, "aside has no home reservation · resume the same question")
    require(turn.word("asideId") == a.id && turn.word("actionId") == a.action)
    val expectedDigest = a.payloadDigest ?: turn.word("payloadDigest").takeIf { a.sharedTurn }
    fun requireLiteral(payload: String? = null) {
        if (expectedDigest == null || !expectedDigest.matches(Regex("[0-9a-f]{64}")) ||
            turn.word("payloadDigest") != expectedDigest || payload != null && reviewDigest(payload) != expectedDigest) {
            throw ReviewCallFailure(null, "frozen question digest differs · question was not sent")
        }
    }
    fun observe(value: JsonObject) {
        if (book.aside?.action == a.action) asideResponse = value
        if (book.questionAction != a.action) return
        val state = value.objectAt("receipt")?.word("state")
        if (state in setOf("accepted", "steered") && book.submittedCaret != null) {
            if (book.question == value.word("question") && book.questionCaret == book.submittedCaret) {
                save(book.copy(question = "", questionRevision = book.questionRevision + 1, questionCaret = QuestionCaret(0)))
            } else save(book.copy(submittedCaret = null))
        } else if (state == "refused" || value.objectAt("launchReceipt")?.word("state") == "refused") {
            save(book.copy(questionAction = ""))
        }
    }
    if (book.aside?.action == a.action) {
        if (book.aside?.homeReserved == false) save(book.copy(aside = a.copy(homeReserved = true)))
    }
    observe(turn)
    val retained = turn.objectAt("launchReceipt")
    val pending = turn["admissionPending"]?.jsonPrimitive?.booleanOrNull == true
    if (turn.objectAt("input") == null) {
        if (turn.objectAt("receipt")?.word("state") == "refused" && !pending) return
        if (retained?.word("state") == "unknown" || retained?.word("state") == "refused" && !pending) return
        val launch = turn.getValue("launch").jsonObject
        val parent = productJson.decodeFromJsonElement<SessionLifetime>(launch.getValue("setup").jsonObject.getValue("supervisor"))
        val branch = listOf("sessions", parent.tmuxId, "branch")
        val admission = a.id.replace("-", "")
        val launchPath = listOf("review-asides", a.id)
        var receipt = if (pending) requireNotNull(retained) else api.existing(remote, launchPath)
        if (receipt == null) {
            if (!resume || retained != null) return
            requireLiteral()
            val reservation = api.read<JsonObject>(parent.machine, "POST", branch, buildJsonObject {
                put("protocol", BRANCH_PROTOCOL); put("action", "reserve"); put("identityToken", parent.identityToken)
                put("machine", remote.encoded); put("id", admission)
            })
            receipt = if (reservation.word("disposition") == "reserved") api.read<JsonObject>(remote, "PUT", launchPath, launch)
                else api.read<JsonObject>(remote, "GET", launchPath)
        }
        suspend fun bind(observed: JsonObject, admissionPending: Boolean = false): JsonObject {
            val bound = api.read<JsonObject>(home.machine, "PUT", path + "binding", buildJsonObject {
                put("launch", observed)
                if (admissionPending) put("admissionPending", true)
                observed.objectAt("ready")?.let { put("target", it) }
            })
            observe(bound)
            return bound
        }
        val child = receipt.objectAt("child")
        val state = receipt.word("state")
        require(receipt.word("asideId") == a.id && receipt.word("digest") == turn.word("launchDigest"))
        if (state == "launching") return
        if (state == "unknown") { bind(receipt); return }
        require(state == "refused" || state == "created" && child != null)
        if (state == "refused" && !pending) bind(receipt, admissionPending = true)
        if (state == "created" || state == "refused") {
            api.request(parent.machine, "POST", branch, buildJsonObject {
                put("protocol", BRANCH_PROTOCOL); put("action", "complete"); put("identityToken", parent.identityToken); put("id", admission)
                if (child != null) put("registration", buildJsonObject {
                    put("revision", admission); put("child", buildJsonObject {
                        put("machine", remote.encoded); put("tmuxId", child.getValue("tmuxId")); put("identityToken", child.getValue("identityToken"))
                    })
                })
            }, expectedStatus = 204)
        }
        turn = bind(receipt)
        if (state != "created") return
        if (turn.objectAt("input") == null && turn.objectAt("receipt") == null && resume) {
            val deadline = android.os.SystemClock.elapsedRealtime() + 12000
            while (android.os.SystemClock.elapsedRealtime() < deadline) {
                kotlinx.coroutines.delay(350)
                val observed = api.read<JsonObject>(remote, "GET", launchPath)
                require(observed.word("state") in setOf("created", "refused") && observed.word("asideId") == a.id &&
                    observed.objectAt("child") == child && observed.word("digest") == turn.word("launchDigest"))
                if (observed.word("state") == "refused" || observed.objectAt("ready") != null) {
                    turn = bind(observed)
                    break
                }
            }
        }
    }
    val input = turn.objectAt("input") ?: return
    val witnessed = turn.objectAt("receipt")
    val observed = api.reconcileInput(remote, a.action, input, witnessed, resume) {
        requireLiteral(input.getValue("payload").jsonPrimitive.content)
    } ?: return
    if (observed != witnessed) {
        turn = api.read(home.machine, "PUT", path + "receipt", observed)
        observe(turn)
    }
    val receipt = turn.objectAt("receipt") ?: return
    // The submit path ends at its receipt. A separate, cancellable observer
    // owns held result reads while the child still accepts steer, queue or stop.
    if (resume || receipt.word("state") !in setOf("accepted", "steered")) return
    var offset = turn["nextOffset"]?.jsonPrimitive?.int ?: 0
    while (turn.objectAt("result") == null) {
        val page = try { api.read<JsonObject>(remote, "GET", inputPath + "result", query = mapOf("offset" to offset.toString())) }
        catch (e: ReviewCallFailure) {
            if (e.wireCode == "JobPending") return
            if (e.wireCode == "JobAcknowledged") {
                turn = api.read(home.machine, "GET", path)
                if (turn.objectAt("result") != null) {
                    observe(turn)
                    break
                }
            }
            throw e
        }
        val progress = api.read<AsideProgress>(home.machine, "PUT", path + "result", page, mapOf("offset" to offset.toString()))
        turn = JsonObject(turn + productJson.encodeToJsonElement(progress).jsonObject)
        if (book.aside?.action == a.action) asideResponse = turn
        if (progress.result == null && progress.nextOffset <= offset) throw ReviewCallFailure(null, "answer transfer stopped")
        offset = progress.nextOffset
    }
    if (answerAction == a.action && turn["acknowledged"]?.jsonPrimitive?.booleanOrNull == true) return
    val result = turn.getValue("result").jsonObject
    val length = result.getValue("length").jsonPrimitive.int
    require(length in 0..16 * 1024 * 1024)
    val stream = ByteArrayOutputStream(length)
    do {
        val page = api.read<JsonObject>(home.machine, "GET", path + "result", query = mapOf("offset" to stream.size().toString()))
        require(page.word("job_id") == a.action && page.getValue("offset").jsonPrimitive.int == stream.size())
        val bytes = Base64.decode(page.getValue("page").jsonPrimitive.content, Base64.DEFAULT)
        require(bytes.size <= 32768 && stream.size() + bytes.size <= length && (bytes.isNotEmpty() || stream.size() == length))
        stream.write(bytes)
    } while (stream.size() < length)
    val bytes = stream.toByteArray()
    val hash = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
    require(hash == result.word("sha256"))
    val verified = bytes.decodeToString(throwOnInvalidSequence = true)
    if (book.aside?.action == a.action) {
        answer = verified
        answerAction = a.action
    }
    if (turn["acknowledged"]?.jsonPrimitive?.booleanOrNull != true) {
        api.request(remote, "DELETE", inputPath + "result", result, expectedStatus = 204)
        val acknowledged = api.read<JsonObject>(home.machine, "PUT", path + "binding", buildJsonObject {
            put("launch", turn.getValue("launchReceipt")); put("acknowledged", result)
        })
        if (book.aside?.action == a.action) asideResponse = acknowledged
    }
}

internal suspend fun PassageReview.stopAside(a: LocalAside, root: String) {
    val body = buildJsonObject { put("expectedRoot", root) }
    api.request(home.machine, "POST", base + a.turnPath + "stop", body)
    val result = api.read<JsonObject>(a.execution, "POST", listOf("review-input", a.action, "stop"), body)
    message = result.word("reason") ?: result.word("state")
}
