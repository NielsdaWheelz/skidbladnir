package dev.niels.skidbladnir

import android.content.Context
import android.os.SystemClock
import java.time.Instant
import java.util.UUID
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.withContext

internal sealed interface SkidbladnirUiState {
    data object Booting : SkidbladnirUiState

    data class FleetConnect(
        val mode: FleetConnectMode,
        val phase: FleetConnectPhase,
    ) : SkidbladnirUiState

    data class Dashboard(
        val machines: List<MachineState>,
        val refreshing: Boolean,
        val notice: String? = null,
        val forge: ForgeState?,
        val forgeRecovery: ForgeRecovery?,
        val close: CloseState?,
        val groupEditor: SessionEdit? = null,
        val needsInputSettled: Boolean = true,
        val stop: TerminalStop? = null,
    ) : SkidbladnirUiState

    data class Terminal(
        val machine: MachineState,
        val machines: List<MachineState>,
        val attempt: TerminalAttachment,
        val textSize: TerminalTextSizeState,
        val close: CloseState?,
        val rename: SessionEdit? = null,
        val stop: TerminalStop? = null,
        val shellPending: Boolean = false,
    ) : SkidbladnirUiState {
        val target: SessionTarget get() = attempt.target
    }
}

/** A change of local selection supersedes a pending external navigation; reconfirming it does nothing. */
internal class NavigationSelection<T>(initial: T, private val changed: () -> Unit) {
    private var selected by mutableStateOf(initial)
    operator fun getValue(owner: Any?, property: kotlin.reflect.KProperty<*>): T = selected
    operator fun setValue(owner: Any?, property: kotlin.reflect.KProperty<*>, value: T) {
        if (value == selected) return
        changed()
        selected = value
    }
}

internal fun fleetReconnectCanCancel(state: SkidbladnirUiState.FleetConnect): Boolean =
    state.mode == FleetConnectMode.Reconnect &&
        state.phase != FleetConnectPhase.Connecting && state.phase != FleetConnectPhase.ResetRequired

internal sealed interface ForgeRecovery {
    val draft: ForgeDraft
    data class RefreshRequired(override val draft: ForgeDraft) : ForgeRecovery
    data class ReviewReady(override val draft: ForgeDraft) : ForgeRecovery
}
/** One stop admission. A callback can release only its own button. */
internal class TerminalStop(val machine: MachineHandle)

internal data class CloseState(
    val machine: PairedMachine,
    val target: SessionTarget,
    val pending: Boolean,
    val terminalOnly: Boolean = false,
    val plan: BranchPlan? = null,
) {
    // An in-flight tree walk discovers its participants incrementally. A revoked host can rejoin before it ends.
    private val retiredDuringPreview = mutableSetOf<MachineHandle>()

    fun allowsPreview(handle: MachineHandle) = handle !in retiredDuringPreview

    fun afterAuthorityChange(changed: Set<MachineHandle>): CloseState? {
        if (plan == null) retiredDuringPreview += changed
        return takeUnless { affectedBy(changed) }
    }

    fun reviewed(plan: BranchPlan): CloseState? = copy(plan = plan).takeUnless { it.affectedBy(retiredDuringPreview) }

    private fun affectedBy(changed: Set<MachineHandle>): Boolean = target.machineHandle in changed || plan?.members?.any { member ->
        member.lifetime.machine in changed || member.node.relationship.parent?.machine in changed ||
            member.obsolete.any { it.child.machine in changed }
    } == true
}

internal data class ForgeCarry(val forge: ForgeState?, val recovery: ForgeRecovery?)
internal fun forgeCarry(state: SkidbladnirUiState): ForgeCarry {
    val dashboard = state as? SkidbladnirUiState.Dashboard ?: return ForgeCarry(null, null)
    val forge = dashboard.forge
    return if (forge?.pending == true) {
        ForgeCarry(
            null,
            ForgeRecovery.RefreshRequired(
                checkNotNull(forge.form.submission()),
            ),
        )
    }
    else ForgeCarry(forge, dashboard.forgeRecovery)
}

private fun ForgeCarry.retaining(changed: Set<MachineHandle>): ForgeCarry {
    val notice = recovery?.takeUnless { it.draft.machineHandle in changed }
    val draft = forge?.takeIf { it.form.machineHandle?.let { host -> host !in changed } ?: (notice != null) }
    return ForgeCarry(draft, notice)
}

private fun machineAccessMessage(machine: MachineState): String = when (machine.access) {
    MachineAccess.Ready -> "${machine.machine.label.text}: reconnect required."
    MachineAccess.AuthRequired -> "${machine.machine.label.text}: authentication required."
    MachineAccess.IdentityChanged ->
        "${machine.machine.label.text}: machine identity changed. Fleet reset is required."
}

/**
 * The ui state machine over [Machines]: lifecycle, fleet connect and watch, dashboard and terminal
 * actions, access-loss routing and one derivation of machine facts into ui state ([publish]).
 * Main-confined. Every step does its machine operations first, then re-reads [state].
 */
internal class SkidbladnirController(
    context: Context,
    private val dashboardEntry: DashboardEntryState,
) {
    var state: SkidbladnirUiState by mutableStateOf(SkidbladnirUiState.Booting)
        private set

    /** Whether any machine is installed; MainActivity reads this instead of decrypting the store on main. */
    val paired: Boolean get() = machines.all.isNotEmpty()

    private val applicationContext = context.applicationContext
    /** Controller lifetime: dispatched mutations, store operations and text size. */
    private val app = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    /** Serial store and hub work: a staged join and a connect never interleave. */
    private val fleetIO = Dispatchers.IO.limitedParallelism(1)
    /** One per foreground span, a child of [app]: observations, polls and the fleet watch die with it. */
    private var foreground: CoroutineScope? = null
    private val store = MachineStore(applicationContext)
    private val fleetClient = FleetClient(store)
    private val notifications = applicationContext.notificationOwner()
    val notificationView = notifications.view
    val closeActions = (applicationContext as SkidNotificationApplication).closeActions
    private val machines: Machines = Machines(app, object : Machines.Listener {
        override fun changed() = publish()
        override fun inventoryReadStarting() = notifications.refresh()
        override fun inventoryRead(handle: MachineHandle) {
            publish(handle)
            advanceTerminalRename(handle)
            advanceGroupEditor(handle)
            pollForgeQuota()
            dashboardEntry.resolveGroup { observedGroups(machines.all) }
        }
        override fun accessLost(handle: MachineHandle, failure: GatewayFailure.Api) = machineAccessLost(handle, failure)
    }, closeActions.lanes)
    val reviewGateway = ReviewGateway(gatewayTransport(machines::credential))
    // Passage state per session lifetime: the shelf and reading position live until the process ends,
    // the drafts in their private journal. Rotation keeps this controller, so both survive it.
    private val readers = mutableMapOf<SessionLifetime, ConversationReader>()
    private val drafts = mutableMapOf<SessionLifetime, SessionDrafts>()
    /** Managed sessions show their conversation over a held terminal; native sessions stay terminals. */
    var conversationShown by mutableStateOf(true)
        private set

    init {
        // Hard cut: retired passage reviews, drafts and unfinished sends are abandoned, never replayed.
        val retiredDraft = Regex("""review-t-[0-9a-f]{16}\.json(?:\.new)?""")
        applicationContext.noBackupFilesDir.listFiles().orEmpty()
            .filter { it.isFile && retiredDraft.matches(it.name) }.forEach { it.delete() }
    }

    fun reader(target: SessionTarget) = readers.getOrPut(target.lifetime) { ConversationReader(reviewGateway, target.pane) }
    fun drafts(target: SessionTarget) = drafts.getOrPut(target.lifetime) {
        SessionDrafts(reviewGateway, target.pane, draftFile(applicationContext.noBackupFilesDir, target.lifetime))
    }

    fun showConversation(shown: Boolean) {
        conversationShown = shown
        if (!shown) attachment?.resumeViewport()
    }

    /** Open a citation's own session and light up its original there; back returns to [from]. */
    suspend fun jumpAcross(citation: ReviewCitation, from: SessionTarget) {
        val provider = citation.parts.firstOrNull()?.source?.word("provider")
            ?: throw ReviewCallFailure(410, "original position unavailable", "ReviewPositionUnavailable")
        val candidates = machines.all.flatMap { host ->
            host.inventory.lastSnapshot()?.sessions.orEmpty().filter { session ->
                session.managed && session.agent?.provider?.name.equals(provider, ignoreCase = true)
            }.map { SessionTarget(host.machine.handle, it) }
        }.sortedByDescending { it.lifetime == citation.route }
        for (target in candidates) {
            try {
                reader(target).jump(citation, from)
                openTerminal(target)
                conversationShown = true
                return
            } catch (failure: ReviewCallFailure) {
                if (failure.wireCode in setOf("ReviewPositionUnavailable", "PassageWorkerMismatch", "PassageProtocolMismatch")) throw failure
            }
        }
        throw ReviewCallFailure(null, "source offline")
    }

    fun openParent(child: SessionTarget) {
        val parent = child.session.parent ?: return
        val session = machines[parent.machine]?.inventory?.observedSessionAt(parent) ?: return
        openTerminal(SessionTarget(parent.machine, session))
    }

    fun sessionAt(machine: MachineHandle, ref: SessionLifetime): TmuxSession? = machines[machine]?.inventory?.observedSessionAt(ref)
    suspend fun awaitSession(ref: SessionLifetime): TmuxSession? {
        sessionAt(ref.machine, ref)?.let { return it }
        machines.refresh(ref.machine)
        repeat(12) {
            delay(300)
            sessionAt(ref.machine, ref)?.let { return it }
        }
        return null
    }
    fun childProfiles(): List<ChildProfileChoice> = machines.all.flatMap { host ->
        host.inventory.lastSnapshot()?.profiles.orEmpty().filter { it.managed && it.provider != null && it.accountScope != null }
            .map { ChildProfileChoice(host.machine.handle, host.machine.label.text, it) }
    }

    /** Native agents: literal insert of selected screen words, where the host verified prompt paste. */
    fun insertLiteral(target: SessionTarget, capture: ScreenCapture) {
        app.launch {
            val message = try { reviewGateway.insertLiteral(target, capture.selected).label(target.session.tmuxName) }
                catch (e: ReviewCallFailure) { e.message.orEmpty() }
            android.widget.Toast.makeText(applicationContext, message, android.widget.Toast.LENGTH_LONG).show()
        }
    }

    private val branches = Branches(machines::credential)
    var inspectingClose by NavigationSelection<Long?>(null, ::claimNavigation)

    private val textSize = TerminalTextSize(applicationContext, app, ::publish)
    private val attachment get() = (state as? SkidbladnirUiState.Terminal)?.attempt
    private var directorySearch: Job? = null
    private var fleetWatch: Job? = null
    private var pendingFleetScan: String? = null
    private class NotificationOpen(val key: NotificationKey) {
        var read: Job? = null
    }
    private var notificationOpen: NotificationOpen? = null
    private var pendingDashboardNotice: String? = null
    private var retainedForgeCarry: ForgeCarry? = null

    init {
        app.launch {
            closeActions.latest.collect { outcome ->
                if (outcome == null) return@collect
                for (ref in outcome.closed) machines.forget(ref)
                val current = state
                fun awaiting(close: CloseState?) = close?.pending == true && close.plan === outcome.plan
                when (current) {
                    is SkidbladnirUiState.Dashboard -> if (awaiting(current.close)) state = current.copy(close = null)
                    is SkidbladnirUiState.Terminal -> if (current.target.lifetime in outcome.closed) {
                        attachment?.detach()
                        publishDashboard()
                    } else if (awaiting(current.close)) state = current.copy(close = null)
                    else -> Unit
                }
                machines.refresh(outcome.plan.members.mapTo(mutableSetOf()) { it.lifetime.machine })
            }
        }
        textSize.read()
    }

    fun start() {
        if (foreground != null) return
        val span = CoroutineScope(app.coroutineContext + Job(app.coroutineContext.job))
        foreground = span
        notifications.refresh()
        val connectState = state as? SkidbladnirUiState.FleetConnect
        if (connectState?.phase == FleetConnectPhase.Scanning) {
            machines.start(span)
            resolveNotificationOpen()
            pendingFleetScan?.let { encoded ->
                pendingFleetScan = null
                acceptFleetScan(encoded)
            }
            return
        }
        val currentCredentials = machines.credentials()
        val carry = when (val current = state) {
            is SkidbladnirUiState.Dashboard -> forgeCarry(current).takeUnless { it == ForgeCarry(null, null) }
            SkidbladnirUiState.Booting -> retainedForgeCarry
            is SkidbladnirUiState.FleetConnect, is SkidbladnirUiState.Terminal -> null
        }
        retainedForgeCarry = carry
        state = SkidbladnirUiState.Booting
        span.launch {
            val stored = withContext(fleetIO) {
                fleetAttempt { if (store.association()?.joined == false) fleetClient.resume() }
                store.read()
            }
            retainedForgeCarry = null
            val revision = stored.view?.configRevision ?: 0
            val changedQuota = stored.fleetId != quotaFleet || revision > quotaRevision
            adoptQuotaFleet(stored.fleetId, revision)
            machines.install(stored.credentials)
            machines.start(span)
            notifications.fleetChanged()
            when {
                stored.unreadable -> state = SkidbladnirUiState.FleetConnect(
                    mode = connectState?.mode ?: FleetConnectMode.Install,
                    phase = FleetConnectPhase.ResetRequired,
                )
                stored.credentials.isEmpty() -> state = SkidbladnirUiState.FleetConnect(
                    mode = FleetConnectMode.Install,
                    phase = if (
                        connectState?.phase == FleetConnectPhase.Connecting ||
                        connectState?.phase == FleetConnectPhase.Failed
                    ) FleetConnectPhase.Failed else FleetConnectPhase.Ready,
                )
                connectState?.mode == FleetConnectMode.Reconnect -> state = connectState.copy(
                    phase = if (connectState.phase == FleetConnectPhase.Connecting) FleetConnectPhase.Failed else connectState.phase,
                )
                else -> {
                    val retained = carry?.retaining(authorityChanges(currentCredentials, stored.credentials))
                    val draft = retained?.forge
                    val quota = draft?.quota
                    val restored = if (changedQuota && quota != null)
                        retained.copy(forge = draft.copy(quota = ForgeQuotaState(quota.target, outcome = quotaReceipts[quota.target])))
                    else retained
                    publishDashboard(carry = restored ?: ForgeCarry(null, null))
                    if (activeForge()?.surface == ForgeSurface.Quota) refreshForgeQuota()
                    watchFleet()
                }
            }
            resolveNotificationOpen()
        }
    }

    fun stopForBackground() {
        claimNavigation()
        val span = foreground ?: return
        foreground = null
        span.cancel()
        cancelForgeQuotaRead()
        fleetClient.stopWatching()
        machines.stop()
        attachment?.detach()
        when (val current = state) {
            is SkidbladnirUiState.Dashboard -> state = current.copy(
                refreshing = false,
                forge = current.forge?.let(::workingDirectoryPickerAfterForegroundInvalidation)?.let { forge ->
                    forge.copy(quota = forge.quota?.let { quota ->
                        quota.copy(
                            reading = false,
                            selectedGrant = null,
                            confirmation = null,
                            spending = null,
                            route = null,
                            failed = quota.failed || quota.spending != null,
                            outcome = quota.spending?.let { quotaReceipts[it.profile] } ?: quota.outcome,
                        )
                    })
                },
            )
            is SkidbladnirUiState.Terminal -> publishDashboard()
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> Unit
        }
    }

    fun close() {
        stopForBackground()
        pendingFleetScan = null
        app.cancel()
    }

    fun requestFleetScan() {
        val current = state as? SkidbladnirUiState.FleetConnect ?: return
        if (current.phase != FleetConnectPhase.Ready && current.phase != FleetConnectPhase.Failed) return
        state = current.copy(phase = FleetConnectPhase.Scanning)
    }

    fun requestFleetReconnect() {
        if (state !is SkidbladnirUiState.Dashboard) return
        claimNavigation()
        state = SkidbladnirUiState.FleetConnect(FleetConnectMode.Reconnect, FleetConnectPhase.Scanning)
    }

    fun cancelFleetReconnect() {
        val current = state as? SkidbladnirUiState.FleetConnect ?: return
        if (!fleetReconnectCanCancel(current)) return
        publishDashboard()
    }

    fun cancelFleetScan() {
        val current = state as? SkidbladnirUiState.FleetConnect ?: return
        if (current.phase == FleetConnectPhase.Scanning) state = current.copy(phase = FleetConnectPhase.Ready)
    }

    fun failFleetScan() {
        val current = state as? SkidbladnirUiState.FleetConnect ?: return
        if (current.phase == FleetConnectPhase.Scanning) state = current.copy(phase = FleetConnectPhase.Failed)
    }

    fun acceptFleetScan(encoded: String) {
        val current = state as? SkidbladnirUiState.FleetConnect ?: return
        if (current.phase != FleetConnectPhase.Scanning) return
        val span = foreground
        if (span == null) {
            pendingFleetScan = encoded
            return
        }
        val invite = parseFleetInvite(encoded)
        if (invite == null) {
            state = current.copy(phase = FleetConnectPhase.Failed)
            return
        }
        val mode = current.mode
        state = current.copy(phase = FleetConnectPhase.Connecting)
        span.launch {
            val connected = withContext(fleetIO) { fleetAttempt { fleetClient.connect(invite) } }
            val active = state as? SkidbladnirUiState.FleetConnect ?: return@launch
            if (active.mode != mode || active.phase != FleetConnectPhase.Connecting) return@launch
            if (connected == null) {
                state = active.copy(phase = FleetConnectPhase.Failed)
                return@launch
            }
            adoptQuotaFleet(invite.fleetId, 0)
            machines.replace(connected)
            notifications.fleetChanged()
            publishDashboard()
            watchFleet()
        }
    }

    /** Hub membership revisions arrive on the event stream; each wake-up re-reads the committed store. */
    private fun watchFleet() {
        val span = foreground ?: return
        fleetWatch?.cancel()
        fleetClient.stopWatching()
        fleetWatch = span.launch(Dispatchers.IO) {
            var view = store.read().view
            while (isActive) {
                fleetClient.watch {
                    val stored = store.read()
                    val notificationChanged = stored.view != view
                    view = stored.view
                    span.launch { fleetChanged(stored, notificationChanged) }
                }
                delay(2_000)
            }
        }
    }

    private fun fleetChanged(stored: MachineStoreRead, notificationChanged: Boolean) {
        if (stored.unreadable) return
        adoptQuotaFleet(stored.fleetId, stored.view?.configRevision ?: 0)
        val prior = machines.credentials()
        val next = stored.credentials
        if (next.toSet() == prior.toSet()) {
            if (notificationChanged) notifications.fleetChanged()
            return
        }
        val changed = authorityChanges(prior, next)
        invalidateQuotaRoutes(changed)
        val current = state
        val leave = current is SkidbladnirUiState.Terminal && current.target.machineHandle in changed
        if (leave) attachment?.detach()
        // Retire approvals before install publishes the new roster to the open screen.
        state = when (current) {
            is SkidbladnirUiState.Dashboard -> {
                val carry = ForgeCarry(current.forge, current.forgeRecovery).retaining(changed)
                current.copy(
                    forge = carry.forge,
                    forgeRecovery = carry.recovery,
                    groupEditor = current.groupEditor?.takeUnless { it.target.machineHandle in changed },
                    close = current.close?.afterAuthorityChange(changed),
                    stop = current.stop?.takeUnless { it.machine in changed },
                )
            }
            is SkidbladnirUiState.Terminal -> current.copy(close = current.close?.afterAuthorityChange(changed))
            else -> current
        }
        machines.install(next, changed)
        notifications.fleetChanged()
        when {
            next.isEmpty() -> state = SkidbladnirUiState.FleetConnect(FleetConnectMode.Install, FleetConnectPhase.Ready)
            leave -> publishDashboard()
        }
    }

    fun verifyVisibleInventory() {
        notifications.refresh()
        if (state !is SkidbladnirUiState.Dashboard) return
        // Only machines that still own live polling can be refreshed; a machine whose access
        // failed says so instead of silently dropping the request.
        val requested = machines.refresh()
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        state = current.copy(
            refreshing = machines.refreshing,
            notice = if (requested) null else unrefreshableNotice(),
        )
    }

    fun restoreDashboardOnce(items: List<DashboardItem>, noticeCount: Int) {
        if (foreground != null && machines.settled) {
            dashboardEntry.restoreOnce(items, noticeCount)
        }
    }

    private fun unrefreshableNotice(): String {
        val all = machines.all
        if (all.isEmpty()) return "No fleet is connected."
        return all.joinToString(" ", transform = ::machineAccessMessage)
    }

    fun openForge() {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        if (machines.all.none { it.canMutate } || current.groupEditor != null) return
        claimNavigation()
        cancelDirectorySearch()
        state = current.copy(
            forge = ForgeState(
                ForgeForm(null, "", null, "", "", dashboardEntry.view.creationDraft()),
                pending = false,
                failure = ForgeFailure.None,
                surface = ForgeSurface.Form,
            ),
        )
    }

    fun browseWorkingDirectoryHome() {
        val forge = (state as? SkidbladnirUiState.Dashboard)?.forge ?: return
        if (forge.surface == ForgeSurface.Form) requestDirectory(HomeDirectory.Home)
    }

    fun openWorkingDirectoryChild(directory: HomeDirectory) {
        val view = activeWorkingDirectoryPicker()?.actionableDirectoryView() ?: return
        if (view.listing.children.any { it.directory == directory }) requestDirectory(directory, view)
    }

    fun openWorkingDirectoryParent() {
        val view = activeWorkingDirectoryPicker()?.actionableDirectoryView() ?: return
        requestDirectory(view.listing.parentDirectory ?: return, view)
    }

    fun retryWorkingDirectory() {
        val failed = activeWorkingDirectoryPicker()?.load as? DirectoryLoad.Failed ?: return
        requestDirectory(failed.candidate, failed.view)
    }

    fun refineWorkingDirectory(view: DirectoryView, filter: String, showHidden: Boolean): Boolean {
        if (activeWorkingDirectoryPicker()?.load?.view !== view) return false
        if (view.refine(filter, showHidden)) claimNavigation()
        return true
    }

    fun focusWorkingDirectory() {
        val forge = (state as? SkidbladnirUiState.Dashboard)?.forge ?: return
        if (forge.directorySearch is DirectorySearchState.Loading || forge.directorySearch is DirectorySearchState.Ready) return
        scheduleDirectorySearch()
    }

    private fun scheduleDirectorySearch() {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val forge = current.forge ?: return
        val span = foreground ?: return
        if (forge.pending || forge.surface != ForgeSurface.Form) return
        val input = classifyWorkingDirectory(forge.form.cwd) as? WorkingDirectoryInput.Query ?: return
        val handle = forge.form.machineHandle ?: return
        if (!machines.canMutate(handle)) return
        // Each edit gets a distinct snapshot; reference equality binds the debounce and the reply to it.
        val loading = DirectorySearchState.Loading()
        state = current.copy(forge = forge.copy(directorySearch = loading))
        directorySearch = span.launch {
            delay(150)
            val active = (state as? SkidbladnirUiState.Dashboard)?.forge ?: return@launch
            if (active.directorySearch !== loading || active.form.machineHandle != handle) return@launch
            if (!machines.canMutate(handle)) {
                updateForge { it.copy(directorySearch = DirectorySearchState.Idle) }
                return@launch
            }
            machines.request(handle, { GatewayClient.searchDirectories(it, input.terms) }) { result ->
                val dashboard = state as? SkidbladnirUiState.Dashboard ?: return@request
                val currentForge = dashboard.forge ?: return@request
                if (currentForge.directorySearch !== loading || currentForge.form.machineHandle != handle) return@request
                state = dashboard.copy(forge = currentForge.copy(directorySearch = if (!machines.canMutate(handle)) {
                    DirectorySearchState.Idle
                } else when (result) {
                    is GatewayResult.Success -> DirectorySearchState.Ready(result.value)
                    is GatewayResult.Failure -> DirectorySearchState.Failed(result.failure)
                }))
            }
        }
    }

    private fun cancelDirectorySearch() {
        directorySearch?.cancel()
        directorySearch = null
    }

    fun chooseWorkingDirectory(handle: MachineHandle, directory: WorkingDirectoryPath): Boolean {
        val current = state as? SkidbladnirUiState.Dashboard ?: return false
        val forge = current.forge ?: return false
        if (forge.form.machineHandle != handle) return false
        val machine = machines[handle] ?: return false
        if (foreground == null || !machine.canMutate || forge.pending || forge.surface != ForgeSurface.Form) return false
        val literal = when (val input = classifyWorkingDirectory(forge.form.cwd)) {
            WorkingDirectoryInput.Home -> directory.encoded == "~"
            is WorkingDirectoryInput.Literal -> directory == input.path
            is WorkingDirectoryInput.Query, WorkingDirectoryInput.Invalid -> false
        }
        if (!literal && directory !in workingDirectoryChoices(forge, machine)) return false
        if (forge.form.cwd != directory.encoded) claimNavigation()
        cancelDirectorySearch()
        state = current.copy(forge = forge.copy(
            form = forge.form.copy(cwd = directory.encoded),
            failure = forge.failure.afterWorkingDirectoryChoice(),
            directorySearch = DirectorySearchState.Idle,
        ))
        return true
    }

    fun useCurrentWorkingDirectory(): Boolean {
        val picker = activeWorkingDirectoryPicker() ?: return false
        if (foreground == null || machines[picker.machine.handle]?.canMutate != true) return false
        return updateForge(userEdit = true, ::useCurrentWorkingDirectory)?.surface == ForgeSurface.Form
    }

    fun workingDirectoryBack(): Boolean {
        if (activeWorkingDirectoryPicker() == null) return false
        return updateForge(userEdit = true, ::workingDirectoryBack)?.surface == ForgeSurface.Form
    }

    fun cancelWorkingDirectoryPicker(): Boolean {
        if (activeWorkingDirectoryPicker() == null) return false
        return updateForge(userEdit = true, ::cancelWorkingDirectoryPicker)?.surface == ForgeSurface.Form
    }

    private fun updateForge(userEdit: Boolean = false, transform: (ForgeState) -> ForgeState): ForgeState? {
        val current = state as? SkidbladnirUiState.Dashboard ?: return null
        val forge = current.forge ?: return null
        val updated = transform(forge)
        if (updated != forge) {
            if (userEdit) claimNavigation()
            state = current.copy(forge = updated)
        }
        return updated
    }

    private fun activeWorkingDirectoryPicker(): WorkingDirectoryPickerState? {
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return null
        return (dashboard.forge?.surface as? ForgeSurface.DirectoryPicker)?.picker
    }

    private fun requestDirectory(directory: HomeDirectory, retained: DirectoryView? = null) {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val forge = current.forge ?: return
        val handle = forge.form.machineHandle ?: return
        if (foreground == null || forge.pending || !machines.canMutate(handle)) return
        val active = (forge.surface as? ForgeSurface.DirectoryPicker)?.picker
        val machine = active?.machine ?: machines[handle]?.machine ?: return
        claimNavigation()
        val request = DirectoryRequest(directory)
        val picker = WorkingDirectoryPickerState(
            machine, DirectoryLoad.Loading(request, retained), active?.history.orEmpty(),
        )
        cancelDirectorySearch()
        state = current.copy(forge = forge.copy(
            surface = ForgeSurface.DirectoryPicker(picker), directorySearch = DirectorySearchState.Idle,
        ))
        machines.request(handle, { GatewayClient.listDirectory(it, directory) }) { result ->
            val currentPicker = activeWorkingDirectoryPicker() ?: return@request
            val next = currentPicker.complete(request, result)
            if (next !== currentPicker) updateForge { it.copy(surface = ForgeSurface.DirectoryPicker(next)) }
        }
    }

    fun resumeForgeRecovery() {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val recovery = current.forgeRecovery as? ForgeRecovery.ReviewReady ?: return
        val target = current.machines.singleOrNull { it.machine.handle == recovery.draft.machineHandle } ?: return
        if (!target.canMutate) return
        claimNavigation()
        state = current.copy(
            forge = ForgeState(
                ForgeForm(recovery.draft),
                pending = false,
                failure = ForgeFailure.None,
                surface = ForgeSurface.Form,
            ),
            forgeRecovery = null,
        )
    }

    fun dismissForge() {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val forge = current.forge ?: return
        if (!forge.pending && forge.quota?.spending == null) {
            claimNavigation()
            cancelDirectorySearch()
            cancelForgeQuotaRead()
            state = current.copy(forge = null)
        }
    }

    fun discardForgeRecovery() {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        if (current.forgeRecovery !is ForgeRecovery.RefreshRequired) state = current.copy(forgeRecovery = null)
    }

    fun updateForgeDraft(transform: (ForgeForm) -> ForgeForm) {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val forge = current.forge ?: return
        if (forge.pending || forge.quota?.spending != null) return
        val proposed = transform(forge.form)
        if (proposed.machineHandle != null && machines[proposed.machineHandle] == null) return
        val updated = forge.withForm(proposed)
        val directoryChanged = updated.form.machineHandle != forge.form.machineHandle || updated.form.cwd != forge.form.cwd
        val quotaTargetChanged = updated.quota !== forge.quota
        if (quotaTargetChanged) cancelForgeQuotaRead()
        if (updated != forge) claimNavigation()
        if (directoryChanged) cancelDirectorySearch()
        state = current.copy(forge = updated)
        if (directoryChanged) scheduleDirectorySearch()
        if (quotaTargetChanged) pollForgeQuota()
    }

    private var quotaRead: Job? = null
    private var quotaSummaryStarted: Long? = null

    private fun cancelForgeQuotaRead() {
        quotaRead?.cancel()
        quotaRead = null
        quotaSummaryStarted = null
    }

    private fun activeForge() = (state as? SkidbladnirUiState.Dashboard)?.forge

    private var quotaFleet: String? = null
    private var quotaRevision = 0L
    private val quotaViews = mutableMapOf<ProfileKey, ProfileQuota>()
    private val quotaReceipts = mutableMapOf<ProfileKey, QuotaFeedback>()

    private fun adoptQuotaFleet(fleetId: String?, revision: Long) {
        if (fleetId == quotaFleet && revision <= quotaRevision) return
        cancelForgeQuotaRead()
        quotaViews.clear()
        if (fleetId != quotaFleet) quotaReceipts.clear()
        quotaRevision = revision
        quotaFleet = fleetId
        updateForge { forge ->
            forge.copy(quota = forge.quota?.let { ForgeQuotaState(it.target, spending = it.spending, outcome = quotaReceipts[it.target]) })
        }
    }

    private fun invalidateQuotaRoutes(changed: Set<MachineHandle>) {
        updateForge { forge ->
            val quota = forge.quota ?: return@updateForge forge
            if (quota.route?.machine !in changed && quota.spending?.route?.machine !in changed) return@updateForge forge
            forge.copy(quota = quota.copy(
                route = null, confirmation = null, selectedGrant = null, spending = null, outcome = quotaReceipts[quota.target],
            ))
        }
    }

    private fun admitQuotaRevision(fleetId: String, revision: Long): Boolean {
        if (fleetId != quotaFleet || revision < quotaRevision) return false
        if (revision > quotaRevision) quotaViews.clear()
        quotaRevision = revision
        return true
    }

    // Any enrolled gateway can serve the fleet projection. Prioritize known-reachable
    // installations; only read operations may try another credential.
    private suspend fun <T> readFleetQuota(accept: (T) -> Boolean, read: suspend (MachineCredential) -> GatewayResult<T>): GatewayResult<T> {
        val candidates = machines.all.filter { machines.polled(it.machine.handle) }.sortedByDescending { it.canMutate }
        val deadline = SystemClock.elapsedRealtime() + 15_000L
        for ((i, machine) in candidates.withIndex()) {
            val handle = machine.machine.handle
            val credential = machines.credential(handle) ?: continue
            val remaining = deadline - SystemClock.elapsedRealtime()
            val timeout = remaining / (candidates.size - i)
            val result = withTimeoutOrNull(timeout) { read(credential) } ?: continue
            if (!sameAuthority(credential, machines.credential(handle)) || !machines.polled(handle)) continue
            when (result) {
                is GatewayResult.Success -> if (accept(result.value)) return result
                is GatewayResult.Failure -> machines.accessFailure(handle, result.failure)
            }
        }
        return GatewayResult.Failure(GatewayFailure.Transport)
    }

    private fun pollForgeQuota() {
        val forge = activeForge() ?: return
        val quota = forge.quota ?: return
        if (quotaRead?.isActive == true || quota.spending != null || foreground == null) return
        val now = SystemClock.elapsedRealtime()
        if (quotaSummaryStarted?.let { now - it < 60_000 } == true) return
        if (forge.surface == ForgeSurface.Quota && quota.confirmation == null && quota.selectedGrant == null) {
            refreshForgeQuota()
            return
        }
        if (forge.surface != ForgeSurface.Form && forge.surface != ForgeSurface.Quota) return
        quotaSummaryStarted = now
        updateForge { it.copy(quota = quota.copy(
            reading = forge.surface == ForgeSurface.Form, view = quotaViews[quota.target] ?: quota.view, outcome = quotaReceipts[quota.target],
        )) }
        quotaRead = foreground?.launch {
            val before = quotaRevision
            val result = readFleetQuota({ admitQuotaRevision(it.fleetId, it.configRevision) }, GatewayClient::readProfileQuotas)
            val summary = (result as? GatewayResult.Success)?.value
            val admitted = summary != null
            if (admitted) {
                quotaViews.clear()
                summary.profiles.associateByTo(quotaViews) { it.key }
            }
            updateForge { current ->
                val active = current.quota?.takeIf { it.target == quota.target } ?: return@updateForge current
                val updated = if (admitted) quotaViews[active.target] else active.view
                val route = active.route?.takeIf { admitted && before == quotaRevision && updated?.state == QuotaReadState.Ready &&
                    it.count == updated.bankedCount && active.view?.accountName == updated.accountName }
                current.copy(quota = active.copy(
                    route = route, confirmation = active.confirmation?.takeIf { route != null },
                    selectedGrant = active.selectedGrant?.takeIf { route != null },
                    reading = false, failed = !admitted, declared = if (admitted) active.target in quotaViews else active.declared,
                    view = updated,
                ))
            }
        }
    }

    fun openForgeQuota() {
        val forge = activeForge() ?: return
        if (forge.surface != ForgeSurface.Form || forge.quota?.declared == false || forge.quota == null) return
        cancelDirectorySearch()
        updateForge(userEdit = true) { it.copy(surface = ForgeSurface.Quota, directorySearch = DirectorySearchState.Idle) }
        refreshForgeQuota()
    }

    fun closeForgeQuota() {
        val forge = activeForge() ?: return
        val quota = forge.quota ?: return
        if (forge.surface != ForgeSurface.Quota || quota.spending != null) return
        cancelForgeQuotaRead()
        updateForge(userEdit = true) { it.copy(
            surface = ForgeSurface.Form,
            quota = quota.copy(reading = false, route = null, selectedGrant = null, confirmation = null),
        ) }
        pollForgeQuota()
    }

    fun refreshForgeQuota(userEdit: Boolean = false) {
        val forge = activeForge() ?: return
        val quota = forge.quota ?: return
        if (forge.surface != ForgeSurface.Quota || quota.spending != null || foreground == null) return
        quotaRead?.cancel()
        quotaSummaryStarted = SystemClock.elapsedRealtime()
        updateForge(userEdit = userEdit && (quota.selectedGrant != null || quota.confirmation != null)) { it.copy(quota = quota.copy(
            reading = true, route = null, selectedGrant = null, confirmation = null,
            view = quotaViews[quota.target] ?: quota.view, outcome = quotaReceipts[quota.target],
        )) }
        quotaRead = foreground?.launch {
            val credentials = machines.credentials()
            var known = quotaViews[quota.target] ?: quota.view
            var admitted = false
            if (known?.provider != AgentProvider.Codex) {
                val result = readFleetQuota({ admitQuotaRevision(it.fleetId, it.configRevision) }, GatewayClient::readProfileQuotas)
                val summary = (result as? GatewayResult.Success)?.value
                if (summary != null) {
                    admitted = true
                    quotaViews.clear()
                    summary.profiles.associateByTo(quotaViews) { it.key }
                    known = quotaViews[quota.target]
                }
            }
            val detail = if (known?.provider == AgentProvider.Codex) {
                val result = readFleetQuota<ProfileQuotaDetail>({ admitQuotaRevision(it.fleetId, it.configRevision) }) {
                    GatewayClient.prepareProfileReset(it, quota.target)
                }
                (result as? GatewayResult.Success)?.value
            } else null
            if (detail != null) {
                admitted = true
                quotaViews[quota.target] = detail.view
            }
            updateForge { current ->
                val active = current.quota?.takeIf { it.target == quota.target && current.surface == ForgeSurface.Quota }
                    ?: return@updateForge current
                current.copy(quota = active.copy(
                    view = if (admitted) quotaViews[quota.target] else active.view,
                    declared = if (admitted) quota.target in quotaViews else active.declared,
                    route = detail?.route?.takeIf { route ->
                        machines.polled(route.machine) && sameAuthority(credentials.singleOrNull { it.machine.handle == route.machine },
                            machines.credential(route.machine))
                    },
                    reading = false, failed = !admitted, outcome = quotaReceipts[quota.target],
                ))
            }
        }
    }

    fun selectForgeQuotaGrant(grant: QuotaGrant) = updateForge(userEdit = true) { forge ->
        val quota = forge.quota ?: return@updateForge forge
        if (forge.surface != ForgeSurface.Quota || grant !in quota.selectableGrants(Instant.now())) forge
        else forge.copy(quota = quota.copy(selectedGrant = grant))
    }

    fun cancelForgeQuotaGrant() {
        updateForge(userEdit = true) { forge -> forge.copy(quota = forge.quota?.copy(selectedGrant = null, confirmation = null)) }
    }

    fun reviewForgeQuotaSpend() {
        updateForge(userEdit = true) { forge ->
            val quota = forge.quota ?: return@updateForge forge
            val grant = quota.selectedGrant ?: return@updateForge forge
            val profile = quota.view ?: return@updateForge forge
            val route = quota.route ?: return@updateForge forge
            if (forge.surface != ForgeSurface.Quota || quota.confirmation != null ||
                grant !in quota.selectableGrants(Instant.now()) || !machines.polled(route.machine)) return@updateForge forge
            forge.copy(quota = quota.copy(confirmation = QuotaConfirmation(
                quota.target, route, grant, UUID.randomUUID().toString(), profile.label, profile.accountName,
            )))
        }
    }

    fun cancelForgeQuotaConfirmation() {
        updateForge(userEdit = true) { forge -> forge.copy(quota = forge.quota?.copy(confirmation = null)) }
    }

    fun confirmForgeQuotaSpend(confirmation: QuotaConfirmation) {
        val forge = activeForge() ?: return
        val quota = forge.quota ?: return
        if (forge.surface != ForgeSurface.Quota || quota.confirmation !== confirmation) return
        if (quota.route != confirmation.route || !machines.polled(confirmation.route.machine) ||
            confirmation.grant !in quota.selectableGrants(Instant.now())) {
            val feedback = confirmation.receipt("Reset was not sent. Refresh and review the grant again.")
            quotaReceipts[confirmation.profile] = feedback
            updateForge(userEdit = true) { it.copy(quota = quota.copy(
                route = null, confirmation = null, selectedGrant = null, outcome = feedback,
            )) }
            return
        }
        // A lost poll or foreground lifetime can end the observer before the provider replies.
        // Keep the original reviewed identity and never repeat the write.
        quotaReceipts[confirmation.profile] = confirmation.lostResponse()
        updateForge(userEdit = true) { it.copy(quota = quota.copy(
            confirmation = null, selectedGrant = null, route = null, spending = confirmation, outcome = null,
        )) }
        fun finish(feedback: QuotaFeedback) {
            quotaReceipts[confirmation.profile] = feedback
            updateForge { current ->
                val active = current.quota?.takeIf { it.spending === confirmation } ?: return@updateForge current
                current.copy(quota = active.copy(spending = null, failed = true, outcome = feedback))
            }
        }
        machines.mutate(
            confirmation.route.machine, Reservation.None,
            call = { GatewayClient.redeemQuotaReset(it, confirmation) },
            beforeAccessLoss = { failure ->
                finish(if (failure.dispatch == MutationDispatch.NotSent) confirmation.receipt("Reset was not sent.")
                       else confirmation.lostResponse())
            },
        ) { _, result ->
            val feedback = when (result) {
                is GatewayResult.Success -> confirmation.receipt(result.value.outcome.text)
                is GatewayResult.Failure -> if (gatewayRefusedBeforeDispatch(result.failure)) confirmation.receipt("Reset was not sent.")
                    else confirmation.lostResponse()
            }
            finish(feedback)
            if (result is GatewayResult.Success) refreshForgeQuota()
        }
    }

    fun resumeForgeQuota() {
        val forge = activeForge() ?: return
        if (forge.surface == ForgeSurface.Quota && forge.quota?.reading != true) refreshForgeQuota()
    }

    fun forge() {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val forge = current.forge ?: return
        val draft = forge.admissibleSubmission() ?: return
        val handle = draft.machineHandle
        if (!machines.canMutate(handle)) return
        claimNavigation()
        state = current.copy(
            forge = forge.copy(
                pending = true,
                failure = ForgeFailure.None,
                surface = ForgeSurface.Form,
            ),
        )
        machines.mutate(handle, Reservation.Inventory, { branches.create(it, draft) }) { _, result ->
            machines.refresh(handle)
            val active = (state as? SkidbladnirUiState.Dashboard)?.forge ?: return@mutate
            if (!active.pending || active.form !== forge.form) return@mutate
            when (result) {
                is GatewayResult.Success -> {
                    result.value.warning?.let {
                        pendingDashboardNotice = it
                        android.widget.Toast.makeText(applicationContext, it, android.widget.Toast.LENGTH_LONG).show()
                    }
                    enterCreatedTerminal(SessionTarget(handle, result.value.session))
                }
                is GatewayResult.Failure -> {
                    val failure = result.failure
                    if (failure is GatewayFailure.Api && gatewayRefusedBeforeDispatch(failure)) {
                        machines.settle(handle)
                        updateForge { it.copy(pending = false, failure = ForgeFailure.Definite(failure), surface = ForgeSurface.Form) }
                    } else {
                        machines.fail(handle, failure)
                        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return@mutate
                        state = dashboard.copy(
                            forge = null,
                            forgeRecovery = ForgeRecovery.RefreshRequired(checkNotNull(active.form.submission())),
                        )
                    }
                }
            }
        }
    }

    fun newTerminalFrom(attempt: TerminalAttachment, shown: TmuxSession) {
        val source = state as? SkidbladnirUiState.Terminal ?: return
        val remote = shown.connection != null
        if (source.attempt != attempt || source.target.session.activePaneId != shown.activePaneId ||
            remote != (source.target.session.connection != null) ||
            source.shellPending || source.close != null || source.rename != null ||
            !terminalActionAdmissible(source.machine.canMutate, source.attempt.status)) return
        val handle = source.target.machineHandle
        if (!machines.canMutate(handle)) return
        claimNavigation()
        if (remote) {
            attachment?.detach()
            publishDashboard(carry = ForgeCarry(
                ForgeState(
                    ForgeForm(handle, "", LaunchChoice.Terminal, "", "",
                        GroupDraft.Chosen(source.target.session.group?.text.orEmpty())),
                    pending = false,
                    failure = ForgeFailure.None,
                    surface = ForgeSurface.Form,
                ),
                null,
            ))
            verifyVisibleInventory()
            return
        }
        state = source.copy(shellPending = true)
        machines.mutate(handle, Reservation.Inventory, { GatewayClient.createShell(it, source.target) }) { _, result ->
            machines.refresh(handle)
            val current = state as? SkidbladnirUiState.Terminal ?: return@mutate
            if (current.attempt != source.attempt || !current.shellPending) return@mutate
            when (result) {
                is GatewayResult.Success -> enterCreatedTerminal(SessionTarget(handle, result.value))
                is GatewayResult.Failure -> {
                    val definite = gatewayRefusedBeforeDispatch(result.failure)
                    if (definite) machines.settle(handle) else machines.fail(handle, result.failure)
                    val active = state as? SkidbladnirUiState.Terminal ?: return@mutate
                    state = active.copy(shellPending = false)
                    val message = if (definite) {
                        gatewayFailureMessage(result.failure)
                    } else "Terminal creation outcome unknown. Inspect the session collection before creating another."
                    android.widget.Toast.makeText(applicationContext, message, android.widget.Toast.LENGTH_LONG).show()
                }
            }
        }
    }

    fun openGroupEditor(target: SessionTarget) {
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
        if (dashboard.forge != null || dashboard.close != null || dashboard.groupEditor != null) return
        val machine = machines[target.machineHandle] ?: return
        if (!machine.canMutate) return
        val observed = machine.inventory.observedSession(target.session) ?: return
        claimNavigation()
        state = dashboard.copy(groupEditor = beginGroupEdit(target.copy(session = observed)))
    }

    fun updateGroupDraft(draft: String) {
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
        val editor = dashboard.groupEditor ?: return
        val updated = editor.withDraft(draft)
        if (updated == editor) return
        claimNavigation()
        state = dashboard.copy(groupEditor = updated)
    }

    fun dismissGroupEditor() {
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
        val editor = dashboard.groupEditor ?: return
        val updated = editor.dismissed()
        if (updated == editor) return
        claimNavigation()
        state = dashboard.copy(groupEditor = updated)
    }

    fun submitGroup() {
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
        val editor = dashboard.groupEditor ?: return
        val handle = editor.target.machineHandle
        val machine = machines[handle] ?: return
        if (!editor.groupAdmits(machine) || !machines.canMutate(handle)) return
        claimNavigation()
        val label = groupLabelOf(editor.draft)
        val sending = editor.copy(phase = EditPhase.Sending, error = null, labelRejection = null)
        state = dashboard.copy(groupEditor = sending)
        machines.mutate(handle, Reservation.Metadata, { GatewayClient.setSessionGroup(it, editor.target, label) }) { fence, result ->
            val reply = sending.afterReply(result)
            if (!reply.needsRead) machines.settleMetadata(handle, fence)
            val current = state as? SkidbladnirUiState.Dashboard
            if (current?.groupEditor == sending) state = current.copy(groupEditor = reply.edit)
            if (reply.needsRead) machines.refresh(handle)
        }
    }

    private fun advanceGroupEditor(handle: MachineHandle) {
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
        val editor = dashboard.groupEditor ?: return
        if (editor.target.machineHandle != handle) return
        // The caller has just published this machine's Fresh snapshot, so absence means the lifetime ended.
        val observed = (machines[handle] ?: return).inventory.observedSession(editor.target.session)
        state = dashboard.copy(
            groupEditor = editor.afterRead(observed),
            notice = if (observed == null) "that session lifetime is no longer available." else dashboard.notice,
        )
    }

    fun openTerminal(target: SessionTarget) {
        if ((state as? SkidbladnirUiState.Dashboard)?.groupEditor != null) return
        val machine = machines[target.machineHandle] ?: return
        if (!machine.canMutate) return
        val session = machine.inventory.observedSession(target.session) ?: return
        claimNavigation()
        enterTerminal(target.machineHandle, session)
    }

    /** A newer local choice or notification owns navigation, including while the fleet starts. */
    fun claimNavigation() {
        val previous = notificationOpen
        notificationOpen = null
        previous?.read?.cancel()
    }

    fun openNotificationReference(ref: String) {
        val key = notificationReference(ref) ?: return
        claimNavigation()
        if (activeForge()?.quota?.spending != null) {
            notificationFailure("A usage reset is in progress. Open the terminal after the result arrives.")
            return
        }
        notificationOpen = NotificationOpen(key)
        if (foreground != null && state != SkidbladnirUiState.Booting) resolveNotificationOpen()
    }

    private fun resolveNotificationOpen() {
        val open = notificationOpen ?: return
        val handle = MachineHandle(open.key.machine)
        val machine = machines[handle]?.machine?.takeUnless { state is SkidbladnirUiState.FleetConnect }
        val read = machine?.let {
            machines.read(handle) { result ->
                if (notificationOpen !== open) return@read
                notificationOpen = null
                when (result) {
                    is GatewayResult.Failure -> notificationFailure(machineError(machine, result.failure))
                    is GatewayResult.Success -> {
                        val session = result.value.sessions.singleOrNull {
                            it.tmuxId == open.key.tmuxId && it.identityToken == open.key.identityToken
                        }
                        if (session == null) notificationFailure("that session lifetime is no longer available.")
                        else {
                            inspectingClose = null
                            enterTerminal(handle, session)
                        }
                    }
                }
            }
        }
        if (read == null) {
            notificationOpen = null
            notificationFailure("that session's machine is unavailable.")
        } else {
            open.read = read
            read.invokeOnCompletion { cause ->
                if (cause is kotlinx.coroutines.CancellationException) app.launch {
                    if (notificationOpen === open) notificationOpen = null
                }
            }
        }
    }

    private fun notificationFailure(message: String) {
        val dashboard = state as? SkidbladnirUiState.Dashboard
        if (dashboard != null && inspectingClose == null &&
            dashboard.groupEditor == null && dashboard.forge == null && dashboard.close == null) {
            state = dashboard.copy(notice = message)
        } else {
            android.widget.Toast.makeText(applicationContext, message, android.widget.Toast.LENGTH_LONG).show()
        }
    }

    /** Every entry starts Preparing; the gateway checks the session lifetime at attach. */
    private fun enterTerminal(handle: MachineHandle, session: TmuxSession) {
        val machine = machines[handle] ?: return
        attachment?.detach()
        textSize.sheet(open = false)
        conversationShown = true
        val target = SessionTarget(handle, session)
        state = SkidbladnirUiState.Terminal(
            machine = machine,
            machines = machines.all,
            attempt = TerminalAttachment(checkNotNull(machines.credential(handle)), target, notifications, { conversationShown && target.session.managed }) {
                machines.accessFailure(handle, it)
            },
            textSize = textSize.state,
            close = null,
        )
        publish()
        // The saved size is loaded before the page exists; the page is created only once it is Ready.
        if (textSize.state == TerminalTextSizeState.Unavailable) textSize.read()
    }

    private fun enterCreatedTerminal(target: SessionTarget) {
        dashboardEntry.followCreatedMembership(target.session.group)
        enterTerminal(target.machineHandle, target.session)
    }

    fun openTextSize() {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        if (current.rename != null || current.close != null || terminalTextSizeSheet(textSize.state, current.attempt.status) != null) return
        if (textSize.state !is TerminalTextSizeState.Ready || !terminalPageLive(current.attempt.status)) return
        attachment?.resetInputState()
        claimNavigation()
        textSize.sheet(open = true)
    }

    fun dismissTextSize() {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        if (terminalTextSizeSheet(textSize.state, current.attempt.status) != null) {
            claimNavigation()
            textSize.sheet(open = false)
        }
    }

    fun decreaseTextSize() = writeTextSize { it - 1 }

    fun increaseTextSize() = writeTextSize { it + 1 }

    fun resetTextSize() = writeTextSize { TERMINAL_TEXT_SIZE_DEFAULT_SP }

    fun retryTextSizeRead() {
        if (state is SkidbladnirUiState.Terminal && textSize.state == TerminalTextSizeState.Unavailable) textSize.read()
    }

    private fun writeTextSize(next: (committedSp: Int) -> Int) {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        val ready = textSize.state as? TerminalTextSizeState.Ready ?: return
        val nominalSp = next(ready.nominalSp)
        if (!terminalTextSizeStepAdmissible(ready, current.attempt.status, nominalSp)) return
        textSize.write(nominalSp) { attachment?.setTextSize(it) }
    }

    fun openRename(attempt: TerminalAttachment) {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        if (current.attempt != attempt || current.rename != null || current.close != null || terminalTextSizeSheet(current.textSize, current.attempt.status) != null ||
            !terminalActionAdmissible(current.machine.canMutate, current.attempt.status)
        ) return
        attachment?.resetInputState()
        claimNavigation()
        state = current.copy(rename = beginRename(current.target))
    }

    fun updateRenameDraft(draft: String) {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        val rename = current.rename ?: return
        val updated = rename.withDraft(draft)
        if (updated != rename) {
            claimNavigation()
            state = current.copy(rename = updated)
        }
    }

    fun dismissRename() {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        val rename = current.rename ?: return
        val updated = rename.dismissed()
        if (updated != rename) {
            claimNavigation()
            state = current.copy(rename = updated)
        }
    }

    fun submitRename() {
        val rename = (state as? SkidbladnirUiState.Terminal)?.rename ?: return
        submitNaming(SessionNaming.Manual(rename.draft))
    }

    fun useAutomaticTitle() = submitNaming(SessionNaming.Automatic)

    private fun submitNaming(naming: SessionNaming) {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        val rename = current.rename ?: return
        if (!rename.renameAdmits(naming, current.target, terminalActionAdmissible(current.machine.canMutate, current.attempt.status))) return
        val sending = rename.sendingRename(naming)
        val handle = current.target.machineHandle
        if (!machines.canMutate(handle)) return
        val attempt = current.attempt
        claimNavigation()
        state = current.copy(rename = sending)
        machines.mutate(handle, Reservation.Metadata, {
            GatewayClient.renameSession(it, sending.target, sending.expectedNaming, naming)
        }) { fence, result ->
            val reply = sending.afterReply(result)
            if (!reply.needsRead) machines.settleMetadata(handle, fence)
            val terminal = state as? SkidbladnirUiState.Terminal
            if (terminal?.attempt == attempt && terminal.rename == sending) state = terminal.copy(rename = reply.edit)
            if (reply.needsRead) machines.refresh(handle)
        }
    }

    /** No inventory read: the gateway checks the lifetime at attach, and the adopted session is the latest observed one. */
    fun reattachTerminal() {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        if (current.close?.pending == true || !terminalActionAdmissible(current.machine.canMutate, current.attempt.status)) return
        claimNavigation()
        enterTerminal(
            current.target.machineHandle,
            current.machine.inventory.observedSession(current.target.session) ?: current.target.session,
        )
    }

    fun detachToSessions() {
        if (state is SkidbladnirUiState.Terminal) claimNavigation()
        val presented = attachment?.presented == true
        attachment?.detach()
        publishDashboard()
        if (!presented) verifyVisibleInventory()
    }

    fun stopTerminal(target: SessionTarget) {
        val handle = target.machineHandle
        val machine = machines[handle] ?: return
        if (!machines.canMutate(handle)) return
        val stop = TerminalStop(handle)
        val current = state
        state = when (current) {
            is SkidbladnirUiState.Dashboard -> {
                if (current.stop != null || current.close != null || current.groupEditor != null || current.forge != null) return
                current.copy(stop = stop)
            }
            is SkidbladnirUiState.Terminal -> {
                if (current.stop != null || current.close != null || current.rename != null ||
                    !terminalActionAdmissible(machine.canMutate, current.attempt.status) || current.target.machineHandle != target.machineHandle ||
                    current.target.session.identityToken != target.session.identityToken) return
                attachment?.resetInputState()
                current.copy(stop = stop)
            }
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> return
        }
        machines.mutate(handle, Reservation.None, { GatewayClient.stopTerminal(it, target) }) { _, result ->
            state = when (val latest = state) {
                is SkidbladnirUiState.Dashboard -> if (latest.stop === stop) latest.copy(stop = null) else latest
                is SkidbladnirUiState.Terminal -> if (latest.stop === stop) latest.copy(stop = null) else latest
                SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> latest
            }
            val message = when (result) {
                is GatewayResult.Success -> terminalStopMessage(result.value)
                is GatewayResult.Failure -> if (result.failure is GatewayFailure.Api && result.failure.dispatch == MutationDispatch.NotSent) {
                    machineError(machine.machine, result.failure)
                } else TERMINAL_INPUT_UNKNOWN
            }
            android.widget.Toast.makeText(applicationContext, message, android.widget.Toast.LENGTH_LONG).show()
            machines.refresh(handle)
        }
    }

    fun clearParent(target: SessionTarget) {
        val handle = target.machineHandle
        if (target.session.parent == null || !machines.canMutate(handle)) return
        machines.mutate(handle, Reservation.Inventory, { branches.clearParent(target) }) { _, result ->
            val warning = when (result) {
                is GatewayResult.Success -> result.value
                is GatewayResult.Failure -> gatewayFailureMessage(result.failure)
            }
            if (warning != null) pendingDashboardNotice = warning
            android.widget.Toast.makeText(applicationContext, warning ?: "parent changed", android.widget.Toast.LENGTH_LONG).show()
            machines.refresh(handle)
        }
    }

    fun requestClose(target: SessionTarget) = prepareClose(target, terminalOnly = false)

    fun requestTerminalClose(target: SessionTarget) = prepareClose(target, terminalOnly = true)

    private fun prepareClose(target: SessionTarget, terminalOnly: Boolean) {
        val machine = machines[target.machineHandle] ?: return
        if (closeActions.pending || machine.inventory.observedSession(target.session) == null) return
        val close = CloseState(machine.machine, target, false, terminalOnly)
        state = when (val current = state) {
            is SkidbladnirUiState.Dashboard -> if (machine.canMutate && current.groupEditor == null && current.close == null && current.stop == null) current.copy(close = close) else return
            is SkidbladnirUiState.Terminal ->
                if (current.close == null && current.stop == null && current.rename == null && terminalTextSizeSheet(current.textSize, current.attempt.status) == null &&
                    terminalActionAdmissible(machine.canMutate, current.attempt.status)
                ) {
                    attachment?.resetInputState()
                    current.copy(close = close)
                } else {
                    return
                }
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> return
        }
        claimNavigation()
        foreground?.launch {
            val preview = Branches { handle -> machines.credential(handle)?.takeIf { close.allowsPreview(handle) } }
            val result = preview.preview(target, terminalOnly)
            val current = state
            val next = (result as? GatewayResult.Success)?.let { close.reviewed(it.value) }
            state = when (current) {
                is SkidbladnirUiState.Dashboard -> if (current.close === close) current.copy(close = next) else return@launch
                is SkidbladnirUiState.Terminal -> if (current.close === close) current.copy(close = next) else return@launch
                else -> return@launch
            }
            if (result is GatewayResult.Failure) closeActions.previewFailed(close, result.failure)
        }
    }

    fun dismissClose() {
        val current = state
        val next = when (current) {
            is SkidbladnirUiState.Dashboard -> if (current.close?.pending == true) current else current.copy(close = null)
            is SkidbladnirUiState.Terminal -> if (current.close?.pending == true) current else current.copy(close = null)
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> current
        }
        if (next != current) {
            claimNavigation()
            state = next
        }
    }

    fun confirmClose() {
        val current = state
        val close = when (current) {
            is SkidbladnirUiState.Dashboard -> current.close
            is SkidbladnirUiState.Terminal -> current.close
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> null
        } ?: return
        val plan = close.plan ?: return
        if (closeActions.pending || close.pending || !machines.canMutate(close.target.machineHandle)) return
        val pending = close.copy(pending = true)
        state = when (current) {
            is SkidbladnirUiState.Dashboard -> current.copy(close = pending)
            is SkidbladnirUiState.Terminal -> {
                if (!terminalActionAdmissible(current.machine.canMutate, current.attempt.status)) return
                current.copy(close = pending)
            }
            else -> return
        }
        claimNavigation()
        closeActions.submit(plan, machines.credentials())
    }

    private fun advanceTerminalRename(handle: MachineHandle) {
        val terminal = state as? SkidbladnirUiState.Terminal ?: return
        val rename = terminal.rename ?: return
        if (terminal.target.machineHandle != handle) return
        // The caller has just published this machine's Fresh snapshot, so absence means the lifetime ended.
        val observed = terminal.machine.inventory.observedSession(terminal.target.session)
        if (observed == null) {
            terminal.attempt.reconnectRequired("${terminal.machine.machine.label.text}: that session lifetime is no longer available.")
            state = terminal.copy(rename = null)
            return
        }
        state = terminal.copy(rename = rename.afterRead(observed))
    }

    /** The machine is already downgraded and unpolled; this routes the ui away from it. */
    private fun machineAccessLost(handle: MachineHandle, failure: GatewayFailure.Api) {
        val machine = machines[handle] ?: return
        val message = machineAccessMessage(machine)
        invalidateQuotaRoutes(setOf(handle))
        when (val current = state) {
            is SkidbladnirUiState.Dashboard -> {
                val affectedForge = current.forge?.takeIf { it.form.machineHandle == handle }
                if (affectedForge != null) cancelDirectorySearch()
                state = current.copy(
                    notice = message,
                    forge = affectedForge?.copy(
                        pending = false,
                        failure = ForgeFailure.Definite(failure),
                        surface = if (affectedForge.surface == ForgeSurface.Quota) ForgeSurface.Quota else ForgeSurface.Form,
                        directorySearch = DirectorySearchState.Idle,
                    ) ?: current.forge,
                    close = current.close?.afterAuthorityChange(setOf(handle)),
                    groupEditor = current.groupEditor?.takeUnless { it.target.machineHandle == handle },
                    stop = current.stop?.takeUnless { it.machine == handle },
                )
            }
            is SkidbladnirUiState.Terminal -> if (current.target.machineHandle == handle) {
                attachment?.detach()
                dashboardEntry.resetViewportAfterAccessLoss()
                state = SkidbladnirUiState.Dashboard(
                    machines = machines.all,
                    refreshing = machines.refreshing,
                    notice = message,
                    needsInputSettled = machines.settled,
                    forge = null,
                    forgeRecovery = null,
                    close = null,
                )
            } else {
                state = current.copy(close = current.close?.afterAuthorityChange(setOf(handle)))
                pendingDashboardNotice = message
            }
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> pendingDashboardNotice = message
        }
    }

    /** The one derivation of machine facts and text size into the visible state. */
    private fun publish(inventoryRead: MachineHandle? = null) {
        val all = machines.all
        state = when (val current = state) {
            is SkidbladnirUiState.Dashboard -> {
                // A draft whose outcome was unknown becomes reviewable once its machine reads fresh.
                val recovery = current.forgeRecovery
                val recoveryMachine = recovery?.let { r -> all.singleOrNull { it.machine.handle == r.draft.machineHandle } }
                current.copy(
                    machines = all,
                    refreshing = machines.refreshing,
                    needsInputSettled = machines.settled,
                    forgeRecovery = if (recovery is ForgeRecovery.RefreshRequired && recoveryMachine?.inventory is InventoryState.Fresh) {
                        ForgeRecovery.ReviewReady(recovery.draft)
                    } else recovery,
                )
            }
            is SkidbladnirUiState.Terminal -> all.firstOrNull { it.machine.handle == current.target.machineHandle }?.let { machine ->
                // A live attachment follows tmux's active pane. Only an accepted read can move its controls to that pane.
                val session = (machine.inventory as? InventoryState.Fresh)?.observedSession(current.target.session)?.takeIf {
                    inventoryRead == machine.machine.handle || it.activePaneId == current.target.session.activePaneId
                }
                if (session != null) current.attempt.observe(session)
                current.copy(
                    machine = machine,
                    machines = all,
                    textSize = textSize.state,
                )
            } ?: current
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> current
        }
    }

    private fun publishDashboard(
        notice: String? = null,
        carry: ForgeCarry = forgeCarry(state),
    ) {
        val dashboardNotice = notice ?: pendingDashboardNotice
        pendingDashboardNotice = null
        state = SkidbladnirUiState.Dashboard(
            machines = machines.all,
            refreshing = machines.refreshing,
            needsInputSettled = machines.settled,
            notice = dashboardNotice,
            forge = carry.forge,
            forgeRecovery = carry.recovery,
            close = null,
        )
    }

    private fun machineError(machine: PairedMachine, failure: GatewayFailure): String =
        "${machine.label.text}: ${gatewayFailureMessage(failure)}"
}
