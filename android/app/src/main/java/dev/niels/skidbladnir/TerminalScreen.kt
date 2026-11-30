package dev.niels.skidbladnir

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
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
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

internal sealed interface TerminalUiStatus {
    data object Preparing : TerminalUiStatus
    data object Connecting : TerminalUiStatus
    data class Connected(val attachedClients: Int) : TerminalUiStatus
    data class ReconnectRequired(val message: String = "Reconnect required.") : TerminalUiStatus
}

/** The page's last fitted grid, retained independently of the connection. */
internal sealed interface TerminalViewport {
    data object Pending : TerminalViewport
    data class Fitted(val columns: Int, val rows: Int) : TerminalViewport
    data object TooSmall : TerminalViewport
}

internal fun terminalActionAdmissible(machineCanMutate: Boolean, connection: TerminalUiStatus): Boolean =
    machineCanMutate && when (connection) {
        is TerminalUiStatus.Connected, is TerminalUiStatus.ReconnectRequired -> true
        TerminalUiStatus.Preparing, TerminalUiStatus.Connecting -> false
    }

/** User ingress (touch, focus, typing, accessories) needs both an attachment and a fitted grid. */
internal fun terminalInputAdmissible(connection: TerminalUiStatus, viewport: TerminalViewport): Boolean =
    connection is TerminalUiStatus.Connected && viewport is TerminalViewport.Fitted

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
    onDetach: () -> Unit,
) {
    var modifiers by remember(state.attempt) {
        mutableStateOf(
            TerminalModifiers(
                control = TerminalModifierPhase.Off,
                alt = TerminalModifierPhase.Off,
                shift = TerminalModifierPhase.Off,
            ),
        )
    }
    val sheet = remember(state.attempt) { NavigationSelection(false, controller::claimNavigation) }
    var sessionSheet by sheet
    val inputAdmissible = terminalInputAdmissible(state.connection, state.viewport)
    val recovering = terminalPageLive(state.connection) && state.viewport == TerminalViewport.TooSmall
    val execution = state.machine.executionContext(state.target.session)
    val owner = state.machine.machine.label.text
    // Where typed input runs, which is the rail's one safety fact: an ssh/mosh
    // pane executes on its destination, never on the machine owning the pane.
    val place = when (execution) {
        is ExecutionContext.Local -> owner
        is ExecutionContext.Remote -> "${execution.machine.label.text} via $owner"
        ExecutionContext.RemoteUnknown -> "remote via $owner"
    }
    val presence = terminalPresence(state.connection)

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
            name = state.target.session.tmuxName,
            place = place,
            presence = presence,
            presenceColor = terminalPresenceColor(state.connection),
            onDetach = if (controller.asideReturn != null) controller::returnFromAside else onDetach,
            detachLabel = if (controller.asideReturn != null) "Back to passage" else "Detach",
            onRead = { controller.read(state.target) },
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
                    if (textSize is TerminalTextSizeState.Ready) {
                        key(state.attempt) {
                            AndroidView(
                                modifier = Modifier.fillMaxSize(),
                                factory = { context ->
                                    LockedTerminalWebView(
                                        context = context,
                                        nominalTextSizeSp = textSize.nominalSp,
                                        listener = object : TerminalPageListener {
                                            override fun onReady(page: TerminalPage) {
                                                controller.terminalPageReady(state.attempt, page)
                                            }

                                            override fun onOutputApplied(page: TerminalPage) {
                                                controller.terminalOutputPresented(state.attempt, page)
                                            }

                                            override fun onInput(bytes: ByteArray) {
                                                controller.sendTerminal(state.attempt, bytes)
                                            }

                                            override fun onResize(columns: Int, rows: Int) {
                                                controller.resizeTerminal(state.attempt, columns, rows)
                                            }

                                            override fun onViewportTooSmall() {
                                                controller.viewportTooSmall(state.attempt)
                                            }

                                            override fun onPassage(action: PassageAction, capture: ScreenCapture) {
                                                controller.read(state.target, action, capture)
                                            }

                                            override fun onModifiersChanged(newModifiers: TerminalModifiers) {
                                                modifiers = newModifiers
                                            }

                                            override fun onUnavailable() {
                                                controller.terminalPageFailed(state.attempt)
                                            }
                                        },
                                    )
                                },
                                update = { view ->
                                    view.isEnabled = inputAdmissible
                                    if (!view.isEnabled) view.clearFocus()
                                },
                                onRelease = { view ->
                                    controller.terminalPageDisposed(state.attempt, view)
                                    view.dispose()
                                },
                            )
                        }
                    }

                    // A failed preference read blocks initialization until Retry succeeds.
                    if (textSize == TerminalTextSizeState.Unavailable &&
                        state.connection !is TerminalUiStatus.ReconnectRequired
                    ) {
                        TextSizeUnavailable(onRetry = controller::retryTextSizeRead)
                    } else when (val connection = state.connection) {
                        TerminalUiStatus.Preparing -> TerminalWaiting("Preparing terminal…")
                        TerminalUiStatus.Connecting -> if (!recovering) TerminalWaiting("Connecting…")
                        is TerminalUiStatus.Connected -> Unit
                        is TerminalUiStatus.ReconnectRequired -> ReconnectPanel(
                            machineLabel = state.machine.machine.label,
                            message = connection.message,
                            actionAdmissible = terminalActionAdmissible(state.machine.canMutate, state.connection),
                            onReattach = controller::reattachTerminal,
                            onSessions = onDetach,
                        )
                    }
                }

                TerminalKeyDeck(
                    modifiers = modifiers,
                    enabled = inputAdmissible,
                    onAccessory = { controller.sendTerminalAccessory(state.attempt, it) },
                )
            }

            if (recovering) {
                TerminalTooSmall(onTextSize = controller::openTextSize)
            }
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
            actionAdmissible = terminalActionAdmissible(state.machine.canMutate, state.connection),
            onDismiss = controller::dismissClose,
            onConfirm = controller::confirmClose,
            terminalInput = true,
        )
    }
    state.rename?.let { RenameSheet(it, state, controller) }
    terminalTextSizeSheet(state.textSize, state.connection)?.let { TerminalTextSizeSheet(it, state.connection, controller) }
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
    detachLabel: String,
    onRead: () -> Unit,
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
                Text(detachLabel, color = Gold, style = MaterialTheme.typography.labelLarge)
            }
            TextButton(onClick = onRead) { Text("Read") }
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
                        overflow = TextOverflow.Ellipsis,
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
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun TerminalSessionSheet(
    state: SkidbladnirUiState.Terminal,
    execution: ExecutionContext,
    place: String,
    presence: String,
    controller: SkidbladnirController,
    onDismiss: () -> Unit,
) {
    val owner = state.machine.machine.label.text
    val session = state.target.session
    val status = sessionStatusContent(state.machine, state.target)
    val actionAdmissible = terminalActionAdmissible(state.machine.canMutate, state.connection)
    // A checking rename keeps `rename` set after its sheet hides; rows the controller would then refuse are disabled.
    val sheetFree = state.close == null && state.rename == null
    val renameEnabled = sheetFree && actionAdmissible
    val actionsEnabled = !state.terminalControlPending && sheetFree && actionAdmissible
    val shellEnabled = !state.shellPending && sheetFree && actionAdmissible
    val textSize = state.textSize
    val context = when (execution) {
        is ExecutionContext.Local -> null
        is ExecutionContext.Remote -> listOfNotNull(
            "running on ${execution.machine.label.text}",
            execution.agent?.let { agentLabel(it.provider, it.label) },
            "terminal on $owner",
        ).joinToString(" · ")
        ExecutionContext.RemoteUnknown -> "remote context unknown · terminal on $owner"
    }
    // An unknown remote context has no directory claim to make, not a missing one.
    val directory = when (execution) {
        is ExecutionContext.Local -> "directory ${execution.cwd ?: "unavailable"}"
        is ExecutionContext.Remote -> "directory ${execution.cwd ?: "unavailable"}"
        ExecutionContext.RemoteUnknown -> null
    }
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
                    withStyle(SpanStyle(color = terminalPresenceColor(state.connection))) { append(presence) }
                },
                color = Muted,
                style = MaterialTheme.typography.labelMedium,
                fontFamily = NidavellirType.Data,
                modifier = Modifier.padding(horizontal = 16.dp),
            )
            Row(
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
            listOfNotNull(
                context,
                directory,
                session.parent?.let {
                    val parent = SessionTree(state.machines).parentOf(session)
                    if (parent == null) "parent unavailable" else "parent: ${parent.target.session.tmuxName} on ${parent.machine.label.text}"
                },
                status.secondary,
            ).forEach { line ->
                Text(line, color = Muted, style = MaterialTheme.typography.labelMedium, fontFamily = NidavellirType.Data,
                    modifier = Modifier.padding(horizontal = 16.dp))
            }
            Column(Modifier.padding(top = 12.dp)) {
                // terminalLifetimeActions and ActionRows are shared with the card menu, so the two cannot drift.
                ActionRows(
                    listOf(
                        MenuAction("rename", renameEnabled, destructive = false, controller::openRename),
                        MenuAction("new terminal on $owner", shellEnabled, destructive = false,
                            if (session.connection == null) controller::newTerminalHere else controller::openSourceTerminalForge),
                        MenuAction(
                            if (textSize is TerminalTextSizeState.Ready) "text size · ${textSize.nominalSp}" else "text size",
                            sheetFree && textSize is TerminalTextSizeState.Ready && terminalPageLive(state.connection),
                            destructive = false,
                            controller::openTextSize,
                        ),
                    ) + listOfNotNull(session.parent?.let { MenuAction("make top-level", actionsEnabled, false) { controller.clearParent(state.target) } }) + terminalLifetimeActions(
                        actionsEnabled,
                        closePending = controller.closeActions.pending,
                        onStop = { controller.stopTerminal(state.target) },
                        onTerminalClose = { controller.requestTerminalClose(state.target) },
                        onClose = { controller.requestClose(state.target) },
                    ),
                    dismiss = onDismiss,
                )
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
