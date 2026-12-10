package dev.niels.skidbladnir

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.focusable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.text.contextmenu.provider.LocalTextContextMenuToolbarProvider
import androidx.compose.foundation.text.contextmenu.provider.TextContextMenuDataProvider
import androidx.compose.foundation.text.contextmenu.provider.TextContextMenuProvider
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.input.key.*
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal enum class Composer { Main, Note }

/** What a jump hands back on return: the caller's scroll and open editor. Carets live in their fields. */
private data class EditPrompt(val control: WorkControl, val turn: String, val restoreFiles: Boolean, val excerpt: String)
private data class Caller(val scroll: Int, val composer: Composer)

private suspend fun guarded(report: (String) -> Unit, block: suspend () -> Unit) {
    try { block() } catch (e: CancellationException) { throw e }
    catch (e: ReviewCallFailure) { report(e.message.orEmpty()) }
    catch (e: IOException) { report("private draft unavailable · ${e.localizedMessage}") }
    catch (_: IllegalArgumentException) { report("could not read the conversation") }
}

/**
 * A managed session's live conversation: the window, the local shelf, the shared
 * main draft or a private note, and the child question. Touch saves a selection when it is released.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable internal fun ConversationScreen(target: SessionTarget, controller: SkidbladnirController,
    onAttachmentPick: (ReviewAttachmentPick) -> Unit, onTranscriptPick: (ConversationReader, LocalTranscript) -> Boolean,
    covered: Boolean,
    modifier: Modifier = Modifier) {
    if (target.visitStore != null) {
        val live = target.lifecycleTarget() ?: return
        val reader = remember(live, target.visitStore) {
            ConversationReader(controller.reviewGateway, target.pane, target.visitStore).also { it.bindLifecycleTarget(live) }
        }
        LaunchedEffect(reader) {
            guarded({ reader.notice = it }) {
                try { reader.poll(fullPage = true) } catch (failure: ReviewCallFailure) {
                    controller.observedVisitFailed(target, failure)
                    throw failure
                }
            }
        }
        Column(modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("session list is out of date")
            val page = reader.window
            val notice = reader.notice
            if (notice != null) Text(notice)
            else if (page == null) Text("reading conversation…")
            else SelectionContainer { Text(reader.reading.text.ifEmpty { "no messages" }) }
        }
        return
    }
    val reader = controller.reader(target)
    val drafts = controller.drafts(target)
    val priorVisit = drafts.priorVisitDraft
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    val report: (String) -> Unit = { reader.notice = it }
    val act: (suspend () -> Unit) -> Unit = { block ->
        if (!busy) { busy = true; scope.launch { try { guarded(report, block) } finally { busy = false } } }
    }
    var workShown by rememberSaveable { mutableStateOf(false) }
    var workShortcut by rememberSaveable(reader.pane) { mutableStateOf<String?>(null) }
    fun openWork(control: WorkControl? = null) {
        workShortcut = control?.let { productJson.encodeToString(WorkControl.serializer(), it) }
        workShown = true
    }
    var composer by rememberSaveable { mutableStateOf(reader.composer) }
    LaunchedEffect(controller.composerEntry.showMain, target.pane) {
        if (controller.composerEntry.showMain == target.pane) {
            composer = Composer.Main
            controller.composerEntry.showMain = null
        }
    }
    var question by remember(target.lifetime) { mutableStateOf<ChildQuestion?>(null) }
    var showProviders by remember(drafts) { mutableStateOf(false) }
    var editPrompt by remember(drafts) { mutableStateOf<EditPrompt?>(null) }
    var workspacePick by remember(drafts) { mutableStateOf<WorkspaceReferencePick?>(null) }
    var threadPick by remember(drafts) { mutableStateOf<ThreadReferencePick?>(null) }
    var inputHistory by remember(drafts) { mutableStateOf<MainEditorPick?>(null) }
    var changes by remember(reader) { mutableStateOf<PassageChanges?>(null) }
    // A note typed on selected lines stays here until its lines are added, across reloads and reopened Changes.
    var quoteNote by remember(reader) { mutableStateOf("") }
    var plan by remember(reader) { mutableStateOf<SelectedPlan?>(null) }
    val scroll = rememberScrollState(reader.scrollPosition)
    val shelfFocus = remember { FocusRequester() }
    val composerFocus = remember { FocusRequester() }
    LaunchedEffect(reader) {
        if (reader.restoreTranscriptFocus) {
            reader.restoreTranscriptFocus = false
            composerFocus.requestFocus()
        }
    }
    val activeComposer by rememberUpdatedState(composer)
    val activePane by rememberUpdatedState(target.pane)
    fun workspaceCurrent() = reader.workCurrent && drafts.pane == activePane
    fun historyCurrent(pick: MainEditorPick) = workspaceCurrent() && composer == Composer.Main && drafts.inputHistoryCurrent(pick)
    fun openHistory() {
        if (!busy && workspaceCurrent() && composer == Composer.Main) inputHistory = drafts.inputHistoryPick()
    }
    DisposableEffect(reader) {
        onDispose {
            reader.park()
            reader.scrollPosition = scroll.value
            reader.composer = activeComposer
        }
    }
    val focus = LocalFocusManager.current
    val name = target.session.tmuxName

    LaunchedEffect(reader) {
        while (true) {
            guarded({ if (reader.notice == null || reader.notice == "source offline") reader.notice = it }) {
                reader.poll()
                if (reader.workCurrent) {
                    reader.latest?.let(drafts::observe)
                    guarded(report) { drafts.receivePredecessor(controller.draftRecovery) }
                    guarded(report) { drafts.receiveWorktreeHandoff() }
                    drafts.flush()
                }
                reader.bind()
            }
            guarded(report) { drafts.observeQueuedAttachments() }
            delay(1000)
        }
    }
    // Committed words coalesce after a typing pause; an active composition stays with the input method.
    LaunchedEffect(reader.workCurrent, drafts.main.value.text, drafts.main.composition) {
        delay(400)
        if (reader.workCurrent) guarded(report) { drafts.flush() }
    }
    if (reader.latest == null && reader.window == null && !drafts.hasSavedDraft) {
        Column(modifier.fillMaxSize().background(Ink).padding(12.dp)) {
            Text(reader.notice?.let { "$it · retrying…" } ?: "Opening conversation…", color = Muted)
            DraftRecoveryEntry(controller.draftRecovery, controller::profileIdentity)
        }
        return
    }

    val reading = reader.reading
    val highlighted = reader.highlight?.let(reading::locate).orEmpty()
    val markers = remember(reader.window, reader.bindings) {
        if (reader.window?.workId == null) reading.markers(reader.bindings) else emptyList()
    }
    var layout by remember { mutableStateOf<TextLayoutResult?>(null) }
    val page = reader.window
    val windowFocused = LocalWindowInfo.current.isWindowFocused
    val itemDetail = reader.itemDetail
    val obscured = covered || workShown || itemDetail != null || plan != null || changes != null || question != null ||
        workspacePick != null || threadPick != null || inputHistory != null
    ReportPassageFocus(controller, reader, obscured)
    val painted = layout?.let { reading.text.isNotEmpty() && it.layoutInput.text.text == reading.text } == true
    var visitedRun by remember(reader, windowFocused) { mutableStateOf<String?>(null) }
    val completion = page?.lifecycle?.takeIf { state ->
        state.read != null && page.blocks.any { block ->
            block.sealed && block.source.word("turn") == state.latestRunId &&
                (block.role == ReviewRole.Reply || block.step?.verb == "plan" && block.detail != null)
        }
    }?.completedRevision
    LaunchedEffect(reader, completion, windowFocused, painted, obscured, reader.follow) {
        if (completion == null || !windowFocused || !painted || obscured || !reader.follow ||
            page?.session != target.lifetime || page.workId != null) return@LaunchedEffect
        val thread = page.conversation?.thread ?: return@LaunchedEffect
        withFrameNanos { }
        val life = reader.window?.lifecycle ?: return@LaunchedEffect
        if (life.completedRevision != completion || visitedRun == life.latestRunId) return@LaunchedEffect
        visitedRun = life.latestRunId
        if (life.read != false) return@LaunchedEffect
        val id = java.util.UUID.randomUUID().toString()
        while (true) {
            try {
                controller.reviewGateway.request(target.machineHandle, "PUT",
                    listOf("app-conversations", thread, "lifecycle", id),
                    buildJsonObject { put("operation", "mark-read"); put("completedRevision", completion) })
                break
            } catch (_: IOException) {
                delay(2000)
            } catch (e: ReviewCallFailure) {
                if (e.status != null && e.status < 500) break
                delay(2000)
            }
        }
    }
    val revision = page?.readRevision
    var lastViewed by remember(reader, windowFocused) { mutableStateOf<String?>(null) }
    LaunchedEffect(revision, painted, workShown, itemDetail, plan, windowFocused, reader.follow) {
        if (!windowFocused || !painted || !reader.follow || workShown || itemDetail != null || plan != null || page?.workId != null ||
            page?.session != target.lifetime || revision.isNullOrEmpty() || lastViewed == revision) return@LaunchedEffect
        val conversation = page.conversation?.takeIf { it.provider == "Codex" } ?: return@LaunchedEffect
        val profile = target.session.agent?.profile?.encoded ?: return@LaunchedEffect
        val cwd = target.session.cwd ?: return@LaunchedEffect
        withFrameNanos { }
        if (reader.window?.readRevision != revision) return@LaunchedEffect
        lastViewed = revision
        guarded(report) {
            val host = controller.reviewGateway.paired(target.machineHandle)
            val action = SavedConversationAction(profile, cwd, conversation, "thread.read", revision)
            GatewayClient.changeConversation(host, java.util.UUID.randomUUID().toString(), action)
        }
    }
    LaunchedEffect(reader.window, scroll.maxValue) { if (reader.follow) scroll.scrollTo(scroll.maxValue) }
    LaunchedEffect(highlighted, layout) {
        val first = highlighted.firstOrNull() ?: return@LaunchedEffect
        val measured = layout?.takeIf { it.layoutInput.text.text == reading.text } ?: return@LaunchedEffect
        scroll.animateScrollTo(measured.getLineTop(measured.getLineForOffset(first.first)).toInt())
    }
    // A keyboard resize changes the range without choosing a different passage.
    LaunchedEffect(reader) {
        var previous = scroll.value to scroll.maxValue
        snapshotFlow { scroll.value to scroll.maxValue }.collect { point ->
            if (point.second == previous.second && point.first != previous.first) {
                reader.keepFollowing(point.first >= point.second - 4)
            }
            previous = point
        }
    }

    var terminalExcerpt by remember(reader) { mutableStateOf<ReviewCitation?>(null) }
    fun jump(citation: ReviewCitation) = act {
        if (citation.parts.singleOrNull()?.source?.word("kind") == "terminal") terminalExcerpt = citation
        else if (citation.route == target.lifetime) reader.jump(citation, Caller(scroll.value, composer))
        else controller.jumpAcross(citation, target)
    }
    terminalExcerpt?.let { citation ->
        val part = citation.parts.single()
        val pane = part.source.word("paneId")
        AlertDialog(onDismissRequest = { terminalExcerpt = null }, title = { Text("Terminal excerpt") }, text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                Text("${citation.route.machine.encoded} · ${citation.route.reviewHandle} · pane $pane", color = Muted)
                Text(citation.text)
            }
        }, confirmButton = { TextButton(onClick = { terminalExcerpt = null }) { Text("Close") } })
    }
    fun back() {
        when (val caller = reader.back()) {
            is Caller -> { composer = caller.composer; scope.launch { scroll.scrollTo(caller.scroll) } }
            is SessionTarget -> controller.openTerminal(caller)
        }
    }
    BackHandler(enabled = reader.reveal != null, onBack = ::back)

    // The selection attaches to a particular text layout and its source addresses.
    // A status or action update can change a block without moving a single byte.
    val addresses = remember(reading.blocks) { reading.blocks.map { it.source to it.startByte } }
    val textWindow = remember(reader, page?.epoch, reading.text, addresses) { Any() }
    var selection by remember(textWindow) { mutableStateOf(TextRange.Zero) }
    var passage by remember(textWindow) { mutableStateOf<TextRange?>(null) }
    var lastSaved by remember(textWindow) { mutableStateOf<TextRange?>(null) }
    var releaseId by remember(textWindow) { mutableStateOf<String?>(null) }
    var releaseJob by remember(textWindow) { mutableStateOf<Job?>(null) }
    DisposableEffect(textWindow) { onDispose { releaseJob?.cancel() } }
    // The toolbar request is Compose's own release point: after the long press lifts and after
    // each handle drag ends. Saving there keeps ordinary copy, since the menu still opens.
    val platformToolbar = LocalTextContextMenuToolbarProvider.current
    val releaseToolbar = remember(platformToolbar, reader, textWindow) {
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

    val providerOptions = controller.childProfiles().filter { it.machine == target.machineHandle &&
        it.profile.key != target.session.agent?.profile }.map { it.profile }
    if (showProviders) ProviderSwitchDialog(providerOptions, { showProviders = false }) { profile ->
        showProviders = false
        act { controller.switchProvider(target, profile) }
    }

    val rootChanges = reader.changes(target.pane)
    val readerChanges = if (page?.workId == null) rootChanges else reader.changes(target.pane, page.workId)
    val workAvailable = reader.latest.hasWork() || drafts.workPending != null || drafts.fork != null || rootChanges != null
    Column(modifier.fillMaxSize().background(Ink).onPreviewKeyEvent { event ->
        if (workAvailable && event.isAltPressed && event.key == Key.W) {
            if (event.type == KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount == 0) openWork()
            true
        } else false
    }) {
        val linkedIssues = reader.latest?.issues.orEmpty()
        if (linkedIssues.isNotEmpty()) {
            val uri = androidx.compose.ui.platform.LocalUriHandler.current
            Row(Modifier.horizontalScroll(rememberScrollState())) {
                for (issue in linkedIssues) TextButton(onClick = {
                    try { uri.openUri(issue.url) }
                    catch (_: IllegalArgumentException) { report("No app can open this issue link.") }
                }) {
                    Text("${issue.scope}${issue.displayKey} · ${issue.title}", maxLines = 1)
                }
            }
        }
        reader.notice?.let { Text(it, Modifier.padding(horizontal = 12.dp, vertical = 4.dp), color = Gold, style = MaterialTheme.typography.labelMedium) }
        if (!reader.visibilityOpen) TriageFeedback(controller.reviewGateway.triage) {}
        val picked = passage
        val selectedBlock = picked?.let { at -> reading.windows.singleOrNull { at.min >= it.start && at.min < it.end && at.max <= it.end }?.block }
        Row(Modifier.horizontalScroll(rememberScrollState())) {
            DraftRecoveryEntry(controller.draftRecovery, controller::profileIdentity)
            if (page?.workId == null && page?.conversation != null && page.lifecycle != null)
                ConversationVisibilityButton(controller.reviewGateway, target.machineHandle,
                    page.conversation.thread, page.lifecycle, !busy, onOpenChanged = { reader.visibilityOpen = it })
            if (drafts.providerSwitch != null || reader.workCurrent && providerOptions.isNotEmpty()) {
                TextButton(enabled = !busy, onClick = {
                    if (drafts.providerSwitch != null) act { controller.switchProvider(target, null) }
                    else showProviders = true
                }) { Text(if (drafts.providerSwitch == null) "Provider" else "Check switch") }
            }
            if (workAvailable) TextButton(onClick = { openWork() }) { Text("Work") }
            if (readerChanges != null) TextButton(onClick = { changes = readerChanges }) { Text("Changes") }
            if (readerChanges?.hostEditor == true && readerChanges.liveWorkspace != null && readerChanges.target != null && page?.workId == null) {
                TextButton(enabled = !busy && drafts.workPending == null, onClick = {
                    val control = readerChanges.editorControl(null)
                    if (control != null) act { drafts.workControl(control, true, readerChanges.liveWorkspace) }
                }) { Text("Open folder on host") }
            }
            if (page != null && picked != null) {
                val source = drafts.sideChatSource()
                val row = selectedBlock?.source
                val turn = row?.word("turn")
                if (source != null && row != null && page.workId == null && reader.workCurrent &&
                    page.epoch == source.epoch && page.conversation == reader.latest?.conversation &&
                    row.word("kind") == "item" && row.word("thread") == source.target.word("thread") &&
                    row.word("account") == source.target.word("account") && !turn.isNullOrBlank() && turn != reader.latest?.currentRoot) {
                    TextButton(enabled = !busy && !drafts.sideChatPending, onClick = { act {
                        controller.openSideChat(target, drafts.sideChat(source.copy(throughTurn = turn), null))
                    } }) { Text("Fork through this turn") }
                }
                reading.detail(picked.min, picked.max)?.let { detail ->
                    val offered = selectedBlock?.takeIf { it.detail == detail }
                    val proposed = page.blocks.any { it.detail == detail && it.isProposedPlan() }
                    TextButton(enabled = !busy && reader.workCurrent, onClick = { act {
                        if (proposed) plan = SelectedPlan(detail, page, reader.readPlanExport(detail, page))
                        else reader.openItemDetail(detail, page, offered?.singlePublication)
                    } }) { Text(if (proposed) "Proposed plan" else offered?.figureDetailLabel() ?: "Item details") }
                }
            }
            val selected = if (selection.collapsed) null else reading.text.substring(selection.min, selection.max)
            TranscriptControls(reader, controller.reviewGateway, selected, onTranscriptPick) { pin, page, part ->
                reader.revealTranscript(pin, page, part, Caller(scroll.value, composer))
            }
        }
        selectedBlock?.mcpApp?.let { MCPAppButton(it, target.machineHandle, controller.reviewGateway) }
        val live = reader.latest
        val epoch = live?.epoch
        val actor = live?.target
        if (selectedBlock != null && reader.workCurrent && page != null && page.workId == null &&
            epoch != null && page.epoch == epoch && page.conversation == live.conversation && actor != null) {
            remember(page.blocks, selectedBlock) { reading.fileOffers(selectedBlock) }?.let { files ->
                val item = buildJsonObject {
                    put("kind", "conversation")
                    put("target", target.pane.wire())
                    put("epoch", epoch)
                    put("conversation", productJson.encodeToJsonElement(page.conversation))
                    put("detail", productJson.encodeToJsonElement(files.detail))
                }
                LinkedFileButtons(controller.reviewGateway, target.machineHandle, controller.machineLabel(target.machineHandle),
                    "review-pages", item, files.linkedFiles, files.linkedFileNotice)
            }
            OutputActionButton(selectedBlock, epoch, !busy && drafts.workPending == null, onTemplate = { template ->
                act {
                    drafts.useOutputTemplate(template)
                    composer = Composer.Main
                    withFrameNanos { }
                    composerFocus.requestFocus()
                }
            }, onRun = { command ->
                controller.runOutputCommand(target, ReviewShellRun(actor, epoch, command))
            })
            val offer = selectedBlock.editFromHere
            val row = selectedBlock.source
            val item = row.word("item")
            val turn = row.word("turn")
            if (offer != null && !turn.isNullOrEmpty() && !item.isNullOrEmpty() && row.word("kind") == "item" &&
                row.word("thread") == actor.word("thread") && row.word("account") == actor.word("account") &&
                row.word("originThread") == null && selectedBlock.role == ReviewRole.Prompt) {
                TextButton(enabled = !busy && drafts.workPending == null, onClick = {
                    val action = ReviewAvailableAction("message.edit", item)
                    editPrompt = EditPrompt(WorkControl(reviewId(), actor, epoch, action), turn, offer.restoreFiles, selectedBlock.visibleText)
                }) { Text("Edit from here") }
            }
        }
        plan?.let { selected ->
            ProposedPlanDialog(selected, reader, drafts, busy, act, controller.machineLabel(target.machineHandle)) { plan = null }
        }
        itemDetail?.let { detail ->
            if (detail.block.figures.isNotEmpty()) {
                key(reader, detail) {
                    FigureDetails(detail.block, { figure, source, output -> reader.readFigure(detail, figure, source, output) },
                        detail.publication, reader::closeItemDetail)
                }
            } else {
                AlertDialog(
                    onDismissRequest = reader::closeItemDetail,
                    title = { Text("Item details") },
                    text = {
                        SelectionContainer {
                            Box(Modifier.verticalScroll(rememberScrollState())) {
                                Text(detail.block.visibleText, color = Bone, fontFamily = NidavellirType.Data)
                            }
                        }
                    },
                    confirmButton = { TextButton(onClick = reader::closeItemDetail) { Text("Close") } },
                )
            }
        }
        page?.workId?.let { workId ->
            TextButton(onClick = ::back) { Text("Back to conversation") }
            val title = when (page.workInspection?.kind) {
                "workflow" -> "Workflow inspection"
                "phase" -> "Phase inspection"
                else -> "Work output · $workId"
            }
            Text(title, Modifier.padding(horizontal = 12.dp), color = Gold)
            if (page.workInspection == null && page.blocks.isEmpty()) {
                Text("No output retained for this work", Modifier.padding(horizontal = 12.dp), color = Muted)
            }
        }
        if (reader.window?.omittedBefore == true) Text("Unavailable text before this window",
            Modifier.padding(horizontal = 12.dp), color = Muted, style = MaterialTheme.typography.labelMedium)
        if (reader.window?.gaps.orEmpty().isNotEmpty()) Text("Conversation incomplete · " +
            reader.window?.gaps.orEmpty().joinToString { it.replace('_', ' ') },
            Modifier.padding(horizontal = 12.dp), color = Muted, style = MaterialTheme.typography.labelMedium)
        Column(Modifier.weight(1f).fillMaxWidth().verticalScroll(scroll).padding(horizontal = 12.dp)) {
            val inspection = page?.workInspection
            if (inspection != null) {
                WorkInspection(inspection)
            } else {
                reader.window?.olderCursor?.let { TextButton(enabled = !busy, onClick = { act { reader.older() } }) { Text("Earlier") } }
                val text = remember(reading.text, highlighted) {
                    buildAnnotatedString {
                        append(reading.text)
                        for (w in reading.windows) {
                            val style = when {
                                !w.block.sealed -> SpanStyle(color = Muted, fontStyle = FontStyle.Italic)
                                w.block.role == ReviewRole.Prompt -> SpanStyle(color = Bone, fontWeight = FontWeight.Medium)
                                w.block.role == ReviewRole.Reply -> SpanStyle(color = Bone)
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
                            passage = next.selection
                            selection = next.selection
                        }
                    }, readOnly = true,
                        onTextLayout = { layout = it }, modifier = Modifier.fillMaxWidth().padding(vertical = 8.dp)
                            .pointerInput(textWindow) {
                                // Selecting words and scrolling keep their ordinary gestures. A short tap
                                // also chooses a passage for its actions, including on a read-only field.
                                awaitEachGesture {
                                    val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                                    if (scroll.isScrollInProgress) return@awaitEachGesture
                                    val up = waitForUpOrCancellation(pass = PointerEventPass.Initial) ?: return@awaitEachGesture
                                    if (up.uptimeMillis - down.uptimeMillis >= viewConfiguration.longPressTimeoutMillis ||
                                        (up.position - down.position).getDistance() > viewConfiguration.touchSlop) return@awaitEachGesture
                                    val measured = layout ?: return@awaitEachGesture
                                    val line = measured.getLineForVerticalPosition(up.position.y)
                                    if (up.position.x !in measured.getLineLeft(line)..measured.getLineRight(line)) return@awaitEachGesture
                                    val offset = measured.getOffsetForPosition(up.position)
                                    // The caret after the last glyph belongs to the tapped line.
                                    val end = measured.getLineEnd(line, visibleEnd = true)
                                    passage = TextRange(if (offset == end && end > measured.getLineStart(line)) end - 1 else offset)
                                }
                            },
                        textStyle = MaterialTheme.typography.bodyMedium.copy(color = Bone))
                }
                if (page != null) FeedPublications(page, reader, preview = reader.workCurrent && !obscured && windowFocused,
                    enabled = reader.workCurrent && !busy) { detail, figure ->
                    act { reader.openItemDetail(detail, page, figure) }
                }
            }
            if (reader.window?.newerCursor != null || !reader.follow) {
                TextButton(enabled = !busy, onClick = { act { reader.newer() } }) {
                    Text(when {
                        reader.window?.newerCursor != null -> "Later"
                        inspection != null -> "Refresh inspection"
                        reader.window?.workId != null -> "Latest work output"
                        else -> "Follow live"
                    })
                }
            }
        }
        if (reader.shelf.isNotEmpty()) Shelf(reader, shelfFocus, enabled = !busy && priorVisit == null,
            quote = { c -> composer = Composer.Main; act {
                drafts.quoteMain(c)
                if (reader.workCurrent) drafts.flush()
            } },
            note = { c -> composer = Composer.Note; drafts.quoteNote(c) },
            ask = { c -> question = ChildQuestion(controller.reviewGateway, target.pane, target.lifecycleTarget(), drafts.childDraft, c, drafts::saveChild) },
            jump = ::jump)
        (reader.latest?.takeIf { reader.workCurrent } ?: drafts.composerPage ?: reader.latest)?.let { page ->
            val managed = MANAGED_SESSION_PROTOCOL in page.capabilities
            val actor = page.target
            val held = if (reader.workCurrent) emptyList() else drafts.heldQuestions(actor)
            val attempts = drafts.answerAttempts.filter { it.belongsTo(actor) }
            val feedback = drafts.answerFeedback?.takeIf { it.belongsTo(actor) }
            feedback?.let {
                Text(it.text, Modifier.padding(horizontal = 12.dp), color = Gold)
            }
            for (attempt in attempts) {
                Row(Modifier.padding(start = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(when {
                            drafts.submittingAnswer == attempt.id -> when (attempt.decision) {
                                "dismiss" -> "Dismissing…"
                                null -> "Sending answer…"
                                else -> "Sending answers…"
                            }
                            attempt.decision != null -> (if (attempt.status == "claimed") "Answer claimed · awaiting delivery" else "Outcome unknown") +
                                (attempt.reason?.let { " · $it" } ?: "") +
                                (if (attempt.winnerActionId != null && attempt.winnerActionId != attempt.actionId) " · another action won" else "")
                            !attempt.recorded -> "Answer outcome unknown"
                            reader.workCurrent && managed && page.epoch != null && page.epoch != attempt.epoch ->
                                "Answer recorded · full response unconfirmed after worker replacement"
                            else -> "Answer recorded · full response unconfirmed"
                        }, color = Gold)
                        if (attempt.label.isNotBlank()) Text(attempt.label, maxLines = 1, overflow = TextOverflow.Ellipsis, color = Muted)
                    }
                    TextButton(enabled = !busy && managed && (reader.workCurrent || attempt.decision != null), onClick = {
                        act {
                            val current = reader.latest
                            val live = current?.target
                            if (reader.workCurrent && live != null && MANAGED_SESSION_PROTOCOL in current.capabilities) {
                                drafts.interactionAnswer(attempt, live, submit = false)
                                if (attempt.decision != null) reader.poll(fullPage = true)
                            } else if (attempt.decision != null && attempt.belongsTo(actor)) {
                                drafts.interactionAnswer(attempt, attempt.target, submit = false)
                            }
                        }
                    }) { Text(if (attempt.decision != null) "Check status" else "Check answer") }
                }
            }
            val offers = if (reader.workCurrent) page.interactions()
                else page.interactions().filterNot { it.isMessageQuestion } + held.map { it.prompt }
            val prompts = offers.filterNot { prompt ->
                attempts.any { it.id == prompt.id } || feedback?.resolved == true && feedback.id == prompt.id
            }
            key(actor, page.epoch, managed) {
                InteractionPrompts(prompts, drafts, reader, enabled = !busy && priorVisit == null && !drafts.readingAttachment && (reader.workCurrent || held.isNotEmpty()), managed = managed,
                    pickFile = onAttachmentPick, act = act, messageDecision = { prompt, mode ->
                        act {
                            val current = reader.latest
                            val saved = if (reader.workCurrent) null else drafts.heldQuestions(actor).singleOrNull { it.prompt == prompt }
                            if (saved == null && (!reader.workCurrent || current?.target == null || current.target != actor ||
                                current.epoch != page.epoch || prompt !in current.pendingInteractions))
                                throw ReviewCallFailure(null, "Questions changed · review them again")
                            val form = saved ?: drafts.questionDraft(prompt) ?: throw ReviewCallFailure(null, "Questions changed · review them again")
                            val fields = if (mode == null) emptyList() else form.messageAnswers()
                                ?: throw ReviewCallFailure(null, "Complete each question")
                            drafts.interactionAnswer(InteractionAnswerAttempt(prompt.id, null, reviewId(), form.target, form.epoch,
                                "", "", prompt.fields.first().question, decision = if (mode == null) "dismiss" else "answer",
                                mode = mode, fields = fields), form.target, submit = true, held = saved)
                            if (reader.workCurrent) reader.poll(fullPage = true)
                        }
                    }) { prompt, answer, note, files ->
                    act {
                        val current = reader.latest
                        val epoch = page.epoch
                        if (!managed || !reader.workCurrent || current == null || actor == null || epoch == null ||
                            !prompt.answerUnavailableReason.isNullOrEmpty() || prompt !in current.interactions() ||
                            current.target != actor || current.epoch != epoch || MANAGED_SESSION_PROTOCOL !in current.capabilities) {
                            throw ReviewCallFailure(null, "Request changed · review it again")
                        }
                        drafts.interactionAnswer(InteractionAnswerAttempt(prompt.id, prompt.requestId?.ifEmpty { null },
                            java.util.UUID.randomUUID().toString(), actor, epoch, answer, note,
                            prompt.message.lineSequence().first(), attachments = files.map { it.descriptor }), actor, submit = true)
                    }
                }
            }
        }
        val openWorkspacePicker: (() -> Unit)? = if (workspaceCurrent() && drafts.workspaceReferencePick(composer == Composer.Note) != null) {
            { if (workspaceCurrent()) workspacePick = drafts.workspaceReferencePick(composer == Composer.Note) }
        } else null
        val openThreadPicker: (() -> Unit)? = if (workspaceCurrent() && drafts.threadReferencePick(composer == Composer.Note) != null) {
            { if (workspaceCurrent()) threadPick = drafts.threadReferencePick(composer == Composer.Note) }
        } else null
        val sideChatSource = drafts.sideChatSource()
        val openSideChat: (suspend (SideChatCommand?) -> Unit)? =
            if (workspaceCurrent() && (sideChatSource != null || drafts.sideChatPending)) {
                { command ->
                    if (workspaceCurrent()) controller.openSideChat(target, drafts.sideChat(sideChatSource, command))
                }
            } else null
        if (priorVisit != null) {
            Text("A pending action belongs to the previous provider visit. The original draft and files are saved.", color = Gold)
            DraftRecoveryEntry(DraftRecovery(listOf(priorVisit), false), controller::profileIdentity, priorVisit = true)
        }
        if (drafts.referenceDrainRequired) Text("Old reference draft preserved · check it with the previous client", color = Gold)
        else ComposerPanel(drafts, composer, name, busy || drafts.readingAttachment || priorVisit != null, reader.workCurrent && priorVisit == null,
            controller::targetIdentity, onComposer = { composer = it },
            act = act, jump = ::jump, onAttachmentPick = onAttachmentPick,
            onWorkspacePick = openWorkspacePicker, onThreadPick = openThreadPicker, onSideChat = openSideChat,
            onFeedback = ::openWork,
            onHistory = ::openHistory.takeIf { workspaceCurrent() && composer == Composer.Main && drafts.inputHistoryPick() != null },
            cwd = reader.latest?.workspaceCwd?.takeIf { workspaceCurrent() && it.isNotBlank() },
            fieldFocus = Modifier.focusRequester(composerFocus).onFocusChanged { reader.composerFocused = it.isFocused },
            currentLines = { reader.currentLines(controller.reviewGateway, target.pane, it) },
            escape = { if (reader.shelf.isEmpty()) focus.clearFocus() else shelfFocus.requestFocus() })
        inputHistory?.let { pick ->
            InputHistoryDialog(controller.reviewGateway, target.machineHandle, pick, historyCurrent(pick),
                ready = !busy && drafts.inputHistoryReady, onClose = { inputHistory = null }, onRestore = { text ->
                    if (inputHistory !== pick || busy || !historyCurrent(pick)) {
                        throw ReviewCallFailure(null, "Conversation or draft changed · reopen history")
                    }
                    drafts.restoreInputHistory(pick, text)
                    inputHistory = null
                    scope.launch {
                        withFrameNanos { }
                        composerFocus.requestFocus()
                    }
                })
        }
        workspacePick?.let { pick ->
            val current = workspaceCurrent() && (composer == Composer.Note) == pick.note && drafts.workspaceReferencePick(pick.note) == pick
            WorkspaceReferenceDialog(controller.reviewGateway, drafts.pane.lifetime.machine, pick, current,
                onClose = { workspacePick = null }, onInsert = { text ->
                    if (workspacePick !== pick || !workspaceCurrent() || (composer == Composer.Note) != pick.note) {
                        throw ReviewCallFailure(null, "Conversation or draft changed · reopen the picker")
                    }
                    drafts.insertWorkspaceReference(pick, text)
                    workspacePick = null
                })
        }
        threadPick?.let { pick ->
            val current = workspaceCurrent() && (composer == Composer.Note) == pick.note && drafts.threadReferencePick(pick.note) == pick
            ThreadReferenceDialog(controller.reviewGateway, drafts.pane.lifetime.machine, pick, current,
                onClose = { threadPick = null }, onSelect = { row ->
                    if (threadPick !== pick || !workspaceCurrent() || (composer == Composer.Note) != pick.note) {
                        throw ReviewCallFailure(null, "Conversation changed · reopen the picker")
                    }
                    drafts.insertThreadReference(pick, row)
                    threadPick = null
                    scope.launch {
                        withFrameNanos { }
                        composerFocus.requestFocus()
                    }
                })
        }
        if (drafts.childDraft != null && question == null) {
            TextButton(onClick = {
                question = ChildQuestion(controller.reviewGateway, target.pane, target.lifecycleTarget(), drafts.childDraft, null, drafts::saveChild)
            }) { Text("Continue question") }
        }
    }
    editPrompt?.let { selected ->
        fun applyEdit(files: Boolean) {
            editPrompt = null
            act {
                drafts.editSelectedPrompt(selected.control, selected.turn, files, reader.latest?.workspaceCwd.orEmpty())
                reader.notice = drafts.workNotice
                if (drafts.workPending == null) { composer = Composer.Main; reader.poll(fullPage = true) }
            }
        }
        AlertDialog(
            onDismissRequest = { editPrompt = null },
            title = { Text("Edit from here?") },
            text = { Column {
                Text(selected.excerpt, style = MaterialTheme.typography.bodyMedium, color = Bone, maxLines = 3, overflow = TextOverflow.Ellipsis)
                Text("Rewind chat to before this message. Its prompt and attachments return to your draft.")
                if (selected.restoreFiles) {
                    Text("Restoring files also undoes your own edits. Restored changes become unstaged.")
                    TextButton(onClick = { applyEdit(true) }) { Text("Restore files too") }
                }
            } },
            confirmButton = { TextButton(onClick = { applyEdit(false) }) { Text("Rewind chat and keep files") } },
            dismissButton = { TextButton(onClick = { editPrompt = null }) { Text("Cancel") } },
        )
    }
    if (workShown) PassageWorkDialog(controller.reviewGateway, reader, drafts, busy, act, reader.latest?.workspaceCwd ?: target.session.cwd ?: "~",
        host = controller.machineLabel(target.machineHandle), profileIdentity = controller::profileIdentity,
        openFork = { controller.openClaimedFork(target, it) },
        rootChanges = rootChanges, activePane = target.pane, openChanges = { changes = it }, opening = workShortcut,
        openOutput = { workId, selected -> act {
            try {
                reader.openWorkOutput(workId, selected, Caller(scroll.value, composer))
                workShown = false
                scroll.scrollTo(0)
            } catch (failure: ReviewCallFailure) {
                drafts.workNotice = failure.message
            }
        } }) { workShown = false }
    changes?.let { pick ->
        val exactTurn = if (pick.workId == null) reader.latest?.currentRoot else {
            page?.takeIf { it.workId == pick.workId && it.epoch == pick.epoch }?.blocks
                ?.lastOrNull { it.source.word("kind") == "item" }?.source?.word("turn")
        }
        PassageChangesDialog(controller.reviewGateway, pick, reader.changes(target.pane, pick.workId) == pick,
            exactTurn?.takeIf(String::isNotBlank), !busy && drafts.workPending==null, drafts.workNotice,
            openEditor = { file ->
                val control = pick.editorControl(file)
                if (control != null && pick.liveWorkspace != null && reader.changes(target.pane, pick.workId) == pick) {
                    act { drafts.workControl(control, true, pick.liveWorkspace) }
                }
            },
            quoteNote = quoteNote, onQuoteNote = { quoteNote = it },
            quoteInto = { if (reader.changes(target.pane, pick.workId) == pick) drafts.codeQuotePick(composer == Composer.Note) else null },
            addQuote = drafts::attachCodeQuote) { changes = null }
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

@Composable private fun InteractionPrompts(prompts: List<ReviewInteraction>, drafts: SessionDrafts, reader: ConversationReader, enabled: Boolean, managed: Boolean,
    pickFile: (ReviewAttachmentPick) -> Unit, act: (suspend () -> Unit) -> Unit,
    messageDecision: (ReviewInteraction, String?) -> Unit,
    answer: (ReviewInteraction, String, String, List<PickedAttachment>) -> Unit) {
    if (prompts.isEmpty() && reader.notificationPrompt == null) return
    var open by rememberSaveable { mutableStateOf(false) }
    var selected by rememberSaveable { mutableStateOf<String?>(null) }
    var fieldIndex by rememberSaveable { mutableIntStateOf(0) }
    var fingerprint by rememberSaveable { mutableStateOf<String?>(null) }
    var choice by rememberSaveable { mutableStateOf<String?>(null) }
    var words by rememberSaveable(stateSaver = TextFieldValue.Saver) { mutableStateOf(TextFieldValue()) }
    var note by rememberSaveable(stateSaver = TextFieldValue.Saver) { mutableStateOf(TextFieldValue()) }
    fun fingerprintOf(request: ReviewInteraction) = reviewDigest(productJson.encodeToString(request))
    fun select(request: ReviewInteraction) {
        if (reader.workCurrent) drafts.openMessageQuestion(request)
        val fresh = fingerprintOf(request)
        if (fresh != fingerprint) {
            fieldIndex = 0
            val saved = drafts.questionDraft(request)
            words = TextFieldValue(saved?.words.orEmpty())
            note = TextFieldValue(saved?.note.orEmpty())
            choice = saved?.choice
        }
        selected = request.id
        fingerprint = fresh
    }
    val notification = reader.notificationPrompt
    LaunchedEffect(notification) {
        if (notification != null) {
            if (notification in prompts) {
                select(notification)
                open = true
            } else reader.notice = "This request is no longer pending."
            reader.notificationPrompt = null
        }
    }
    if (prompts.isEmpty()) return
    val returned = drafts.returnedQuestion
    LaunchedEffect(returned) {
        val pick = returned ?: return@LaunchedEffect
        val request = pick.question
        if (request != null && request in prompts && drafts.questionDraft(request)?.let { it.target == pick.target && it.epoch == pick.epoch } == true) {
            select(request)
            if (request.isMessageQuestion) fieldIndex = request.fields.indexOfFirst { it.ordinal == pick.questionOrdinal }.coerceAtLeast(0)
            open = true
        }
        drafts.questionShown(pick)
    }
    val current = prompts.firstOrNull { it.id == selected }
    val currentFingerprint = remember(current) { current?.let(::fingerprintOf) }
    val prompt = current?.takeIf { currentFingerprint == fingerprint }
    DisposableEffect(reader, open, prompt?.isMessageQuestion) {
        reader.messageQuestionOpen = open && prompt?.isMessageQuestion == true
        onDispose { reader.messageQuestionOpen = false }
    }
    val stale = selected != null && prompt == null
    LaunchedEffect(stale) {
        if (stale) fingerprint = null
    }
    val answerAvailable = managed && prompt != null && prompt.answerUnavailableReason.isNullOrEmpty() &&
        (reader.workCurrent || prompt.isMessageQuestion)
    val offer = prompt?.form?.let { ReviewAvailableAction(operation = "", label = it.label, forms = listOf(it)) }
    val formState = if (offer != null && offer.supported) key(fingerprint) {
        rememberSaveable(saver = ActionFormState.saver(offer)) {
            val defaults = offer.forms.single().fields.mapNotNull { field ->
                field.default?.contentOrNull?.let { field.key to it }
            }.toMap()
            ActionFormState(offer, defaults)
        }
    } else null
    val freeText = answerAvailable && offer == null && prompt?.allowsText == true
    val selectedChoice = prompt?.choices?.firstOrNull { it == choice }
    val files = prompt?.let(drafts::questionDraft)?.files.orEmpty()
    fun saveWords() {
        prompt?.let { drafts.editQuestion(it, choice, words.text, note.text) }
    }
    val response = selectedChoice ?: formState?.arguments()?.toString() ?: words.text.takeIf { freeText }
    val selectedNote = note.text.takeIf { selectedChoice != null && prompt?.allowsNote == true }.orEmpty()
    fun submit(request: ReviewInteraction, value: String, detail: String) {
        open = false
        answer(request, value, detail, files)
        words = TextFieldValue()
        note = TextFieldValue()
        choice = null
        selected = null
        fingerprint = null
    }
    val only = prompts.singleOrNull()
    val label = when {
        only?.isMessageQuestion == true -> "Optional · ${only.fields.firstOrNull()?.question.orEmpty()}"
        only != null -> "Agent needs an answer"
        prompts.all { it.isMessageQuestion } -> "Optional questions (${prompts.size})"
        else -> "Agent requests (${prompts.size})"
    }
    TextButton(enabled = enabled, onClick = {
        prompts.singleOrNull()?.let(::select)
        open = true
    }) { Text(label, maxLines = 2, overflow = TextOverflow.Ellipsis) }
    if (!open) return
    val messageGroup = prompt?.takeIf { it.isMessageQuestion }
    val field = messageGroup?.fields?.getOrNull(fieldIndex)
    val draft = messageGroup?.let(drafts::questionDraft)
    val writable = enabled && answerAvailable && draft != null
    val complete = writable && draft?.messageAnswers() != null
    val modes = drafts.composerPage?.modes.orEmpty()
    val canQueue = complete && "queue" in modes
    val canSend = complete && ("direct" in modes || canQueue)
    fun collapse() {
        open = false
        if (messageGroup != null) {
            selected = null
            fingerprint = null
        }
    }
    fun decide(mode: String?) {
        collapse()
        messageGroup?.let { messageDecision(it, mode) }
    }
    AlertDialog(onDismissRequest = ::collapse, title = { Text(field?.question ?: "Agent requests") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                if (stale) Text("Request changed · select it again", color = Gold)
                if (messageGroup == null && (prompts.size > 1 || stale)) for (request in prompts) TextButton(onClick = { select(request) }) {
                    Text(if (request.isMessageQuestion) "Optional · ${request.fields.firstOrNull()?.question.orEmpty()}"
                        else listOfNotNull(request.workId, request.message.lineSequence().firstOrNull()).joinToString(" · "),
                        maxLines = 2)
                }
                if (messageGroup != null && field != null) {
                    val entry = draft?.fields?.get(field.ordinal) ?: QuestionFieldDraft()
                    Text("${fieldIndex + 1} of ${messageGroup.fields.size} · Optional", color = Muted)
                    if (!reader.workCurrent) Text("Answer in the original conversation", color = Gold)
                    for (option in field.choices) FilterChip(selected = entry.choice == option, enabled = writable,
                        onClick = { drafts.editQuestionField(messageGroup, field.ordinal, option.takeUnless { it == entry.choice }, entry.words) },
                        label = { Text(option) })
                    key(messageGroup.id, field.ordinal) {
                        OutlinedTextField(if (entry.choice == null) entry.words else "", { drafts.editQuestionField(messageGroup, field.ordinal, null, it) },
                            Modifier.fillMaxWidth().passageKeys({ decide("direct") }.takeIf { canSend }, { decide("queue") }.takeIf { canQueue },
                                ::collapse, null), enabled = writable, label = { Text(if (field.choices.isEmpty()) "Your answer" else "Custom answer") })
                        for (file in entry.files) DraftAttachmentChip(drafts, file, managed, writable) {
                            act { drafts.removeQuestionFile(messageGroup, file, field.ordinal) }
                        }
                    }
                    if (field.allowsAttachments) TextButton(enabled = writable && reader.workCurrent && drafts.questionPick(messageGroup, field.ordinal) != null,
                        onClick = { drafts.questionPick(messageGroup, field.ordinal)?.let(pickFile) }) { Text("Attach file") }
                    if (messageGroup.fields.size > 1) Row {
                        TextButton(enabled = fieldIndex > 0, onClick = { fieldIndex-- }) { Text("Previous") }
                        TextButton(enabled = fieldIndex < messageGroup.fields.lastIndex, onClick = { fieldIndex++ }) { Text("Next") }
                    }
                    TextButton(enabled = writable, onClick = { decide(null) }) { Text("Dismiss without answering") }
                    messageGroup.answerUnavailableReason?.let { Text(it, color = Gold) }
                } else if (prompt != null && !prompt.isMessageQuestion) {
                    prompt.workId?.let { Text("Work $it", color = Gold) }
                    Text(prompt.message)
                    prompt.instructions?.let { Text(it, color = Muted, style = MaterialTheme.typography.labelMedium) }
                    for (option in prompt.choices) FilterChip(selected = choice == option, onClick = {
                        if (choice != option) note = TextFieldValue()
                        choice = option.takeUnless { it == choice && (freeText || formState != null) }
                        saveWords()
                    },
                        enabled = enabled && answerAvailable, label = { Text(option) })
                    if (answerAvailable && selectedChoice != null && prompt.allowsNote) {
                        OutlinedTextField(note, {
                            note = it
                            saveWords()
                        }, Modifier.fillMaxWidth(), enabled = enabled, label = { Text("Optional note") })
                    }
                    if (offer != null) {
                        if (formState != null && selectedChoice == null) PassageActionForm(offer, formState)
                        else Text(if (formState == null) "Unsupported form · ${offer.title}" else offer.title)
                    } else if (freeText) OutlinedTextField(if (choice == null) words else TextFieldValue(), {
                        words = it
                        choice = null
                        note = TextFieldValue()
                        saveWords()
                    },
                        Modifier.fillMaxWidth(), enabled = enabled, label = { Text(if (prompt.choices.isEmpty()) "Your answer" else "Custom answer") })
                    else if (prompt.choices.isEmpty() && answerAvailable) Text("No answer options available", color = Muted)
                    if (freeText && prompt.allowsAttachments) {
                        for (file in files) DraftAttachmentChip(drafts, file, live = managed, removable = enabled) {
                            act { drafts.removeQuestionFile(prompt, file) }
                        }
                        TextButton(enabled = enabled && selectedChoice == null && drafts.questionPick(prompt) != null,
                            onClick = { drafts.questionPick(prompt)?.let(pickFile) }) { Text("Attach file") }
                        if (selectedChoice != null) Text("Tap the selected choice again to use a custom answer.", color = Muted)
                    }
                    if (!managed) Text("Reconnect to the live conversation to answer", color = Gold)
                    prompt.answerUnavailableReason?.let { Text(it, color = Gold) }
                }
            }
        },
        confirmButton = {
            if (messageGroup != null) Row {
                TextButton(enabled = canQueue, onClick = { decide("queue") }) { Text("Queue") }
                TextButton(enabled = canSend, onClick = { decide("direct") }) { Text("Send answers") }
            } else if (answerAvailable) Row {
                if (prompt.allowsSkip && files.isEmpty()) TextButton(enabled = enabled, onClick = { submit(prompt, "", "") }) { Text("Skip question") }
                TextButton(enabled = enabled && response != null && (response.isNotBlank() || files.isNotEmpty()) &&
                    (files.isEmpty() || selectedChoice == null) &&
                    '\u0000' !in response && '\u0000' !in selectedNote &&
                    response.encodeToByteArray().size + selectedNote.encodeToByteArray().size <= REVIEW_PAYLOAD_BYTES,
                    onClick = { submit(prompt, requireNotNull(response), selectedNote) }) { Text(if (offer != null && selectedChoice == null) "Submit form" else "Answer") }
            }
        },
        dismissButton = { TextButton(onClick = ::collapse) { Text(if (messageGroup != null) "Collapse" else "Back") } })
}

@Composable internal fun SavedComposer(drafts: SessionDrafts, initial: Composer, targetIdentity: (MachineHandle, JsonObject) -> AgentIdentity,
    pick: (ReviewAttachmentPick) -> Unit, close: () -> Unit) {
    val scope = rememberCoroutineScope()
    var composer by rememberSaveable(drafts.pane.toString(), initial) { mutableStateOf(initial) }
    var busy by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    val target = drafts.composerPage?.target
    val profile = target?.let { targetIdentity(drafts.pane.lifetime.machine, it) }
    AlertDialog(onDismissRequest = close, title = { Text("Saved draft") }, text = {
        Column(Modifier.verticalScroll(rememberScrollState())) {
            Text(listOfNotNull(profile?.mark(), target?.word("thread")).joinToString(" · "))
            ComposerPanel(drafts, composer, profile?.words().orEmpty(), busy || drafts.readingAttachment, false, targetIdentity,
                onComposer = { composer = it }, act = { block ->
                    if (!busy) {
                        busy = true
                        scope.launch { try { guarded({ notice = it }, block) } finally { busy = false } }
                    }
                }, jump = { notice = "Reconnect to open this citation" }, onAttachmentPick = pick, onWorkspacePick = null,
                onThreadPick = null, onSideChat = null, onHistory = null, cwd = null, fieldFocus = Modifier, currentLines = null, escape = close)
            notice?.let { Text(it, color = Gold) }
        }
    }, confirmButton = { TextButton(onClick = close) { Text("Done") } })
}

@OptIn(ExperimentalLayoutApi::class)
@Composable private fun ComposerPanel(drafts: SessionDrafts, composer: Composer, name: String, busy: Boolean, live: Boolean,
    targetIdentity: (MachineHandle, JsonObject) -> AgentIdentity, onComposer: (Composer) -> Unit, act: (suspend () -> Unit) -> Unit, jump: (ReviewCitation) -> Unit,
    onAttachmentPick: (ReviewAttachmentPick) -> Unit, onWorkspacePick: (() -> Unit)?, onThreadPick: (() -> Unit)?,
    onSideChat: (suspend (SideChatCommand?) -> Unit)?, onHistory: (() -> Unit)?, cwd: String?, fieldFocus: Modifier, onFeedback: ((WorkControl) -> Unit)? = null,
    currentLines: (suspend (ReviewComment) -> CurrentLines)?, escape: () -> Unit) {
    val resolver = androidx.compose.ui.platform.LocalContext.current.contentResolver
    val page = drafts.composerPage
    val modes = if (live) page?.modes.orEmpty() else page?.modes.orEmpty().filter { it == "queue" }
    val unavailable = if (live) page?.unavailableModes.orEmpty() else emptyMap()
    val note = composer == Composer.Note
    val field = if (note) drafts.note else drafts.main
    var savedQuote by remember { mutableStateOf<ReviewComment?>(null) }
    savedQuote?.let { SavedCodeQuote(it, currentLines) { savedQuote = null } }
    val files = drafts.attachments(note)
    val threadReferences = drafts.threadReferences(note)
    val referencesCurrent = drafts.threadReferencesCurrent(note)
    val types = drafts.attachmentTypes(note, offline = !live)
    val heldMain = !note && drafts.mainOnPhone
    val unsettled = if (note) drafts.notePending else drafts.mainPending && !heldMain
    val sideCommand = !unsettled && !page?.environmentId.isNullOrBlank() &&
        sideChatQuestion(field.segments.firstOrNull()?.text) != null
    val plain = drafts.plainComposer(note)
    val trimmed = plain?.trim(Char::isPromptSpace).orEmpty()
    val command = trimmed.takeWhile { !it.isPromptSpace() }
    val usageCommand = trimmed.equals("/usage-limits", ignoreCase = true)
    val feedbackCommand = page?.conversation?.provider.equals("Codex", ignoreCase = true) && command.equals("/feedback", ignoreCase = true)
    var report by remember(drafts, page?.epoch) { mutableStateOf<ProfileQuota?>(null) }
    val clearCommand = !note && !unsettled && drafts.isClearCommand()
    val goalCommand = drafts.goalCommand(note)
    val compactCommand = drafts.explicitCompactCommand(note)
    val fresh = !note && (if (heldMain) drafts.queuedMain?.send?.freshArm else drafts.freshArm) != null && !compactCommand && !goalCommand
    val resumeCompaction = if (live && !heldMain && !clearCommand && !sideCommand) drafts.resumeCompaction(note) else null
    val directLabel = when {
        clearCommand -> "Start fresh on next message"
        sideCommand -> "Open side chat"
        goalCommand -> "Run goal command"
        resumeCompaction != null && !drafts.keepingHistory -> "Compact and send"
        fresh && !page?.currentRoot.isNullOrEmpty() -> "Queue fresh turn"
        page?.currentRoot.isNullOrEmpty() -> "Send"
        page?.conversation?.provider.equals("Claude", ignoreCase = true) -> "Steer if possible"
        else -> "Steer"
    }
    val recoveries = drafts.attachmentRecoveries(note)
    var outcome by rememberSaveable(drafts.pane.toString(), composer) { mutableStateOf<String?>(null) }
    val queueFeedback = (drafts.phoneQueueFeedback[note] as? PhoneQueueFeedback.Observed)?.takeIf {
        it.receipt.target == page?.target && it.receipt.epoch == page?.epoch
    }
    var sendingFiles by remember { mutableStateOf(false) }
    val send: (String) -> Unit = { mode -> act {
        if (usageCommand) {
            report = drafts.conversationLimits(note, requireNotNull(plain))
            return@act
        }
        if (feedbackCommand) {
            val offer = page?.availableActions?.singleOrNull { it.operation == "feedback.upload" && it.reason == null }
            val target = page?.target
            val epoch = page?.epoch
            if (offer == null || target == null || epoch == null || onFeedback == null) outcome = "Feedback unavailable for this Codex session"
            else onFeedback(WorkControl(reviewId(), target, epoch, offer,
                arguments = buildJsonObject { put("reason", trimmed.drop(command.length).trim(Char::isPromptSpace)) },
                feedbackDraft = FeedbackDraft(requireNotNull(plain), note, page.editor?.revision)))
            return@act
        }
        if (clearCommand) {
            drafts.submitClear()
            outcome = null
            drafts.clearPhoneQueueFeedback(note)
            return@act
        }
        if (sideCommand) {
            if (mode == "direct" && onSideChat != null) onSideChat(drafts.sideChatCommand(note))
            return@act
        }
        if (mode == "queue" && !unsettled) {
            drafts.queueOnPhone(note)
            outcome = null
            if (live) drafts.replayOnPhone()
            return@act
        }
        drafts.clearPhoneQueueFeedback(note)
        sendingFiles = files.isNotEmpty() && !unsettled
        try {
            val receipt = if (note) drafts.sendNote(mode) else drafts.sendMain(mode)
            outcome = receiptLabel(receipt, name)
        } finally {
            sendingFiles = false
        }
    } }
    val canSend = !busy && !unsettled && !heldMain && referencesCurrent && (!field.value.text.all(Char::isPromptSpace) || files.isNotEmpty())
    fun supports(mode: String) = page?.offersDelivery(if (compactCommand) "queue" else mode, fresh) == true &&
        (!compactCommand || COMPOSER_COMPACTION_CAPABILITY in page.capabilities) &&
        page.attachmentProblem(mode, fresh, files.map { it.descriptor }) == null
    val direct = { send("direct") }.takeIf { live && canSend &&
        if (goalCommand) page?.capabilities?.contains(COMPOSER_GOAL_CAPABILITY) == true else if (clearCommand || usageCommand || feedbackCommand) true else if (sideCommand) onSideChat != null && !drafts.sideChatPending else supports("direct") }
    val queue = { send("queue") }.takeIf { canSend && !usageCommand && !feedbackCommand && !sideCommand && !clearCommand && supports("queue") }
    val density = LocalDensity.current
    val imeHeight = WindowInsets.ime.getBottom(density)
    val compact = imeHeight > 0 && LocalWindowInfo.current.containerSize.height - imeHeight < with(density) { 600.dp.roundToPx() }
    var showMore by remember(compact) { mutableStateOf(false) }
    report?.let { profile ->
        AlertDialog(onDismissRequest = { report = null }, title = { Text("Usage limits") },
            text = { Column(Modifier.verticalScroll(rememberScrollState())) {
                Text(profile.identity.mark())
                if (profile.state == QuotaReadState.Ready) AccountAllowanceWindows(profile, java.time.Instant.now())
                else Text("Allowance unavailable for this account")
            } }, confirmButton = { TextButton(onClick = { report = null }) { Text("Done") } })
    }

    Column(Modifier.fillMaxWidth().background(RaisedSurface).padding(horizontal = 8.dp, vertical = 4.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            FilterChip(selected = !note, onClick = { onComposer(Composer.Main) },
                modifier = Modifier.semantics { contentDescription = "message to $name" }, label = { Text("message") })
            val pendingNotes = if (note) emptyList() else drafts.attachmentRecoveries(true)
            val status = when {
                pendingNotes.any { it.refused } -> " · refused"
                pendingNotes.any { it.recalled } -> " · recalled"
                else -> ""
            }
            FilterChip(selected = note, onClick = { onComposer(Composer.Note) },
                modifier = Modifier.semantics { contentDescription = "note to $name$status" }, label = { Text("note$status") })
            if (compact) {
                Spacer(Modifier.weight(1f))
                TextButton(onClick = { showMore = !showMore }) { Text(if (showMore) "Fewer actions" else "More") }
            }
        }
        if (!compact) cwd?.let { Text(it, color = Muted, style = MaterialTheme.typography.labelSmall, maxLines = 1,
            overflow = TextOverflow.StartEllipsis) }
        if (!note && drafts.base?.pending != null) Text("sending · words you type now stay on this phone", color = Muted,
            style = MaterialTheme.typography.labelSmall)
        SegmentField(field, if (note) "private until sent or queued to this agent · main draft kept" else "shared draft",
            onChange = {
                try { if (note) drafts.editNote(it) else drafts.editMain(it) }
                catch (failure: ReviewCallFailure) { outcome = failure.message }
                catch (_: IOException) { outcome = "private draft could not be saved" }
            }, onCitation = jump, onReviewComment = { savedQuote = it },
            modifier = fieldFocus.passageKeys(direct, queue, escape, onHistory.takeUnless { busy }),
            threadReferences = threadReferences, compact = compact, enabled = !heldMain, readOnly = drafts.priorVisitDraft != null,
            onPasteReference = if (busy || unsettled || heldMain) null else { range, clip ->
                val saved = field.saved()
                act {
                    val skipped = drafts.pasteComposerFragment(note, saved, range, clip)
                    if (skipped != 0) outcome = "Kept unavailable references as text · $skipped"
                }
            },
            onPasteFiles = if (busy || unsettled || heldMain || types.isEmpty()) null else { uris ->
                drafts.attachmentPick(note, offline = !live)?.let { pick ->
                    act { drafts.addAttachments(pick, resolver, uris) }
                }
            },
            onPaste = { value, range, text ->
                val bytes = text.encodeToByteArray()
                val overflow = value.text.length.toLong() - range.length + text.length > PROMPT_CHARS
                val pick = drafts.attachmentPick(note, offline = !live)
                when {
                    text.isEmpty() || bytes.size < 32 * 1024 && !overflow -> false
                    pick != null && FILE_MEDIA_TYPE in pick.types && !unsettled && !busy &&
                        bytes.size <= FILE_LIMIT -> {
                        val original = field.segments
                        act {
                            val added = drafts.attachPastedText(note, original, range, bytes, pick)
                            outcome = "Attached $added · choose Paste as text to keep it inline"
                        }
                        true
                    }
                    overflow -> { outcome = PROMPT_LIMIT_NOTICE; true }
                    else -> false
                }
            })
        if (live && !busy) {
            drafts.pullRequestPick(note)?.let { pick ->
                PullRequestComposer(drafts = drafts, pick = pick, field = field)
            }
        }
        if (note) drafts.noteFromAnotherConversation?.let { original ->
            Text("Recovered from ${targetIdentity(drafts.pane.lifetime.machine, original.target).words()} · ${original.target.word("thread")}", color = Gold)
            val target = page?.target
            val epoch = page?.epoch
            if (target != null && epoch != null && original.items.isEmpty() && files.none { it.source != null }) {
                TextButton(enabled = !busy, onClick = { act { drafts.useNoteHere(target, epoch) } }) {
                    Text("Use as a new note in ${targetIdentity(drafts.pane.lifetime.machine, target).words()} · ${target.word("thread")}")
                }
            }
        }
        if (fresh) Row(verticalAlignment = Alignment.CenterVertically) {
            Text(if (heldMain) "Queued message starts a fresh context" else "Next message starts a fresh context", color = Gold, style = MaterialTheme.typography.labelMedium)
            if (!heldMain) TextButton(enabled = !busy && !unsettled, onClick = drafts::cancelFresh) { Text("Cancel") }
        }
        if (resumeCompaction != null) Row(verticalAlignment = Alignment.CenterVertically) {
            Text("${java.text.NumberFormat.getIntegerInstance().format(resumeCompaction.usedTokens)} tokens",
                modifier = Modifier.weight(1f), color = Muted, style = MaterialTheme.typography.labelMedium)
            TextButton(enabled = !busy && !unsettled, onClick = { drafts.chooseKeepHistory(!drafts.keepingHistory) }) {
                Text(if (drafts.keepingHistory) "Compact first" else "Keep full history")
            }
        }
        val queueOutcome = queueFeedback?.receipt?.let { receiptLabel(it, name) }
        (if (sendingFiles) "sending attachments…" else outcome ?: queueOutcome)?.let {
            Text(it, color = Muted, style = MaterialTheme.typography.labelMedium)
            queueFeedback?.preview?.takeIf { outcome == null }?.let { line ->
                Text(line, maxLines = 1, overflow = TextOverflow.Ellipsis, color = Bone)
            }
        }
        for (message in drafts.outbox.filter { it.note == note }) {
            val sending = drafts.sendingOnPhone == message.send.id
            val removable = !sending && (!message.submitted || message.failure != null)
            val receipt = queueFeedback?.receipt?.takeIf { it.actionId == message.send.id }
            val waitReason = drafts.outboxWait?.takeIf { it.first == message.send.id }?.second
            val status = message.failure ?: receipt?.let { receiptLabel(it, name) } ?: waitReason ?: when {
                message != drafts.outbox.firstOrNull { it.failure == null } -> "waiting for an earlier message"
                message.submitted -> "checking delivery"
                sending -> "sending"
                else -> "queued on this phone"
            }
            if (receipt == null || outcome != null || sendingFiles) {
                Text("$status · " + (message.words.fieldText().takeIf { it.isNotBlank() }
                    ?: message.files.firstOrNull()?.descriptor?.name.orEmpty()), maxLines = 2, color = Gold)
            } else if (waitReason != null) {
                Text(waitReason, color = Muted, style = MaterialTheme.typography.labelMedium)
            }
            if (removable) Row {
                TextButton(enabled = !busy, onClick = { act { drafts.cancelOnPhone(message) } }) { Text("Cancel queued message") }
                if (note && field.segments.isEmpty() && files.isEmpty()) {
                    TextButton(enabled = !busy, onClick = { act { drafts.restorePhoneNote(message) } }) { Text("Return to note") }
                }
            }
        }
        drafts.lost.forEachIndexed { index, lost ->
            Column(Modifier.fillMaxWidth().background(DeepSurface).padding(8.dp)) {
                Text("not saved · written at revision ${lost.baseRevision}", color = Gold, style = MaterialTheme.typography.labelSmall)
                Text(lost.segments.joinToString("") { it.text ?: it.pullRequest?.let { pr -> "[#${pr.number}]" } ?: it.reviewComment?.let { q -> "[${q.chip()}]" } ?: "[${it.citation!!.text.take(24)}]" }, color = Bone)
                Row {
                    TextButton(onClick = { act { drafts.reapply(index) } }) { Text("Reapply at caret") }
                    TextButton(onClick = { drafts.discardLost(index) }) { Text("Discard") }
                }
            }
        }
        if (files.isNotEmpty()) {
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                for (file in files) {
                    DraftAttachmentChip(drafts, file, live, removable = !busy && !unsettled) {
                        act { drafts.removeAttachment(note, file) }
                    }
                }
            }
            if (modes.none(::supports)) {
                val parts = files.map { it.descriptor }
                val reason = modes.firstNotNullOfOrNull { page?.attachmentProblem(it, fresh, parts) }
                Text(reason ?: "attachments unavailable in this turn", color = Muted)
            }
        }
        if (threadReferences.isNotEmpty()) {
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                for (reference in threadReferences) {
                    InputChip(selected = false, enabled = !busy && !unsettled,
                        onClick = { act { drafts.removeThreadReference(note, reference) } },
                        label = { Text("Remove thread · ${reference.label}") })
                }
            }
        }
        if (!referencesCurrent) Text("Selected threads are unavailable in this conversation or epoch", color = Gold)
        if (recoveries.isNotEmpty()) {
            val notice = recoveries.map {
                when {
                    note && it.recalled -> "note recalled"
                    note -> "note refused"
                    it.recalled -> "queue recalled"
                    else -> "queue refused"
                }
            }.distinct().joinToString(" · ")
            val blocked = when {
                recoveries.any { drafts.canRestoreQueuedAttachments(note, it) } -> ""
                files.isNotEmpty() || threadReferences.isNotEmpty() -> " · remove current attachments and threads to restore"
                note && field.segments.isNotEmpty() -> " · clear the current note to restore"
                else -> ""
            }
            Text(notice + blocked, color = Gold, style = MaterialTheme.typography.labelSmall)
            Column(Modifier.heightIn(max = 144.dp).verticalScroll(rememberScrollState())) {
                for (entry in recoveries) {
                    val recoveredThreads = drafts.recoveryThreadReferences(note, entry)
                    val canRestore = drafts.canRestoreQueuedAttachments(note, entry)
                    val label = (entry.files.map { it.descriptor.name } + recoveredThreads.map { it.label }).joinToString(" + ")
                    val noteSuffix = if (label.isEmpty()) "" else " · $label"
                    val action = when {
                        note && entry.recalled -> "Restore recalled note$noteSuffix"
                        note -> "Restore refused note$noteSuffix"
                        entry.recalled -> "Restore recalled $label"
                        else -> "Restore $label"
                    }
                    TextButton(enabled = !busy && !unsettled && canRestore, onClick = {
                        act { drafts.restoreQueuedAttachments(note, entry) }
                    }) { Text(action) }
                }
            }
        }
        Row(Modifier.horizontalScroll(rememberScrollState())) {
            if ("direct" in modes || "direct" in unavailable || unsettled || sideCommand || clearCommand || fresh) Button(enabled = direct != null || unsettled && !busy, onClick = { send("direct") }) {
                Text(if (unsettled) "Check delivery" else directLabel)
            }
            if ("queue" in modes || "queue" in unavailable) TextButton(enabled = queue != null, onClick = { send("queue") }) { Text("Queue") }
            if (types.isNotEmpty() && !unsettled && !heldMain) TextButton(enabled = !busy && files.size < ATTACHMENT_COUNT, onClick = {
                drafts.attachmentPick(note, offline = !live)?.let(onAttachmentPick)
            }) { Text("Attach file") }
            if (unsettled) TextButton(enabled = !busy, onClick = { drafts.abandon(note); outcome = null }) { Text("Start fresh") }
            if (modes.isEmpty() && unavailable.isEmpty() && !unsettled) {
                Text("message controls unavailable", Modifier.padding(12.dp), color = Muted)
            }
        }
        if (!compact || showMore) FlowRow(Modifier.fillMaxWidth()) {
            if (onHistory != null) TextButton(enabled = !busy, onClick = onHistory) { Text("History") }
            if (onWorkspacePick != null) TextButton(enabled = !busy, onClick = onWorkspacePick) { Text("Cite file") }
            if (onThreadPick != null) TextButton(enabled = !busy, onClick = onThreadPick) {
                Text("Link thread")
            }
            key(drafts, composer, page?.epoch) {
                ComposerDictation(!busy && !unsettled) { words ->
                    val value = field.value
                    val start = value.selection.min
                    val text = value.text.replaceRange(start, value.selection.max, words)
                    val next = TextFieldValue(text, TextRange(start + words.length))
                    try { if (note) drafts.editNote(next) else drafts.editMain(next) }
                    catch (failure: ReviewCallFailure) { outcome = failure.message }
                    catch (_: IOException) { outcome = "private draft could not be saved" }
                }
            }
            if (onSideChat != null) TextButton(enabled = !busy, onClick = { act { onSideChat(null) } }) {
                Text(if (drafts.sideChatPending) "Check side chat" else "Side chat")
            }
        }
        for ((mode, label) in listOf("direct" to directLabel, "queue" to "Queue")) {
            val reason = unavailable[mode]?.takeIf { it.isNotBlank() && mode !in modes } ?: continue
            Text("$label · ${reason.modeUnavailableLabel()}", color = Muted, style = MaterialTheme.typography.labelSmall)
        }
    }
}
