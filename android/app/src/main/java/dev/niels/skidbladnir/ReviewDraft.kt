package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import java.io.File
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

/** A citation occupies one placeholder character in a text field and moves, replaces and deletes as one unit. */
internal const val CHIP = '￼'

internal fun List<ReviewSegment>.fieldText() = joinToString("") { it.text ?: CHIP.toString() }

/** Server editor units: graphemes of text, one per citation. */
private fun List<ReviewSegment>.units(): List<Any> = flatMap { s -> s.text?.let(::graphemes) ?: listOf(s.citation!!) }

private fun List<Any>.joined(): List<ReviewSegment> = buildList {
    for (unit in this@joined) {
        val last = lastOrNull()?.text
        if (unit is String && last != null) set(lastIndex, ReviewSegment(text = last + unit))
        else add(if (unit is String) ReviewSegment(text = unit) else ReviewSegment(citation = unit as ReviewCitation))
    }
}

private fun sameUnit(a: Any, b: Any) = if (a is ReviewCitation && b is ReviewCitation) a.id == b.id else a == b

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

private fun List<ReviewSegment>.slice(start: Int, end: Int): List<ReviewSegment> = buildList {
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
    (slice(0, start) + insert + slice(end, fieldText().length)).filter { it.text != "" }.flatMap { it.text?.let(::graphemes) ?: listOf(it.citation!!) }.joined()

/** One replacement that turns [base] into [local], in server units, or null when they agree. */
private data class UnitDiff(val start: Int, val end: Int, val insert: List<ReviewSegment>)
private fun diff(base: List<ReviewSegment>, local: List<ReviewSegment>): UnitDiff? {
    val a = base.units()
    val b = local.units()
    var prefix = 0
    while (prefix < minOf(a.size, b.size) && sameUnit(a[prefix], b[prefix])) prefix++
    var suffix = 0
    while (suffix < minOf(a.size, b.size) - prefix && sameUnit(a[a.size - 1 - suffix], b[b.size - 1 - suffix])) suffix++
    if (prefix == a.size && prefix == b.size) return null
    return UnitDiff(prefix, a.size - suffix, b.subList(prefix, b.size - suffix).joined())
}

@Serializable internal data class LocalText(val segments: List<ReviewSegment> = emptyList(), val anchor: Int = 0, val focus: Int = 0)
@Serializable internal data class PendingEdit(val id: String, val request: ReviewEditorEdit)
@Serializable internal data class LostWords(val baseRevision: Long, val segments: List<ReviewSegment>)
@Serializable internal data class PendingSend(val id: String, val request: JsonObject)

/** The private journal: everything this device has not seen acknowledged, in one atomic file per session. */
@Serializable internal data class DraftJournal(
    val epoch: String? = null,
    val target: JsonObject? = null, // the actor that owned [base], so a revived draft can flush before its first read
    val base: ReviewEditor? = null,
    val main: LocalText = LocalText(),
    val edit: PendingEdit? = null,
    val lost: List<LostWords> = emptyList(),
    val note: LocalText = LocalText(),
    val child: ChildDraft? = null,
    val mainSend: PendingSend? = null,
    val noteSend: PendingSend? = null,
)

/** One editable field over segments. Compose reads [value]; the IME's composition stays with the IME. */
internal class DraftField(text: LocalText) {
    var segments by mutableStateOf(text.segments)
    var selection by mutableStateOf(TextRange(text.anchor, text.focus))
    var composition by mutableStateOf<TextRange?>(null)
    val value get() = TextFieldValue(segments.fieldText(), selection, composition)
    fun saved() = LocalText(segments, selection.start, selection.end)

    fun edit(next: TextFieldValue) {
        val before = segments.fieldText()
        composition = next.composition
        val typed = next.text
        if (before != typed) {
            // IMEs report the new text and caret. Bound the common suffix by the new caret so
            // deleting one of two adjacent citations keeps the right one.
            var oldEnd = before.length
            var newEnd = typed.length
            while (newEnd > next.selection.max && oldEnd > 0 && before[oldEnd - 1] == typed[newEnd - 1]) { oldEnd--; newEnd-- }
            var start = 0
            while (start < minOf(oldEnd, newEnd) && before[start] == typed[start]) start++
            val inserted = typed.substring(start, newEnd).replace(CHIP.toString(), "")
            segments = segments.replaced(start, oldEnd, listOf(ReviewSegment(text = inserted)))
        }
        val length = segments.fieldText().length
        selection = TextRange(next.selection.start.coerceIn(0, length), next.selection.end.coerceIn(0, length))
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
}

/**
 * This device's view of one managed session's shared main draft and its private note.
 * The worker owns the main draft; edits travel one at a time as compare-and-set replacements.
 */
internal class SessionDrafts(private val api: ReviewGateway, val pane: PaneRef, private val file: File) {
    private val store = PrivateFile(file)
    private var journal = store.read()?.let { productJson.decodeFromString<DraftJournal>(it.decodeToString(throwOnInvalidSequence = true)) } ?: DraftJournal()
    val main = DraftField(journal.main)
    val note = DraftField(journal.note)
    var lost by mutableStateOf(journal.lost)
        private set
    var page by mutableStateOf<ConversationPage?>(null)
        private set
    var childDraft by mutableStateOf(journal.child)
        private set
    val base get() = journal.base
    val mainPending get() = journal.mainSend != null
    val notePending get() = journal.noteSend != null
    private var flushing = false

    private fun persist(change: DraftJournal.() -> DraftJournal = { this }) {
        val next = journal.change().copy(main = main.saved(), note = note.saved(), lost = lost, child = childDraft)
        store.write(productJson.encodeToString(next).encodeToByteArray())
        journal = next
    }

    private fun preserve(revision: Long, oldBase: List<ReviewSegment>) {
        val words = diff(oldBase, main.segments)?.insert.orEmpty()
        if (words.isNotEmpty()) lost = lost + LostWords(revision, words)
    }

    /** Adopt a newer editor from a conversation read unless local words still await acknowledgement. */
    fun observe(next: ConversationPage) {
        page = next
        val editor = next.editor ?: return
        val old = journal.base
        if (journal.edit != null || flushing) return
        if (old == null || journal.epoch != next.epoch || old.id != editor.id) {
            if (old != null) preserve(old.revision, old.segments)
            main.reset(editor.segments)
            persist { copy(epoch = next.epoch, target = next.target, base = editor) }
            return
        }
        if (editor.revision <= old.revision && editor.pending == old.pending) return
        if (diff(old.segments, main.segments) == null) {
            main.reset(editor.segments)
        } else if (old.pending != null && editor.pending == null) {
            // Settlement cleared only the accepted text; the words typed meanwhile are offered back.
            preserve(old.revision, old.segments)
            main.reset(editor.segments)
        } else return // a later flush meets the newer revision as a conflict and preserves the words
        persist { copy(base = editor) }
    }

    fun editMain(value: TextFieldValue) { main.edit(value); persist() }
    fun editNote(value: TextFieldValue) { note.edit(value); persist() }
    fun quoteMain(citation: ReviewCitation) { main.insert(listOf(ReviewSegment(citation = citation))); persist() }
    fun quoteNote(citation: ReviewCitation) { note.insert(listOf(ReviewSegment(citation = citation))); persist() }
    fun reapply(index: Int) { main.insert(lost[index].segments); lost = lost.filterIndexed { i, _ -> i != index }; persist() }
    fun discardLost(index: Int) { lost = lost.filterIndexed { i, _ -> i != index }; persist() }
    fun saveChild(child: ChildDraft?) { childDraft = child; persist() }

    /**
     * Send local words in order, one edit in flight. An uncertain edit retries under its original id;
     * an active composition stays with the input method until it commits.
     */
    suspend fun flush(expected: List<ReviewSegment>? = null) {
        if (flushing) return
        flushing = true
        try {
            while (true) {
                if (expected != null && main.segments != expected) return
                val pending = journal.edit ?: run {
                    if (main.composition != null) return
                    val base = journal.base ?: return
                    if (base.pending != null) return // a frozen send keeps newly typed words local
                    val change = diff(base.segments, main.segments) ?: return
                    val target = journal.target ?: return
                    val caret = main.segments.unitAt(main.selection.end)
                    PendingEdit(reviewId(), ReviewEditorEdit(target, requireNotNull(journal.epoch), base.id, base.revision,
                        change.start, change.end, caret, change.insert)).also { persist { copy(edit = it) } }
                }
                val origin = pending.request.target
                val active = page?.target ?: origin
                val stable = listOf("session", "paneId", "profile", "account", "thread").all { active[it] == origin[it] } &&
                    active.objectAt("foreground")?.word("provider") == origin.objectAt("foreground")?.word("provider")
                val old = requireNotNull(journal.base)
                if (!stable) {
                    val editor = page?.editor ?: return
                    preserve(old.revision, old.segments)
                    main.reset(editor.segments)
                    persist { copy(base = editor, target = active, epoch = page?.epoch, edit = null) }
                    return
                }
                // Only the live routing identity changes after a restart. The
                // original worker edit id, epoch, range and body remain frozen.
                val request = pending.request.copy(target = active)
                val result = api.read<ReviewEditorResult>(pane.lifetime.machine, "PUT",
                    listOf("sessions", pane.lifetime.tmuxId, "managed", "editor", pending.id),
                    productJson.encodeToJsonElement(request) as JsonObject, conflictBody = true)
                when (result.state) {
                    "applied" -> {
                        val units = old.segments.units()
                        val applied = (units.take(request.start) + request.segments.units() + units.drop(request.end)).joined()
                        if (result.editor.segments != applied) {
                            // A durable receipt may be returned alongside a
                            // newer draft. Offer only words typed after this edit.
                            preserve(result.appliedRevision ?: old.revision, applied)
                            main.reset(result.editor.segments)
                        }
                        persist { copy(base = result.editor, target = active, epoch = page?.epoch ?: epoch, edit = null) }
                    }
                    "conflict" -> {
                        preserve(pending.request.expectedRevision, old.segments)
                        main.reset(result.editor.segments)
                        persist { copy(base = result.editor, target = active, epoch = page?.epoch ?: epoch, edit = null) }
                        return
                    }
                    "pending" -> return
                    else -> throw ReviewCallFailure(null, "edit acknowledgement is invalid")
                }
            }
        } finally { flushing = false }
    }

    private suspend fun deliver(send: PendingSend, submit: Boolean): ReviewReceipt {
        val delivery = try {
            api.read<ReviewDelivery>(pane.lifetime.machine, if (submit) "PUT" else "GET",
                listOf("reviews", pane.lifetime.reviewHandle, "deliveries", send.id), if (submit) send.request else null)
        } catch (failure: ReviewCallFailure) {
            if (!submit && failure.missing) throw ReviewCallFailure(null, "no receipt · inspect the conversation before starting fresh")
            throw failure
        }
        return delivery.receipt ?: throw ReviewCallFailure(null, "awaiting receipt · check again")
    }

    private fun envelope(scope: String, mode: String) = buildJsonObject {
        val current = page ?: throw ReviewCallFailure(null, "conversation not loaded")
        if (mode !in current.modes) throw ReviewCallFailure(null, "this agent does not offer $mode now")
        put("session", productJson.encodeToJsonElement(pane.lifetime))
        put("target", current.target ?: throw ReviewCallFailure(null, "conversation not loaded"))
        put("scope", scope); put("mode", mode); put("epoch", current.epoch ?: throw ReviewCallFailure(null, "conversation not loaded"))
        current.currentRoot?.let { put("observedRoot", it) }
    }

    /** Finish composition, flush, await acknowledgement, then freeze the accepted revision as one message. */
    suspend fun sendMain(mode: String): ReviewReceipt {
        val retained = journal.mainSend
        val send = retained ?: run {
            val frozen = envelope("main", mode)
            val words = main.segments
            main.composition = null
            flush(words)
            val base = journal.base ?: throw ReviewCallFailure(null, "conversation not loaded")
            if (main.segments != words || envelope("main", mode) != frozen) throw ReviewCallFailure(null, "draft or turn changed · press send again")
            if (journal.edit != null || diff(base.segments, words) != null) throw ReviewCallFailure(null, "draft not yet saved · try again")
            if (base.segments.isEmpty()) throw ReviewCallFailure(null, "nothing to send")
            val body = JsonObject(frozen + ("editorRevision" to kotlinx.serialization.json.JsonPrimitive(base.revision)))
            PendingSend(reviewId(), body).also { persist { copy(mainSend = it) } }
        }
        val receipt = deliver(send, submit = retained == null)
        if (receipt.state in setOf("accepted", "steered", "queued", "refused")) persist { copy(mainSend = null) }
        return receipt
    }

    /** A note to this agent: its own segments, leaving the main draft intact. */
    suspend fun sendNote(mode: String): ReviewReceipt {
        val retained = journal.noteSend
        val send = retained ?: run {
            note.composition = null
            if (note.segments.isEmpty() || note.segments.fieldText().isBlank()) throw ReviewCallFailure(null, "nothing to send")
            checkReviewPayload(note.segments.joinToString("") { it.text ?: it.citation!!.text })
            val body = JsonObject(envelope("note", mode) + ("segments" to productJson.encodeToJsonElement(note.segments)))
            PendingSend(reviewId(), body).also { persist { copy(noteSend = it) } }
        }
        val receipt = deliver(send, submit = retained == null)
        if (receipt.state in setOf("accepted", "steered", "queued")) {
            val sent = productJson.decodeFromJsonElement<List<ReviewSegment>>(send.request.getValue("segments"))
            note.reset(diff(sent, note.segments)?.insert.orEmpty())
        }
        if (receipt.state in setOf("accepted", "steered", "queued", "refused")) persist { copy(noteSend = null) }
        return receipt
    }

    /** An unknown effect stays inspectable; abandoning it permits a fresh draft without replay. */
    fun abandon(scopeNote: Boolean) = persist { if (scopeNote) copy(noteSend = null) else copy(mainSend = null) }
}

/** Private drafts live under no-backup storage, one file per session lifetime. */
internal fun draftFile(directory: File, lifetime: SessionLifetime) = File(directory, "passages-${lifetime.reviewHandle}.json")
