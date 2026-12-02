package dev.niels.skidbladnir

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
internal fun Modifier.passageKeys(send: (() -> Unit)?, queue: (() -> Unit)?, escape: () -> Unit): Modifier =
    onPreviewKeyEvent { event ->
        if (event.nativeKeyEvent.flags and android.view.KeyEvent.FLAG_SOFT_KEYBOARD != 0) return@onPreviewKeyEvent false
        val action: (() -> Unit)? = when {
            event.key == Key.Escape -> escape
            event.key == Key.Enter && !event.isShiftPressed && !event.isAltPressed -> send
            event.key == Key.Tab && !event.isShiftPressed -> queue
            else -> null
        }
        if (action == null) false else {
            if (event.type == KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount == 0) action()
            true
        }
    }

/** Shows each citation placeholder as its message-order number `[n]`, one atomic, tappable unit. */
internal class ChipDisplay(segments: List<ReviewSegment>) : VisualTransformation {
    val citations = mutableMapOf<Int, Pair<Int, ReviewCitation>>()
    init {
        var at = 0
        var number = 0
        for (segment in segments) {
            segment.citation?.let { citations[at] = ++number to it }
            at += segment.text?.length ?: 1
        }
    }

    override fun filter(text: AnnotatedString): TransformedText {
        val starts = IntArray(text.length + 1)
        val display = buildAnnotatedString {
            text.forEachIndexed { index, char ->
                starts[index] = length
                val chip = citations[index]
                if (chip == null) append(char)
                else withAnnotation("citation", index.toString()) {
                    withStyle(SpanStyle(color = Ink, background = Gold)) { append("[${chip.first}]") }
                }
            }
            starts[text.length] = length
        }
        return TransformedText(display, object : OffsetMapping {
            override fun originalToTransformed(offset: Int) = starts[offset.coerceIn(0, text.length)]
            override fun transformedToOriginal(offset: Int): Int {
                val found = starts.binarySearch(offset)
                return if (found >= 0) found else -found - 2
            }
        })
    }
}

/** A full-width segment editor. Tapping a chip jumps to its original; the caret stays where it was. */
@Composable internal fun SegmentField(field: DraftField, label: String, onChange: (TextFieldValue) -> Unit,
    onCitation: (ReviewCitation) -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true) {
    val display = remember(field.segments) { ChipDisplay(field.segments) }
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    Column {
        Text(label, color = Muted, style = MaterialTheme.typography.labelMedium)
        BasicTextField(field.value, onChange, modifier.fillMaxWidth().heightIn(min = 72.dp, max = 240.dp)
            .background(DeepSurface).padding(8.dp)
            .pointerInput(display) {
                awaitEachGesture {
                    val down = awaitFirstDown(false, PointerEventPass.Initial)
                    val measured = layout ?: return@awaitEachGesture
                    val caret = measured.getOffsetForPosition(down.position)
                    val text = measured.layoutInput.text
                    val glyph = listOf(caret, caret - 1).firstOrNull { it in text.indices && measured.getBoundingBox(it).contains(down.position) }
                        ?: return@awaitEachGesture
                    val mapped = text.getStringAnnotations("citation", glyph, glyph + 1).singleOrNull()?.item?.toIntOrNull()
                        ?: return@awaitEachGesture
                    val citation = display.citations[mapped]?.second ?: return@awaitEachGesture
                    down.consume()
                    do {
                        val contact = awaitPointerEvent(PointerEventPass.Initial).changes.firstOrNull { it.id == down.id } ?: return@awaitEachGesture
                        if ((contact.position - down.position).getDistance() > viewConfiguration.touchSlop) return@awaitEachGesture
                        contact.consume()
                    } while (contact.pressed)
                    onCitation(citation)
                }
            },
            enabled = enabled, textStyle = MaterialTheme.typography.bodyLarge.copy(color = Bone), visualTransformation = display,
            cursorBrush = SolidColor(Gold), onTextLayout = { layout = it })
    }
}

internal fun receiptLabel(receipt: ReviewReceipt, name: String) = when {
    receipt.state in setOf("accepted", "steered") && receipt.reason == "next_turn" && receipt.acceptedItem == null -> "sent as next turn · citation link pending"
    receipt.state in setOf("accepted", "steered") && receipt.acceptedItem == null -> "sent · citation link pending"
    else -> receipt.label(name)
}
