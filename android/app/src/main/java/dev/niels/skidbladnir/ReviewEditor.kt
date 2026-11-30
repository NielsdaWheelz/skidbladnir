package dev.niels.skidbladnir

import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusManager
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.*
import androidx.compose.ui.text.input.*
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.isActive
import kotlinx.serialization.json.*

internal fun Modifier.reviewKeys(value: TextFieldValue, focus: FocusManager, direct: (() -> Unit)?, queue: (() -> Unit)?): Modifier =
    onPreviewKeyEvent { event ->
        if (event.nativeKeyEvent.flags and android.view.KeyEvent.FLAG_SOFT_KEYBOARD != 0 || value.composition != null) return@onPreviewKeyEvent false
        val action: (() -> Unit)? = when {
            event.key == Key.Escape -> ({ focus.clearFocus() })
            value.text.isBlank() -> null
            event.key == Key.Enter && !event.isShiftPressed && !event.isAltPressed -> direct
            event.key == Key.Tab && !event.isShiftPressed -> queue
            else -> null
        }
        if (action == null) false else {
            if (event.type == KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount == 0) action()
            true
        }
    }

@Composable internal fun Destination(w: PassageReview, machines: List<MachineState>, live: List<SessionTarget>, act: ReviewAction) {
    PickSession("To", w.destination, machines, live, !w.busy) { chosen -> act { w.inspect(chosen) } }
}

@Composable private fun SendButtons(w: PassageReview, enabled: Boolean, directLabel: String, send: (String) -> Unit) {
    val modes = w.controls?.availableModes.orEmpty()
    ReviewBar {
        if ("direct" in modes) TextButton(enabled = enabled && !w.busy, onClick = { send("direct") }) {
            Text(if (w.controls?.currentRoot != null) "Steer · $directLabel" else directLabel)
        }
        if ("queue" in modes) TextButton(enabled = enabled && !w.busy, onClick = { send("queue") }) { Text("Queue for next turn") }
        if ("insert" in modes) TextButton(enabled = enabled && !w.busy, onClick = { send("insert") }) { Text("Insert into agent prompt") }
        if (modes.isEmpty()) Text("no write mode available", Modifier.padding(8.dp), color = Muted)
    }
}

@Composable internal fun NotePanel(w: PassageReview, machines: List<MachineState>, live: List<SessionTarget>, act: ReviewAction) {
    val panel = rememberCoroutineScope()
    var field by remember(w.passage?.version) { mutableStateOf(TextFieldValue(w.note, TextRange(w.note.length))) }
    val focus = LocalFocusManager.current
    val send: (String) -> Unit = { mode -> act { w.send(mode, listOf(w.keep())) } }
    val modes = w.controls?.availableModes.orEmpty()
    fun update(value: TextFieldValue) {
        val changed = value.text != field.text
        field = value
        if (!changed) return
        w.editedNote = value.text
        w.editLocal { w.save(w.book.copy(editingMark = requireNotNull(w.passage), editingNote = value.text)) }
    }
    Column(Modifier.fillMaxWidth().background(DeepSurface, NidavellirShapes.Card).padding(12.dp)) {
        OutlinedTextField(field, ::update, label = { Text("Note") }, modifier = Modifier.fillMaxWidth().reviewKeys(field, focus,
            { send("direct") }.takeIf { "direct" in modes }, { send("queue") }.takeIf { "queue" in modes && w.controls?.currentRoot != null }))
        ReviewBar {
            TextButton(onClick = { act {
                val saved = w.keep()
                if (panel.isActive && w.view == ReviewView.Note && w.passage?.version == saved.version) w.view = ReviewView.Reading
            } }) { Text("Keep note") }
            TextButton(onClick = { update(field.newline()) }) { Text("Newline") }
        }
        w.conflict?.let { latest ->
            Text("revision ${latest.revision} · ${latest.note}", color = Gold)
            TextButton(onClick = {
                val mine = field.text
                w.open(latest, mine)
                w.editLocal { w.save(w.book.copy(editingMark = latest, editingNote = mine)) }
            }) { Text("Edit from revision ${latest.revision}") }
        }
        Destination(w, machines, live, act)
        SendButtons(w, true, "Send just this", send)
    }
}

internal fun TextFieldValue.newline(): TextFieldValue =
    TextFieldValue(text.replaceRange(selection.min, selection.max, "\n"), TextRange(selection.min + 1))

private class ChipDisplay(private val draft: ReviewDraft) : VisualTransformation {
    val marks = mutableMapOf<Int, PassageMark>()
    init {
        var at = 0
        for (segment in draft.segments) {
            segment.reference?.let { marks[at] = it }
            at += segment.text?.length ?: 1
        }
    }

    override fun filter(text: AnnotatedString): TransformedText {
        val starts = IntArray(text.length + 1)
        val display = buildAnnotatedString {
            text.forEachIndexed { index, char ->
                starts[index] = length
                val mark = marks[index]
                if (mark == null) append(char)
                else withAnnotation("passage", index.toString()) {
                    withStyle(SpanStyle(color = Ink, background = Gold)) { append("[${mark.number}]") }
                }
            }
            starts[text.length] = length
        }
        return TransformedText(display, object : OffsetMapping {
            override fun originalToTransformed(offset: Int) = starts[offset]
            override fun transformedToOriginal(offset: Int): Int {
                val found = starts.binarySearch(offset)
                return if (found >= 0) found else -found - 2
            }
        })
    }
}

@Composable internal fun ReviewEditor(w: PassageReview, machines: List<MachineState>, live: List<SessionTarget>, act: ReviewAction) {
    val draft = w.book.draft
    var field by remember { mutableStateOf(TextFieldValue(draft.text, draft.selection)) }
    LaunchedEffect(draft) {
        if (field.text != draft.text || field.selection != draft.selection) field = TextFieldValue(draft.text, draft.selection)
    }
    val focus = LocalFocusManager.current
    val display = remember(draft.segments) { ChipDisplay(draft) }
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    val send: (String) -> Unit = { mode -> act { w.send(mode, null) } }
    val modes = w.controls?.availableModes.orEmpty()
    fun update(value: TextFieldValue) {
        field = value
        w.editLocal { w.save(w.book.copy(draft = w.book.draft.edit(value))) }
    }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp)) {
        Text("Draft", style = MaterialTheme.typography.titleMedium)
        androidx.compose.foundation.text.BasicTextField(field, ::update, Modifier.fillMaxWidth().heightIn(min = 96.dp)
            .background(DeepSurface).padding(8.dp)
            .reviewKeys(field, focus, { send("direct") }.takeIf { "direct" in modes },
                { send("queue") }.takeIf { "queue" in modes && w.controls?.currentRoot != null })
            .pointerInput(display) {
                awaitEachGesture {
                    val down = awaitFirstDown(false, PointerEventPass.Initial)
                    val measured = layout ?: return@awaitEachGesture
                    val caret = measured.getOffsetForPosition(down.position)
                    val text = measured.layoutInput.text
                    val glyph = listOf(caret, caret - 1).firstOrNull {
                        it in text.indices && measured.getBoundingBox(it).contains(down.position)
                    } ?: return@awaitEachGesture
                    val mapped = text.getStringAnnotations("passage", glyph, glyph + 1).singleOrNull()?.item?.toIntOrNull()
                        ?: return@awaitEachGesture
                    val mark = display.marks[mapped] ?: return@awaitEachGesture
                    down.consume()
                    do {
                        val contact = awaitPointerEvent(PointerEventPass.Initial).changes.firstOrNull { it.id == down.id }
                            ?: return@awaitEachGesture
                        if ((contact.position - down.position).getDistance() > viewConfiguration.touchSlop) return@awaitEachGesture
                        contact.consume()
                    } while (contact.pressed)
                    w.open(mark); w.chipOffset = mapped; w.returnToDraft = true; w.selectView(ReviewView.Reading)
                }
            }, textStyle = MaterialTheme.typography.bodyLarge.copy(color = Bone), visualTransformation = display,
            cursorBrush = androidx.compose.ui.graphics.SolidColor(Gold), onTextLayout = { layout = it })
        TextButton(onClick = { update(field.newline()) }) { Text("Newline") }
        Destination(w, machines, live, act)
        SendButtons(w, field.text.isNotBlank(), "Send to ${w.destination?.session?.tmuxName.orEmpty()}", send)
        ReceiptControls(w, act)
    }
}

@Composable internal fun ReviewFold(w: PassageReview, machines: List<MachineState>, live: List<SessionTarget>, act: ReviewAction) {
    val deletion = remember { NavigationSelection<PassageMark?>(null, w.claimNavigation) }
    var delete by deletion
    val pending = w.marks.filter { it.state == "pending" }.map { it.mark }
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (w.marks.isEmpty()) Text("no kept passages", color = Muted)
        for ((m, state) in w.marks) {
            Column(Modifier.fillMaxWidth().background(DeepSurface, NidavellirShapes.Card).padding(10.dp)) {
                Text("[${m.number}]  ${m.snapshot.tabLabel} · $state", color = Gold)
                Text(m.snapshot.text, fontFamily = NidavellirType.Data, color = Bone)
                if (m.note.isNotEmpty()) Text(m.note, color = Bone)
                ReviewBar {
                    TextButton(onClick = { w.open(m); w.selectView(ReviewView.Reading) }) { Text("Open capture") }
                    TextButton(onClick = { w.open(m); w.selectView(ReviewView.Note) }) { Text("Note") }
                    TextButton(onClick = { w.open(m); w.selectView(ReviewView.Ask) }) { Text("Ask") }
                    TextButton(onClick = { delete = m }) { Text("Delete") }
                    if (state == "pending" && "direct" in w.controls?.availableModes.orEmpty())
                        TextButton(enabled = !w.busy, onClick = { act { w.send("direct", listOf(m)) } }) { Text("Send just this") }
                }
            }
        }
        if (w.marks.isNotEmpty()) TextButton(onClick = {
            w.editLocal { w.save(w.book.copy(draft = w.book.draft.insert(w.marks.map { it.mark }))); w.selectView(ReviewView.Draft) }
        }) { Text("Insert in draft") }
        w.book.aside?.let { pending ->
            if (w.asides.none { it.asideId == pending.id && it.actionId == pending.action }) {
                TextButton(onClick = { w.open(pending.mark); w.selectView(ReviewView.Ask) }) { Text("Open pending question") }
            }
        }
        for ((index, ref) in w.asides.withIndex()) {
            TextButton(onClick = { act { w.reopenAside(ref) } }) { Text("Open aside · exchange ${index + 1}") }
        }
        Destination(w, machines, live, act)
        if (pending.isNotEmpty()) SendButtons(w, true, "Send ${pending.size} to ${w.destination?.session?.tmuxName.orEmpty()}") {
            act { w.send(it, pending) }
        }
        ReceiptControls(w, act)
    }
    delete?.let { kept -> AlertDialog(onDismissRequest = { delete = null },
        title = { Text("Delete passage [${kept.number}]?") },
        confirmButton = { TextButton(onClick = {
            delete = null
            act {
                w.api.request(w.home.machine, "DELETE", w.base + listOf("marks", kept.id),
                    buildJsonObject { put("expectedRevision", kept.revision) })
                w.refreshCollection()
            }
        }) { Text("Delete") } },
        dismissButton = { TextButton(onClick = { delete = null }) { Text("Back") } }) }
}

@Composable private fun ReceiptControls(w: PassageReview, act: ReviewAction) {
    val ids = (w.deliveries.map { it.id } + w.book.deliveries.map { it.id }).distinct()
    for (id in ids.asReversed()) {
        val local = w.book.deliveries.find { it.id == id }
        if (local?.discarded == true) continue
        val receipt = w.deliveries.find { it.id == id }?.receipt ?: local?.receipt
        val name = local?.name ?: "destination"
        Text(receipt?.label(name) ?: "awaiting receipt · $name", color = Muted)
        if (receipt == null || receipt.state in setOf("claimed", "queued")) ReviewBar {
            TextButton(onClick = { act { w.relay(id, resume = false) } }) { Text("Check receipt") }
            if (receipt == null) TextButton(onClick = { act { w.relay(id, resume = true) } }) { Text("Resume same action") }
        }
        if (receipt == null || receipt.state == "unknown" && local != null) TextButton(onClick = {
            act { w.relay(id, resume = false, discard = true) }
        }) { Text("Discard this send") }
    }
}
