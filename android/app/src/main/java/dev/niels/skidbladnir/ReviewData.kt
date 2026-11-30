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

internal const val REVIEW_REQUEST_BYTES = 64 * 1024
internal const val REVIEW_PAYLOAD_BYTES = 32 * 1024
internal const val REVIEW_RESPONSE_BYTES = 1024 * 1024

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

@Serializable internal data class ReviewFile(val code: String, val path: String, val from: String? = null)

internal sealed class PageSource(val kind: String) {
    data object Terminal : PageSource("terminal")
    data object Conversation : PageSource("conversation")
    data object PhoneScreen : PageSource("phoneScreen")
    data class Diff(val worktree: String, val file: ReviewFile) : PageSource("diff")
}

@Serializable internal data class ReviewBlock(val id: String, val source: JsonObject, val visibleText: String, val startByte: Int = 0)
@Serializable internal data class ReviewPage(val id: String, val session: SessionLifetime, val tabLabel: String,
    val workspaceLabel: String? = null, val clippedBefore: Boolean, val clippedAfter: Boolean,
    val blocks: List<ReviewBlock>, val nextCursor: String? = null,
    val capabilities: List<String> = emptyList(), val omittedBefore: Boolean = false, val moreInCapture: Boolean = false)
@Serializable internal data class ReviewRange(val pageId: String, val blockId: String, val startByte: Int, val endByte: Int)
@Serializable internal data class KeptPart(val pageId: String, val blockId: String, val startByte: Int, val endByte: Int,
    val source: JsonObject, val windowStart: Int, val windowText: String,
    val clippedBefore: Boolean = false, val clippedAfter: Boolean = false) {
    val selected get() = windowText.encodeToByteArray().decodeToString(startByte - windowStart, endByte - windowStart, true)
}
@Serializable internal data class ReviewHistoryContext(val profile: String, val account: String, val cwd: String)
@Serializable internal data class ReviewSnapshot(val session: SessionLifetime, val workspaceLabel: String? = null,
    val tabLabel: String, val parts: List<KeptPart>, val history: ReviewHistoryContext? = null) {
    fun selectionOnly() = copy(parts = parts.map { p ->
        val offset = p.startByte - p.windowStart
        p.copy(windowStart = p.startByte, windowText = p.selected, clippedBefore = p.clippedBefore || offset > 0,
            clippedAfter = p.clippedAfter || p.endByte - p.windowStart < p.windowText.encodeToByteArray().size)
    })
    val text get() = parts.joinToString("\n") { it.selected }
}
@Serializable internal data class PassageMark(val id: String, val number: Int, val revision: Int,
    val snapshot: ReviewSnapshot, val note: String) {
    val version get() = MarkVersion(id, revision)
}
@Serializable internal data class MarkVersion(val id: String, val revision: Int)
internal data class MarkEntry(val mark: PassageMark, val state: String)
@Serializable internal data class CollectionMark(val mark: PassageMark? = null,
    val retained: MarkVersion? = null, val state: String) {
    fun resolve(offered: Map<MarkVersion, PassageMark>): MarkEntry {
        val passage = when {
            retained == null -> mark
            mark == null -> offered[retained]
            else -> null
        } ?: throw ReviewCallFailure(null, "invalid mark reference in passage collection", "InvalidReviewResponse")
        return MarkEntry(passage, state)
    }
}
@Serializable internal data class ReviewSummary(val handle: String, val session: SessionLifetime, val markCount: Int)
@Serializable internal data class ReviewList(val reviews: List<ReviewSummary>?, val next: String? = null)
@Serializable internal data class DeliveryRow(val id: String, val receipt: ReviewReceipt? = null)
@Serializable internal data class AsideRef(val asideId: String, val actionId: String)
@Serializable internal data class ReviewDetail(val review: ReviewSummary, val marks: List<CollectionMark>?,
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
        query: Map<String, String> = emptyMap(), expectedStatus: Int? = null): String {
        val paired = credential(machine)?.takeIf { it.machine.origin != null }
            ?: throw ReviewCallFailure(null, "machine unavailable")
        val encoded = body?.toString()
        if (encoded != null && encoded.encodeToByteArray().size > REVIEW_REQUEST_BYTES) {
            throw ReviewCallFailure(413, "selection or draft exceeds 64 kib", "RequestTooLarge")
        }
        return when (val result = GatewayClient.call(paired, method, listOf("v1") + path, encoded, expectedStatus, { it }, query = query, client = GatewayClient.reviewHttp, maximumResponseBytes = REVIEW_RESPONSE_BYTES)) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> throw ReviewCallFailure((result.failure as? GatewayFailure.Api)?.httpStatus,
                gatewayFailureMessage(result.failure), (result.failure as? GatewayFailure.Api)?.wireCode)
        }
    }
}

// A prior receipt witnesses destination custody, even when its store later loses the action.
// Only an explicit submission without that witness may spend an authenticated missing response.
internal suspend fun ReviewGateway.reconcileInput(machine: MachineHandle, id: String, input: JsonObject,
    witnessed: JsonObject?, submit: Boolean, discard: Boolean = false, beforeSubmit: () -> Unit = {}): JsonObject? {
    val path = listOf("review-input", id)
    if (witnessed != null && witnessed.word("state") !in setOf("claimed", "queued")) return witnessed
    if (discard && witnessed == null) return read(machine, "PUT", path + "discard", input)
    return try { read<JsonObject>(machine, "GET", path) } catch (e: ReviewCallFailure) {
        if (!e.missing) throw e
        if (witnessed != null || !submit) witnessed else {
            beforeSubmit()
            read(machine, "PUT", path, input)
        }
    }
}

// Release private pending state only after a deterministic reservation rejection
// and a fresh home read confirming the specified action still does not exist.
internal suspend inline fun <reified T> ReviewGateway.reserve(machine: MachineHandle, path: List<String>,
    request: JsonObject, onRejected: () -> Unit): T = try { read(machine, "PUT", path, request) }
    catch (e: ReviewCallFailure) {
        if (e.status to e.wireCode in setOf(400 to "InvalidRequest", 404 to "ReviewNotFound",
                409 to "ReviewStale", 413 to "RequestTooLarge")) {
            try { read<JsonObject>(machine, "GET", path) } catch (observed: ReviewCallFailure) {
                if (observed.missing) onRejected()
            }
        }
        throw e
    }

internal fun checkReviewPayload(text: String) {
    if (text.encodeToByteArray().size > REVIEW_PAYLOAD_BYTES) throw ReviewCallFailure(413, "expanded input exceeds 32 kib")
}

internal fun JsonObject.sourceLabel(): String {
    fun field(key: String) = word(key).orEmpty()
    return when (val kind = field("kind")) {
        "phoneScreen" -> "screen text"
        "terminal" -> "$kind ${field("paneId")} ${field("scope")}"
        "item" -> listOf(kind, field("provider"), field("thread"), field("turn"), field("item"), field("itemKind")).joinToString(" ")
        "diff" -> "$kind ${field("worktree")} ${field("baseOid").ifEmpty { "unborn" }} ${field("oldPath")} → ${field("newPath")} ${field("hunk")}"
        "checkout" -> "$kind ${field("scope")} ${field("worktree")} ${field("baseOid")}"
        "aside" -> "$kind ${field("asideId")} ${field("exchangeId")}"
        else -> kind
    }.trim()
}

// Mirror the home renderer for the local byte-limit preview. The home freezes the actual input.
internal fun PassageMark.renderText(): String {
    var line = 1
    val labels = snapshot.parts.map { part ->
        val label = part.source.sourceLabel()
        if (snapshot.parts.size == 1) label else {
            val first = line
            line += part.selected.count { it == '\n' } + 1
            "lines $first–${line - 1} $label"
        }
    }
    val location = listOfNotNull(snapshot.session.machine.encoded, snapshot.workspaceLabel?.takeIf { it.isNotEmpty() },
        snapshot.tabLabel, labels.joinToString(", ")).joinToString(" / ")
    return location + "\n> " + snapshot.text.replace("\n", "\n> ") + if (note.isEmpty()) "" else "\nnote: $note"
}

private fun ReviewBlock.continues(previous: ReviewBlock?): Boolean {
    if (previous == null || startByte <= 0 || startByte != previous.startByte + previous.visibleText.encodeToByteArray().size) return false
    return source.word("kind") == "item" && previous.source.word("kind") == "item" &&
        listOf("provider", "thread", "turn", "item", "itemKind").all { source[it] == previous.source[it] }
}

// Keep original page addresses while rendering contiguous windows of one provider item.
internal class ReviewReading(pages: List<ReviewPage>) {
    private data class Window(val page: String, val block: ReviewBlock, val offset: Int)
    private val windows = mutableListOf<Window>()
    val text = buildString {
        var previous: ReviewBlock? = null
        for (page in pages) for (block in page.blocks) {
            if (previous != null && !block.continues(previous)) append('\n')
            windows += Window(page.id, block, length)
            append(block.visibleText)
            previous = block
        }
    }

    fun ranges(start: Int, end: Int): List<ReviewRange> = windows.mapNotNull { (page, block, offset) ->
        val words = block.visibleText
        val first = (minOf(start, end) - offset).coerceIn(0, words.length)
        val last = (maxOf(start, end) - offset).coerceIn(0, words.length)
        if (first == last) return@mapNotNull null
        val graphemes = BreakIterator.getCharacterInstance().apply { setText(words) }
        val from = if (graphemes.isBoundary(first)) first else graphemes.preceding(first)
        val to = if (graphemes.isBoundary(last)) last else graphemes.following(last)
        ReviewRange(page, block.id, block.startByte + words.substring(0, from).encodeToByteArray().size,
            block.startByte + words.substring(0, to).encodeToByteArray().size)
    }
}
