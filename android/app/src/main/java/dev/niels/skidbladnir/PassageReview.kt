package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

/**
 * The displayed text of one conversation window. Offsets are utf-16 in [text]; each block's bytes are
 * the utf-8 of its unwrapped item from [ReviewBlock.startByte]. Conversion happens only here, at the layout edge.
 */
internal class Reading(val blocks: List<ReviewBlock>) {
    data class Window(val block: ReviewBlock, val start: Int) {
        val end get() = start + block.visibleText.length
    }
    val windows = mutableListOf<Window>()
    val text = buildString {
        var previous: ReviewBlock? = null
        for (block in blocks) {
            if (previous != null) append(if (block.continues(previous)) "" else "\n\n")
            windows += Window(block, length)
            append(block.visibleText)
            previous = block
        }
    }

    private fun ReviewBlock.continues(previous: ReviewBlock) = startByte > 0 &&
        startByte == previous.startByte + previous.visibleText.encodeToByteArray().size &&
        listOf("kind", "provider", "account", "thread", "projection", "turn", "item", "itemKind").all { source[it] == previous.source[it] }

    /** The anchors a utf-16 selection covers, snapped outward to grapheme boundaries; null if any part is unfinished. */
    fun anchors(start: Int, end: Int): List<ReviewAnchor>? = windows.mapNotNull { w ->
        val words = w.block.visibleText
        val from = (minOf(start, end) - w.start).coerceIn(0, words.length)
        val to = (maxOf(start, end) - w.start).coerceIn(0, words.length)
        if (from == to) return@mapNotNull null
        if (!w.block.sealed || w.block.source.word("kind") != "item") return null
        val first = snapToGrapheme(words, from, forward = false)
        val last = snapToGrapheme(words, to, forward = true)
        val excerpt = words.substring(first, last)
        val startByte = w.block.startByte + words.substring(0, first).encodeToByteArray().size
        ReviewAnchor(w.block.source, startByte, startByte + excerpt.encodeToByteArray().size, text = excerpt)
    }

    /**
     * Sent messages' citation numbers `[n]` at the host's exact marker offsets, each mapped to its bound
     * citation. A marker is a utf-8 offset into the item's payload; one whose label is absent here stays plain.
     */
    fun markers(bindings: Map<ReviewBindingItem, ReviewBinding>): List<Pair<IntRange, ReviewCitation>> = windows.flatMap { w ->
        val binding = bindings[w.block.item() ?: return@flatMap emptyList()] ?: return@flatMap emptyList()
        if (binding.markers.size != binding.citations.size) return@flatMap emptyList()
        val bytes = w.block.visibleText.encodeToByteArray()
        binding.markers.zip(binding.citations).mapIndexedNotNull { index, (marker, citation) ->
            val label = "[${index + 1}]".encodeToByteArray()
            val from = marker - w.block.startByte
            if (from < 0 || from + label.size > bytes.size || !bytes.copyOfRange(from, from + label.size).contentEquals(label)) return@mapIndexedNotNull null
            val at = w.start + bytes.decodeToString(0, from).length
            (at until at + label.size) to citation
        }
    }

    /** The utf-16 ranges of exactly these parts, or null when any part is absent from this window. */
    fun locate(parts: List<ReviewAnchor>): List<IntRange>? = parts.map { part ->
        windows.firstNotNullOfOrNull { w ->
            val bytes = w.block.visibleText.encodeToByteArray()
            val from = part.startByte - w.block.startByte
            val to = part.endByte - w.block.startByte
            if (w.block.source != part.source || from < 0 || to > bytes.size) null
            else w.start + bytes.decodeToString(0, from).length until w.start + bytes.decodeToString(0, to).length
        } ?: return null
    }.takeIf { it.isNotEmpty() }
}

internal fun ReviewBlock.item(): ReviewBindingItem? {
    val turn = source.word("turn") ?: return null
    val item = source.word("item") ?: return null
    return ReviewBindingItem(turn, item).takeIf { sealed && source.word("kind") == "item" && source.word("itemKind").orEmpty().contains("user", ignoreCase = true) }
}

/** Where a jump came from: the window, follow setting and whatever caller state the screen hands in. */
internal data class Reveal(val window: ConversationPage?, val follow: Boolean, val caller: Any?)

/**
 * One viewer's reading of one managed conversation, with its local shelf of sealed citations.
 * The controller keeps one per session lifetime until the process ends, so the shelf survives child visits.
 */
internal class ConversationReader(private val api: ReviewGateway, val pane: PaneRef) {
    var latest by mutableStateOf<ConversationPage?>(null)
        private set
    var window by mutableStateOf<ConversationPage?>(null)
        private set
    var follow by mutableStateOf(true)
        private set
    var highlight by mutableStateOf<List<ReviewAnchor>?>(null)
        private set
    var reveal by mutableStateOf<Reveal?>(null)
        private set
    var shelf by mutableStateOf(emptyList<ReviewCitation>())
        private set
    var row by mutableStateOf<Int?>(null)
    var notice by mutableStateOf<String?>(null)
    var bindings by mutableStateOf(emptyMap<ReviewBindingItem, ReviewBinding>())
        private set
    var scrollPosition = 0
    var composer = Composer.Main
    val reading get() = Reading(window?.blocks.orEmpty())

    private fun request(scope: ReviewConversation? = latest?.conversation, build: kotlinx.serialization.json.JsonObjectBuilder.() -> Unit) = buildJsonObject {
        put("target", pane.wire()); put("kind", "conversation")
        scope?.let { put("conversation", productJson.encodeToJsonElement(it)) }
        build()
    }

    private suspend fun read(body: JsonObject): ConversationPage = try {
        api.read(pane.lifetime.machine, "POST", listOf("review-pages"), body)
    } catch (e: ReviewCallFailure) {
        notice = when (e.wireCode) {
            "ReviewPositionUnavailable" -> "original position unavailable"
            "PassageProtocolMismatch", "PassageWorkerMismatch", "ManagedViewIncompatible", "ReviewWindowExpired", "ReviewSourceBusy" -> e.message
            else -> "source offline"
        }
        throw e
    }

    suspend fun poll() {
        val page = read(request { put("latest", true); latest?.revision?.let { put("since", it) } })
        if (page.unchanged && latest != null) return
        latest = page
        if (follow && reveal == null) window = page
        if (notice == "source offline") notice = null
    }

    /** Resolve sent messages in view to their citations; an unbound send stays plain until observed. */
    suspend fun bind() {
        val conversation = latest?.conversation ?: return
        val wanted = window?.blocks.orEmpty().mapNotNull { it.item() }.filter { it !in bindings }.distinct().take(16)
        if (wanted.isEmpty()) return
        suspend fun fetch(machine: MachineHandle, actions: List<String> = emptyList()) =
            api.read<ReviewBindingResponse>(machine, "POST", listOf("review-bindings"), buildJsonObject {
                put("provider", conversation.provider); put("account", conversation.account); put("thread", conversation.thread)
                put("items", productJson.encodeToJsonElement(wanted))
                if (actions.isNotEmpty()) put("actions", productJson.encodeToJsonElement(actions))
            })
        val observed = fetch(pane.lifetime.machine)
        val responses = mutableListOf(observed)
        for ((host, asides) in observed.asides.groupBy { it.home.machine }) {
            for (aside in asides) {
                val action = aside.receipt.actionId
                api.request(host, "PUT", listOf("reviews", aside.home.reviewHandle, "asides", aside.asideId, "turns", action, "receipt"),
                    productJson.encodeToJsonElement(aside.receipt) as JsonObject)
            }
            responses += fetch(host, asides.map { it.receipt.actionId }.distinct())
        }
        val conflicts = responses.flatMap { it.conflicts }.toSet()
        val verified = responses.flatMap { it.bindings }.groupBy { ReviewBindingItem(it.turn, it.item) }
            .mapNotNull { (key, values) -> values.distinct().singleOrNull()?.takeIf { key !in conflicts }?.let { key to it } }
        bindings = (bindings - conflicts) + verified
    }

    /** Reading away from the live end stops following; returning to it resumes. */
    fun keepFollowing(on: Boolean) {
        if (reveal != null || on == follow || on && window !== latest && window?.newerCursor != null) return
        follow = on
        if (on) window = latest
    }

    suspend fun older() = window?.olderCursor?.let { page(it) }
    suspend fun newer() {
        val cursor = window?.newerCursor
        if (cursor == null) { follow = reveal == null; if (follow) window = latest; return }
        page(cursor)
    }

    private suspend fun page(cursor: String) {
        follow = false
        window = read(request { put("cursor", cursor) })
    }

    // A seek returns within a second; "finding" hands back a continuation for the next bounded step.
    private suspend fun seek(seek: ReviewSeek, conversation: ReviewConversation? = latest?.conversation): ConversationPage {
        var step = seek
        try {
            while (true) {
                val page = read(request(conversation) { put("seek", productJson.encodeToJsonElement(step)) })
                if (page.seekState != "finding") return page
                notice = "finding original…"
                step = step.copy(continuation = page.continuation ?: throw ReviewCallFailure(null, "original position unavailable"))
            }
        } catch (cancelled: CancellationException) {
            step.continuation?.let { token ->
                withContext(NonCancellable) {
                    withTimeoutOrNull(500) {
                        try {
                            read(request(conversation) { put("seek", productJson.encodeToJsonElement(ReviewSeek(emptyList(), continuation = token, cancel = true))) })
                        } catch (_: ReviewCallFailure) { Unit }
                    }
                }
            }
            throw cancelled
        }
    }

    /** Seal a touch or drag selection from finished replies into a shelf row. The clipboard is untouched. */
    suspend fun save(start: Int, end: Int, replace: String? = null): ReviewCitation? {
        val parts = reading.anchors(start, end)
        if (parts == null) { notice = "wait for the reply to finish"; return null }
        if (parts.isEmpty()) return null
        if (parts.sumOf { it.endByte - it.startByte } + parts.size - 1 > REVIEW_PAYLOAD_BYTES) {
            notice = "select a shorter passage"
            return null
        }
        notice = "saving passage…"
        val citation = seek(ReviewSeek(parts, seal = true)).citation
        if (citation == null) { notice = "original position unavailable"; return null }
        val index = shelf.indexOfFirst { it.id == replace }
        if (index >= 0) {
            shelf = shelf.mapIndexed { i, old -> if (i == index) citation else old }
            row = index
        } else {
            shelf = shelf + citation
            row = shelf.lastIndex
        }
        notice = null
        return citation
    }

    fun remove(index: Int) {
        shelf = shelf.filterIndexed { i, _ -> i != index }
        row = row?.let { if (shelf.isEmpty()) null else minOf(it, shelf.lastIndex) }
    }

    /** Light up the exact original on this viewer only. [caller] comes back from [back]. */
    suspend fun jump(citation: ReviewCitation, caller: Any?) {
        val source = citation.parts.firstOrNull()?.source ?: throw ReviewCallFailure(410, "original position unavailable", "ReviewPositionUnavailable")
        val scope = ReviewConversation(source.word("provider") ?: "", source.word("account") ?: "", source.word("thread") ?: "")
        notice = "finding original…"
        val page = seek(ReviewSeek(citation.parts), scope)
        if (Reading(page.blocks).locate(citation.parts) == null) throw ReviewCallFailure(410, "original position unavailable", "ReviewPositionUnavailable")
        if (reveal == null) reveal = Reveal(window, follow, caller)
        window = page
        follow = false
        highlight = citation.parts
        notice = null
    }

    fun back(): Any? {
        val returning = reveal ?: return null
        reveal = null
        highlight = null
        follow = returning.follow
        window = if (returning.follow) latest else returning.window
        return returning.caller
    }
}
