package dev.niels.skidbladnir

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.text.contextmenu.modifier.appendTextContextMenuComponents
import androidx.compose.foundation.text.contextmenu.builder.item
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusManager
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.key.*
import androidx.compose.ui.platform.*
import androidx.compose.ui.text.*
import androidx.compose.ui.text.input.*
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.serialization.json.*

internal fun passageCount(count: Int) = if (count == 1) "1 passage" else "$count passages"

internal typealias ReviewAction = (suspend () -> Unit) -> Unit

internal fun PassageReview.editLocal(change: () -> Unit) {
    try { change() } catch (e: IOException) { message = "could not save private draft · ${e.localizedMessage}" }
}

internal suspend fun PassageReview.report(action: suspend () -> Unit) {
    try { action() } catch (e: CancellationException) { throw e }
    catch (e: ReviewCallFailure) { message = e.message }
    catch (e: IOException) { message = "private review unavailable · ${e.localizedMessage}" }
    catch (_: IllegalArgumentException) { message = "could not read review data" }
}

@Composable internal fun ReviewHistory(machines: List<MachineState>, controller: SkidbladnirController) {
    var entries by remember { mutableStateOf(emptyList<ReviewSummary>()) }
    var errors by remember { mutableStateOf(emptyList<String>()) }
    val context = LocalContext.current
    LaunchedEffect(Unit) {
        val saved = context.noBackupFilesDir.listFiles().orEmpty().filter { it.name.startsWith("review-t-") && it.extension == "json" }
        for (file in saved) {
            try {
                val local = productJson.decodeFromString<ReviewNotebook>(file.readText())
                if (machines.any { it.machine.handle == local.session.machine }) {
                    entries += ReviewSummary(local.session.reviewHandle, local.session, 0)
                }
            } catch (_: IOException) { errors += "could not open a private review" }
            catch (_: IllegalArgumentException) { errors += "unreadable private review" }
        }
        for (machine in machines) {
            try {
                var cursor: String? = null
                do {
                    val page = controller.reviewGateway.read<ReviewList>(machine.machine.handle, "GET", listOf("reviews"),
                        query = cursor?.let { mapOf("cursor" to it) }.orEmpty())
                    for (review in page.reviews.orEmpty()) entries = entries.filter { it.session != review.session } + review
                    cursor = page.next
                } while (!cursor.isNullOrEmpty())
            } catch (e: ReviewCallFailure) { errors += "${machine.machine.label.text} · ${e.message}" }
            catch (_: IllegalArgumentException) { errors += "${machine.machine.label.text} · unreadable review list" }
        }
    }
    AlertDialog(onDismissRequest = { controller.reviewHistory = false }, title = { Text("Passage reviews") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                if (entries.isEmpty()) Text("no retained passages on this phone")
                entries.forEach { entry ->
                    val m = machines.find { it.machine.handle == entry.session.machine }
                    val live = m?.inventory?.lastSnapshot()?.inventory?.sessions?.find { it.identityToken == entry.session.identityToken && it.tmuxId == entry.session.tmuxId }
                    TextButton(onClick = { controller.openReview(ReviewOpening(entry.session, live?.let { SessionTarget(entry.session.machine, it) })) }) {
                        Text("${live?.tmuxName ?: entry.handle} · ${m?.machine?.label?.text} · ${passageCount(entry.markCount)}")
                    }
                }
                errors.forEach { Text(it) }
            }
        }, confirmButton = { TextButton(onClick = { controller.reviewHistory = false }) { Text("Back") } })
}

@Composable internal fun PassageReviewScreen(opening: ReviewOpening, machines: List<MachineState>, controller: SkidbladnirController) {
    val context = LocalContext.current
    val work = remember(opening) { PassageReview(context, opening, controller.reviewGateway) }
    val scope = rememberCoroutineScope()
    val act: ReviewAction = { block ->
        if (!work.busy) {
            work.busy = true
            scope.launch { try { work.message = null; work.report(block) } finally { work.busy = false } }
        }
    }
    LaunchedEffect(work) {
        work.busy = true
        try {
            work.report { work.load() }
            if (!work.readable) return@LaunchedEffect
            work.report { work.refreshCollection() }
            for (action in work.book.deliveries.filter { !it.discarded && (it.receipt == null || it.receipt.state in setOf("claimed","queued")) }) {
                work.report { work.relay(action.id, resume = false) }
            }
            work.report { work.inspect(opening.source) }
            if (opening.retained != null) {
                work.open(opening.retained)
                work.view = ReviewView.Reading
            } else if (!opening.captureConsumed && opening.capture != null && opening.action != null) work.report {
                work.readPage("phoneScreen")
                val capture = requireNotNull(work.capture)
                while (work.continuation != null && work.pages.last().blocks.last().let { it.startByte + it.visibleText.encodeToByteArray().size < capture.endByte }) {
                    work.readPage("phoneScreen", cursor = work.continuation, append = true)
                }
                val pages = work.pages
                val ranges = pages.flatMap { page ->
                    page.blocks.mapNotNull { block ->
                        val end = block.startByte + block.visibleText.encodeToByteArray().size
                        val l = maxOf(capture.startByte, block.startByte)
                        val r = minOf(capture.endByte, end)
                        if (l < r) ReviewRange(page.id, block.id, l, r) else null
                    }
                }
                if (ranges.sumOf { it.endByte - it.startByte } != capture.endByte - capture.startByte) {
                    throw ReviewCallFailure(413, "selection exceeds this page")
                }
                work.choose(opening.action, ranges)
                opening.captureConsumed = true
            } else if (opening.source != null && work.book.editingMark == null) work.report { work.readPage("terminal") }
        } finally { work.busy = false }
    }
    val activeAside = work.book.aside
    LaunchedEffect(activeAside?.action) {
        val a = activeAside ?: return@LaunchedEffect
        while (true) {
            // Observing an answer must never take the input controls. Switching
            // exchanges cancels the held read, even when the margin is folded.
            try { work.advanceAside(a, resume = false) }
            catch (e: ReviewCallFailure) { if (!e.missing && work.book.aside?.action == a.action) work.message = e.message }
            catch (_: IOException) { work.message = "could not save the aside" }
            catch (_: IllegalArgumentException) { work.message = "could not read the aside"; break }
            val turn = work.asideResponse?.takeIf { it.word("actionId") == a.action }
            if (turn?.get("acknowledged")?.jsonPrimitive?.booleanOrNull == true && work.answerAction == a.action ||
                turn?.objectAt("receipt")?.word("state") in setOf("unknown", "refused") ||
                turn?.objectAt("launchReceipt")?.word("state") in setOf("unknown", "refused") && turn?.get("admissionPending")?.jsonPrimitive?.booleanOrNull != true) break
            delay(1500)
        }
    }
    val live = machines.flatMap { m ->
        m.inventory.lastSnapshot()?.inventory?.sessions.orEmpty().map { SessionTarget(m.machine.handle, it) }
    }
    val back = {
        when {
            work.view == ReviewView.Ask || work.view == ReviewView.Note -> work.view = ReviewView.Reading
            work.returnToDraft && work.view == ReviewView.Reading -> { work.returnToDraft = false; work.view = ReviewView.Draft }
            work.view != ReviewView.Reading -> work.view = ReviewView.Reading
            else -> controller.closeReview()
        }
    }
    Dialog(onDismissRequest = back, properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false)) {
        val keyboard = LocalSoftwareKeyboardController.current
        val imeUp = WindowInsets.ime.getBottom(LocalDensity.current) > 0
        BackHandler { if (imeUp) keyboard?.hide() else back() }
        Column(Modifier.fillMaxSize().background(Ink).systemBarsPadding().imePadding()) {
            ReviewBar {
                Text("read  ${opening.source?.session?.tmuxName ?: opening.home.reviewHandle}", color = Bone, fontFamily = NidavellirType.Data)
                TextButton(onClick = {
                    controller.closeReview()
                    opening.source?.let { if (controller.state !is SkidbladnirUiState.Terminal) controller.openTerminal(it) }
                }) { Text(if (opening.source == null) "Close" else "Live terminal") }
            }
            work.message?.let { Text(it, Modifier.padding(horizontal = 12.dp), color = Gold) }
            BoxWithConstraints(Modifier.weight(1f).fillMaxWidth()) {
                val wide = maxWidth >= 720.dp
                val viewportHeight = constraints.maxHeight
                val scroll = rememberScrollState()
                when (work.view) {
                    ReviewView.Fold -> ReviewFold(work, machines, live, act)
                    ReviewView.Draft -> ReviewEditor(work, machines, live, act)
                    else -> {
                        val panel: @Composable () -> Unit = {
                            when (work.view) {
                                ReviewView.Note -> NotePanel(work, machines, live, act)
                                ReviewView.Ask -> AsidePanel(work, machines, live, controller, act)
                                else -> Unit
                            }
                        }
                        if (wide && work.view != ReviewView.Reading) {
                            Row(Modifier.fillMaxSize()) {
                                Column(Modifier.weight(1f).verticalScroll(scroll)) { CaptureWindow(work, false) }
                                Column(Modifier.weight(1f).verticalScroll(rememberScrollState())) { panel() }
                            }
                        } else Column(Modifier.fillMaxSize().verticalScroll(scroll).padding(horizontal = 12.dp)) {
                            if (work.view == ReviewView.Reading) {
                                ReviewReader(work, machines, live, viewportHeight, act)
                            } else {
                                CaptureWindow(work, imeUp)
                                panel()
                            }
                        }
                    }
                }
            }
            ReviewBar {
                TextButton(onClick = { work.view = ReviewView.Fold; act { work.refreshCollection() } }) { Text(passageCount(work.rows.size)) }
                TextButton(onClick = { work.view = ReviewView.Draft }) { Text("Draft") }
                if (work.view != ReviewView.Reading) TextButton(onClick = { work.view = ReviewView.Reading }) { Text("Back to passage") }
                else if (work.returnToDraft) TextButton(onClick = { work.returnToDraft = false; work.view = ReviewView.Draft }) { Text("Back to draft") }
            }
        }
    }
}

@Composable internal fun ReviewBar(content: @Composable RowScope.() -> Unit) {
    Row(Modifier.fillMaxWidth().background(DeepSurface).horizontalScroll(rememberScrollState()).padding(horizontal = 8.dp),
        verticalAlignment = androidx.compose.ui.Alignment.CenterVertically, content = content)
}

@Composable internal fun PickSession(label: String, chosen: SessionTarget?, machines: List<MachineState>, live: List<SessionTarget>,
    enabled: Boolean, select: (SessionTarget) -> Unit) {
    var menu by remember { mutableStateOf(false) }
    Box {
        TextButton(onClick = { menu = true }, enabled = enabled) {
            Text("$label · ${chosen?.let { targetLabel(it, machines) } ?: "choose session"}")
        }
        DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            live.forEach { target ->
                DropdownMenuItem(text = { Text(targetLabel(target, machines)) }, onClick = { menu = false; select(target) })
            }
        }
    }
}

internal fun targetLabel(target: SessionTarget, machines: List<MachineState>) =
    "${target.session.tmuxName} on ${machines.find { it.machine.handle == target.machineHandle }?.machine?.label?.text ?: target.machineHandle.encoded}"

@OptIn(ExperimentalFoundationApi::class)
@Composable private fun ReviewReader(w: PassageReview, machines: List<MachineState>, live: List<SessionTarget>, viewportHeight: Int, act: ReviewAction) {
    PickSession("Source", w.source, machines, live, !w.busy) { next ->
        act { w.source = next; w.pages = emptyList(); w.files = emptyList(); w.snapshot = null; w.readPage("terminal") }
    }
    var append by remember { mutableStateOf(false) }
    ReviewBar {
        for ((label, kind) in listOf("Terminal" to "terminal", "Conversation" to "conversation", "Diff" to "diff")) {
            if (kind == "conversation" && w.pages.isNotEmpty() && w.pages.none { "conversation" in it.capabilities }) continue
            TextButton(enabled = !w.busy && w.source != null, onClick = {
                act { if (kind == "diff") w.checkout() else w.readPage(kind, append = append) }
            }) { Text(label) }
        }
        if (w.pages.isNotEmpty()) FilterChip(selected = append, onClick = { append = !append }, label = { Text("Append source") })
    }
    w.files.forEach { file -> TextButton(onClick = { act { w.readPage("diff", file, append = append); w.files = emptyList() } }) {
        Text("${file.word("code")}  ${file.word("path")}")
    } }
    val selected = w.snapshot
    if (selected != null) {
        CaptureWindow(w, false)
        w.activeMark?.let { m ->
            if (w.returnToDraft) {
                val current = w.marks.find { it.id == m.id && it.revision > m.revision }
                val at = w.chipOffset
                if (current != null && at != null) TextButton(onClick = {
                    w.editLocal {
                        val draft = w.book.draft
                        w.save(w.book.copy(draft = draft.replaceChip(at, current)))
                        w.view = ReviewView.Draft; w.returnToDraft = false
                    }
                }) { Text("Replace with revision ${current.revision}") }
            }
            ReviewBar {
                TextButton(onClick = { w.note = m.note; w.view = ReviewView.Note }) { Text("Note [${m.number}]") }
                TextButton(onClick = { w.view = ReviewView.Ask }) { Text("Ask") }
                TextButton(onClick = { w.editLocal { w.save(w.book.copy(draft = w.book.draft.insert(listOf(m)))); w.view = ReviewView.Draft } }) { Text("Quote") }
            }
        }
        if (w.pages.isNotEmpty()) TextButton(onClick = { w.snapshot = null; w.activeMark = null }) { Text("Continue reading") }
        return
    }
    val text = w.text
    var find by remember { mutableStateOf(false) }
    var query by remember { mutableStateOf("") }
    val reveal = remember { BringIntoViewRequester() }
    val readerScope = rememberCoroutineScope()
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    if (text.isNotEmpty()) {
        TextButton(onClick = { find = !find }) { Text("Find in capture") }
        if (find) {
            OutlinedTextField(query, { query = it }, label = { Text("Find") }, singleLine = true)
            TextButton(enabled = query.isNotEmpty() && !w.busy, onClick = { act {
                val selection = w.findNext(query) ?: return@act
                val words = w.text
                readerScope.launch {
                    // A continuation can append text before Compose has laid it out.
                    snapshotFlow { layout?.layoutInput?.text?.text == words || w.text != words || w.readingRange != selection }.first { it }
                    if (w.text != words || w.readingRange != selection) return@launch
                    val result = layout ?: return@launch
                    val first = result.getLineForOffset(selection.min)
                    val top = result.getLineTop(first)
                    val end = result.getLineBottom(result.getLineForOffset(selection.max - 1))
                    val bottom = if (end - top <= viewportHeight) end else result.getLineBottom(first)
                    reveal.bringIntoView(Rect(0f, top, result.size.width.toFloat(), bottom))
                }
            } }) { Text("Next match") }
        }
    }
    if (w.pages.firstOrNull()?.clippedBefore == true) Text("earlier output omitted", color = Muted)
    BasicTextField(TextFieldValue(text, w.readingRange), { w.readingRange = it.selection }, readOnly = true,
        onTextLayout = { layout = it },
        textStyle = MaterialTheme.typography.bodyMedium.copy(fontFamily = NidavellirType.Data, color = Bone),
        modifier = Modifier.fillMaxWidth().appendTextContextMenuComponents {
            if (!w.readingRange.collapsed && !w.busy) for (action in PassageAction.entries) {
                item(key = action, label = action.name) {
                    val parts = w.selectedRanges()
                    close()
                    act { w.choose(action, parts) }
                }
            }
        }.padding(vertical = 8.dp).bringIntoViewRequester(reveal))
    if (w.pages.lastOrNull()?.clippedAfter == true) Text("later output omitted", color = Muted)
    ReviewBar {
        PassageAction.entries.forEach { action ->
            TextButton(enabled = !w.busy && !w.readingRange.collapsed, onClick = { act { w.choose(action) } }) { Text(action.name) }
        }
        w.continuation?.takeIf { it.isNotEmpty() }?.let { next ->
            TextButton(onClick = { act { w.readPage(w.sourceKind, w.fileRow, next, true) } }) { Text("Next page") }
        }
    }
    val ids = w.pages.map { it.id }.toSet()
    w.marks.filter { mark -> mark.snapshot.parts.any { it.pageId in ids } }.forEach { mark ->
        TextButton(onClick = { w.open(mark) }) { Text("[${mark.number}]  ${mark.snapshot.text.take(48)}") }
    }
}

@Composable internal fun CaptureWindow(w: PassageReview, compact: Boolean) {
    val snap = w.snapshot ?: return
    var expanded by remember(snap) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().padding(12.dp)) {
        Text(listOfNotNull(snap.workspaceLabel, snap.tabLabel).joinToString(" · "),
            color = Muted, style = MaterialTheme.typography.labelMedium)
        val details = !compact || expanded
        for (part in snap.parts) {
            val bytes = part.windowText.encodeToByteArray()
            val start = part.startByte - part.windowStart
            val end = part.endByte - part.windowStart
            if (details) {
                val origin = part.source
                val sides = if (origin.word("kind") == "diff")
                    " · −${origin.word("oldStart") ?: 0},${origin.word("oldCount") ?: 0} +${origin.word("newStart") ?: 0},${origin.word("newCount") ?: 0}" else ""
                Text("${origin.sourceLabel()}$sides · bytes [${part.startByte}, ${part.endByte})",
                    color = Muted, style = MaterialTheme.typography.labelSmall)
                if (part.clippedBefore) Text("earlier output omitted", color = Muted)
            }
            SelectionContainer {
                Text(buildAnnotatedString {
                    if (details) append(bytes.decodeToString(0, start))
                    withStyle(SpanStyle(background = Gold, color = Ink)) { append(bytes.decodeToString(start, end)) }
                    if (details) append(bytes.decodeToString(end, bytes.size))
                }, fontFamily = NidavellirType.Data, color = Bone, maxLines = if (details) Int.MAX_VALUE else 2,
                    overflow = TextOverflow.Ellipsis)
            }
            if (details && part.clippedAfter) Text("later output omitted", color = Muted)
        }
        if (compact) TextButton(onClick = { expanded = !expanded }) { Text(if (expanded) "Collapse source" else "Expand source") }
    }
}
