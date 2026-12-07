package dev.niels.skidbladnir

import android.content.ClipData
import android.content.ClipboardManager
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.focusable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onKeyEvent
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.isShiftPressed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

// §2 of docs/managed-session-review-inputs.md: select whole lines in a read-only source, add a note, and carry
// the host-verified lines into a composer as one reviewComment segment. Capture reads; it never starts a turn.

/** The composer that receives added lines, as it stood when Add was pressed. */
internal data class CodeQuotePick(val target: JsonObject, val epoch: String, val note: Boolean, val draft: LocalText)

/**
 * One logical line of a shown block. [start] and [end] are utf-16 offsets into its visible text, [end] before the
 * newline; [byte] is the line's first byte in the original block. [point] is its source line where this window shows
 * the origin of the numbering. Rows that share a [file] are lines of one file. [plain] lines carry no patch marker.
 */
internal data class CodeRow(val block: Int, val start: Int, val end: Int, val byte: Int, val point: ReviewCodeLine?,
    val file: Int, val plain: Boolean, val selectable: Boolean)

private val hunkHeader = Regex("""^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@""")

/**
 * Mirrors Go's eachCodeRow. Inside a hunk a line is code by its marker and the hunk's remaining counts, so an added
 * `++ x` is never mistaken for a `+++` header. A file page that begins after the file's first byte has code but no
 * numbers, and a diff page has neither rule until its first hunk header; the host verifies whatever is chosen there.
 * Unless the window is [whole], its cut first line and an unfinished last line are not offered.
 */
internal fun codeRows(blocks: List<ReviewBlock>, moreAfter: Boolean, whole: Boolean = false): List<CodeRow> = buildList {
    var fileId = 0
    blocks.forEachIndexed { index, block ->
        val text = block.visibleText
        val native = block.source.word("kind") == "item"
        val blockEnd = block.startByte + text.encodeToByteArray().size
        val files = if (native) block.codeFiles else listOf(ReviewCodeFile(block.startByte, blockEnd,
            plainSide = if (block.source.word("kind") == "workspace-file") "file" else ""))
        var file: ReviewCodeFile? = null
        var numbered = false
        var old = 0
        var oldCount = 0
        var new = 0
        var newCount = 0
        var line = 0
        var byte = block.startByte
        var start = 0
        while (start < text.length) {
            val newline = text.indexOf('\n', start)
            val end = if (newline < 0) text.length else newline
            val content = text.substring(start, end)
            val at = files.firstOrNull { byte >= it.startByte && byte < it.endByte }
            if (at !== file) {
                file = at
                fileId++
                // A native patch that began before this window has no origin here. The host skips it too.
                numbered = at != null && (if (native) at.startByte >= block.startByte else block.startByte == 0)
                old = 0; oldCount = 0; new = 0; newCount = 0; line = 0
            }
            var point: ReviewCodeLine? = null
            var code = false
            if (at != null && at.plainSide.isNotEmpty()) {
                code = numbered || !native
                if (numbered) point = ReviewCodeLine(at.plainSide, ++line)
            } else if (at != null && (numbered || !native)) {
                val counts = hunkHeader.find(content)?.let { m -> (1..4).map { m.groupValues[it].ifEmpty { "1" }.toIntOrNull() } }
                when {
                    counts != null && null !in counts -> {
                        numbered = true
                        old = counts[0]!!; oldCount = counts[1]!!; new = counts[2]!!; newCount = counts[3]!!
                    }
                    !numbered -> code = content.isNotEmpty() && content[0] in " +-"
                    content.startsWith('-') && oldCount > 0 -> { code = true; point = ReviewCodeLine("old", old++); oldCount-- }
                    content.startsWith('+') && newCount > 0 -> { code = true; point = ReviewCodeLine("new", new++); newCount-- }
                    (content.isEmpty() || content.startsWith(' ')) && oldCount > 0 && newCount > 0 -> {
                        code = true
                        point = ReviewCodeLine("new", new++)
                        newCount--; old++; oldCount--
                    }
                    !content.startsWith("\\ ") -> { oldCount = 0; newCount = 0 }
                }
            }
            val cut = !whole && (start == 0 && block.startByte > 0 ||
                newline < 0 && (moreAfter && index == blocks.lastIndex || at != null && at.endByte > blockEnd))
            add(CodeRow(index, start, end, byte, point, fileId, at?.plainSide?.isNotEmpty() == true, code && !cut && block.codeIndex > 0))
            byte += content.encodeToByteArray().size + 1
            start = end + 1
        }
    }
}

/** Selected rows by index, [anchor] where the selection began. */
internal data class CodeSelection(val anchor: Int, val focus: Int) {
    val first get() = minOf(anchor, focus)
    val last get() = maxOf(anchor, focus)
}

/** A byte of the original utf-8 block, addressed by the block's one-based code index. */
@Serializable internal data class CodePoint(val block: Int, val byte: Int)

/** The wire `codeQuote`: inclusive endpoints at the first byte of the first and last selected lines. */
internal data class CodeQuote(val id: String, val revision: String, val comment: String, val start: CodePoint, val end: CodePoint) {
    fun wire() = buildJsonObject {
        put("id", id); put("revision", revision)
        put("start", productJson.encodeToJsonElement(start)); put("end", productJson.encodeToJsonElement(end))
        put("comment", comment)
    }

    /** The host's capture belongs to this request, its exact note and the revision the person was reading. */
    fun accepts(captured: ReviewComment?) = captured != null && captured.valid() && captured.id == id &&
        captured.revision == revision && captured.comment == comment
}

/** Both ends are code lines of one file. Hunk headers between them travel as the excerpt's own gap lines. */
private fun quotable(rows: List<CodeRow>, selection: CodeSelection): Boolean {
    val first = rows.getOrNull(selection.first) ?: return false
    val last = rows.getOrNull(selection.last) ?: return false
    return first.selectable && last.selectable && first.file == last.file
}

internal fun codeQuote(blocks: List<ReviewBlock>, rows: List<CodeRow>, selection: CodeSelection, revision: String?,
    comment: String): CodeQuote? {
    if (revision.isNullOrEmpty() || !quotable(rows, selection)) return null
    val block = blocks[rows[selection.first].block].codeIndex
    return CodeQuote(reviewId(), revision, comment, CodePoint(block, rows[selection.first].byte), CodePoint(block, rows[selection.last].byte))
}

/** The selection, the typed note and the one draft that would receive them. */
internal class CodeCapture(val selection: CodeSelection?, val onSelect: (CodeSelection?) -> Unit, val revision: String?,
    val note: String, val onNote: (String) -> Unit, val destination: String?, val adding: Boolean, val onAdd: () -> Unit)

private const val CODE_CHUNK = 48

/**
 * The shown lines of one page. The text is ordinary selectable text, copied exactly within a run of 48 lines. The
 * gutter selects whole lines: tap a number to choose its line and tap it again to clear, long-press or shift-click
 * another to extend from the first. A gutter tap also focuses the list, where arrows move, shift-arrows extend,
 * ctrl+c copies, enter moves to the note and escape clears. Keys typed in the note never move the selection.
 * The note sits under the last chosen line and stays in view while long lines scroll. Without a [capture] the lines
 * are read-only and [marked] rows are lit.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable internal fun CodeLines(blocks: List<ReviewBlock>, rows: List<CodeRow>, capture: CodeCapture?, marked: IntRange?,
    horizontal: ScrollState, modifier: Modifier = Modifier) {
    val selection = capture?.selection
    val lit = selection?.let { it.first..it.last } ?: marked
    val clipboard = LocalContext.current.getSystemService(ClipboardManager::class.java)
    fun copy() {
        val chosen = selection ?: return
        clipboard.setPrimaryClip(ClipData.newPlainText("Selected lines", (chosen.first..chosen.last).joinToString("\n") {
            rows[it].let { row -> blocks[row.block].visibleText.substring(row.start, row.end) }
        }))
    }
    // Gutter gestures outlive a recomposition, so they reach the current selection through this.
    val choose by rememberUpdatedState<(Int, Boolean) -> Unit> { row, extend ->
        if (capture != null && !capture.adding && rows[row].selectable) capture.onSelect(when {
            extend && selection != null && rows[selection.anchor].file == rows[row].file -> selection.copy(focus = row)
            selection == CodeSelection(row, row) -> null
            else -> CodeSelection(row, row)
        })
    }
    val style = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "'liga' 0, 'calt' 0")
    val density = LocalDensity.current
    val lineHeight = with(density) { style.lineHeight.toPx() }
    val digits = remember(rows) { (rows.maxOfOrNull { it.point?.line ?: 0 } ?: 0).toString().length }
    var focused by remember { mutableStateOf(false) }
    var viewport by remember { mutableIntStateOf(0) }
    val width = with(density) { viewport.toDp() }
    val list = rememberLazyListState()
    val lines = remember { FocusRequester() }
    val noteFocus = remember { FocusRequester() }
    val scope = rememberCoroutineScope()
    val reveal = selection?.focus ?: marked?.first
    LaunchedEffect(reveal) {
        val row = reveal ?: return@LaunchedEffect
        val top = (row % CODE_CHUNK * lineHeight).toInt()
        val info = list.layoutInfo
        val at = info.visibleItemsInfo.firstOrNull { it.index == row / CODE_CHUNK }?.let { it.offset + top }
        if (at == null || at < info.viewportStartOffset || at + lineHeight > info.viewportEndOffset) {
            list.animateScrollToItem(row / CODE_CHUNK, (top - lineHeight.toInt()).coerceAtLeast(0))
        }
    }
    LazyColumn(modifier.onSizeChanged { viewport = it.width }
        .border(1.dp, if (focused) Gold.copy(alpha = 0.5f) else Color.Transparent)
        .onFocusChanged { focused = it.isFocused }.onKeyEvent { event ->
            if (!focused || capture == null || capture.adding || event.type != KeyEventType.KeyDown) return@onKeyEvent false
            when {
                event.key == Key.DirectionDown || event.key == Key.DirectionUp -> {
                    val step = if (event.key == Key.DirectionUp && selection != null) -1 else 1
                    val extend = selection != null && event.isShiftPressed
                    // With nothing chosen, either arrow starts at the first line in view.
                    var next = selection?.let { it.focus + step }
                        ?: (list.firstVisibleItemIndex * CODE_CHUNK + (list.firstVisibleItemScrollOffset / lineHeight).toInt())
                    while (next in rows.indices && !(rows[next].selectable && (!extend || rows[next].file == rows[selection!!.anchor].file))) next += step
                    if (next in rows.indices) capture.onSelect(if (extend) selection!!.copy(focus = next) else CodeSelection(next, next))
                    true
                }
                selection == null -> false
                event.key == Key.Escape -> { capture.onSelect(null); true }
                event.key == Key.C && event.isCtrlPressed -> { copy(); true }
                event.key == Key.Enter || event.key == Key.NumPadEnter -> {
                    scope.launch {
                        // The note is composed only while the last chosen line is near the viewport.
                        list.animateScrollToItem(selection.last / CODE_CHUNK, (selection.last % CODE_CHUNK * lineHeight).toInt())
                        noteFocus.requestFocus()
                    }
                    true
                }
                else -> false
            }
        }.focusRequester(lines).focusable().horizontalScroll(horizontal), list) {
        items((rows.size + CODE_CHUNK - 1) / CODE_CHUNK, key = { it }) { chunk ->
            val range = chunk * CODE_CHUNK..minOf(rows.lastIndex, chunk * CODE_CHUNK + CODE_CHUNK - 1)
            val gutter = { row: Int, extend: Boolean -> lines.requestFocus(); choose(row, extend) }.takeIf { capture != null }
            val cut = selection?.last?.takeIf { capture != null && it in range }
            Column {
                CodePart(blocks, rows, range.first..(cut ?: range.last), lit, digits, width, horizontal, style, gutter)
                if (cut != null && capture != null && selection != null) {
                    val count = selection.last - selection.first + 1
                    val problem = when {
                        capture.revision.isNullOrEmpty() -> "This host cannot quote these lines"
                        !quotable(rows, selection) -> "Choose whole code lines in one file"
                        capture.destination == null -> "The draft is sending or cannot take code quotes"
                        else -> codeNoteProblem(capture.note)
                    }
                    Column(Modifier.offset { IntOffset(horizontal.value, 0) }.width(width).background(RaisedSurface).padding(6.dp)) {
                        OutlinedTextField(capture.note, capture.onNote, Modifier.fillMaxWidth().focusRequester(noteFocus).onPreviewKeyEvent { event ->
                            when {
                                event.type != KeyEventType.KeyDown -> false
                                event.key == Key.Escape -> { lines.requestFocus(); true }
                                event.key == Key.Enter && event.isCtrlPressed -> { if (problem == null && !capture.adding) capture.onAdd(); true }
                                else -> false
                            }
                        }, enabled = !capture.adding, maxLines = 4,
                            label = { Text("Note on $count selected line" + if (count == 1) "" else "s") })
                        FlowRow {
                            TextButton(enabled = problem == null && !capture.adding, onClick = capture.onAdd) {
                                Text("Add to ${capture.destination ?: "draft"}")
                            }
                            TextButton(onClick = ::copy) { Text("Copy lines") }
                            TextButton(enabled = !capture.adding, onClick = { capture.onSelect(null) }) { Text("Clear") }
                        }
                        problem?.let { Text(it, color = Muted, style = MaterialTheme.typography.labelSmall) }
                    }
                    if (cut < range.last) CodePart(blocks, rows, cut + 1..range.last, lit, digits, width, horizontal, style, gutter)
                }
            }
        }
    }
}

/** A run of lines: a pinned number gutter that selects whole lines, beside one selectable text. */
@Composable private fun CodePart(blocks: List<ReviewBlock>, rows: List<CodeRow>, range: IntRange, lit: IntRange?, digits: Int,
    width: Dp, horizontal: ScrollState, style: TextStyle, onGutter: ((Int, Boolean) -> Unit)?) {
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    val press by rememberUpdatedState(onGutter)
    val numbers = remember(rows, range, digits) {
        range.joinToString("\n") { rows[it].let { row -> (row.point?.line?.toString() ?: if (row.selectable) "·" else "").padStart(digits) } }
    }
    val body = remember(blocks, rows, range) {
        buildAnnotatedString {
            for (index in range) {
                if (index > range.first) append('\n')
                val row = rows[index]
                val line = blocks[row.block].visibleText.substring(row.start, row.end).removeSuffix("\r")
                withStyle(SpanStyle(color = when {
                    row.plain -> Bone
                    !row.selectable && (line.startsWith("+++ ") || line.startsWith("--- ") || line.startsWith("diff --git ")) -> Muted
                    line.startsWith("+") -> Moss
                    line.startsWith("-") -> Ember
                    line.startsWith("@@") -> Frost
                    else -> Bone
                })) { append(line) }
            }
        }
    }
    val light: DrawScope.() -> Unit = {
        val measured = layout
        if (measured != null && lit != null) for (index in maxOf(lit.first, range.first)..minOf(lit.last, range.last)) {
            val line = index - range.first
            if (line < measured.lineCount) {
                drawRect(ForgeGlow, Offset(0f, measured.getLineTop(line)), Size(size.width, measured.getLineBottom(line) - measured.getLineTop(line)))
            }
        }
    }
    Row(Modifier.widthIn(min = width).drawBehind(light)) {
        Text(numbers, Modifier.offset { IntOffset(horizontal.value, 0) }.zIndex(1f).background(DeepSurface).drawBehind(light)
            .pointerInput(range) {
                var shift = false
                fun row(at: Offset) = layout?.let { range.first + it.getLineForVerticalPosition(at.y).coerceIn(0, range.last - range.first) }
                coroutineScope {
                    launch {
                        awaitPointerEventScope {
                            while (true) shift = awaitPointerEvent(PointerEventPass.Initial).keyboardModifiers.isShiftPressed
                        }
                    }
                    detectTapGestures(onTap = { at -> row(at)?.let { press?.invoke(it, shift) } },
                        onLongPress = { at -> row(at)?.let { press?.invoke(it, true) } })
                }
            }.widthIn(min = 40.dp).padding(horizontal = 8.dp),
            color = if (onGutter == null) Muted else Gold, fontFamily = NidavellirType.Data, softWrap = false, textAlign = TextAlign.End,
            style = style, onTextLayout = { layout = it })
        SelectionContainer {
            Text(body, Modifier.padding(start = 6.dp), color = Bone, fontFamily = NidavellirType.Data, softWrap = false, style = style)
        }
    }
}

/** Current source the host matched to a saved quote's revision, with the quoted rows. */
internal class CurrentLines(val blocks: List<ReviewBlock>, val rows: List<CodeRow>, val quoted: IntRange)

/**
 * A saved quote opens from its own bytes, after the file has changed or gone. Jump reads the same lines as they
 * stand now and shows them only when the host still finds the saved revision. The saved view is always one tap back.
 */
@Composable internal fun SavedCodeQuote(quote: ReviewComment, currentLines: (suspend (ReviewComment) -> CurrentLines)?, onClose: () -> Unit) {
    var live by remember(quote) { mutableStateOf<CurrentLines?>(null) }
    var status by remember(quote) { mutableStateOf<String?>(null) }
    var reading by remember(quote) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val horizontal = key(live) { rememberScrollState() }
    val vertical = rememberScrollState()
    val shown = live
    AlertDialog(onDismissRequest = onClose, title = { Text(quote.chip()) }, text = {
        // The current lines scroll themselves. The saved view scrolls whole, however long its excerpt.
        Column(if (shown == null) Modifier.verticalScroll(vertical) else Modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
            SelectionContainer { Text(quote.label(), color = Bone) }
            quote.oldPath?.takeIf { it.isNotEmpty() && it != quote.path }?.let { Text("$it → ${quote.path}", color = Muted) }
            if (shown != null) {
                Text("Current lines · same revision as the saved quote", color = Moss, style = MaterialTheme.typography.labelMedium)
                CodeLines(shown.blocks, shown.rows, null, shown.quoted, horizontal,
                    Modifier.fillMaxWidth().weight(1f, fill = false).heightIn(max = 320.dp))
            } else {
                Text("Saved lines · revision ${quote.revision.take(12)}", color = Muted, style = MaterialTheme.typography.labelMedium)
                SelectionContainer {
                    Text(quote.excerpt, Modifier.fillMaxWidth().background(DeepSurface).horizontalScroll(horizontal).padding(6.dp),
                        color = Bone, fontFamily = NidavellirType.Data, softWrap = false,
                        style = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "'liga' 0, 'calt' 0"))
                }
            }
            SelectionContainer { Text(quote.comment, Modifier.heightIn(max = 96.dp).verticalScroll(rememberScrollState()), color = Gold) }
            (status ?: "Reconnect to read the current lines".takeIf { currentLines == null })?.let {
                Text(it, color = Gold, style = MaterialTheme.typography.bodySmall)
            }
        }
    }, dismissButton = {
        if (shown != null) TextButton(onClick = { live = null }) { Text("Back to saved lines") }
        else TextButton(enabled = currentLines != null && !reading, onClick = {
            val read = currentLines ?: return@TextButton
            reading = true
            status = null
            scope.launch {
                try {
                    live = read(quote)
                } catch (failure: ReviewCallFailure) {
                    status = if (failure.status == 404 || failure.status == 409) "Source changed. Kept the saved quote." else failure.message
                } catch (_: IllegalArgumentException) {
                    status = "Could not read the current lines · saved lines shown"
                } finally {
                    reading = false
                }
            }
        }) { Text(if (reading) "Reading current lines…" else "Jump to current lines") }
    }, confirmButton = { TextButton(onClick = onClose) { Text("Close") } })
}
