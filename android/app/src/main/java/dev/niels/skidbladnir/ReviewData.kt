package dev.niels.skidbladnir

import android.icu.text.BreakIterator
import java.security.MessageDigest
import java.util.UUID
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put

internal fun reviewId(): String = UUID.randomUUID().toString()
internal fun reviewDigest(value: String): String = MessageDigest.getInstance("SHA-256")
    .digest(value.encodeToByteArray()).joinToString("") { "%02x".format(it) }

internal val SessionLifetime.reviewHandle: String
    get() = "t-" + reviewDigest(productJson.encodeToString(listOf("skid-terminal-handle", machine.encoded, tmuxId, identityToken))).take(16)

internal fun SessionTarget.reviewPane() = buildJsonObject {
    put("tmuxId", session.tmuxId)
    put("identityToken", session.identityToken)
    put("paneId", session.activePaneId)
}

@Serializable internal data class ReviewBlock(val id: String, val source: JsonObject, val visibleText: String, val startByte: Int = 0)
@Serializable internal data class ReviewPage(val id: String, val session: SessionLifetime, val tabLabel: String,
    val workspaceLabel: String? = null, val clippedBefore: Boolean, val clippedAfter: Boolean,
    val blocks: List<ReviewBlock>, val nextCursor: String? = null,
    val capabilities: List<String> = emptyList())
@Serializable internal data class ReviewRange(val pageId: String, val blockId: String, val startByte: Int, val endByte: Int)
@Serializable internal data class KeptPart(val pageId: String, val blockId: String, val startByte: Int, val endByte: Int,
    val source: JsonObject, val windowStart: Int, val windowText: String,
    val clippedBefore: Boolean = false, val clippedAfter: Boolean = false) {
    val selected get() = windowText.encodeToByteArray().decodeToString(startByte - windowStart, endByte - windowStart, true)
}
@Serializable internal data class ReviewSnapshot(val session: SessionLifetime, val workspaceLabel: String? = null,
    val tabLabel: String, val parts: List<KeptPart>) {
    val text get() = parts.joinToString("\n") { it.selected }
}
@Serializable internal data class PassageMark(val id: String, val number: Int, val revision: Int,
    val snapshot: ReviewSnapshot, val note: String)
@Serializable internal data class MarkVersion(val id: String, val revision: Int)
@Serializable internal data class MarkRow(val id: String, val number: Int, val revision: Int, val state: String)
@Serializable internal data class ReviewSummary(val handle: String, val session: SessionLifetime, val markCount: Int)
@Serializable internal data class ReviewList(val reviews: List<ReviewSummary>?, val next: String? = null)
@Serializable internal data class DeliveryRow(val id: String, val receipt: ReviewReceipt? = null)
@Serializable internal data class AsideRef(val asideId: String, val actionId: String)
@Serializable internal data class ReviewDetail(val review: ReviewSummary, val marks: List<MarkRow>?,
    val deliveries: List<DeliveryRow>?, val next: String? = null, val asides: List<AsideRef>? = null)
@Serializable internal data class ReviewControls(val target: JsonObject, val activity: String,
    val currentRoot: String? = null, val editorRevision: Long? = null, val availableModes: List<String>?)
@Serializable internal data class ReviewReceipt(val actionId: String, val target: JsonObject, val digest: String,
    val state: String, val actualRoot: String? = null, val reason: String? = null) {
    fun label(destination: String) = when (state) {
        "accepted" -> "accepted by $destination"
        "steered" -> "steered turn ${actualRoot.orEmpty()}"
        "queued" -> "queued for next turn"
        "inserted" -> "inserted"
        "unknown" -> "delivery unknown · inspect $destination"
        "refused" -> reason ?: "refused by $destination"
        else -> "awaiting receipt from $destination"
    }
}
@Serializable internal data class ReviewDelivery(val id: String, val digest: String, val input: JsonObject,
    val draftRevision: Long? = null, val receipt: ReviewReceipt? = null)

internal fun JsonObject.word(key: String): String? = (this[key] as? JsonPrimitive)?.content

internal class ReviewCallFailure(val status: Int?, message: String, val wireCode: String? = null) : Exception(message) {
    val missing: Boolean get() = status == 404 && wireCode == "ReviewNotFound"
}

// Each hop resolves its own paired machine. Read errors and ambiguous writes remain
// distinguishable from an authenticated "no such action" at the destination.
internal class ReviewGateway(private val credential: (MachineHandle) -> MachineCredential?) {
    suspend inline fun <reified T> read(machine: MachineHandle, method: String, path: List<String>,
        body: JsonObject? = null, query: Map<String, String> = emptyMap()): T =
        productJson.decodeFromString<T>(request(machine, method, path, body, query))

    suspend fun request(machine: MachineHandle, method: String, path: List<String>, body: JsonObject? = null,
        query: Map<String, String> = emptyMap()): String {
        val paired = credential(machine)?.takeIf { it.machine.origin != null }
            ?: throw ReviewCallFailure(null, "machine unavailable")
        val encoded = body?.toString()
        if (encoded != null && encoded.encodeToByteArray().size > 64 * 1024) {
            throw ReviewCallFailure(413, "selection or draft exceeds 64 kib")
        }
        return when (val result = GatewayClient.call(paired, method, listOf("v1") + path, encoded, null, { it }, query = query, client = GatewayClient.reviewHttp)) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> throw ReviewCallFailure((result.failure as? GatewayFailure.Api)?.httpStatus,
                gatewayFailureMessage(result.failure), (result.failure as? GatewayFailure.Api)?.wireCode)
        }
    }
}

internal fun reviewSelection(page: ReviewPage, start: Int, end: Int): List<ReviewRange> {
    val result = mutableListOf<ReviewRange>()
    var cursor = 0
    for (block in page.blocks) {
        val words = block.visibleText
        val first = (minOf(start, end) - cursor).coerceIn(0, words.length)
        val last = (maxOf(start, end) - cursor).coerceIn(0, words.length)
        if (first < last) {
            val graphemes = BreakIterator.getCharacterInstance().apply { setText(words) }
            val from = if (graphemes.isBoundary(first)) first else graphemes.preceding(first)
            val to = if (graphemes.isBoundary(last)) last else graphemes.following(last)
            result += ReviewRange(page.id, block.id, block.startByte + words.substring(0, from).encodeToByteArray().size,
                block.startByte + words.substring(0, to).encodeToByteArray().size)
        }
        cursor += words.length + 1
    }
    return result
}
