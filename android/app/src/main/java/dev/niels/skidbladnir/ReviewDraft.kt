package dev.niels.skidbladnir

import android.content.Context
import android.util.AtomicFile
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import java.io.File
import java.io.IOException
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

@Serializable internal data class DraftSegment(val text: String? = null, val reference: PassageMark? = null)
@Serializable internal data class ReviewDraft(
    val revision: Long = 1,
    val segments: List<DraftSegment> = emptyList(),
    val anchor: Int = 0,
    val focus: Int = 0,
) {
    val text get() = segments.joinToString("") { it.text ?: "\uFFFC" }
    val selection get() = TextRange(anchor, focus)
    fun literal() = segments.joinToString("") { it.text ?: requireNotNull(it.reference).renderText() }

    private fun slice(start: Int, end: Int): List<DraftSegment> = buildList {
        var offset = 0
        for (segment in segments) {
            val length = segment.text?.length ?: 1
            val from = (start - offset).coerceIn(0, length)
            val to = (end - offset).coerceIn(0, length)
            if (from < to) add(if (segment.text == null) segment else DraftSegment(text = segment.text.substring(from, to)))
            offset += length
        }
    }

    private fun replace(start: Int, end: Int, insert: List<DraftSegment>, next: TextRange): ReviewDraft {
        val joined = mutableListOf<DraftSegment>()
        for (part in slice(0, start) + insert + slice(end, text.length)) {
            val last = joined.lastOrNull()?.text
            if (part.text == "") continue
            if (last != null && part.text != null) joined[joined.lastIndex] = DraftSegment(last + part.text)
            else joined += part
        }
        return copy(revision = revision + 1, segments = joined, anchor = next.start, focus = next.end)
    }

    fun edit(value: TextFieldValue): ReviewDraft {
        val before = text
        if (before == value.text) return copy(anchor = value.selection.start, focus = value.selection.end)
        // IMEs report the new text and caret. Bound the common suffix by the
        // new caret so deleting one of two adjacent references keeps the right one.
        var oldEnd = before.length
        var newEnd = value.text.length
        while (newEnd > value.selection.max && oldEnd > 0 && before[oldEnd - 1] == value.text[newEnd - 1]) {
            oldEnd--
            newEnd--
        }
        var start = 0
        while (start < minOf(oldEnd, newEnd) && before[start] == value.text[start]) start++
        return replace(start, oldEnd, listOf(DraftSegment(text = value.text.substring(start, newEnd))), value.selection)
    }

    fun replaceChip(at: Int, mark: PassageMark): ReviewDraft {
        val original = slice(at, at + 1).singleOrNull()?.reference
        require(original?.id == mark.id)
        return replace(at, at + 1, listOf(DraftSegment(reference = mark)), selection)
    }

    fun insert(marks: List<PassageMark>): ReviewDraft {
        val at = selection.min + marks.size
        return replace(selection.min, selection.max, marks.map { DraftSegment(reference = it) }, TextRange(at))
    }
}

private val deliveryBindingFields = setOf("target", "mode", "observedRoot", "editorRevision")

@Serializable internal data class PhoneDelivery(val id: String, val request: JsonObject,
    val requestDigest: String, val destination: MachineHandle, val name: String,
    val draftRevision: Long? = null, val inputDigest: String? = null, val receipt: ReviewReceipt? = null, val discarded: Boolean = false,
    val payloadDigest: String? = null) {
    fun confirm(frozen: ReviewDelivery): PhoneDelivery {
        if (id != frozen.id || draftRevision != frozen.draftRevision || deliveryBindingFields.any { request[it] != frozen.input[it] }) {
            throw ReviewCallFailure(null, "reservation differs from the private send")
        }
        if (inputDigest == frozen.digest) return this
        require(inputDigest == null) { "reservation digest changed" }
        return pinned(frozen.digest)
    }

    // Once the home owns the input, keep the request fields used to verify its binding.
    fun pinned(digest: String) = copy(inputDigest = digest, request = JsonObject(request.filterKeys(deliveryBindingFields::contains)))
}

// A saved private draft can retain quoted revisions. Only its literal belongs at home.
internal fun PhoneDelivery.reservation(): JsonObject {
    val saved = request["draft"] ?: return request
    val draft = productJson.decodeFromJsonElement<ReviewDraft>(saved)
    val payload = draft.literal()
    if (payloadDigest != null && reviewDigest(payload) != payloadDigest) throw IOException("frozen draft changed")
    return JsonObject(request - "draft" + ("literal" to buildJsonObject {
        put("revision", draft.revision); put("payload", payload)
    }))
}

@Serializable internal data class LocalAside(val id: String, val action: String, val mark: PassageMark,
    val request: JsonObject, val execution: MachineHandle, val questionRevision: Long? = null,
    val homeReserved: Boolean = false, val payloadDigest: String? = null, val previous: String? = null)

@Serializable internal data class QuestionCaret(val anchor: Int, val focus: Int = anchor) {
    val range get() = TextRange(anchor, focus)
}

@Serializable internal data class ReviewNotebook(val session: SessionLifetime, val draft: ReviewDraft = ReviewDraft(),
    val deliveries: List<PhoneDelivery> = emptyList(), val aside: LocalAside? = null,
    val editingMark: PassageMark? = null, val editingNote: String? = null, val question: String = "", val questionRevision: Long = 0,
    val questionAction: String = aside?.takeIf { it.questionRevision == questionRevision }?.action.orEmpty(),
    val questionCaret: QuestionCaret = QuestionCaret(question.length), val submittedCaret: QuestionCaret? = null)

internal class ReviewDraftFile(context: Context, private val home: SessionLifetime) {
    private val file = AtomicFile(File(context.noBackupFilesDir, "review-${home.reviewHandle}.json"))
    fun read(): ReviewNotebook {
        val bytes = try { file.openRead().use { it.readBytes() } } catch (error: java.io.FileNotFoundException) {
            if (file.baseFile.exists()) throw error
            return ReviewNotebook(home)
        }
        return productJson.decodeFromString<ReviewNotebook>(bytes.decodeToString(throwOnInvalidSequence = true)).let { book ->
            require(book.session == home) { "private review identity differs" }
            book.copy(deliveries = book.deliveries.map { action -> action.inputDigest?.let(action::pinned) ?: action })
        }
    }

    fun save(book: ReviewNotebook) = file.writeAtomically(productJson.encodeToString(book).encodeToByteArray())
}
