package dev.niels.skidbladnir

import android.content.Context
import android.view.View
import android.view.WindowInsets as PlatformWindowInsets
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsBottomHeight
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.minimumInteractiveComponentSize
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.view.doOnPreDraw
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewOutcomeReceiver
import androidx.webkit.WebViewStartUpConfig
import androidx.webkit.WebViewStartUpResult
import androidx.webkit.WebViewStartupException
import kotlin.coroutines.resume
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.asExecutor
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull

/** The page exists and is still attachable, so its font and recovery surfaces are live. */
internal fun terminalPageLive(connection: TerminalUiStatus): Boolean = when (connection) {
    TerminalUiStatus.Connecting, is TerminalUiStatus.Connected -> true
    TerminalUiStatus.Preparing, is TerminalUiStatus.ReconnectRequired -> false
}

/** One admission for the sheet's three controls and for the write they order: page live, no write in flight, a real step in range. */
internal fun terminalTextSizeStepAdmissible(
    textSize: TerminalTextSizeState.Ready,
    connection: TerminalUiStatus,
    nominalSp: Int,
): Boolean = terminalPageLive(connection) && textSize.write != TerminalTextSizeWrite.Pending &&
    nominalSp != textSize.nominalSp && nominalSp in TERMINAL_TEXT_SIZE_RANGE_SP

/** The sheet shows only over a live page, so a lost attachment closes it. */
internal fun terminalTextSizeSheet(
    textSize: TerminalTextSizeState,
    connection: TerminalUiStatus,
): TerminalTextSizeState.Ready? =
    (textSize as? TerminalTextSizeState.Ready)?.takeIf { it.sheetOpen && terminalPageLive(connection) }

@Composable
internal fun TerminalScreen(
    state: SkidbladnirUiState.Terminal,
    controller: SkidbladnirController,
    rendererReady: Boolean,
    onRendererReady: () -> Unit,
    onDetach: () -> Unit,
) {
    var modifiers by remember(state.attempt) { mutableStateOf(TerminalModifiers()) }
    val sheet = remember(state.attempt) { NavigationSelection(false, controller::claimNavigation) }
    var sessionSheet by sheet
    val target = state.target
    val pane = state.attempt.rawPane
    val paneAvailable = state.attempt.rawPaneAvailable
    val view = LocalView.current
    val startRenderer = !rendererReady && paneAvailable && state.attempt.status == TerminalUiStatus.Preparing
    LaunchedEffect(state.attempt, view, startRenderer) {
        if (!startRenderer) return@LaunchedEffect
        awaitTerminalDraw(view)
        val started = withTimeoutOrNull(10_000L) { startTerminalRenderer(view.context.applicationContext) }
        if (started != null) onRendererReady()
        else state.attempt.reconnectRequired("The terminal renderer could not start.")
    }
    val openNotice = target.session.openNotice
    val inputAdmissible = state.attempt.rawInputAllowed && terminalInputAdmissible(state.attempt.status, state.attempt.viewport)
    val textSizeSheet = terminalTextSizeSheet(state.textSize, state.attempt.status)
    val recovering = terminalPageLive(state.attempt.status) && state.attempt.viewport == TerminalViewport.TooSmall
    val inventory = state.machine.inventory
    val observed = if (sessionSheet || inventory is InventoryState.Fresh) inventory.observedSession(target.session) else null
    val execution = state.machine.executionContext(target.session, observed)
    val owner = state.machine.machine.label.text
    // Where typed input runs, which is the rail's one safety fact: an ssh/mosh
    // pane executes on its destination, never on the machine owning the pane.
    val place = if (pane != null) "$owner · ${pane.windowIndex}:${pane.paneIndex}" else when (execution) {
        is ExecutionContext.Local -> owner
        is ExecutionContext.Remote -> "${execution.machine.label.text} via $owner"
        ExecutionContext.RemoteUnknown -> "remote via $owner"
    }
    val choosing = pane == null && target.session.open.kind == "choosePane"
    val presence = if (choosing) "choose a pane" else terminalPresence(state.attempt.status)

    // The screen is the sole inset owner: the rail pads the status bar and a
    // band under the deck fills the navigation bar or keyboard inset, so both
    // strata reach the top and bottom edges and the terminal keeps the space
    // between. Side insets stay Ink.
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(Ink)
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal)),
    ) {
        TerminalRail(
            controller = controller,
            name = target.session.tmuxName,
            place = place,
            presence = if (target.visitStore != null && !state.machine.canMutate) "$presence · session list out of date" else presence,
            presenceColor = terminalPresenceColor(state.attempt.status),
            onDetach = onDetach,
            onConversation = controller::returnToConversation.takeIf { state.excerptDestination != null },
            parentName = target.session.parent?.let { controller.sessionAt(it.machine, it)?.tmuxName },
            onParent = { controller.openParent(target) },
            onSession = { sessionSheet = true },
        )

        // The recovery overlay sits over the terminal area and the key deck
        // together, so it never changes the WebView's measured bounds and its
        // controls stay reachable even at zero terminal height.
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f),
        ) {
            Column(modifier = Modifier.fillMaxSize()) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .weight(1f),
                ) {
                    val textSize = state.textSize
                    if (rendererReady && paneAvailable && textSize is TerminalTextSizeState.Ready) {
                        val selectedKey = state.attempt.preparedPage ?: state.attempt
                        for (pageKey in listOfNotNull(state.stagedShellPage, selectedKey)) key(pageKey) {
                            val selected = pageKey == selectedKey
                            AndroidView(
                                modifier = Modifier.fillMaxSize().alpha(if (selected) 1f else 0f),
                                factory = { context ->
                                    LockedTerminalWebView(context, textSize.nominalSp, prepared = !selected) {
                                        (pageKey as? ShellPagePreparation)?.let(controller::discardShellPreparation)
                                    }
                                },
                                update = { view ->
                                    view.setTextSize(textSize.nominalSp)
                                    val bound = selected && view.bind(
                                        state.attempt,
                                        onAttachSelection = if (state.excerptDestination != null) { capture ->
                                            controller.attachTerminalSelection(state.attempt, capture)
                                        } else null,
                                        onModifiersChanged = { modifiers = it },
                                    )
                                    view.isEnabled = bound && inputAdmissible
                                    if (!view.isEnabled) view.clearFocus()
                                },
                                onRelease = LockedTerminalWebView::dispose,
                            )
                        }
                    }

                    if (openNotice == null && !paneAvailable) {
                        Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp)) {
                            if (pane != null) Text("Selected pane is no longer available.", color = Muted)
                            RawPaneRows(state, controller)
                            TextButton(onClick = controller::refreshRawPanes) { Text("Refresh panes") }
                        }
                    } else if (paneAvailable && textSize == TerminalTextSizeState.Unavailable &&
                        state.attempt.status !is TerminalUiStatus.ReconnectRequired
                    ) {
                        TextSizeUnavailable(onRetry = controller::retryTextSizeRead)
                    } else if (paneAvailable) when (val connection = state.attempt.status) {
                        TerminalUiStatus.Preparing -> TerminalWaiting("Preparing terminal…")
                        TerminalUiStatus.Connecting -> if (!recovering) TerminalWaiting("Connecting…")
                        is TerminalUiStatus.Connected -> if (state.attempt.resizeRejected) TerminalWaiting("Enlarge to fit the terminal.")
                        is TerminalUiStatus.ReconnectRequired -> ReconnectPanel(
                            machineLabel = state.machine.machine.label,
                            message = connection.message,
                            actionAdmissible = terminalActionAdmissible(state.machine.canMutate, state.attempt.status),
                            onReattach = controller::reattachTerminal,
                            onSessions = onDetach,
                        )
                    }
                }

                if (!choosing) TerminalKeyDeck(
                    modifiers = modifiers,
                    enabled = inputAdmissible,
                    onAccessory = state.attempt::sendAccessory,
                )
            }

            if (recovering) {
                TerminalTooSmall(onTextSize = controller::openTextSize)
            }
            openNotice?.let { TerminalWaiting(it) }

        }
        // The deck's ground continues under the navigation bar or keyboard.
        // A separate band, not deck padding, so the recovery overlay above
        // stays bounded by the visible area and its actions remain reachable.
        Spacer(
            Modifier
                .fillMaxWidth()
                .background(RaisedSurface)
                .windowInsetsBottomHeight(WindowInsets.safeDrawing),
        )
    }

    if (sessionSheet) {
        TerminalSessionSheet(
            state = state,
            observedPane = observed?.takeIf { it.activePaneId == state.target.session.activePaneId },
            execution = execution,
            place = place,
            presence = presence,
            controller = controller,
            onDismiss = { sessionSheet = false },
        )
    }
    state.close?.let { close ->
        CloseConfirmation(
            state = close,
            actionAdmissible = terminalActionAdmissible(state.machine.canMutate, state.attempt.status) ||
                close.operation != null && state.machine.access == MachineAccess.Ready,
            onDismiss = controller::dismissClose,
            onConfirm = controller::confirmClose,
            terminalInput = true,
        )
    }
    state.rename?.let { RenameSheet(it, state, controller) }
    textSizeSheet?.let { TerminalTextSizeSheet(it, state.attempt.status, controller) }
}

private suspend fun awaitTerminalDraw(view: View): Unit = suspendCancellableCoroutine { continuation ->
    val afterDraw = Runnable { continuation.resume(Unit) }
    // A posted continuation runs after the traversal that paints the native terminal chrome.
    val listener = view.doOnPreDraw { view.post(afterDraw) }
    continuation.invokeOnCancellation {
        listener.removeListener()
        view.removeCallbacks(afterDraw)
    }
    view.invalidate()
}

private suspend fun startTerminalRenderer(context: Context): WebViewStartUpResult? {
    val startup = CompletableDeferred<WebViewStartUpResult?>()
    val executor = Dispatchers.IO.asExecutor()
    val config = WebViewStartUpConfig.Builder { task ->
        executor.execute {
            try {
                task.run()
            } catch (_: RuntimeException) {
                // Older providers can throw in AndroidX's fallback before returning a typed error.
                startup.complete(null)
            }
        }
    }.build()
    val receiver = object : WebViewOutcomeReceiver<WebViewStartUpResult, WebViewStartupException> {
        override fun onResult(result: WebViewStartUpResult) { startup.complete(result) }
        override fun onError(error: WebViewStartupException) { startup.complete(null) }
    }
    try {
        WebViewCompat.startUpWebView(context, config, receiver)
    } catch (_: RuntimeException) {
        return null
    }
    return startup.await()
}

// The whole top chrome: one stratum, one row. Detach leads; the rest of the
// row is the session's identity and opens the session sheet, which holds
// every rarer fact and action. Nothing here may grow a second row: the
// terminal takes every pixel the rail and the deck leave (architecture.md, phone
// terminal invariant 7).
@Composable
private fun TerminalRail(
    controller: SkidbladnirController,
    name: String,
    place: String,
    presence: String,
    presenceColor: Color,
    onDetach: () -> Unit,
    onConversation: (() -> Unit)?,
    parentName: String?,
    onParent: () -> Unit,
    onSession: () -> Unit,
) {
    Surface(color = DeepSurface, modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Top))
                .heightIn(min = 48.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .clickable(
                        interactionSource = null,
                        indication = AngularIndication(NidavellirShapes.Chip),
                        onClick = onDetach,
                    )
                    .minimumInteractiveComponentSize()
                    .padding(horizontal = 12.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text("Detach", color = Gold, style = MaterialTheme.typography.labelLarge)
            }
            if (onConversation != null) TextButton(onClick = onConversation) {
                Text("Conversation")
            }
            if (parentName != null) TextButton(onClick = onParent) { Text("↑ ${parentName.take(12)}", maxLines = 1) }
            CloseDetailsButton(controller)
            Row(
                modifier = Modifier
                    .weight(1f)
                    .clickable(
                        interactionSource = null,
                        indication = AngularIndication(NidavellirShapes.Chip),
                        onClick = onSession,
                    )
                    .heightIn(min = 48.dp)
                    .padding(start = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(1f)) {
                    Text(
                        text = name,
                        color = Bone,
                        style = MaterialTheme.typography.bodyMedium,
                        fontFamily = NidavellirType.Data,
                        fontWeight = FontWeight.SemiBold,
                        maxLines = 1,
                        overflow = TextOverflow.MiddleEllipsis,
                    )
                    // The host truncates before presence does, and only an
                    // anomaly spends colour: the resting state stays Muted.
                    Row {
                        Text(
                            text = place,
                            color = Muted,
                            style = MaterialTheme.typography.labelSmall,
                            fontFamily = NidavellirType.Data,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                        Text(
                            text = " · $presence",
                            color = presenceColor,
                            style = MaterialTheme.typography.labelSmall,
                            fontFamily = NidavellirType.Data,
                            maxLines = 1,
                        )
                    }
                }
                Text(
                    text = "⋯",
                    color = Gold,
                    style = MaterialTheme.typography.headlineSmall,
                    modifier = Modifier.padding(horizontal = 16.dp),
                )
            }
        }
    }
}

// Everything the rail does not show; each row routes to the sheet or confirmation that owns its action.
@Composable
private fun RawPaneRows(
    state: SkidbladnirUiState.Terminal,
    controller: SkidbladnirController,
    onDismiss: () -> Unit = {},
) {
    val panes = state.target.session.rawPanes.filter(state.target.session::permitsPane)
    if (panes.isEmpty() && state.target.session.direct) {
        Text("Current terminal · ${state.target.session.activePaneId}", color = Muted)
    } else if (panes.isEmpty()) {
        Text("No Skid-owned shell panes. Use SSH or Mosh for unmanaged shells.", color = Muted)
    } else {
        Text("Shell panes", color = Muted, modifier = Modifier.padding(horizontal = 16.dp))
        for (pane in panes) {
            val selected = state.attempt.rawPane?.sameBinding(pane) == true
            ActionRow(
                pane.label + if (selected) " · selected" else "",
                onDismiss,
                state.machine.canMutate && state.stop == null && !state.shellPending && !selected,
            ) { controller.selectRawPane(pane) }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun TerminalSessionSheet(
    state: SkidbladnirUiState.Terminal,
    observedPane: TmuxSession?,
    execution: ExecutionContext,
    place: String,
    presence: String,
    controller: SkidbladnirController,
    onDismiss: () -> Unit,
) {
    val owner = state.machine.machine.label.text
    val session = state.target.session
    val notifications by controller.notificationView.collectAsState()
    val status = sessionStatusContent(state.machine, state.target, notifications, observedPane)
    val foregroundShown = state.attempt.rawPane?.paneId?.let { it == session.activePaneId } ?: true
    val actionAdmissible = terminalActionAdmissible(state.machine.canMutate, state.attempt.status)
    // A checking rename keeps `rename` set after its sheet hides; rows the controller would then refuse are disabled.
    val sheetFree = state.close == null && state.rename == null && session.openNotice == null
    val renameEnabled = sheetFree && actionAdmissible
    val actionsEnabled = foregroundShown && state.stop == null && sheetFree && actionAdmissible
    val target = state.target.lifecycleTarget(state.attempt.rawPane)
    val authority = state.machine.inventory.lastSnapshot()?.lifecycleAuthority
    val exactNative = target != null && authority?.enrollment == target.address.enrollment &&
        (target.binding is LifecycleBinding.Owned || target.binding is LifecycleBinding.Imported)
    val shellEnabled = foregroundShown && !state.shellPending && sheetFree && state.stop == null && actionAdmissible &&
        (session.connection != null || exactNative)
    val textSize = state.textSize
    val context = when (val remote = execution.remotePlace) {
        null -> execution.identity?.words()
        else -> listOfNotNull(remote, execution.identity?.words(), "terminal on $owner").joinToString(" · ")
    }
    val directory = if (execution == ExecutionContext.RemoteUnknown) null else "directory ${execution.cwd ?: "unavailable"}"
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        shape = NidavellirShapes.Sheet,
    ) {
        KeepTerminalKeyboard()
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                // 4dp plus each row's own 16dp lands on the sheets' 20dp text edge.
                .padding(horizontal = 4.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Text(
                text = session.tmuxName,
                style = MaterialTheme.typography.titleMedium,
                fontFamily = NidavellirType.Data,
                fontWeight = FontWeight.SemiBold,
                modifier = Modifier.padding(horizontal = 16.dp),
            )
            Text(
                text = buildAnnotatedString {
                    append("$place · ")
                    withStyle(SpanStyle(color = terminalPresenceColor(state.attempt.status))) { append(presence) }
                },
                color = Muted,
                style = MaterialTheme.typography.labelMedium,
                fontFamily = NidavellirType.Data,
                modifier = Modifier.padding(horizontal = 16.dp),
            )
            if (foregroundShown) Row(
                modifier = Modifier
                    .padding(horizontal = 16.dp)
                    .padding(top = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                StatusSign(status.sign, status.workContinues, Modifier.alignByBaseline())
                Text(
                    text = listOfNotNull(status.label, status.detail, status.evidence).joinToString(" · "),
                    color = signFace(status.sign).ink,
                    style = MaterialTheme.typography.labelMedium,
                    fontFamily = NidavellirType.Data,
                    modifier = Modifier.alignByBaseline(),
                )
            }
            if (foregroundShown) session.nativeStatus?.details()?.forEach { line ->
                Text(line, color = Muted, style = MaterialTheme.typography.labelMedium, modifier = Modifier.padding(horizontal = 16.dp))
            }
            listOfNotNull(
                context.takeIf { foregroundShown },
                directory.takeIf { foregroundShown },
                if (session.parent != null || session.parentUnresolved) SessionTree(state.machines, notifications).parentDescription(state.target) else null,
                status.secondary.takeIf { foregroundShown },
            ).forEach { line ->
                Text(line, color = Muted, style = MaterialTheme.typography.labelMedium, fontFamily = NidavellirType.Data,
                    modifier = Modifier.padding(horizontal = 16.dp))
            }
            Column(Modifier.padding(top = 12.dp)) {
                if (session.rawPanes.isNotEmpty() && sheetFree) RawPaneRows(state, controller, onDismiss)
                ActionRow("rename", onDismiss, renameEnabled) { controller.openRename(state.attempt) }
                if (state.shellLaunch != null) {
                    ActionRow(if (state.shellPending) "checking shell launch…" else "check shell launch", onDismiss,
                        !state.shellPending && sheetFree && state.stop == null && state.machine.access == MachineAccess.Ready,
                        perform = controller::checkShellLaunch)
                } else {
                    key(session.activePaneId, session.connection != null) {
                        ActionRow("new terminal on $owner", onDismiss, shellEnabled) { controller.newTerminalFrom(state.attempt, session) }
                    }
                }
                ActionRow(
                    if (textSize is TerminalTextSizeState.Ready) "text size · ${textSize.nominalSp}" else "text size",
                    onDismiss, sheetFree && textSize is TerminalTextSizeState.Ready && terminalPageLive(state.attempt.status),
                    perform = controller::openTextSize,
                )
                SessionControlRows(state.target, actionsEnabled && state.target.lifecycleTarget(state.attempt.rawPane) != null,
                    actionsEnabled, controller, onDismiss)
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun TerminalTextSizeSheet(
    textSize: TerminalTextSizeState.Ready,
    connection: TerminalUiStatus,
    controller: SkidbladnirController,
) {
    ModalBottomSheet(
        onDismissRequest = controller::dismissTextSize,
        shape = NidavellirShapes.Sheet,
    ) {
        SheetForm {
            SheetTitle("Text size")
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                OutlinedButton(
                    onClick = controller::decreaseTextSize,
                    enabled = terminalTextSizeStepAdmissible(textSize, connection, textSize.nominalSp - 1),
                    shape = NidavellirShapes.Chip,
                ) {
                    Text("−")
                }
                Text(
                    text = textSize.nominalSp.toString(),
                    style = MaterialTheme.typography.headlineMedium,
                    fontFamily = NidavellirType.Data,
                )
                OutlinedButton(
                    onClick = controller::increaseTextSize,
                    enabled = terminalTextSizeStepAdmissible(textSize, connection, textSize.nominalSp + 1),
                    shape = NidavellirShapes.Chip,
                ) {
                    Text("+")
                }
            }
            OutlinedButton(
                onClick = controller::resetTextSize,
                enabled = terminalTextSizeStepAdmissible(textSize, connection, TERMINAL_TEXT_SIZE_DEFAULT_SP),
                shape = NidavellirShapes.Chip,
            ) {
                Text("Reset to $TERMINAL_TEXT_SIZE_DEFAULT_SP")
            }
            if (textSize.write == TerminalTextSizeWrite.Failed) {
                Text("Text size could not be saved.", color = noticeToneColor(NoticeTone.Failure))
            }
            Text("Saved on this phone. Android’s text-size setting also applies.", color = Muted)
            Text("Screen size is shared with other attached terminals.", color = Muted)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.End,
            ) {
                Button(onClick = controller::dismissTextSize, shape = NidavellirShapes.Chip) {
                    Text("Done")
                }
            }
        }
    }
}

@Composable
private fun TextSizeUnavailable(onRetry: () -> Unit) {
    Box(
        modifier = Modifier.fillMaxSize(),
        contentAlignment = Alignment.Center,
    ) {
        NoticePanel(tone = NoticeTone.Failure, body = "Text size unavailable.") {
            TextButton(onClick = onRetry) { Text("Retry") }
        }
    }
}

@Composable
private fun TerminalTooSmall(onTextSize: () -> Unit) {
    val imeVisible = WindowInsets.ime.getBottom(LocalDensity.current) > 0
    // The terminal IME is raised by the WebView through the window's insets
    // controller, never by a Compose text-input session, so it is hidden there.
    val view = LocalView.current
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(Ink.copy(alpha = 0.96f))
            .verticalScroll(rememberScrollState())
            .padding(vertical = 12.dp),
    ) {
        NoticePanel(
            tone = NoticeTone.Armed,
            title = "Terminal needs more room",
            body = "Hide the keyboard, reduce text size, or make the app window larger.",
        ) {
            if (imeVisible) {
                TextButton(
                    onClick = { view.windowInsetsController?.hide(PlatformWindowInsets.Type.ime()) },
                ) { Text("Hide keyboard") }
            }
            TextButton(onClick = onTextSize) { Text("Text size") }
        }
    }
}

@Composable
private fun TerminalWaiting(message: String) {
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(Ink.copy(alpha = 0.88f)),
        contentAlignment = Alignment.Center,
    ) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            CircularProgressIndicator()
            Text(message, color = Muted, modifier = Modifier.padding(top = 12.dp))
            Text(
                "Input stays locked until the fresh attachment is ready.",
                color = Muted,
                style = MaterialTheme.typography.labelSmall,
                modifier = Modifier.padding(top = 4.dp),
            )
        }
    }
}

@Composable
private fun ReconnectPanel(
    machineLabel: MachineLabel,
    message: String,
    actionAdmissible: Boolean,
    onReattach: () -> Unit,
    onSessions: () -> Unit,
) {
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(Ink.copy(alpha = 0.96f)),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            horizontalAlignment = Alignment.CenterHorizontally,
            modifier = Modifier
                .widthIn(max = 320.dp)
                .padding(24.dp),
        ) {
            Text(
                "Reconnect to ${machineLabel.text}",
                style = MaterialTheme.typography.titleLarge,
                fontWeight = FontWeight.SemiBold,
            )
            Text(message, color = noticeToneColor(NoticeTone.Failure), modifier = Modifier.padding(top = 8.dp))
            Text(
                terminalReconnectSafetyCopy(machineLabel),
                color = Muted,
                modifier = Modifier.padding(top = 8.dp, bottom = 20.dp),
            )
            Button(
                onClick = onReattach,
                enabled = actionAdmissible,
                modifier = Modifier.fillMaxWidth(),
            ) {
                Text("Reattach to ${machineLabel.text}")
            }
            OutlinedButton(
                onClick = onSessions,
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 8.dp),
            ) {
                // LocalContentColor, not a fixed accent, so the drawn mark dims with the
                // button when it is disabled (design-language.md §12).
                HlidskjalfMark(
                    color = LocalContentColor.current,
                    markSize = 18.dp,
                    modifier = Modifier.padding(end = ButtonDefaults.IconSpacing),
                )
                Text("Back to Dwarves")
            }
        }
    }
}

// Terse because the terminal area's own overlays carry the full sentences.
private fun terminalPresence(connection: TerminalUiStatus): String = when (connection) {
    TerminalUiStatus.Preparing -> "preparing"
    TerminalUiStatus.Connecting -> "connecting"
    is TerminalUiStatus.ReconnectRequired -> "input frozen"
    is TerminalUiStatus.Connected -> {
        val clients = connection.attachedClients
        "$clients ${if (clients == 1) "client" else "clients"}"
    }
}

// Transit is absence, not an armed recovery, so only frozen input is coloured.
private fun terminalPresenceColor(connection: TerminalUiStatus): Color = when (connection) {
    is TerminalUiStatus.ReconnectRequired -> noticeToneColor(NoticeTone.Failure)
    is TerminalUiStatus.Connected, TerminalUiStatus.Preparing, TerminalUiStatus.Connecting -> Muted
}

internal fun terminalReconnectSafetyCopy(machineLabel: MachineLabel): String =
    "${machineLabel.text} terminal is frozen. No input will be replayed."
