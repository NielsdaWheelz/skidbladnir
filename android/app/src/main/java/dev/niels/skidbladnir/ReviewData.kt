package dev.niels.skidbladnir

import java.security.MessageDigest
import java.text.BreakIterator
import java.util.UUID
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Wire for docs/terminal-passages.md. Each type mirrors internal/api/review*.go. Sources and targets
// stay JSON objects: the host compares them field for field, so the phone echoes them byte-faithfully.

internal const val REVIEW_REQUEST_BYTES = 64 * 1024
internal const val REVIEW_PAYLOAD_BYTES = 32 * 1024
internal const val REVIEW_RESPONSE_BYTES = 1024 * 1024
internal const val CONTEXT_PAGE_BYTES = 32 * 1024

internal fun reviewId(): String = UUID.randomUUID().toString()
internal fun sha256(bytes: ByteArray): String = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
internal fun reviewDigest(value: String): String = sha256(value.encodeToByteArray())

internal val SessionLifetime.reviewHandle: String
    get() = "t-" + reviewDigest(productJson.encodeToString(listOf("skid-terminal-handle", machine.encoded, tmuxId, identityToken))).take(16)

/** One pane of one session lifetime: the address every passage read and write names. */
internal data class PaneRef(val lifetime: SessionLifetime, val paneId: String) {
    fun wire() = buildJsonObject {
        put("tmuxId", lifetime.tmuxId); put("identityToken", lifetime.identityToken); put("paneId", paneId)
    }
}

internal val SessionTarget.pane get() = PaneRef(lifetime, session.activePaneId)

@Serializable internal data class ReviewConversation(val provider: String, val account: String, val thread: String)
@Serializable internal data class ReviewAnchor(val source: JsonObject, val startByte: Int, val endByte: Int,
    val prefixDigest: String? = null, val text: String? = null)
@Serializable internal data class ReviewCitation(val id: String, val text: String, val parts: List<ReviewAnchor>, val route: SessionLifetime)
@Serializable internal data class ReviewSeek(val parts: List<ReviewAnchor>, val seal: Boolean = false,
    val continuation: String? = null, val cancel: Boolean = false)
@Serializable internal data class ReviewInteraction(val id: String, val kind: String, val message: String, val instructions: String? = null)
@Serializable internal data class ReviewSegment(val text: String? = null, val citation: ReviewCitation? = null)
@Serializable internal data class ReviewEditor(val id: String, val revision: Long, val segments: List<ReviewSegment>,
    val pending: String? = null, val pendingClaimed: Boolean = false, val unknownAction: String? = null)
@Serializable internal data class ReviewEditorEdit(val target: JsonObject, val epoch: String, val editor: String,
    val expectedRevision: Long, val start: Int, val end: Int, val caret: Int, val segments: List<ReviewSegment>)
@Serializable internal data class ReviewEditorResult(val state: String, val editor: ReviewEditor, val caret: Int, val appliedRevision: Long? = null)
@Serializable internal data class ReviewBindingItem(val turn: String, val item: String)
/** A sent message's accepted user item and the numbered citations it carried, the same on every device. */
@Serializable internal data class ReviewBinding(val turn: String, val item: String, val actionId: String,
    val citations: List<ReviewCitation>, val markers: List<Int>)
@Serializable internal data class ReviewBindingAside(val home: SessionLifetime, val asideId: String, val receipt: ReviewReceipt)
@Serializable internal data class ReviewBindingResponse(val bindings: List<ReviewBinding>,
    val asides: List<ReviewBindingAside> = emptyList(), val conflicts: List<ReviewBindingItem> = emptyList())
@Serializable internal data class ReviewModels(val profile: String, val account: String, val models: List<String>)
@Serializable private data class PassageSupport(val gateway: String, val worker: String? = null)
@Serializable internal data class ReviewBlock(val id: String, val source: JsonObject, val visibleText: String,
    val startByte: Int = 0, val sealed: Boolean = false)

/** A managed conversation window: `POST /v1/review-pages` with exactly one of latest, cursor or seek. */
@Serializable internal data class ConversationPage(
    val session: SessionLifetime,
    val tabLabel: String = "",
    val target: JsonObject? = null,
    val conversation: ReviewConversation? = null,
    val olderCursor: String? = null,
    val newerCursor: String? = null,
    val epoch: String? = null,
    val revision: String? = null,
    val reset: Boolean = false,
    val unchanged: Boolean = false,
    val currentRoot: String? = null,
    val model: String? = null,
    val activity: String? = null,
    val modes: List<String> = emptyList(),
    val editorRevision: Long = 0,
    val editor: ReviewEditor? = null,
    val interaction: ReviewInteraction? = null,
    val seekState: String? = null,
    val continuation: String? = null,
    val citation: ReviewCitation? = null,
    val capabilities: List<String> = emptyList(),
    val omittedBefore: Boolean = false,
    val blocks: List<ReviewBlock> = emptyList(),
)

@Serializable internal data class ReviewControls(val target: JsonObject, val activity: String,
    val currentRoot: String? = null, val editorRevision: Long? = null, val availableModes: List<String>? = null)
@Serializable internal data class ReviewReceipt(val actionId: String, val target: JsonObject, val digest: String,
    val state: String, val actualRoot: String? = null, val reason: String? = null, val acceptedItem: String? = null) {
    fun label(destination: String) = when (state) {
        "accepted" -> if (reason == "next_turn") "sent as next turn" else "accepted by $destination"
        "steered" -> if (reason == "next_turn") "sent as next turn" else "steered turn ${actualRoot.orEmpty()}"
        "queued" -> "queued for next turn"
        "inserted" -> "inserted as text"
        "unknown" -> "delivery unknown · inspect $destination"
        "refused" -> reason ?: "refused by $destination"
        else -> "awaiting receipt from $destination"
    }
}
@Serializable internal data class ReviewDelivery(val id: String, val digest: String, val input: JsonObject, val receipt: ReviewReceipt? = null)

internal fun JsonObject.word(key: String): String? = (this[key] as? JsonPrimitive)?.content
internal fun JsonObject.objectAt(name: String) = this[name] as? JsonObject

internal class ReviewCallFailure(val status: Int?, message: String, val wireCode: String? = null) : Exception(message) {
    val missing: Boolean get() = status == 404 && wireCode == "ReviewNotFound"
}

/**
 * One authenticated round trip to one paired machine. [conflictBody] admits a 409 whose body is the
 * operation's own result (the editor's current draft) rather than an error envelope.
 */
internal fun interface ReviewTransport {
    suspend fun call(machine: MachineHandle, method: String, path: List<String>, body: String?,
        query: Map<String, String>, conflictBody: Boolean): String
}

internal fun gatewayTransport(credential: (MachineHandle) -> MachineCredential?) = ReviewTransport { machine, method, path, body, query, conflictBody ->
    val paired = credential(machine)?.takeIf { it.machine.origin != null } ?: throw ReviewCallFailure(null, "machine unavailable")
    when (val result = GatewayClient.call(paired, method, listOf("v1") + path, body, null, { it }, query = query,
        client = GatewayClient.reviewHttp, maximumResponseBytes = REVIEW_RESPONSE_BYTES, conflictBody = conflictBody)) {
        is GatewayResult.Success -> result.value
        is GatewayResult.Failure -> throw ReviewCallFailure((result.failure as? GatewayFailure.Api)?.httpStatus,
            gatewayFailureMessage(result.failure), (result.failure as? GatewayFailure.Api)?.wireCode)
    }
}

// Each hop resolves its own paired machine. Read errors and ambiguous writes remain
// distinguishable from an authenticated "no such action" at the destination.
internal class ReviewGateway(private val transport: ReviewTransport) {
    suspend inline fun <reified T> read(machine: MachineHandle, method: String, path: List<String>,
        body: JsonObject? = null, query: Map<String, String> = emptyMap(), conflictBody: Boolean = false): T =
        productJson.decodeFromString<T>(request(machine, method, path, body, query, conflictBody))

    suspend fun request(machine: MachineHandle, method: String, path: List<String>, body: JsonObject? = null,
        query: Map<String, String> = emptyMap(), conflictBody: Boolean = false): String {
        val encoded = body?.toString()
        if (encoded != null && encoded.encodeToByteArray().size > REVIEW_REQUEST_BYTES) {
            throw ReviewCallFailure(413, "request exceeds 64 kib", "RequestTooLarge")
        }
        return transport.call(machine, method, path, encoded, query, conflictBody)
    }

    suspend fun requirePassages(machine: MachineHandle, worker: Boolean = false) {
        val support = try {
            read<PassageSupport>(machine, "GET", listOf("passage-protocol"))
        } catch (failure: ReviewCallFailure) {
            if (failure.status !in setOf(404, 405)) throw failure
            throw ReviewCallFailure(409, "update this machine's gateway", "PassageProtocolMismatch")
        }
        if (support.gateway != "1") throw ReviewCallFailure(409, "update this machine's gateway", "PassageProtocolMismatch")
        if (worker && support.worker != "1") throw ReviewCallFailure(409, "update the managed worker on this machine", "PassageWorkerMismatch")
    }

    suspend fun models(machine: MachineHandle, profile: String, account: String): List<String> {
        val result = read<ReviewModels>(machine, "GET", listOf("review-models", profile), query = mapOf("account" to account))
        if (result.profile != profile || result.account != account) throw ReviewCallFailure(null, "model catalogue changed")
        return result.models
    }

    suspend fun insertLiteral(target: SessionTarget, text: String): ReviewReceipt {
        checkReviewPayload(text)
        val machine = target.machineHandle
        val observed = read<JsonObject>(machine, "POST", listOf("sessions", target.lifetime.tmuxId, "terminal", "inspect"),
            JsonObject(target.pane.wire() - "tmuxId" + ("review" to JsonPrimitive(true))))
        val controls = observed["review"]?.let { productJson.decodeFromJsonElement<ReviewControls>(it) }
        val revision = controls?.editorRevision ?: throw ReviewCallFailure(null, "open the native prompt and check its caret")
        if ("insert" !in controls.availableModes.orEmpty()) throw ReviewCallFailure(null, "this native prompt does not offer literal insert")
        return read(machine, "PUT", listOf("review-input", reviewId()), buildJsonObject {
            put("target", controls.target); put("mode", "insert"); put("scope", "native")
            put("editorRevision", revision); put("payload", text)
        })
    }
}

internal fun checkReviewPayload(text: String) {
    if (text.encodeToByteArray().size > REVIEW_PAYLOAD_BYTES) throw ReviewCallFailure(413, "expanded input exceeds 32 kib")
}

/** Grapheme boundaries. java.text follows the platform icu on android and extended clusters on the jvm. */
internal fun graphemes(text: String): List<String> {
    val it = BreakIterator.getCharacterInstance().apply { setText(text) }
    val out = mutableListOf<String>()
    var start = it.first()
    var end = it.next()
    while (end != BreakIterator.DONE) { out += text.substring(start, end); start = end; end = it.next() }
    return out
}

internal fun snapToGrapheme(text: String, offset: Int, forward: Boolean): Int {
    val it = BreakIterator.getCharacterInstance().apply { setText(text) }
    val at = offset.coerceIn(0, text.length)
    return if (it.isBoundary(at)) at else if (forward) it.following(at) else it.preceding(at)
}
