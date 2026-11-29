package dev.niels.skidbladnir

import android.util.Base64
import java.io.ByteArrayOutputStream
import java.security.MessageDigest
import kotlinx.serialization.json.*

internal val LocalAside.turnPath get() = listOf("asides", id, "turns", action)
internal fun JsonObject.objectAt(name: String) = this[name] as? JsonObject

private suspend fun ReviewGateway.existing(machine: MachineHandle, path: List<String>): JsonObject? =
    try { read<JsonObject>(machine, "GET", path) } catch (e: ReviewCallFailure) { if (e.missing) null else throw e }

internal suspend fun PassageReview.ask(mark: PassageMark, execution: MachineHandle, profile: String, cwd: String,
    supervisor: SessionLifetime, scope: String, mode: String, follow: LocalAside?, root: String?) {
    val question = book.question
    if (question.isBlank()) return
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
    val action = LocalAside(follow?.id ?: reviewId(), reviewId(), mark, body, follow?.execution ?: execution, follow?.action, book.questionRevision)
    save(book.copy(aside = action))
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
    var turn = api.existing(home.machine, path) ?: if (resume) api.read(home.machine, "PUT", path, a.request)
        else throw ReviewCallFailure(404, "aside has no home reservation · resume the same question")
    if (book.aside?.action == a.action) asideResponse = turn
    if (turn.objectAt("input") == null && turn.objectAt("launchReceipt")?.word("state") !in setOf("refused", "unknown")) {
        val launch = turn.getValue("launch").jsonObject
        val parent = productJson.decodeFromJsonElement<SessionLifetime>(launch.getValue("setup").jsonObject.getValue("supervisor"))
        val branch = listOf("sessions", parent.tmuxId, "branch")
        val admission = a.id.replace("-", "")
        val launchPath = listOf("review-asides", a.id)
        var receipt = api.existing(remote, launchPath)
        if (receipt == null && resume) {
            api.request(parent.machine, "POST", branch, buildJsonObject {
                put("protocol", BRANCH_PROTOCOL); put("action", "reserve"); put("identityToken", parent.identityToken)
                put("machine", remote.encoded); put("id", admission)
            })
            receipt = api.read(remote, "PUT", launchPath, launch)
        }
        if (receipt == null) return
        val child = receipt.objectAt("child")
        val state = receipt.word("state")
        if (state == "launching") return
        if (state == "created" || state == "refused") {
            api.request(parent.machine, "POST", branch, buildJsonObject {
                put("protocol", BRANCH_PROTOCOL); put("action", "complete"); put("identityToken", parent.identityToken); put("id", admission)
                if (child != null) put("registration", buildJsonObject {
                    put("revision", admission); put("child", buildJsonObject {
                        put("machine", remote.encoded); put("tmuxId", child.getValue("tmuxId")); put("identityToken", child.getValue("identityToken"))
                    })
                })
            })
        }
        var target = receipt.objectAt("ready")
        if (child != null && target == null && resume) {
            val deadline = android.os.SystemClock.elapsedRealtime() + 30000
            while (target == null && android.os.SystemClock.elapsedRealtime() < deadline) {
                kotlinx.coroutines.delay(400)
                receipt = api.read(remote, "GET", launchPath)
                target = receipt?.objectAt("ready")
            }
        }
        if (child != null && target == null) { message = "waiting for child conversation"; return }
        turn = api.read(home.machine, "PUT", path + "binding", buildJsonObject {
            put("launch", requireNotNull(receipt)); target?.let { put("target", it) }
        })
        if (book.aside?.action == a.action) asideResponse = turn
    }
    val input = turn.objectAt("input") ?: return
    if (turn.objectAt("receipt")?.word("state") !in setOf("accepted", "steered", "unknown", "refused")) {
        val remoteReceipt = api.existing(remote, inputPath) ?: if (resume) api.read(remote, "PUT", inputPath, input) else return
        turn = api.read(home.machine, "PUT", path + "receipt", remoteReceipt)
        if (book.aside?.action == a.action) asideResponse = turn
    }
    val receipt = turn.objectAt("receipt") ?: return
    if (receipt.word("state") in setOf("accepted", "steered", "queued") && book.aside?.action == a.action && a.questionRevision == book.questionRevision && book.question == a.request.word("question")) {
        save(book.copy(question = "", questionRevision = book.questionRevision + 1))
    }
    // The submit path ends at its receipt. A separate, cancellable observer
    // owns held result reads while the child still accepts steer, queue or stop.
    if (resume || receipt.word("state") !in setOf("accepted", "steered")) return
    var offset = turn["nextOffset"]?.jsonPrimitive?.int ?: 0
    while (turn.objectAt("result") == null) {
        val page = try { api.read<JsonObject>(remote, "GET", inputPath + "result", query = mapOf("offset" to offset.toString())) }
        catch (e: ReviewCallFailure) { if (e.status in setOf(404, 409)) return else throw e }
        turn = api.read(home.machine, "PUT", path + "result", page, mapOf("offset" to offset.toString()))
        if (book.aside?.action == a.action) asideResponse = turn
        val next = turn.getValue("nextOffset").jsonPrimitive.int
        if (turn.objectAt("result") == null && next <= offset) throw ReviewCallFailure(null, "answer transfer stopped")
        offset = next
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
        try { api.request(remote, "DELETE", inputPath + "result", result) } catch (e: ReviewCallFailure) { if (!e.missing) throw e }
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
