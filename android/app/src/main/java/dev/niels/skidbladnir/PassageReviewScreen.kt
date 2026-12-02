package dev.niels.skidbladnir

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.focusable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.contextmenu.provider.LocalTextContextMenuToolbarProvider
import androidx.compose.foundation.text.contextmenu.provider.TextContextMenuDataProvider
import androidx.compose.foundation.text.contextmenu.provider.TextContextMenuProvider
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.key.*
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.*
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal enum class Composer { Main, Note }

/** What a jump hands back on return: the caller's scroll and open editor. Carets live in their fields. */
private data class Caller(val scroll: Int, val composer: Composer)

private suspend fun guarded(report: (String) -> Unit, block: suspend () -> Unit) {
    try { block() } catch (e: CancellationException) { throw e }
    catch (e: ReviewCallFailure) { report(e.message.orEmpty()) }
    catch (e: IOException) { report("private draft unavailable · ${e.localizedMessage}") }
    catch (_: IllegalArgumentException) { report("could not read the conversation") }
}

/**
 * A managed session's live conversation over its held terminal: the window, the local shelf, the shared
 * main draft or a private note, and the child question. Touch saves a selection when it is released.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable internal fun ConversationScreen(target: SessionTarget, controller: SkidbladnirController, modifier: Modifier = Modifier) {
    val reader = controller.reader(target)
    val drafts = controller.drafts(target)
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    val report: (String) -> Unit = { reader.notice = it }
    val act: (suspend () -> Unit) -> Unit = { block ->
        if (!busy) { busy = true; scope.launch { try { guarded(report, block) } finally { busy = false } } }
    }
    var composer by rememberSaveable { mutableStateOf(reader.composer) }
    var question by remember(target.lifetime) { mutableStateOf<ChildQuestion?>(null) }
    val scroll = rememberScrollState(reader.scrollPosition)
    val shelfFocus = remember { FocusRequester() }
    val activeComposer by rememberUpdatedState(composer)
    DisposableEffect(reader) {
        onDispose {
            reader.scrollPosition = scroll.value
            reader.composer = activeComposer
        }
    }
    val focus = LocalFocusManager.current
    val name = target.session.tmuxName

    LaunchedEffect(target.lifetime) {
        while (true) {
            guarded({ if (reader.notice == null || reader.notice == "source offline") reader.notice = it }) {
                reader.poll()
                reader.latest?.let(drafts::observe)
                drafts.flush()
                reader.bind()
            }
            delay(1000)
        }
    }
    // Committed words coalesce after a typing pause; an active composition stays with the input method.
    LaunchedEffect(drafts.main.value.text, drafts.main.composition) { delay(400); guarded(report) { drafts.flush() } }

    val reading = reader.reading
    val highlighted = reader.highlight?.let(reading::locate).orEmpty()
    val markers = remember(reading.text, reader.bindings) { reading.markers(reader.bindings) }
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    LaunchedEffect(reader.window, scroll.maxValue) { if (reader.follow) scroll.scrollTo(scroll.maxValue) }
    LaunchedEffect(highlighted, layout) {
        val first = highlighted.firstOrNull() ?: return@LaunchedEffect
        val measured = layout?.takeIf { it.layoutInput.text.text == reading.text } ?: return@LaunchedEffect
        scroll.animateScrollTo(measured.getLineTop(measured.getLineForOffset(first.first)).toInt())
    }
    LaunchedEffect(reader) { snapshotFlow { scroll.value >= scroll.maxValue - 4 }.collect(reader::keepFollowing) }

    fun jump(citation: ReviewCitation) = act {
        if (citation.route == target.lifetime) reader.jump(citation, Caller(scroll.value, composer))
        else controller.jumpAcross(citation, target)
    }
    BackHandler(enabled = reader.reveal != null) {
        when (val caller = reader.back()) {
            is Caller -> { composer = caller.composer; scope.launch { scroll.scrollTo(caller.scroll) } }
            is SessionTarget -> controller.openTerminal(caller)
        }
    }

    var selection by remember(reader.window) { mutableStateOf(TextRange.Zero) }
    var lastSaved by remember(reader.window) { mutableStateOf<TextRange?>(null) }
    var releaseId by remember(reader.window) { mutableStateOf<String?>(null) }
    var releaseJob by remember(reader.window) { mutableStateOf<Job?>(null) }
    // The toolbar request is Compose's own release point: after the long press lifts and after
    // each handle drag ends. Saving there keeps ordinary copy, since the menu still opens.
    val platformToolbar = LocalTextContextMenuToolbarProvider.current
    val releaseToolbar = remember(platformToolbar, reader, reader.window) {
        object : TextContextMenuProvider {
            override suspend fun showTextContextMenu(dataProvider: TextContextMenuDataProvider) {
                val released = selection
                if (!released.collapsed && released != lastSaved) {
                    lastSaved = released
                    releaseJob?.cancel()
                    releaseJob = scope.launch {
                        guarded(report) {
                            val saved = reader.save(released.min, released.max, replace = releaseId)
                            if (released == selection) releaseId = saved?.id
                        }
                    }
                }
                platformToolbar?.showTextContextMenu(dataProvider)
            }
        }
    }

    Column(modifier.fillMaxSize().background(Ink)) {
        reader.notice?.let { Text(it, Modifier.padding(horizontal = 12.dp, vertical = 4.dp), color = Gold, style = MaterialTheme.typography.labelMedium) }
        Column(Modifier.weight(1f).fillMaxWidth().verticalScroll(scroll).padding(horizontal = 12.dp)) {
            reader.window?.olderCursor?.let { TextButton(enabled = !busy, onClick = { act { reader.older() } }) { Text("Earlier") } }
            val text = remember(reading.text, highlighted) {
                buildAnnotatedString {
                    append(reading.text)
                    for (w in reading.windows) {
                        val kind = w.block.source.word("itemKind").orEmpty()
                        val style = when {
                            !w.block.sealed -> SpanStyle(color = Muted, fontStyle = FontStyle.Italic)
                            kind.contains("user", ignoreCase = true) -> SpanStyle(color = Gold)
                            kind.contains("message", ignoreCase = true) -> SpanStyle(color = Bone)
                            else -> SpanStyle(color = Muted, fontFamily = NidavellirType.Data)
                        }
                        addStyle(style, w.start, w.end)
                    }
                    for ((range, _) in markers) addStyle(SpanStyle(color = Gold, textDecoration = TextDecoration.Underline), range.first, range.last + 1)
                    for (range in highlighted) addStyle(SpanStyle(background = Gold, color = Ink), range.first, range.last + 1)
                }
            }
            CompositionLocalProvider(LocalTextContextMenuToolbarProvider provides releaseToolbar) {
                BasicTextField(TextFieldValue(text, selection), { next ->
                    // A tap on a sent message's citation number jumps to its original.
                    val tapped = next.selection.takeIf { it.collapsed && it != selection }?.start
                        ?.let { at -> markers.firstOrNull { (range, _) -> at in range }?.second }
                    if (tapped != null) jump(tapped) else {
                        // Pin the window while words are selected; output keeps arriving in the latest page.
                        if (!next.selection.collapsed) reader.keepFollowing(false)
                        else {
                            releaseJob?.cancel()
                            lastSaved = null
                            releaseId = null
                        }
                        selection = next.selection
                    }
                }, readOnly = true,
                    onTextLayout = { layout = it }, modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp),
                    textStyle = MaterialTheme.typography.bodyMedium.copy(color = Bone))
            }
            if (reader.window?.newerCursor != null || !reader.follow) {
                TextButton(enabled = !busy, onClick = { act { reader.newer() } }) { Text(if (reader.window?.newerCursor != null) "Later" else "Follow live") }
            }
        }
        if (reader.shelf.isNotEmpty()) Shelf(reader, shelfFocus, enabled = !busy,
            quote = { c -> composer = Composer.Main; act { drafts.quoteMain(c); drafts.flush() } },
            note = { c -> composer = Composer.Note; drafts.quoteNote(c) },
            ask = { c -> question = ChildQuestion(controller.reviewGateway, target.pane, drafts.childDraft, c, drafts::saveChild) },
            jump = ::jump)
        reader.latest?.interaction?.let { prompt -> InteractionPrompt(prompt, enabled = !busy) { answer ->
            act {
                val page = requireNotNull(reader.latest)
                controller.reviewGateway.request(target.machineHandle, "PUT",
                    listOf("sessions", target.session.tmuxId, "managed", "interactions", prompt.id, "answer"), buildJsonObject {
                        put("target", requireNotNull(page.target)); put("epoch", requireNotNull(page.epoch)); put("answer", answer)
                    })
                reader.poll()
            }
        } }
        ComposerPanel(drafts, composer, name, busy, onComposer = { composer = it }, act = act, jump = ::jump,
            escape = { if (reader.shelf.isEmpty()) focus.clearFocus() else shelfFocus.requestFocus() })
        if (drafts.childDraft != null && question == null) {
            TextButton(onClick = {
                question = ChildQuestion(controller.reviewGateway, target.pane, drafts.childDraft, null, drafts::saveChild)
            }) { Text("Continue question") }
        }
    }
    question?.let { q -> AsidePanel(q, target, controller, onDismiss = { question = null }) }
}

@Composable private fun Shelf(reader: ConversationReader, keys: FocusRequester, enabled: Boolean, quote: (ReviewCitation) -> Unit,
    note: (ReviewCitation) -> Unit, ask: (ReviewCitation) -> Unit, jump: (ReviewCitation) -> Unit) {
    val selected = reader.row?.let(reader.shelf::getOrNull)
    Column(Modifier.fillMaxWidth().background(DeepSurface).focusRequester(keys).focusable().onKeyEvent { event ->
        val row = selected ?: return@onKeyEvent false
        if (event.type != KeyEventType.KeyDown) return@onKeyEvent false
        when (event.key) {
            Key.Q -> quote(row); Key.N -> note(row); Key.A -> ask(row); Key.J -> jump(row)
            Key.X -> reader.remove(requireNotNull(reader.row))
            Key.DirectionLeft -> reader.row = maxOf(0, requireNotNull(reader.row) - 1)
            Key.DirectionRight -> reader.row = minOf(reader.shelf.lastIndex, requireNotNull(reader.row) + 1)
            else -> return@onKeyEvent false
        }
        true
    }) {
        Row(Modifier.horizontalScroll(rememberScrollState()).padding(horizontal = 8.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            reader.shelf.forEachIndexed { index, citation ->
                FilterChip(selected = index == reader.row, onClick = { reader.row = index; keys.requestFocus() },
                    label = { Text(citation.text.replace('\n', ' ').take(32), maxLines = 1) })
            }
        }
        if (selected != null) Row(Modifier.horizontalScroll(rememberScrollState())) {
            TextButton(enabled = enabled, onClick = { quote(selected) }) { Text("Quote") }
            TextButton(onClick = { note(selected) }) { Text("Note") }
            TextButton(onClick = { ask(selected) }) { Text("Ask") }
            TextButton(enabled = enabled, onClick = { jump(selected) }) { Text("Jump") }
            TextButton(onClick = { reader.remove(requireNotNull(reader.row)) }) { Text("Remove") }
        }
    }
}

@Composable private fun InteractionPrompt(prompt: ReviewInteraction, enabled: Boolean, answer: (String) -> Unit) {
    var words by remember(prompt.id) { mutableStateOf("") }
    Column(Modifier.fillMaxWidth().background(DeepSurface).padding(12.dp)) {
        Text(prompt.message, color = Gold)
        prompt.instructions?.let { Text(it, color = Muted, style = MaterialTheme.typography.labelMedium) }
        OutlinedTextField(words, { words = it }, Modifier.fillMaxWidth(), label = { Text("Answer") })
        TextButton(enabled = enabled && words.isNotBlank(), onClick = { answer(words) }) { Text("Answer") }
    }
}

@Composable private fun ComposerPanel(drafts: SessionDrafts, composer: Composer, name: String, busy: Boolean,
    onComposer: (Composer) -> Unit, act: (suspend () -> Unit) -> Unit, jump: (ReviewCitation) -> Unit, escape: () -> Unit) {
    val page = drafts.page
    val modes = page?.modes.orEmpty()
    val busyAgent = page?.activity == "working"
    val note = composer == Composer.Note
    val field = if (note) drafts.note else drafts.main
    var outcome by remember { mutableStateOf<String?>(null) }
    val send: (String) -> Unit = { mode -> act {
        val receipt = if (note) drafts.sendNote(mode) else drafts.sendMain(mode)
        outcome = receiptLabel(receipt, name)
    } }
    val canSend = !busy && field.value.text.isNotBlank()
    val direct = { send("direct") }.takeIf { canSend && "direct" in modes }
    val queue = { send("queue") }.takeIf { canSend && busyAgent && "queue" in modes }
    Column(Modifier.fillMaxWidth().background(RaisedSurface).padding(horizontal = 8.dp, vertical = 4.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            FilterChip(selected = !note, onClick = { onComposer(Composer.Main) }, label = { Text("message to $name") })
            FilterChip(selected = note, onClick = { onComposer(Composer.Note) }, label = { Text("note to $name") })
        }
        if (!note && drafts.base?.pending != null) Text("sending · words you type now stay on this phone", color = Muted,
            style = MaterialTheme.typography.labelSmall)
        SegmentField(field, if (note) "private note · the main draft stays as it is" else "shared draft",
            onChange = {
                try { if (note) drafts.editNote(it) else drafts.editMain(it) }
                catch (_: IOException) { outcome = "private draft could not be saved" }
            }, onCitation = jump, modifier = Modifier.passageKeys(direct, queue, escape))
        drafts.lost.forEachIndexed { index, lost ->
            Column(Modifier.fillMaxWidth().background(DeepSurface).padding(8.dp)) {
                Text("not saved · written at revision ${lost.baseRevision}", color = Gold, style = MaterialTheme.typography.labelSmall)
                Text(lost.segments.joinToString("") { it.text ?: "[${it.citation!!.text.take(24)}]" }, color = Bone)
                Row {
                    TextButton(onClick = { drafts.reapply(index) }) { Text("Reapply at caret") }
                    TextButton(onClick = { drafts.discardLost(index) }) { Text("Discard") }
                }
            }
        }
        val unsettled = if (note) drafts.notePending else drafts.mainPending
        Row(Modifier.horizontalScroll(rememberScrollState())) {
            if ("direct" in modes || unsettled) Button(enabled = direct != null || unsettled && !busy, onClick = { send("direct") }) {
                Text(if (unsettled) "Check delivery" else if (busyAgent) "Steer" else "Send")
            }
            if ("queue" in modes && busyAgent) TextButton(enabled = queue != null, onClick = { send("queue") }) { Text("Queue") }
            if (unsettled) TextButton(onClick = { drafts.abandon(note); outcome = null }) { Text("Start fresh") }
            if (modes.isEmpty()) Text("this agent accepts no message now", Modifier.padding(12.dp), color = Muted)
        }
        outcome?.let { Text(it, color = Muted, style = MaterialTheme.typography.labelMedium) }
    }
}
