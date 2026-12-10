package dev.niels.skidbladnir

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.waitForUpOrCancellation
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.grid.GridCells
import androidx.compose.foundation.lazy.grid.GridItemSpan
import androidx.compose.foundation.lazy.grid.LazyVerticalGrid
import androidx.compose.foundation.lazy.grid.items
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.ModalBottomSheetProperties
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.material3.pulltorefresh.pullToRefresh
import androidx.compose.material3.pulltorefresh.rememberPullToRefreshState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.window.DialogWindowProvider
import android.view.WindowManager
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.platform.LocalContext
import android.view.View
import android.view.accessibility.AccessibilityManager
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo
import android.widget.Button as NativeButton
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp

@Composable
internal fun DashboardScreen(
    state: SkidbladnirUiState.Dashboard,
    entry: DashboardEntryState,
    controller: SkidbladnirController,
    onNotificationSetup: () -> android.content.DialogInterface,
) {
    val context = LocalContext.current
    var setupDialog by remember { mutableStateOf<android.content.DialogInterface?>(null) }
    DisposableEffect(Unit) { onDispose { setupDialog?.dismiss() } }
    val openNotificationSettings = { context.startActivity(context.notificationOwner().settingsIntent()) }
    val machineChoice = remember { NavigationSelection<DashboardMachineSelection?>(null, controller::claimNavigation) }
    var machineSelection by machineChoice
    val sessionChoice = remember { NavigationSelection<SessionTarget?>(null, controller::claimNavigation) }
    var inspecting by sessionChoice
    val machines = state.machines
    val view = entry.view
    val notifications by controller.notificationView.collectAsState()
    val tree = remember(machines, notifications.rows) { SessionTree(machines, notifications) }
    val branch = entry.branch
    val items = tree.items(view, branch?.lifetime)
    val backFromChildren = {
        controller.claimNavigation()
        entry.backFromChildren()
    }
    BackHandler(enabled = branch != null && state.close == null && state.forge == null && state.groupEditor == null &&
        machineSelection == null && inspecting == null, onBack = backFromChildren)
    Box(modifier = Modifier.fillMaxSize().background(Ink).systemBarsPadding()) {
        Column(modifier = Modifier.fillMaxSize()) {
            DashboardTopBar(
                controller = controller,
                onMachines = { machineSelection = DashboardMachineSelection.Machines },
                onNotificationSettings = openNotificationSettings,
            )

            DashboardViewStrip(dashboardViews(machines, view), view, tree.needsInputSign, { selected ->
                if (selected.key != view.key) controller.claimNavigation()
                entry.selectView(selected)
            })
            if (branch != null) {
                val name = tree.sessions.firstOrNull { it.target.lifetime == branch.lifetime }?.target?.session?.tmuxName
                TextButton(onClick = backFromChildren) { Text(if (name == null) "‹  back to sessions" else "‹  children of $name") }
            }
            machines.forEach { machine ->
                key(machine.machine.handle) {
                    val restriction = machineRestriction(machine)
                    if (restriction == null || items.isNotEmpty() && restriction != MachineRestriction.Refreshing && restriction != MachineRestriction.Reading)
                        machineNotice(machine)?.let { MachineNoticeText(it, Modifier.padding(horizontal = 28.dp, vertical = 2.dp)) }
                }
            }
            if (notifications.health !in setOf(NotificationHealth.Ready, NotificationHealth.Disabled)) NoticePanel(
                tone = NoticeTone.Degraded, body = notificationHealthMessage(notifications.health),
                actions = {
                    TextButton(onClick = { setupDialog = onNotificationSetup() }) { Text("set up notifications") }
                },
            )

            state.notice?.let { NoticePanel(tone = NoticeTone.Failure, body = it) }
            for (launch in controller.dashboardShellLaunches()) {
                val host = launch.source.address.host
                val checking = controller.checkingDashboardShell(launch)
                NoticePanel(tone = NoticeTone.Armed, body = "Saved shell launch · ${controller.machineLabel(host)}", actions = {
                    TextButton(
                        enabled = !checking && machines.any { it.machine.handle == host && it.canMutate },
                        onClick = { controller.checkDashboardShell(launch) },
                    ) { Text(if (checking) "Checking shell launch…" else "Check shell launch") }
                })
            }
            for (draft in controller.savedComposers) {
                val target = draft.composerPage?.target ?: continue
                val host = controller.machineLabel(draft.pane.lifetime.machine)
                TextButton(onClick = { controller.savedComposer = draft to
                    (if (draft.outbox.any { it.note } || draft.note.segments.isNotEmpty()) Composer.Note else Composer.Main) }) {
                    Text("Saved draft · $host · ${controller.targetIdentity(draft.pane.lifetime.machine, target).mark()} · ${target.word("thread")}")
                }
            }
            DraftRecoveryEntry(controller.draftRecovery)

            state.forgeRecovery?.let { recovery ->
                NoticePanel(
                    tone = NoticeTone.Armed,
                    body = forgeRecoveryMessage(state, recovery),
                    actions = if (recovery is ForgeRecovery.ReviewReady) {
                        {
                            TextButton(onClick = controller::resumeForgeRecovery) { Text("Resume draft") }
                            TextButton(onClick = controller::discardForgeRecovery) { Text("Discard") }
                        }
                    } else {
                        null
                    },
                )
            }

            DwarfCollection(state, entry, items, controller, onInspect = { target ->
                inspecting = machines.singleOrNull { it.machine.handle == target.machineHandle }?.observedVisit(target) ?: target
            })
        }

        // The margin is the wrapper's, so the seal's semantics bounds stay the 56dp the grid's clearance measures.
        Box(modifier = Modifier.align(Alignment.BottomEnd).padding(16.dp)) {
            ForgeSeal(canForge = machines.any(MachineState::canMutate), onClick = controller::openForge)
        }
    }
    machineSelection?.let { selection ->
        DashboardMachineSheet(
            machines = machines,
            selection = selection,
            onSelect = { machineSelection = it },
            onDismiss = { machineSelection = null },
            onReconnect = {
                machineSelection = null
                controller.requestFleetReconnect()
            },
        )
    }
    inspecting?.let { captured ->
        val row = tree.sessions.find { it.target.lifetime == captured.lifetime &&
            (captured.visitStore == null || it.owner.observedVisit(captured) != null) }
        if (row == null) {
            SideEffect { inspecting = null }
            return@let
        }
        AlertDialog(
            onDismissRequest = { inspecting = null },
            title = { Text(row.target.session.tmuxName) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(row.owner.machine.label.text)
                    Text(listOfNotNull(row.status.label, row.status.detail, row.status.evidence).joinToString(" · "))
                    val session = row.target.session
                    session.openNotice?.let { Text(it) }
                    if (!row.owner.canMutate && captured.visitStore != null) {
                        Text("session list is out of date")
                        TextButton(onClick = { inspecting = null; controller.openObservedVisit(captured) }) {
                            Text(if (session.managed) "open conversation" else "open terminal")
                        }
                    }
                    session.nativeStatus?.details()?.forEach { Text(it) }
                    tree.parentDescription(row.target)?.let { Text(it) }
                    val count = tree.sessions.count { tree.parentOf(it.target)?.target?.lifetime == captured.lifetime }
                    if (tree.hasUnresolvedParents) Text("observed children: $count")
                    else Text(if (count == 1) "1 child" else "$count children")
                }
            },
            confirmButton = { TextButton(onClick = { inspecting = null }) { Text("dismiss") } },
            dismissButton = {
                if (row.target.lifecycleTarget() != null) TextButton(
                    enabled = row.owner.canMutate,
                    onClick = { inspecting = null; controller.editParent(row.target) },
                ) { Text("change parent") }
            },
            shape = NidavellirShapes.Card,
        )
    }
    state.forge?.let { ForgeSheet(it, machines, controller) }
    state.groupEditor?.let { edit ->
        GroupSheet(edit, machines.single { it.machine.handle == edit.target.machineHandle }, observedGroups(machines), controller)
    }
    state.close?.let { close ->
        CloseConfirmation(
            state = close,
            actionAdmissible = machines.singleOrNull { it.machine.handle == close.target.machineHandle }?.let {
                it.canMutate || close.operation != null && it.access == MachineAccess.Ready
            } == true,
            onDismiss = controller::dismissClose,
            onConfirm = controller::confirmClose,
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DwarfCollection(
    state: SkidbladnirUiState.Dashboard,
    entry: DashboardEntryState,
    items: List<DashboardItem>,
    controller: SkidbladnirController,
    onInspect: (SessionTarget) -> Unit,
) {
    val machines = state.machines
    val needsInputView = entry.view == DashboardViewKey.NeedsInput
    val recoveryNotices = machines.mapNotNull { machine ->
        workspaceRecoveryNotice(machine)?.let { machine.machine.handle to it }
    }
    val pending = if (entry.branch != null) emptyList() else machines.flatMap { machine ->
        machine.inventory.lastSnapshot()?.pendingRecovery.orEmpty().filter {
            entry.view.matchesGroup(it.group?.let(::groupLabelOf)) && (!needsInputView || it.state is RecoveryState.Choose || it.state is RecoveryState.Blocked)
        }.map { machine to it }
    }
    var recovery by remember { mutableStateOf<Pair<HostIdentity, LifecycleCurrentRow>?>(null) }
    var discard by remember { mutableStateOf(false) }
    recovery?.let { (host, row) ->
        var showDialog by remember(host, row.slot, discard) { mutableStateOf(false) }
        if (showDialog) {
            val owner = machines.singleOrNull { it.machine.handle == host.host && it.canMutate }
            val snapshot = (owner?.inventory as? InventoryState.Fresh)?.snapshot?.takeIf {
                it.lifecycleAuthority == host && it.pendingRecovery.any { pending -> pending.slot == row.slot }
            }
            RecoverySelection(host, row, discard, snapshot?.sessions, controller) { recovery = null }
        } else {
            BackHandler { recovery = null }
            LaunchedEffect(host, row.slot, discard) {
                withFrameNanos { }
                showDialog = true
            }
        }
    }
    if (entry.restorationPending) {
        SideEffect { controller.restoreDashboardOnce(items, recoveryNotices.size + pending.size + if (entry.view == DashboardViewKey.All && entry.branch == null && machines.any { it.inventory is InventoryState.Fresh }) 1 else 0) }
    }
    if (entry.restorationPending || needsInputView && items.isEmpty() && !state.needsInputSettled) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            CircularProgressIndicator()
        }
        return
    }
    val motionEnabled = rememberMotionEnabled()
    val pull = rememberPullToRefreshState()
    // A gesture that starts on a recovery notice cannot pull; the next down re-enables it, so the notice's fling stays excluded.
    var pullEnabled by remember { mutableStateOf(true) }
    // M3 calls onRefresh on release even when disabled, so a release after the last Ready machine left must not refresh.
    val pullable = machines.any { it.access == MachineAccess.Ready }
    Box(
        modifier = Modifier.fillMaxSize()
            .pointerInput(Unit) {
                awaitEachGesture {
                    awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                    pullEnabled = true
                    waitForUpOrCancellation(pass = PointerEventPass.Initial)
                }
            }
            .pullToRefresh(
                isRefreshing = state.refreshing,
                state = pull,
                enabled = pullEnabled && pullable,
                onRefresh = { if (pullEnabled && pullable && !state.refreshing) controller.verifyVisibleInventory() },
            ),
    ) {
        val topPadding = 12.dp
        // The trailing clearance (16dp margin + 56dp seal + 12dp gap) lets the last row scroll clear of the seal.
        val sealClearance = 84.dp
        BoxWithConstraints(Modifier.fillMaxSize()) {
            val emptyItemHeight = (maxHeight - topPadding - sealClearance).coerceAtLeast(0.dp)
            // One card per row on a phone; wider windows take further columns of the same card.
            LazyVerticalGrid(
                columns = GridCells.Adaptive(300.dp),
                modifier = Modifier.fillMaxSize(),
                state = entry.gridState,
                contentPadding = PaddingValues(
                    start = 12.dp,
                    top = topPadding,
                    end = 12.dp,
                    bottom = sealClearance,
                ),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                items(
                    items = recoveryNotices,
                    key = { "recovery:${it.first.encoded}" },
                    span = { GridItemSpan(maxLineSpan) },
                ) { (_, notice) ->
                    MachineNoticeText(
                        notice,
                        Modifier.fillMaxWidth()
                            .pointerInput(Unit) {
                                awaitEachGesture {
                                    awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                                    pullEnabled = false
                                    waitForUpOrCancellation(pass = PointerEventPass.Initial)
                                }
                            }
                            .padding(horizontal = 16.dp, vertical = 2.dp),
                    )
                }
                if (entry.view == DashboardViewKey.All && entry.branch == null) {
                    val snapshots = machines.mapNotNull { (it.inventory as? InventoryState.Fresh)?.snapshot }
                    if (snapshots.isNotEmpty()) item(key = "recovery-counts", span = { GridItemSpan(maxLineSpan) }) {
                        val live = snapshots.flatMap { it.sessions }
                        Text("${live.count { it.recoverySurface == RecoverySurface.Chat }} chats · ${live.count { it.recoverySurface == RecoverySurface.Shell }} shells · ${live.count { it.recoverySurface == RecoverySurface.Terminal }} other terminals · ${snapshots.sumOf { it.pendingRecovery.size }} outstanding", color = Muted)
                    }
                }
                items(items = pending, key = { (machine, row) -> recoveryCardKey(machine.machine.handle, row.slot).encoded }) { (machine, row) ->
                    val authority = machine.inventory.lastSnapshot()?.lifecycleAuthority
                    Column(Modifier.fillMaxWidth().padding(12.dp)) {
                        Text(row.name)
                        val opening = recovery?.let { (host, selected) -> host == authority && selected.slot == row.slot } == true
                        val status = if (opening) {
                            if (discard) "Discard this recovery slot?" else "Opening conversations…"
                        } else row.state.label + " · " + machine.machine.label.text
                        Text(status, color = Muted, modifier = if (opening) Modifier.semantics { liveRegion = LiveRegionMode.Polite } else Modifier)
                        if (row.state is RecoveryState.Choose || row.state is RecoveryState.Blocked) Row {
                            if (row.state is RecoveryState.Choose && row.scope != null) TextButton(enabled = machine.canMutate && authority != null,
                                onClick = { if (recovery == null && authority != null) { discard = false; recovery = authority to row } }) { Text("Choose conversation") }
                            TextButton(enabled = machine.canMutate && authority != null,
                                onClick = { if (recovery == null && authority != null) { discard = true; recovery = authority to row } }) { Text("Discard…") }
                        }
                    }
                }
                if (items.isEmpty() && pending.isEmpty()) {
                    item(
                        key = "dashboard-empty-state",
                        span = { GridItemSpan(maxLineSpan) },
                    ) {
                        Box(Modifier.fillMaxWidth().height(emptyItemHeight)) {
                            val wait = dashboardInventoryWaitCopy(machines)
                            when {
                                needsInputView -> EmptyState("no sessions currently need input in this view", wait)
                                wait != null -> EmptyState("no matching sessions in available inventory", wait)
                                else -> EmptyState(
                                    "no sessions in this view",
                                    MachineNotice(
                                        "Create a dwarf here, or launch tmux on the visible " +
                                            if (machines.size == 1) "machine." else "machines.",
                                        NoticeTone.Degraded,
                                    ),
                                    ornament = true,
                                )
                            }
                        }
                    }
                } else {
                    items(
                        items = items,
                        key = { it.key.encoded },
                        span = { if (it is DashboardItem.Heading) GridItemSpan(maxLineSpan) else GridItemSpan(1) },
                        contentType = { it::class },
                    ) { item ->
                        when (item) {
                            is DashboardItem.Heading -> {
                                val label = item.label?.text ?: "unassigned"
                                Text(label, fontFamily = NidavellirType.Data, color = Muted,
                                    style = MaterialTheme.typography.labelMedium,
                                    modifier = Modifier.fillMaxWidth(), maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                            is DashboardItem.Session -> {
                                val visible = item.visible
                                val target = visible.target
                                val machine = visible.owner
                                SessionCard(
                                    visible,
                                    needsInputView = needsInputView,
                                    childCount = item.childCount,
                                    parentNotice = item.parentNotice,
                                    contextOnly = item.context,
                                    onChildren = {
                                        controller.claimNavigation()
                                        entry.openChildren(visible)
                                    },
                                    actions = { dismiss ->
                                        ActionRow("session details", dismiss) { onInspect(target) }
                                        if (target.session.nativeStatus?.toolConfirmationPending == true && target.session.terminalPane != null &&
                                            target.session.openNotice == null && machine.canMutate) {
                                            ActionRow("open permission prompt", dismiss) { controller.openNativePrompt(target) }
                                        }
                                        if (target.session.openNotice == null) {
                                            ActionRow("change group", dismiss, machine.canMutate) { controller.openGroupEditor(target) }
                                            SessionControlRows(target, machine.canMutate && target.lifecycleTarget() != null,
                                                machine.canMutate && state.stop == null, controller, dismiss)
                                        }
                                    },
                                    onOpen = { if (machine.canMutate && target.session.openNotice == null) controller.openTerminal(target) else onInspect(target) },
                                )
                            }
                        }
                    }
                }
            }
        }
        val bar = Modifier.align(Alignment.TopCenter).fillMaxWidth().padding(horizontal = 12.dp).height(2.dp)
        if (state.refreshing && motionEnabled) {
            LinearProgressIndicator(
                modifier = bar,
                color = Gold,
                trackColor = Color.Transparent,
                strokeCap = StrokeCap.Butt,
                gapSize = 0.dp,
            )
        } else if (state.refreshing || pull.distanceFraction > 0f) {
            // Without motion a refresh draws the complete static band.
            LinearProgressIndicator(
                progress = { if (state.refreshing) 1f else pull.distanceFraction.coerceIn(0f, 1f) },
                modifier = bar,
                color = Gold,
                trackColor = Color.Transparent,
                strokeCap = StrokeCap.Butt,
                gapSize = 0.dp,
                drawStopIndicator = {},
            )
        }
    }
}

@Composable
private fun DashboardTopBar(
    controller: SkidbladnirController,
    onMachines: () -> Unit,
    onNotificationSettings: () -> Unit,
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .padding(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        HlidskjalfMark(color = Gold, markSize = 24.dp)
        Text(
            "Dwarves",
            modifier = Modifier.weight(1f),
            style = MaterialTheme.typography.titleLarge,
            fontWeight = FontWeight.SemiBold,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        CloseDetailsButton(controller)
        ActionMenuButton(
            description = "dashboard options",
            markCenterY = 24.dp,
        ) { dismiss ->
            ActionRow("machines", dismiss, perform = onMachines)
            ActionRow("check parent change", dismiss) { controller.editParent() }
            ActionRow("notification settings", dismiss, perform = onNotificationSettings)
        }
    }
}

@Composable
private fun DashboardViewStrip(
    views: List<DashboardViewSelection>,
    view: DashboardViewSelection,
    needsInputSign: SessionSign?,
    onSelect: (DashboardViewSelection) -> Unit,
) {
    val selectedChip = remember { BringIntoViewRequester() }
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        // Only selection, its resolved name or the viewport width reveals the chip; inventory polls never move the strip.
        LaunchedEffect(view.key, view.displayLabel(), maxWidth) { selectedChip.bringIntoView() }
        val maximumWidth = (maxWidth - 32.dp).coerceAtLeast(48.dp)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 16.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            views.forEach { choice ->
                key(choice.key) {
                    val selected = choice.key == view.key
                    Box(
                        modifier = Modifier
                            .widthIn(min = 48.dp, max = maximumWidth)
                            .heightIn(min = 48.dp)
                            .then(if (selected) Modifier.bringIntoViewRequester(selectedChip) else Modifier)
                            .selectable(
                                selected = selected,
                                interactionSource = null,
                                indication = AngularIndication(NidavellirShapes.Chip),
                                onClick = { onSelect(choice) },
                            ),
                        contentAlignment = Alignment.Center,
                    ) {
                        Surface(
                            color = if (selected) RaisedSurface else Color.Transparent,
                            shape = NidavellirShapes.Chip,
                            border = if (selected) BorderStroke(1.dp, Gold) else null,
                            modifier = Modifier.widthIn(min = 48.dp).heightIn(min = 32.dp),
                        ) {
                            Text(
                                text = buildAnnotatedString {
                                    append(choice.displayLabel())
                                    if (choice == DashboardViewKey.NeedsInput) {
                                        append(" ")
                                        val face = needsInputSign?.let(::signFace)
                                        withStyle(SpanStyle(
                                            fontFamily = NidavellirType.Data,
                                            color = face?.ink ?: Color.Unspecified,
                                            fontWeight = face?.weight,
                                        )) {
                                            append(face?.glyph ?: "\u00A0")
                                        }
                                    }
                                },
                                color = if (selected) Gold else Bone,
                                style = MaterialTheme.typography.labelLarge,
                                textAlign = TextAlign.Center,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.padding(horizontal = 8.dp, vertical = 6.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun MachineNoticeText(notice: MachineNotice, modifier: Modifier) {
    Text(
        notice.message,
        color = noticeToneColor(notice.tone),
        style = MaterialTheme.typography.labelMedium,
        modifier = modifier,
    )
}

private sealed interface DashboardMachineSelection {
    data object Machines : DashboardMachineSelection
    data class Details(val handle: MachineHandle) : DashboardMachineSelection
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DashboardMachineSheet(
    machines: List<MachineState>,
    selection: DashboardMachineSelection,
    onSelect: (DashboardMachineSelection) -> Unit,
    onDismiss: () -> Unit,
    onReconnect: () -> Unit,
) {
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        shape = NidavellirShapes.Sheet,
        properties = ModalBottomSheetProperties(
            shouldDismissOnBackPress = selection == DashboardMachineSelection.Machines,
        ),
    ) {
        when (selection) {
            DashboardMachineSelection.Machines -> SheetForm {
                SheetTitle("machines")
                machines.forEach { machine ->
                    key(machine.machine.handle) {
                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                            MachinePressureRail(
                                machine.machine, machine.pressure,
                                onOpenDetails = { onSelect(DashboardMachineSelection.Details(machine.machine.handle)) },
                                modifier = Modifier.fillMaxWidth(),
                            )
                            machineNotice(machine)?.let { MachineNoticeText(it, Modifier.padding(horizontal = 12.dp)) }
                        }
                    }
                }
                TextButton(onClick = onReconnect, modifier = Modifier.align(Alignment.End)) {
                    Text("reconnect fleet")
                }
                TextButton(onClick = onDismiss, modifier = Modifier.align(Alignment.End)) {
                    Text("dismiss")
                }
            }
            is DashboardMachineSelection.Details -> {
                ModalBackHandler { onSelect(DashboardMachineSelection.Machines) }
                val machine = machines.single { it.machine.handle == selection.handle }
                MachinePressureDetails(machine.machine, machine.pressure, onDismiss)
            }
        }
    }
}

/** A dialog without a text field can leave the terminal connected to its keyboard. */
@Composable
internal fun KeepTerminalKeyboard() {
    val window = (LocalView.current.parent as? DialogWindowProvider)?.window ?: return
    SideEffect {
        val flag = WindowManager.LayoutParams.FLAG_ALT_FOCUSABLE_IM
        if (window.attributes.flags and flag == 0) window.addFlags(flag)
    }
}

@Composable
internal fun CloseConfirmation(
    state: CloseState,
    actionAdmissible: Boolean,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
    terminalInput: Boolean = false,
) {
    val verb = CLOSE_SESSION_ACTION
    // No ornament near destructive surfaces: the cut-corner shape only.
    AlertDialog(
        onDismissRequest = onDismiss,
        title = {
            if (terminalInput) KeepTerminalKeyboard()
            val count = state.plan?.members?.size ?: 0
            val members = state.plan?.members.orEmpty()
            Text(if (count > 1) {
                val hosts = members.distinctBy { it.target.address.host }.size
                "$verb: ${members.first().name} and all ${count - 1} ${if (count == 2) "descendant" else "descendants"} on $hosts ${if (hosts == 1) "machine" else "machines"}?"
            } else closeConfirmationTitle(state.machine.label, state.target))
        },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(when {
                    state.pending -> "$verb in progress…"
                    state.operation != null -> "closure unconfirmed · check the original close"
                    !actionAdmissible -> "${state.machine.label.text} inventory is not fresh. cancel and check again."
                    else -> closeConsequence(
                        codex = state.plan != null || state.target.session.agent?.provider == AgentProvider.Codex,
                        native = state.exact.target.binding !is LifecycleBinding.Managed,
                    )
                })
                if (state.plan != null && state.plan.members.size > 1) {
                    state.planLabels.forEach { name -> Text(name, fontFamily = NidavellirType.Data) }
                }
            }
        },
        confirmButton = {
            Button(
                onClick = onConfirm,
                enabled = actionAdmissible && !state.pending,
                colors = ButtonDefaults.buttonColors(
                    containerColor = noticeToneColor(NoticeTone.Failure),
                    contentColor = Ink,
                ),
                shape = NidavellirShapes.Cleft,
            ) {
                Text(when {
                    state.pending -> "$verb in progress…"
                    state.operation != null -> "check close"
                    else -> verb
                })
            }
        },
        dismissButton = { OutlinedButton(onClick = onDismiss, enabled = !state.pending) { Text("Cancel") } },
        shape = NidavellirShapes.Card,
    )
}

@Composable
internal fun CloseDetailsButton(controller: SkidbladnirController) {
    val newest = controller.closeActions.details.firstOrNull() ?: return
    val color = MaterialTheme.colorScheme.primary.toArgb()
    val windowFocused = LocalWindowInfo.current.isWindowFocused
    AndroidView(
        modifier = Modifier.height(48.dp).widthIn(min = 48.dp, max = 112.dp),
        factory = { context ->
            NativeButton(context, null, android.R.attr.borderlessButtonStyle).apply {
                text = "close details"
                isAllCaps = false
                setSingleLine()
                ellipsize = android.text.TextUtils.TruncateAt.END
                setTextColor(color)
                accessibilityLiveRegion = View.ACCESSIBILITY_LIVE_REGION_POLITE
                accessibilityDelegate = object : View.AccessibilityDelegate() {
                    override fun onInitializeAccessibilityNodeInfo(host: View, info: AccessibilityNodeInfo) {
                        super.onInitializeAccessibilityNodeInfo(host, info)
                        (host.tag as? CloseDetail)?.let { info.contentDescription = "close details for ${it.label}" }
                    }
                }
            }
        },
        update = { button ->
            button.setOnClickListener { controller.inspectingClose = newest.id }
            button.tag = newest
            // The confirmation owns a separate window. A live-region event sent before it gives up focus is lost.
            if (windowFocused && newest.id > controller.closeActions.announcedThrough) {
                button.postOnAnimation {
                    if (button.hasWindowFocus() && button.isShown && button.tag === newest &&
                        newest.id > controller.closeActions.announcedThrough) {
                        val accessibility = button.context.getSystemService(AccessibilityManager::class.java)
                        if (accessibility?.isEnabled != true) {
                            controller.closeActions.markAnnounced(newest.id)
                            return@postOnAnimation
                        }
                        val event = AccessibilityEvent(AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED).apply {
                            contentChangeTypes = AccessibilityEvent.CONTENT_CHANGE_TYPE_CONTENT_DESCRIPTION
                            contentDescription = "close details for ${newest.label}"
                            packageName = button.context.packageName
                            className = NativeButton::class.java.name
                            setSource(button)
                        }
                        if (button.parent?.requestSendAccessibilityEvent(button, event) == true)
                            controller.closeActions.markAnnounced(newest.id)
                    }
                }
            }
        },
    )
}

@Composable
internal fun CloseReport(detail: CloseDetail, controller: SkidbladnirController) {
    val details = controller.closeActions.details
    val index = details.indexOf(detail)
    val back = { controller.inspectingClose = null }
    AlertDialog(
        onDismissRequest = back,
        title = {
            if (controller.state is SkidbladnirUiState.Terminal) KeepTerminalKeyboard()
            Text("close details · ${detail.label}")
        },
        text = {
            key(detail.id) {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(CLOSE_SESSION_ACTION)
                    detail.summary.forEach { Text(it) }
                }
            }
        },
        confirmButton = { TextButton(onClick = back) { Text("back") } },
        dismissButton = {
            Column {
                if (details.size > 1) Row {
                    TextButton(enabled = index > 0, onClick = { controller.inspectingClose = details[index - 1].id }) { Text("newer") }
                    TextButton(enabled = index < details.lastIndex, onClick = { controller.inspectingClose = details[index + 1].id }) { Text("older") }
                }
                TextButton(onClick = {
                    details.remove(detail)
                    controller.inspectingClose = details.getOrNull(index.coerceAtMost(details.lastIndex))?.id
                }) { Text("clear") }
            }
        },
        shape = NidavellirShapes.Card,
    )
}

@Composable
private fun EmptyState(
    title: String,
    body: MachineNotice?,
    ornament: Boolean = false,
) {
    Box(Modifier.fillMaxSize().padding(32.dp), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            // The top bar's mark, only for a genuinely empty hall, never beside degraded or repair states.
            if (ornament) {
                HlidskjalfMark(
                    color = Muted.copy(alpha = 0.40f),
                    markSize = 48.dp,
                    modifier = Modifier.padding(bottom = 12.dp),
                )
            }
            Text(title, style = MaterialTheme.typography.titleLarge)
            body?.let { Text(it.message, color = noticeToneColor(it.tone), modifier = Modifier.padding(top = 8.dp)) }
        }
    }
}

private fun forgeRecoveryMessage(
    dashboard: SkidbladnirUiState.Dashboard,
    recovery: ForgeRecovery,
): String {
    val target = dashboard.machines.singleOrNull {
        it.machine.handle == recovery.draft.machineHandle
    }
    val label = target?.machine?.label?.text ?: "Machine"
    return when (recovery) {
        is ForgeRecovery.RefreshRequired -> {
            val repair = when (target?.access) {
                null, MachineAccess.IdentityChanged ->
                    "Fleet reset is required before reviewing this draft."
                MachineAccess.AuthRequired -> "Reconnect fleet before reviewing this draft."
                MachineAccess.Ready -> "Pull down to check again before reviewing this draft."
            }
            "$label: create outcome unknown. $repair"
        }
        is ForgeRecovery.ReviewReady -> when {
            recovery.launchId != null -> "$label: launch outcome unknown. Resume the draft to check that launch."
            recovery.workspaceTrust?.phase == WorkspaceTrustPhase.AwaitingReceipt ->
                "$label: workspace approval unconfirmed. Resume the draft to check its receipt."
            recovery.workspaceTrust != null -> "$label: resume the draft to review workspace trust."
            else -> "$label refreshed. Review its sessions before resuming this draft."
        }
    }
}

/** The empty state's wait copy: one Failure among the machines makes the whole notice Failure, so it never whispers what the strip above shouts. */
private fun dashboardInventoryWaitCopy(machines: List<MachineState>): MachineNotice? {
    val waiting = machines.mapNotNull { machine ->
        val label = machine.machine.label.text
        machineRestriction(machine)?.let { MachineNotice("$label: ${it.inventoryWait}", it.tone) }
    }
    if (waiting.isEmpty()) return null
    val tone = if (waiting.any { it.tone == NoticeTone.Failure }) NoticeTone.Failure else NoticeTone.Degraded
    return MachineNotice(waiting.joinToString(" ") { it.message }, tone)
}
