package dev.niels.skidbladnir

import android.content.ClipboardManager
import android.net.Uri
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.text.contextmenu.builder.item
import androidx.compose.foundation.text.contextmenu.data.TextContextMenuKeys
import androidx.compose.foundation.text.contextmenu.modifier.filterTextContextMenuComponents
import androidx.compose.foundation.text.contextmenu.modifier.appendTextContextMenuComponents
import androidx.compose.ui.semantics.pasteText
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.platform.LocalContext
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.*
import androidx.compose.ui.text.input.*
import androidx.compose.ui.unit.dp

/**
 * Hardware keys in a passage editor: enter sends, shift+enter inserts a newline, tab queues, escape returns
 * to the shelf. A software keyboard's return always inserts a newline, and letters always type.
 */
internal fun Modifier.passageKeys(send: (() -> Unit)?, queue: (() -> Unit)?, escape: () -> Unit, history: (() -> Unit)?): Modifier =
    onPreviewKeyEvent { event ->
        if (event.nativeKeyEvent.flags and android.view.KeyEvent.FLAG_SOFT_KEYBOARD != 0) return@onPreviewKeyEvent false
        val action: (() -> Unit)? = when {
            event.key == Key.Escape -> escape
            event.key == Key.R && event.isCtrlPressed && !event.isShiftPressed && !event.isAltPressed && !event.isMetaPressed -> history
            event.key == Key.Enter && !event.isShiftPressed && !event.isAltPressed && !event.isCtrlPressed && !event.isMetaPressed -> send
            event.key == Key.Tab && !event.isShiftPressed && !event.isAltPressed && !event.isCtrlPressed && !event.isMetaPressed -> queue
            else -> null
        }
        if (action == null) false else {
            if (event.type == KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount == 0) action()
            true
        }
    }

/** Shows each citation placeholder as its message-order number `[n]` and each code quote by its file and lines, atomic, tappable units. */
internal class ChipDisplay(segments: List<ReviewSegment>, threads: List<ReviewThreadReference>) : VisualTransformation {
    val citations = mutableMapOf<Int, Pair<Int, ReviewCitation>>()
    private val pulls = mutableMapOf<Int, PullRequestContext>()
    val quotes = mutableMapOf<Int, ReviewComment>()
    private val threadLinks = (if (threads.isEmpty()) emptyList() else threadReferenceLinks(segments.fieldText()))
        .filter { link -> threads.any { it.contextId == link.groupValues[1] } }
        .associateBy { it.range.first }
    init {
        var at = 0
        var number = 0
        for (segment in segments) {
            segment.citation?.let { citations[at] = ++number to it }; segment.pullRequest?.let { pulls[at] = it }
            segment.reviewComment?.let { quotes[at] = it }
            at += segment.text?.length ?: 1
        }
    }

    override fun filter(text: AnnotatedString): TransformedText {
        if (citations.isEmpty() && pulls.isEmpty() && quotes.isEmpty() && threadLinks.isEmpty()) return TransformedText(text, OffsetMapping.Identity)
        val starts = IntArray(text.length + 1)
        val originals = mutableListOf<Int>()
        val display = buildAnnotatedString {
            var index = 0
            while (index < text.length) {
                val chip = citations[index]
                val thread = threadLinks[index]?.takeIf { it.range.last < text.length }
                val end = thread?.let { it.range.last + 1 } ?: index + 1
                starts.fill(length, index, end)
                val before = length
                when {
                    chip != null -> withAnnotation("citation", index.toString()) {
                        withStyle(SpanStyle(color = Ink, background = Gold)) { append("[${chip.first}]") }
                    }
                    pulls[index] != null -> withStyle(SpanStyle(color = Ink, background = Gold)) { append("[#${pulls.getValue(index).number}]") }
                    quotes[index] != null -> withAnnotation("reviewComment", index.toString()) {
                        withStyle(SpanStyle(color = Ink, background = Gold)) { append("[${quotes.getValue(index).chip()}]") }
                    }
                    thread != null -> withStyle(SpanStyle(color = Gold)) { append(thread.value.substringBefore("](") + "]") }
                    else -> append(text[index])
                }
                repeat(length - before) { originals.add(index) }
                index = end
            }
            starts[text.length] = length
            originals.add(text.length)
        }
        return TransformedText(display, object : OffsetMapping {
            override fun originalToTransformed(offset: Int) = starts[offset.coerceIn(0, text.length)]
            override fun transformedToOriginal(offset: Int) = originals[offset.coerceIn(0, display.length)]
        })
    }
}

// Both Android IME commitText overloads and the platform paste command arrive as a
// completed replacement here. A composing update is still the keyboard's draft.
private fun committedPaste(before: TextFieldValue, after: TextFieldValue,
    referenceCandidate: (Int, Int) -> Boolean): Pair<TextRange, String>? {
    if (after.composition != null || before.text == after.text) return null
    val range = before.composition ?: before.selection
    val size = after.text.length - before.text.length + range.length
    if (size < 2 || size < 32768 / 3 && after.text.length <= PROMPT_CHARS && !referenceCandidate(range.min, size)) return null
    val end = range.min + size
    if (!after.selection.collapsed || end !in 0..after.text.length || after.selection.end != end ||
        !after.text.regionMatches(0, before.text, 0, range.min) ||
        !after.text.regionMatches(end, before.text, range.max, before.text.length - range.max)) return null
    val text = after.text.substring(range.min, end)
    if (text.codePointCount(0, text.length) < 2) return null
    return range to text
}

/** A full-width segment editor. Tapping a chip jumps to its original; the caret stays where it was. */
@OptIn(ExperimentalFoundationApi::class)
@Composable internal fun SegmentField(field: DraftField, label: String, onChange: (TextFieldValue) -> Unit,
    onCitation: (ReviewCitation) -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true, readOnly: Boolean = false,
    onReviewComment: (ReviewComment) -> Unit = {},
    threadReferences: List<ReviewThreadReference> = emptyList(), compact: Boolean = false,
    onPasteReference: ((TextRange, ComposerFragment) -> Unit)? = null,
    onPasteFiles: ((List<Uri>) -> Unit)? = null,
    onPaste: ((TextFieldValue, TextRange, String) -> Boolean)? = null) {
    val clipboard = LocalContext.current.getSystemService(ClipboardManager::class.java)
    fun clipboardText() = clipboard.primaryClip?.explicitComposerText()
    fun pasteReference(range: TextRange, text: String): Boolean {
        val accept = onPasteReference ?: return false
        val clip = clipboard.primaryClip ?: return false
        if (clip.itemCount != 1 || clip.getItemAt(0).text?.toString() != text) return false
        val fragment = clip.composerFragment() ?: return false
        accept(range, fragment)
        return true
    }
    fun clipboardFiles(): List<Uri>? {
        if (onPasteFiles == null) return null
        val data = clipboard.primaryClip ?: return null
        return (0 until data.itemCount).map { index ->
            val item = data.getItemAt(index)
            item.uri?.takeIf { it.scheme == "content" && item.intent == null && item.text.isNullOrEmpty() } ?: return null
        }.takeIf { it.isNotEmpty() }
    }
    fun pasteFromClipboard(plain: Boolean): Boolean {
        if (!plain) clipboardFiles()?.let { onPasteFiles?.invoke(it); return true }
        val clip = clipboardText() ?: return true
        val value = field.value
        val range = value.selection
        if (!plain && (pasteReference(range, clip) || onPaste?.invoke(value, range, clip) == true)) return true
        onChange(TextFieldValue(value.text.replaceRange(range.min, range.max, clip), TextRange(range.min + clip.length)))
        return true
    }
    val pasteKeys = if (onPaste == null || !enabled) Modifier else Modifier.onPreviewKeyEvent { e ->
        if (e.key != Key.V || !e.isCtrlPressed || e.isAltPressed || e.isMetaPressed) return@onPreviewKeyEvent false
        e.type == KeyEventType.KeyDown && (e.nativeKeyEvent.repeatCount > 0 || pasteFromClipboard(e.isShiftPressed))
    }.semantics {
        pasteText { pasteFromClipboard(false) }
    }.filterTextContextMenuComponents { it.key != TextContextMenuKeys.PasteKey }.appendTextContextMenuComponents {
        if (clipboardFiles() != null) {
            item("skid-paste-files", "Paste files") { pasteFromClipboard(false); close() }
        } else if (clipboardText() != null) {
            val rich = onPasteReference != null && clipboard.primaryClip?.composerFragment() != null
            item("skid-paste", if (rich) "Paste with references" else "Paste") { pasteFromClipboard(false); close() }
            item("skid-paste-plain", "Paste as text") { pasteFromClipboard(true); close() }
        }
    }
    val clipActions = if (onPasteReference == null) Modifier else Modifier.composerClipboard(
        field, threadReferences, enabled, onChange)
    val display = remember(field.segments, threadReferences) { ChipDisplay(field.segments, threadReferences) }
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    Column {
        Text(label, color = Muted, style = MaterialTheme.typography.labelMedium)
        BasicTextField(field.value, { next ->
            val value = field.value
            val paste = if (onPaste == null) null else committedPaste(value, next) { start, size ->
                onPasteReference != null && (next.text.indexOf("skid://threads/", start) in start..(start + size - "skid://threads/".length) || matchesComposerEcho(next.text, start, size) ||
                    clipboard.primaryClipDescription?.hasMimeType("text/html") == true)
            }?.takeUnless { (range, text) ->
                // A small commit that continues composing text can be an ordinary prediction.
                value.composition != null && text.startsWith(value.text.substring(range.min, range.max)) &&
                    text.length < 32 * 1024 && text.encodeToByteArray().size < 32 * 1024 && clipboardText() != text
            }
            if (paste == null || !pasteReference(paste.first, paste.second) &&
                onPaste?.invoke(value, paste.first, paste.second) != true) onChange(next)
        }, modifier.then(pasteKeys).then(clipActions).fillMaxWidth().heightIn(
            min = if (compact) 48.dp else 72.dp, max = if (compact) 88.dp else 240.dp)
            .background(DeepSurface).padding(8.dp)
            .pointerInput(display) {
                awaitEachGesture {
                    val down = awaitFirstDown(false, PointerEventPass.Initial)
                    val measured = layout ?: return@awaitEachGesture
                    val caret = measured.getOffsetForPosition(down.position)
                    val text = measured.layoutInput.text
                    val glyph = listOf(caret, caret - 1).firstOrNull { it in text.indices && measured.getBoundingBox(it).contains(down.position) }
                        ?: return@awaitEachGesture
                    val chip = text.getStringAnnotations(glyph, glyph + 1).singleOrNull { it.tag == "citation" || it.tag == "reviewComment" }
                        ?: return@awaitEachGesture
                    val mapped = chip.item.toIntOrNull() ?: return@awaitEachGesture
                    val citation = display.citations[mapped]?.second
                    val quote = display.quotes[mapped]
                    if (citation == null && quote == null) return@awaitEachGesture
                    down.consume()
                    do {
                        val contact = awaitPointerEvent(PointerEventPass.Initial).changes.firstOrNull { it.id == down.id } ?: return@awaitEachGesture
                        if ((contact.position - down.position).getDistance() > viewConfiguration.touchSlop) return@awaitEachGesture
                        contact.consume()
                    } while (contact.pressed)
                    if (citation != null) onCitation(citation) else onReviewComment(requireNotNull(quote))
                }
            },
            enabled = enabled, readOnly = readOnly, textStyle = MaterialTheme.typography.bodyLarge.copy(color = Bone), visualTransformation = display,
            cursorBrush = SolidColor(Gold), onTextLayout = { layout = it })
    }
}

internal fun receiptLabel(receipt: ReviewReceipt, name: String) = when {
    receipt.state in setOf("accepted", "steered") && receipt.reason == "next_turn" && receipt.acceptedItem == null -> "sent as next turn · citation link pending"
    receipt.state in setOf("accepted", "steered") && receipt.acceptedItem == null -> "sent · citation link pending"
    else -> receipt.label(name)
}
