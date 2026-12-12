package dev.niels.skidbladnir

import android.content.Context
import android.net.Uri
import android.os.SystemClock
import java.io.IOException
import java.time.Instant
import java.util.UUID
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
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
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import okio.utf8Size

internal class ShellPagePreparation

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

    data class Conversation(val target: SessionTarget, val shellRun: ReviewShellRun? = null, val close: CloseState? = null) : SkidbladnirUiState

    data class Terminal(
        val machine: MachineState,
        val machines: List<MachineState>,
        val attempt: TerminalAttachment,
        val textSize: TerminalTextSizeState,
        val close: CloseState?,
        val rename: SessionEdit? = null,
        val stop: TerminalStop? = null,
        val shellPending: Boolean = false,
        val shellLaunch: SourceShellLaunch? = null,
        val stagedShellPage: ShellPagePreparation? = null,
        val excerptDestination: TerminalDraftTarget? = null,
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
    data class ReviewReady(
        override val draft: ForgeDraft,
        val launchId: String? = null,
        val workspaceTrust: WorkspaceTrustDecision? = null,
    ) : ForgeRecovery
}
/** A native attachment or managed reader belongs to the credential that opened it. */
internal fun SkidbladnirUiState.visitsAuthority(changed: Set<MachineHandle>): Boolean = when (this) {
    is SkidbladnirUiState.Terminal -> target.machineHandle in changed
    is SkidbladnirUiState.Conversation -> target.machineHandle in changed
    else -> false
}

internal fun SkidbladnirUiState.retainedVisitFailure(target: SessionTarget, failure: ReviewCallFailure): GatewayFailure.Api? {
    // Referential identity fences the earlier visit even across a → b → a re-enrollment.
    if ((this as? SkidbladnirUiState.Conversation)?.target !== target || target.visitStore == null) return null
    return failure.wireCode?.let { gatewayApiFailure(it, failure.message.orEmpty(), status = failure.status) }
}

/** One stop admission. A callback can release only its own button. */
internal class TerminalStop(val machine: MachineHandle)

internal data class CloseState(
    val machine: PairedMachine,
    val target: SessionTarget,
    val pending: Boolean,
    val exact: LifecycleCloseSelection,
    val plan: LifecycleClosePlan? = null,
    val planLabels: List<String> = emptyList(),
    val operation: LifecycleOperationKey? = null,
) {
    fun afterAuthorityChange(changed: Set<MachineHandle>): CloseState? = takeUnless {
        target.machineHandle in changed || plan?.members?.any { it.target.address.host in changed } == true
    }
}

internal data class ForgeCarry(val forge: ForgeState?, val recovery: ForgeRecovery?)
internal fun forgeCarry(state: SkidbladnirUiState): ForgeCarry {
    val dashboard = state as? SkidbladnirUiState.Dashboard ?: return ForgeCarry(null, null)
    val forge = dashboard.forge
    if (forge?.pending == true && (forge.launchId != null || forge.workspaceTrust != null)) {
        val failure = forge.launchId?.let { ForgeFailure.Unresolved("Launch outcome unknown · check launch $it") }
        return ForgeCarry(forge.copy(pending = false, failure = failure ?: ForgeFailure.None), dashboard.forgeRecovery)
    }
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
            reviewGateway.triage.sync(handle) {
                (activeForge()?.surface as? ForgeSurface.Conversations)?.request?.takeIf { it.scope.machine == handle }?.let { refineForgeConversations(it) }
            }
            publish(handle)
            advanceTerminalRename(handle)
            advanceGroupEditor(handle)
            pollForgeQuota()
            dashboardEntry.resolveGroup { observedGroups(machines.all) }
        }
        override fun accessLost(handle: MachineHandle, failure: GatewayFailure.Api) = machineAccessLost(handle, failure)
    }, closeActions.lanes)
    val reviewGateway = ReviewGateway(machines::credential, applicationContext.noBackupFilesDir, app)
    val composerEntry = ComposerEntry(applicationContext, this, app)

    val conversationTarget get() = (state as? SkidbladnirUiState.Conversation)?.target

    val entryReady get() = foreground != null && state != SkidbladnirUiState.Booting

    fun showEntryTarget(target: SessionTarget) {
        val dashboard = state as? SkidbladnirUiState.Dashboard
        if (dashboard?.forge != null || dashboard?.groupEditor != null || dashboard?.close != null)
            throw ReviewCallFailure(null, "Finish the open form, then open the conversation link again")
        savedComposer = null
        inspectingClose = null
        if (conversationTarget?.pane != target.pane) enterTerminal(target.machineHandle, target.session, rawPane = null)
    }
    fun retryPassageFocusClose(report: PassageFocusReport) {
        app.launch { reviewGateway.retryPassageFocusClose(report) }
    }

    val draftRecovery = prepareDraftLayout(applicationContext.noBackupFilesDir)
    // A session can visit multiple panes. Keep each reader and private draft at its own address.
    private val readers = mutableMapOf<PaneRef, ConversationReader>()
    private val shellLaunchKeys = applicationContext.getSharedPreferences("source-shell-launches-v2", Context.MODE_PRIVATE)
    private val checkingShellLaunches = mutableStateMapOf<LifecycleLiveTarget, SourceShellLaunch>()
    private var dashboardShellOpen: SourceShellLaunch? = null
    private val drafts = mutableStateMapOf<PaneRef, SessionDrafts>()
    var savedComposer by mutableStateOf<Pair<SessionDrafts, Composer>?>(null)
    val savedComposers get() = drafts.values.filter { draft ->
        val pane = draft.pane
        val machine = machines[pane.lifetime.machine]
        machine != null && draft.composerPage?.target != null && (!machine.canMutate || draft.outbox.isNotEmpty() ||
            draft.hasPrivateWordsOrFiles && machine.inventory.lastSnapshot()?.sessions.orEmpty().none {
                it.lifetime(pane.lifetime.machine) == pane.lifetime && it.activePaneId == pane.paneId
            })
    }
    private val freshContexts = mutableStateMapOf<Pair<String, String>, FreshThreadState>()
    private val keepFullHistory = mutableStateMapOf<Pair<String, String>, Boolean>()
    init {
        // Hard cut: retired passage reviews, drafts and unfinished sends are abandoned, never replayed.
        val retiredDraft = Regex("""review-t-[0-9a-f]{16}\.json(?:\.new)?""")
        applicationContext.noBackupFilesDir.listFiles().orEmpty()
            .filter { it.isFile && retiredDraft.matches(it.name) }.forEach { it.delete() }
    }

    fun reader(target: SessionTarget) = reader(target.pane).also { reader ->
        reader.bindLifecycleTarget(target.session.managedLiveTarget?.takeIf { it.address.host == target.machineHandle })
    }
    private fun reader(pane: PaneRef) = readers.getOrPut(pane) { ConversationReader(reviewGateway, pane) }
    fun drafts(target: SessionTarget) = drafts(target.pane)
    private fun drafts(pane: PaneRef): SessionDrafts = drafts.getOrPut(pane) {
        SessionDrafts(reviewGateway, pane, draftFile(applicationContext.noBackupFilesDir, pane), freshContexts, keepFullHistory, ::drafts)
    }

    suspend fun openClaimedFork(source: SessionTarget, fork: PassageFork) {
        val live = drafts(source).claimFork(fork)
        val binding = live.binding as? LifecycleBinding.Managed ?: throw ReviewCallFailure(null, "Fork launch returned a different surface")
        val expected = fork.conversation.copy(thread = binding.conversation)
        val session = currentDisplay(live, "conversation")
            ?.copy(lifecycleTargets = listOf(live)) ?: throw ReviewCallFailure(null, "Fork target unavailable")
        val target = SessionTarget(live.address.host, session)
        val reader = reader(target)
        reader.poll(expected, fullPage = true)
        val page = reader.latest
        if (!reader.workCurrent || page?.conversation != expected || page.epoch != binding.epoch || page.target?.word("profile") != fork.profile) {
            throw ReviewCallFailure(null, "Fork writer could not be verified · select the conversation from current sessions")
        }
        if (conversationTarget?.pane != source.pane) return
        claimNavigation()
        enterTerminal(target.machineHandle, target.session)
    }

    suspend fun switchProvider(parent: SessionTarget, profile: ProfileChoice?) {
        val old = drafts(parent)
        val (attempt, receipt) = old.switchProvider(profile)
        val result = receipt.target
        if (receipt.state != "created" || result == null) throw ReviewCallFailure(null, "Switch pending · check provider again")
        val destination = productJson.decodeFromJsonElement<BranchTarget>(result)
        if (!destination.managed || destination.conversationId != parent.lifetime.conversationId || receipt.thread != destination.conversationId) {
            throw ReviewCallFailure(null, "Receiving conversation changed")
        }
        val lifetime = destination.lifetime(parent.machineHandle)
        val next = PaneRef(lifetime, "")
        val session = awaitSession(lifetime) { it.managed && it.agent?.profile == attempt.profile.key }
        val expected = ReviewConversation(attempt.profile.provider.name, attempt.profile.accountScope, receipt.thread)
        val reader = reader(next)
        reader.poll(expected, fullPage = true)
        val newPage = reader.latest
        if (session?.managed != true || !reader.workCurrent || newPage?.epoch == attempt.epoch ||
            newPage?.conversation != expected || newPage.target?.word("profile") != attempt.profile.key.encoded) {
            throw ReviewCallFailure(null, "Receiving session changed · check again")
        }
        val newDraft = drafts(next)
        newDraft.observe(newPage)
        old.switched(attempt.id)
        if (conversationTarget?.pane == parent.pane) {
            openTerminal(SessionTarget(parent.machineHandle, session))
        }
    }

    suspend fun openSideChat(parent: SessionTarget, receipt: SideChatReceipt) {
        val source = requireNotNull(receipt.sideChatFrom)
        val child = requireNotNull(receipt.child)
        val ready = requireNotNull(receipt.ready)
        val address = productJson.decodeFromJsonElement<BranchTarget>(child)
        val thread = ready.word("thread")
        val provider = ready.objectAt("foreground")?.word("provider")
        val account = ready.word("account")
        if (!address.managed || address.conversationId != thread || thread.isNullOrEmpty() ||
            provider.isNullOrEmpty() || account.isNullOrEmpty() || thread != receipt.asideId || thread == source.target.word("thread") ||
            ready.word("profile") != source.target.word("profile") || account != source.target.word("account") ||
            provider != source.target.objectAt("foreground")?.word("provider")) {
            throw ReviewCallFailure(null, "Side chat receipt changed · check again")
        }
        val lifetime = address.lifetime(parent.machineHandle)
        val childPane = PaneRef(lifetime, address.paneId)
        if (lifetime == parent.lifetime || !childPane.matches(ready)) throw ReviewCallFailure(null, "Side chat target changed · check again")
        val session = if (receipt.operation == null) awaitSession(lifetime) else {
            val live = receipt.live ?: throw ReviewCallFailure(null, "Side chat binding unavailable · check again")
            val binding = live.binding as? LifecycleBinding.Managed
            val original = parent.lifecycleTarget()
            if (live.lifecycleLifetime() != lifetime || binding?.conversation != thread || binding.account != account ||
                binding.epoch != receipt.readyEpoch || live.address.enrollment != original?.address?.enrollment) {
                throw ReviewCallFailure(null, "Side chat binding changed · check again")
            }
            currentDisplay(live, "side chat")?.copy(lifecycleTargets = listOf(live))
        }
        if (session?.managed != true) throw ReviewCallFailure(null, "Side chat target unavailable · check again")
        val childReader = reader(SessionTarget(parent.machineHandle, session))
        childReader.poll(ReviewConversation(provider, account, thread), fullPage = true)
        val page = childReader.latest
        if (!childReader.workCurrent || page?.target != ready || page.epoch != receipt.readyEpoch ||
            page.environmentId != source.environmentId || conversationTarget?.pane != parent.pane) {
            throw ReviewCallFailure(null, "Side chat target unavailable · check again")
        }
        val parentDraft = drafts(parent)
        parentDraft.sendSideChatQuestion(receipt, drafts(childPane))
        if (conversationTarget?.pane != parent.pane) return
        parentDraft.finishSideChat(receipt)
        if (conversationTarget?.pane == parent.pane) {
            claimNavigation()
            enterTerminal(parent.machineHandle, session)
            if (receipt.operation == null) notificationFailure("Older side chat opened for review · unsent question remains in your draft")
        }
    }

    fun returnFromAttachmentPicker(pick: ReviewAttachmentPick, uris: List<Uri>) {
        val pane = pick.pane
        val reader = reader(pane)
        if (pick.question == null) reader.composer = if (pick.note) Composer.Note else Composer.Main
        if (pick.onPhone || pick.question == null && machines[pane.lifetime.machine]?.canMutate == false) {
            savedComposer = drafts(pane) to (if (pick.note) Composer.Note else Composer.Main)
        } else if (conversationTarget?.pane != pane) {
            val life = pane.lifetime
            claimNavigation()
            openSessionReference(NotificationKey(life.machine.encoded, life.tmuxId, life.identityToken, pane.paneId, life.conversationId), managed = true)
        }
        if (uris.isNotEmpty() || pick.question != null) app.launch {
            val draft = drafts(pane)
            try {
                if (pick.question != null) {
                    reader.poll()
                    val live = reader.latest
                    if (!reader.workCurrent || live == null) throw ReviewCallFailure(null, "question unavailable · select the file again")
                    draft.observe(live)
                }
                draft.addAttachments(pick, applicationContext.contentResolver, uris)
            } catch (failure: ReviewCallFailure) {
                reader.notice = failure.message
            } catch (_: IOException) {
                reader.notice = "could not save the selected attachment"
            } finally {
                if (pick.question != null) draft.returnToQuestion(pick)
            }
        }
    }

    fun returnFromTranscriptPicker(pane: PaneRef) {
        if (conversationTarget?.pane == pane) return
        val life = pane.lifetime
        claimNavigation()
        openSessionReference(NotificationKey(life.machine.encoded, life.tmuxId, life.identityToken, pane.paneId, life.conversationId), managed = true)
    }

    fun returnToConversation() {
        val destination = (state as? SkidbladnirUiState.Terminal)?.excerptDestination ?: return
        val ref = destination.pane.lifetime
        val session = sessionAt(ref.machine, ref)
        if (session?.managed != true) {
            notificationFailure("Original conversation unavailable")
            return
        }
        claimNavigation()
        enterTerminal(ref.machine, session, null)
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
    suspend fun awaitSession(ref: SessionLifetime, accepts: (TmuxSession) -> Boolean = { true }): TmuxSession? {
        sessionAt(ref.machine, ref)?.takeIf(accepts)?.let { return it }
        machines.refresh(ref.machine)
        repeat(12) {
            delay(300)
            sessionAt(ref.machine, ref)?.takeIf(accepts)?.let { return it }
        }
        return null
    }
    fun machineLabel(machine: MachineHandle) = machines[machine]?.machine?.label?.text ?: machine.encoded

    // An empty provider means the caller only knows the key. If no profile matches, name the provider alone.
    fun profileIdentity(machine: MachineHandle, profile: String, provider: String): AgentIdentity = machines[machine]?.inventory?.lastSnapshot()
        ?.profiles?.singleOrNull {
            it.key.encoded == profile && (provider.isEmpty() || it.provider != null && it.provider == providerNamed(provider))
        }?.identity ?: AgentIdentity.provider(provider)

    fun targetIdentity(machine: MachineHandle, target: JsonObject) =
        profileIdentity(machine, target.word("profile").orEmpty(), target.objectAt("foreground")?.word("provider").orEmpty())

    fun childProfiles(): List<ChildProfileChoice> = machines.all.flatMap { host ->
        host.inventory.lastSnapshot()?.profiles.orEmpty().filter { it.managed && it.provider != null && it.accountScope != null }
            .map { ChildProfileChoice(host.machine.handle, host.machine.label.text, it) }
    }

    val parentEdits = ParentEdits(applicationContext, store, app, machines::credential) { machines.refresh(it) }
    var inspectingClose by NavigationSelection<Long?>(null, ::claimNavigation)

    private val textSize = TerminalTextSize(applicationContext, app, ::publish)
    private val attachment get() = (state as? SkidbladnirUiState.Terminal)?.attempt
    private var directorySearch: Job? = null
    private var conversationRead: Job? = null
    private var fleetWatch: Job? = null
    private var pendingFleetScan: String? = null
    private class PendingOpen(
        val key: NotificationKey, val managed: Boolean?, val decision: NotificationDecision?, val native: SessionTarget?,
    ) {
        var read: Job? = null
    }
    private var sessionOpen: PendingOpen? = null
    private var pendingDashboardNotice: String? = null
    private var retainedForgeCarry: ForgeCarry? = null

    init {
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
            resolveSessionOpen()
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
            is SkidbladnirUiState.FleetConnect, is SkidbladnirUiState.Terminal, is SkidbladnirUiState.Conversation -> null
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
            notifications.watchForeground(span)
            span.launch {
                for (pane in draftRecovery.savedComposers) drafts(pane)
                while (isActive) {
                    for (draft in drafts.values.toList()) {
                        if (draft.outbox.none { it.failure == null } || machines[draft.pane.lifetime.machine]?.canMutate != true) continue
                        try {
                            draft.replayOnPhone()
                        } catch (failure: ReviewCallFailure) {
                            reader(draft.pane).notice = failure.message
                        } catch (failure: IOException) {
                            reader(draft.pane).notice = failure.localizedMessage
                        } catch (_: IllegalArgumentException) {
                            reader(draft.pane).notice = "queued message response could not be read"
                        }
                    }
                    delay(2_000)
                }
            }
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
                    if (activeForge()?.surface is ForgeSurface.Quota) refreshForgeQuota()
                    watchFleet()
                }
            }
            resolveSessionOpen()
            composerEntry.resolveLink()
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
                    forge.copy(
                        surface = if (forge.surface is ForgeSurface.Conversations) ForgeSurface.Form else forge.surface,
                        quota = forge.quota?.let { quota ->
                            quota.copy(
                                reading = false,
                                selectedGrant = null,
                                confirmation = null,
                                spending = null,
                                route = null,
                                failed = quota.failed || quota.spending != null,
                                outcome = quota.spending?.let { quotaReceipts[it.profile] } ?: quota.outcome,
                            )
                        },
                    )
                },
            )
            is SkidbladnirUiState.Terminal, is SkidbladnirUiState.Conversation -> publishDashboard()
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
        readers.keys.removeAll { it.lifetime.machine in changed }
        if (state.visitsAuthority(changed)) {
            attachment?.detach()
            claimNavigation()
            dashboardEntry.resetViewportAfterAccessLoss()
            publishDashboard()
        }
        // Retire approvals before install publishes the new roster to the open screen.
        state = when (val current = state) {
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
        if (next.isEmpty()) state = SkidbladnirUiState.FleetConnect(FleetConnectMode.Install, FleetConnectPhase.Ready)
    }

    private fun currentRecovery(authority: HostIdentity, slot: RecoverySlot): LifecycleCurrentRow? {
        val machine = machines[authority.host] ?: return null
        val snapshot = (machine.inventory as? InventoryState.Fresh)?.snapshot ?: return null
        return snapshot.pendingRecovery.singleOrNull { it.slot == slot }.takeIf { machine.canMutate && snapshot.lifecycleAuthority == authority }
    }

    suspend fun recoveryCatalog(authority: HostIdentity, slot: RecoverySlot, query: String, shelf: String, cursor: String?): GatewayResult<RetainedConversations> {
        val row = currentRecovery(authority, slot)
        val scope = row?.scope
        val credential = machines.credential(authority.host)
        if (row?.state !is RecoveryState.Choose || scope == null || credential == null) return GatewayResult.Failure(GatewayFailure.Transport)
        val page = GatewayClient.conversationCatalog(credential, scope.profile, null, query, shelf, view = "history", cursor = cursor)
        val current = currentRecovery(authority, slot)
        if (current?.state !is RecoveryState.Choose || current.scope != scope) return GatewayResult.Failure(GatewayFailure.Transport)
        if (page is GatewayResult.Success && page.value.conversations.any {
                it.conversation.provider != scope.provider || it.conversation.account != scope.account || it.conversation.thread.isBlank()
            }) return GatewayResult.Failure(gatewayApiFailure("CatalogScopeChanged", "The catalog account changed."))
        return page
    }

    fun visitRecovery(authority: HostIdentity, slot: RecoverySlot, conversation: ReviewConversation, offered: TmuxSession): Boolean {
        val source = currentRecovery(authority, slot) ?: return false
        if (source.state !is RecoveryState.Choose || source.scope?.provider != conversation.provider || source.scope.account != conversation.account) return false
        val machine = machines[authority.host] ?: return false
        val visit = machine.observedVisit(SessionTarget(authority.host, offered, authority.storeIncarnation)) ?: return false
        if (visit.session.recoverySlot != offered.recoverySlot || !visit.session.matchesRecovery(conversation)) return false
        claimNavigation()
        enterTerminal(visit.machineHandle, visit.session, visitStore = visit.visitStore)
        return true
    }

    suspend fun changeRecovery(authority: HostIdentity, slot: RecoverySlot, key: LifecycleOperationKey, conversation: ReviewConversation?, useProfileSettings: Boolean): String {
        val row = currentRecovery(authority, slot) ?: return "Recovery changed. Select the session again."
        val allowed = if (conversation == null) {
            !useProfileSettings && (row.state is RecoveryState.Choose || row.state is RecoveryState.Blocked)
        } else {
            row.state is RecoveryState.Choose && row.scope?.provider == conversation.provider && row.scope.account == conversation.account &&
                useProfileSettings == (row.state.value.reason == "choose_reopen_settings")
        }
        if (key.storeIncarnation != authority.storeIncarnation || !allowed) {
            return "Recovery changed. Select the session again."
        }
        val credential = machines.credential(authority.host) ?: return "Machine unavailable"
        val result = GatewayClient.changeRecovery(credential, authority, slot, key, conversation, useProfileSettings)
        machines.refresh(authority.host)
        return when (result) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> "Could not verify the change. Refresh this host."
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

    fun openShareForge(share: ComposerShare) {
        if (share !in composerEntry.inbox) return
        val active = activeForge()
        if (active?.pending == true || active?.quota?.spending != null ||
            active?.workspaceTrust?.phase == WorkspaceTrustPhase.AwaitingReceipt ||
            active?.launchId != null && active.form.shareId != share.id) return
        if (active?.form?.retained != null || active?.form?.launch is LaunchChoice.Terminal ||
            active != null && share.forge != null && active.form.shareId != share.id) {
            composerEntry.notice = "Finish the open form first · the share is saved"
            return
        }
        if (state is SkidbladnirUiState.Terminal || conversationTarget != null) detachToSessions()
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
        if (dashboard.close != null || dashboard.groupEditor != null) return
        val pinned = share.forge
        if (pinned == null) {
            if (dashboard.forge == null) openForge()
            updateForgeDraft { form -> form.copy(shareId = share.id, retained = null,
                launch = form.launch.takeUnless { it is LaunchChoice.Terminal }) }
        } else {
            claimNavigation()
            cancelDirectorySearch()
            // The host owns the launch parameters. Recovery observes this id and never resubmits them.
            val form = ForgeForm(pinned.machine, pinned.cwd, LaunchChoice.Agent(pinned.profile, LaunchMode.Managed, null), "", "",
                parent = pinned.parent?.let { ParentChoice(it, it.tmuxId) }, newWorktree = pinned.newWorktree,
                scratch = pinned.scratch, shareId = share.id)
            state = dashboard.copy(forge = ForgeState(form, pending = false, failure = ForgeFailure.None,
                surface = ForgeSurface.Form, launchId = pinned.launchId))
        }
    }

    fun discardForgeShare(share: ComposerShare) {
        val forge = activeForge() ?: return
        if (forge.pending || forge.form.shareId != share.id || share !in composerEntry.inbox) return
        composerEntry.removeShare(share)
        if (composerEntry.inbox.none { it.id == share.id }) {
            val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
            state = dashboard.copy(
                forge = forge.withForm(forge.form.copy(shareId = null)).takeIf { share.forge == null },
                forgeRecovery = dashboard.forgeRecovery?.takeUnless { it.draft.shareId == share.id },
            )
        }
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
        state = current.copy(forge = forge.withForm(forge.form.copy(cwd = directory.encoded)).copy(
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
        if (foreground == null || forge.pending || forge.launchId != null ||
            forge.workspaceTrust?.phase == WorkspaceTrustPhase.AwaitingReceipt || !machines.canMutate(handle)) return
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
        if (!target.canMutate && (target.access != MachineAccess.Ready ||
                recovery.workspaceTrust?.phase != WorkspaceTrustPhase.AwaitingReceipt)) return
        claimNavigation()
        state = current.copy(
            forge = ForgeState(
                ForgeForm(recovery.draft),
                pending = false,
                failure = recovery.launchId?.let { ForgeFailure.Unresolved("Launch outcome unknown · check launch $it") } ?: ForgeFailure.None,
                launchId = recovery.launchId,
                workspaceTrust = recovery.workspaceTrust,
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
            conversationRead?.cancel()
            cancelForgeQuotaRead()
            val saved = if (forge.launchId != null || forge.workspaceTrust != null) {
                ForgeRecovery.ReviewReady(checkNotNull(forge.form.submission()), forge.launchId, forge.workspaceTrust)
            } else null
            state = current.copy(forge = null, forgeRecovery = saved ?: current.forgeRecovery)
        }
    }

    fun discardForgeRecovery() {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        if (current.forgeRecovery !is ForgeRecovery.RefreshRequired) state = current.copy(forgeRecovery = null)
    }

    fun updateForgeDraft(transform: (ForgeForm) -> ForgeForm) {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val forge = current.forge ?: return
        if (forge.pending || forge.launchId != null || forge.workspaceTrust?.phase == WorkspaceTrustPhase.AwaitingReceipt ||
            forge.quota?.spending != null) return
        val proposed = transform(forge.form)
        if (proposed.machineHandle != null && machines[proposed.machineHandle] == null) return
        val currentChoice = forge.form.launch as? LaunchChoice.Agent
        val proposedChoice = proposed.launch as? LaunchChoice.Agent
        val updated = if (proposed.machineHandle == forge.form.machineHandle &&
            currentChoice != null && proposedChoice != null && proposedChoice.profile == currentChoice.profile &&
            proposedChoice.mode != currentChoice.mode && proposedChoice.enrollmentScope != currentChoice.enrollmentScope
        ) {
            forge.copy(failure = ForgeFailure.Unresolved(FORGE_ENROLLMENT_CHANGED))
        } else forge.withForm(proposed)
        val directoryChanged = updated.form.machineHandle != forge.form.machineHandle || updated.form.cwd != forge.form.cwd
        val quotaTargetChanged = updated.quota !== forge.quota
        if (quotaTargetChanged) cancelForgeQuotaRead()
        if (updated != forge) claimNavigation()
        if (directoryChanged) cancelDirectorySearch()
        if (forge.surface is ForgeSurface.Conversations && updated.surface == ForgeSurface.Form) conversationRead?.cancel()
        state = current.copy(forge = updated)
        if (directoryChanged) scheduleDirectorySearch()
        if (quotaTargetChanged) pollForgeQuota()
    }

    fun openForgeConversations(worktrees: Boolean = false) {
        val forge = activeForge() ?: return
        if (forge.surface != ForgeSurface.Form || forge.pending || forge.launchId != null ||
            forge.workspaceTrust?.phase == WorkspaceTrustPhase.AwaitingReceipt) return
        val scope = forge.form.conversationScope(forge.form.machineHandle?.let { machines[it] }) ?: return
        val directory = forge.form.conversationDirectoryFilter()
        if (worktrees && directory == null) return
        requestForgeConversations(ForgeConversationRequest(scope, directory, "", worktrees = worktrees))
    }

    fun refineForgeConversations(request: ForgeConversationRequest, query: String? = null, matchDirectory: Boolean? = null, shelf: String? = null) {
        val forge = activeForge() ?: return
        val current = (forge.surface as? ForgeSurface.Conversations)?.request ?: return
        if (current.pickerLease !== request.pickerLease ||
            forge.form.conversationScope(machines[request.scope.machine], allowCached = !request.worktrees) != request.scope) return
        val nextQuery = query ?: current.query
        if (nextQuery.utf8Size() > 256 || nextQuery.hasDisplayUnsafeCodePoint()) return
        val directory = when (matchDirectory) {
            true -> forge.form.conversationDirectoryFilter()
            false -> null
            null -> current.cwd
        }
        requestForgeConversations(ForgeConversationRequest(request.scope, directory, nextQuery, request.pickerLease, shelf = shelf ?: current.shelf))
    }

    private fun requestForgeConversations(request: ForgeConversationRequest) {
        val span = foreground ?: return
        conversationRead?.cancel()
        cancelDirectorySearch()
        updateForge(userEdit = true) { it.copy(surface = ForgeSurface.Conversations(request), directorySearch = DirectorySearchState.Idle) }
        conversationRead = span.launch {
            if (request.query.isNotBlank()) delay(200)
            val read = machines.request(request.scope.machine, { GatewayClient.agentConversations(it, request) }) { result ->
                updateForge { forge ->
                    val currentScope = forge.form.conversationScope(machines[request.scope.machine])
                    forge.completeConversations(request, if (currentScope == request.scope) result else
                        GatewayResult.Failure(gatewayApiFailure("CatalogScopeChanged", "The conversation catalog scope changed.")))
                }
            }
            if (read == null) {
                updateForge { it.completeConversations(request, GatewayResult.Failure(GatewayFailure.Transport)) }
            } else try {
                read.join()
            } finally {
                read.cancel()
            }
        }
    }

    fun moveForgeConversation(request: ForgeConversationRequest, row: RetainedConversation, neighbor: RetainedConversation) {
        val span = foreground ?: return
        val forge = activeForge() ?: return
        val picker = forge.surface as? ForgeSurface.Conversations ?: return
        val page = (picker.result as? GatewayResult.Success)?.value ?: return
        val rows = page.conversations
        if (!page.canReorder || picker.request !== request || picker.ordering || reviewGateway.triage.busy || request.shelf != "active" ||
            forge.form.conversationScope(machines[request.scope.machine]) != request.scope || row.lifecycle?.state != "active") return
        val group = rows.filter { (it.pinned == true) == (row.pinned == true) }
        if (row !in group || neighbor !in group || kotlin.math.abs(group.indexOf(row) - group.indexOf(neighbor)) != 1) return
        val credential = machines.credential(request.scope.machine) ?: return
        val move = ConversationMove(row.conversation.thread, neighbor.conversation.thread, group.map { it.conversation.thread })
        updateForge { it.copy(surface = picker.copy(ordering = true, notice = null)) }
        span.launch {
            val plan = (GatewayClient.agentConversations(credential, request, move) as? GatewayResult.Success)?.value?.orderPlan.orEmpty()
            val current = activeForge()?.surface as? ForgeSurface.Conversations ?: return@launch
            if (current.request !== request || !current.ordering) return@launch
            val actions = plan.mapNotNull { change ->
                val target = group.singleOrNull { it.conversation.thread == change.thread } ?: return@mapNotNull null
                val seen = target.lifecycle ?: return@mapNotNull null
                val operation = if (seen.pinnedAt == null) "reorder-active" else "reorder-pinned"
                val selection = SavedVisibilityScope(request.scope.profile.encoded, target.conversation.account, target.cwd)
                val body = kotlinx.serialization.json.buildJsonObject {
                    visibilityChange(operation, selection).forEach { (key, value) -> put(key, value) }
                    put("orderKey", kotlinx.serialization.json.JsonPrimitive(change.key))
                    put("previousOrderKey", kotlinx.serialization.json.JsonPrimitive(change.previous))
                }
                TriageAction(request.scope.machine, change.thread, body, seen)
            }
            if (actions.isEmpty() || actions.size != plan.size) {
                updateForge { it.copy(surface = current.copy(ordering = false, notice = "Conversation order changed or move unavailable.")) }
            } else {
                updateForge { it.copy(surface = current.copy(ordering = false)) }
                reviewGateway.triage.run(actions) { refineForgeConversations(request) }
            }
        }
    }

    fun changeForgeConversation(request: ForgeConversationRequest, row: RetainedConversation, confirmedDelete: Boolean = false, archive: Boolean = false) {
        val span = foreground ?: return
        val forge = activeForge() ?: return
        val picker = forge.surface as? ForgeSurface.Conversations ?: return
        val op = if (confirmedDelete) "thread.delete_archived_tree" else if (archive) "app.archive" else row.pinOperation ?: return
        if (picker.request !== request || picker.pendingAction?.running == true || forge.form.conversationScope(machines[request.scope.machine]) != request.scope ||
            (picker.result as? GatewayResult.Success)?.value?.conversations?.contains(row) != true) return
        val archiveRoot = row.archivedDeleteRoot.takeIf { confirmedDelete }
        if (confirmedDelete) {
            if (!row.archived || archiveRoot == null || request.scope.provider != AgentProvider.Codex) return
        } else if (archive) {
            if (row.archived || row.lifecycle != null) return
        } else {
            val pin = if (row.pinned == true) "unpin" else "pin"
            if (row.archived || op !in setOf("thread.$pin", "app.$pin")) return
        }
        val credential = machines.credential(request.scope.machine) ?: return
        val action = SavedConversationAction(request.scope.profile.encoded, row.cwd, row.conversation, op,
            confirm = confirmedDelete, archivedDeleteRoot = archiveRoot)
        val id = picker.pendingAction?.takeIf { it.action == action }?.id ?: UUID.randomUUID().toString()
        val pending = PendingSavedConversationAction(id, action, true)
        updateForge { it.copy(surface = picker.copy(pendingAction = pending, notice = null)) }
        span.launch {
            val receipt = (GatewayClient.changeConversation(credential, id, action) as? GatewayResult.Success)?.value
            val current = activeForge()?.surface as? ForgeSurface.Conversations ?: return@launch
            if (current.request !== request || current.pendingAction != pending) return@launch
            val applied = receipt?.state in setOf("applied", "observed")
            val matches = receipt?.let {
                if (archiveRoot == null) it.conversation == row.conversation || it.nativeId == row.conversation.thread
                else it.conversation == row.conversation && it.nativeId == archiveRoot
            } == true
            when {
                receipt?.actionId != id || receipt.state == "unknown" || applied && !matches ->
                    updateForge { it.copy(surface = current.copy(pendingAction = pending.copy(running = false), notice = "Change unconfirmed. Retry the same action.")) }
                applied -> {
                    if (op.startsWith("app.")) {
                        val scope=SavedVisibilityScope(request.scope.profile.encoded,row.conversation.account,row.cwd)
                        reviewGateway.triage.remembered(TriageAction(request.scope.machine,row.conversation.thread,visibilityChange(op.removePrefix("app."),scope),row.lifecycle ?: ConversationVisibility("active"),id))
                    }
                    if (confirmedDelete) updateForge { currentForge ->
                        if (currentForge.form.retained?.conversation == row.conversation)
                            currentForge.withForm(currentForge.form.copy(retained = null))
                        else currentForge
                    }
                    refineForgeConversations(request)
                }
                else -> updateForge { it.copy(surface = current.copy(pendingAction = null, notice = "Saved conversation changed or unavailable.")) }
            }
        }
    }

    fun closeForgeConversations() {
        if (activeForge()?.surface !is ForgeSurface.Conversations) return
        conversationRead?.cancel()
        updateForge(userEdit = true) { it.copy(surface = ForgeSurface.Form) }
    }

    fun selectForgeConversation(request: ForgeConversationRequest, row: RetainedConversation) {
        if (foreground == null) return
        updateForge(userEdit = true) { forge ->
            if (forge.form.conversationScope(machines[request.scope.machine]) == request.scope) forge.selectConversation(request, row)
            else forge
        }
    }

    fun selectForgeWorktreeDirectory(request: ForgeConversationRequest, row: ForgeWorktree) {
        updateForge(userEdit = true) { forge ->
            if (forge.form.conversationScope(machines[request.scope.machine]) == request.scope) forge.selectWorktreeDirectory(request, row)
            else forge
        }
    }

    var forgeWorktreeRemoval by mutableStateOf<ForgeWorktreeRemovalAttempt?>(null)
        private set

    suspend fun worktreeLayout(
        request: ForgeConversationRequest, selection: ProjectLayoutSelection?, revoke: Boolean,
    ): ProjectLayoutSettings? {
        val forge = activeForge() ?: return null
        val picker = forge.surface as? ForgeSurface.Conversations ?: return null
        if (foreground == null || !request.worktrees || picker.request !== request ||
            forge.form.conversationScope(machines[request.scope.machine]) != request.scope) return null
        val credential = machines.credential(request.scope.machine) ?: return null
        return requestLayoutSettings(credential, request.cwd ?: return null, selection, revoke)
    }

    fun removeForgeWorktree(request: ForgeConversationRequest, input: ForgeWorktreeRemoval) {
        val forge = activeForge() ?: return
        val picker = forge.surface as? ForgeSurface.Conversations ?: return
        val page = (picker.result as? GatewayResult.Success)?.value ?: return
        if (foreground == null || forgeWorktreeRemoval?.let { it.receipt == null } == true || picker.request !== request || !request.worktrees ||
            forge.form.conversationScope(machines[request.scope.machine]) != request.scope ||
            page.worktrees.orEmpty().singleOrNull { it.root == input.root }?.removal(request.scope, page.worktreeSource)
                ?.withLiveConfirmation(request, forgeWorktreeRemoval) != input) return
        val credential = machines.credential(request.scope.machine) ?: return
        runForgeWorktreeRemoval(credential, ForgeWorktreeRemovalAttempt(UUID.randomUUID().toString(), request, input))
    }

    fun observeForgeWorktreeRemoval() {
        val attempt = forgeWorktreeRemoval ?: return
        if (foreground == null || attempt.running || attempt.receipt != null) return
        val credential = machines.credential(attempt.scope.machine) ?: return
        runForgeWorktreeRemoval(credential, attempt.copy(running = true, observing = true))
    }

    private fun runForgeWorktreeRemoval(credential: MachineCredential, attempt: ForgeWorktreeRemovalAttempt) {
        forgeWorktreeRemoval = attempt
        app.launch {
            val input = attempt.input
            val receipt = (GatewayClient.worktreeRemoval(credential, attempt.id, input.takeUnless { attempt.observing })
                as? GatewayResult.Success)?.value
            if (receipt?.actionId != attempt.id || receipt.state !in setOf("applied", "observed", "retained", "refused")) {
                forgeWorktreeRemoval = attempt.copy(running = false)
                return@launch
            }
            forgeWorktreeRemoval = attempt.copy(running = false, receipt = receipt)
            val picker = activeForge()?.surface as? ForgeSurface.Conversations ?: return@launch
            val source = (picker.result as? GatewayResult.Success)?.value?.worktreeSource
            val request = picker.request
            if (request.worktrees && request.scope == attempt.scope &&
                (source == input.cwd || request.cwd == attempt.request.cwd)) {
                requestForgeConversations(ForgeConversationRequest(request.scope, request.cwd, "",
                    request.pickerLease, worktrees = true))
            }
        }
    }

    private var quotaRead: Job? = null
    private var quotaSummaryStarted: Long? = null

    private fun cancelForgeQuotaRead() {
        quotaRead?.cancel()
        quotaRead = null
        quotaSummaryStarted = null
    }

    private fun activeForge() = (state as? SkidbladnirUiState.Dashboard)?.forge

    fun setNewThreadSelection(selection: ThreadSelection?, revision: String) {
        updateForgeDraft { form ->
            val choice = form.launch as? LaunchChoice.Agent
            if (choice == null || form.defaults?.defaultsRevision != revision ||
                selection != null && selection.profile != choice.profile.encoded) form
            else form.copy(options = selection?.let { ReviewedThreadSelection(it, revision) })
        }
    }

    fun applyNewThreadDefaults(machine: MachineHandle, cwd: String, launch: LaunchChoice?, defaults: NewThreadDefaults?) {
        val forge = activeForge() ?: return
        if (forge.form.machineHandle != machine || forge.form.defaultsDirectory != cwd || forge.form.launch != launch ||
            forge.form.retained != null || forge.pending || forge.launchId != null) return
        val updated = forge.withForm(forge.form.copy(scopedDefaults = defaults?.let { ScopedThreadDefaults(machine, cwd, launch, it) }))
        updateForge { updated.copy(failure = forge.failure,
            workspaceTrust = updated.workspaceTrust.takeIf { forge.form.launch == updated.form.launch }) }
        if (updated.quota !== forge.quota) pollForgeQuota()
    }

    fun openUsageHistory() {
        val forge = activeForge() ?: return
        if (forge.surface != ForgeSurface.Form || forge.pending || forge.launchId != null ||
            forge.workspaceTrust?.phase == WorkspaceTrustPhase.AwaitingReceipt) return
        cancelDirectorySearch()
        updateForge(userEdit = true) { it.copy(surface = ForgeSurface.UsageHistory, directorySearch = DirectorySearchState.Idle) }
    }

    fun closeUsageHistory() {
        if (activeForge()?.surface == ForgeSurface.UsageHistory) updateForge(userEdit = true) { it.copy(surface = ForgeSurface.Form) }
    }

    suspend fun readUsageHistory(machine: MachineHandle, filter: UsageHistoryFilter): GatewayResult<UsageHistoryReport> {
        val unavailable = GatewayResult.Failure(GatewayFailure.Transport)
        val credential = machines.credential(machine) ?: return unavailable
        if (!machines.polled(machine)) return unavailable
        val result = GatewayClient.usageHistory(credential, filter)
        if (!sameAuthority(credential, machines.credential(machine))) return unavailable
        if (result is GatewayResult.Failure) machines.accessFailure(machine, result.failure)
        return result
    }

    suspend fun writeUsagePrice(machine: MachineHandle, change: UsagePriceChange): GatewayResult<UsagePriceChange> {
        val credential = machines.credential(machine)
        if (credential == null || !machines.polled(machine)) return GatewayResult.Failure(
            GatewayFailure.Api(ApiErrorCode.InternalError, "Machine unavailable", MutationDispatch.NotSent))
        val result = GatewayClient.call(credential, "PUT", listOf("v1", "usage-history", "price"),
            change.body(), 200, { body ->
                productJson.decodeFromString<UsagePriceChange>(body).also { require(it == change) }
            })
        if (!sameAuthority(credential, machines.credential(machine))) return GatewayResult.Failure(GatewayFailure.Transport)
        if (result is GatewayResult.Failure) machines.accessFailure(machine, result.failure)
        return result
    }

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
        if (forge.surface is ForgeSurface.Quota && quota.confirmation == null && quota.selectedGrant == null) {
            refreshForgeQuota()
            return
        }
        if (forge.surface != ForgeSurface.Form && forge.surface !is ForgeSurface.Quota) return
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

    fun openForgeQuota(provider: AgentProvider) {
        val forge = activeForge() ?: return
        if (forge.surface != ForgeSurface.Form || forge.quota?.declared == false || forge.quota == null) return
        cancelDirectorySearch()
        updateForge(userEdit = true) { it.copy(surface = ForgeSurface.Quota(provider), directorySearch = DirectorySearchState.Idle) }
        refreshForgeQuota()
    }

    fun closeForgeQuota() {
        val forge = activeForge() ?: return
        val quota = forge.quota ?: return
        if (forge.surface !is ForgeSurface.Quota || quota.spending != null) return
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
        if (forge.surface !is ForgeSurface.Quota || quota.spending != null || foreground == null) return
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
                val active = current.quota?.takeIf { it.target == quota.target && current.surface is ForgeSurface.Quota }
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
        if (forge.surface !is ForgeSurface.Quota || grant !in quota.selectableGrants(Instant.now())) forge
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
            if (forge.surface !is ForgeSurface.Quota || quota.confirmation != null ||
                grant !in quota.selectableGrants(Instant.now()) || !machines.polled(route.machine)) return@updateForge forge
            forge.copy(quota = quota.copy(confirmation = QuotaConfirmation(
                quota.target, route, grant, UUID.randomUUID().toString(), profile.identity.mark(), profile.accountName,
            )))
        }
    }

    fun cancelForgeQuotaConfirmation() {
        updateForge(userEdit = true) { forge -> forge.copy(quota = forge.quota?.copy(confirmation = null)) }
    }

    fun confirmForgeQuotaSpend(confirmation: QuotaConfirmation) {
        val forge = activeForge() ?: return
        val quota = forge.quota ?: return
        if (forge.surface !is ForgeSurface.Quota || quota.confirmation !== confirmation) return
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
        if (forge.surface is ForgeSurface.Quota && forge.quota?.reading != true) refreshForgeQuota()
    }

    fun forge(shownTrust: WorkspaceTrustDecision?) {
        val current = state as? SkidbladnirUiState.Dashboard ?: return
        val forge = current.forge ?: return
        val draft = forge.admissibleSubmission() ?: return
        val handle = draft.machineHandle
        val share = draft.shareId?.let { id -> composerEntry.inbox.singleOrNull { it.id == id } ?: return }
        if (share != null && share.forge?.launchId != forge.launchId) return
        if (forge.workspaceTrust !== shownTrust) return
        val machine = machines[handle]
        if (forge.launchId == null && shownTrust?.phase == WorkspaceTrustPhase.AwaitingReceipt) {
            if (shownTrust.selection.machine == handle && machine?.access == MachineAccess.Ready) {
                requestForgeWorkspace(forge, handle, shownTrust) { GatewayClient.checkWorkspaceTrust(it, shownTrust, grant = false) }
            }
            return
        }
        if (!machines.canMutate(handle)) return
        if (forge.launchId == null && draft.retained?.let { forge.form.conversationScope(machine)?.canReopen(it) != true } == true) return
        val profile = machine?.inventory?.lastSnapshot()?.profiles?.singleOrNull { it.key == forge.form.profileKey }
        val selected = draft.launch as? LaunchChoice.Agent
        if (forge.launchId == null && selected != null &&
            (selected.enrollmentScope == null || selected.enrollmentScope != profile?.accountScope)) {
            updateForge { it.copy(failure = ForgeFailure.Unresolved(FORGE_ENROLLMENT_CHANGED)) }
            return
        }
        if (forge.launchId == null && draft.launch != LaunchChoice.Terminal() &&
            draft.launch !in profile?.launches.orEmpty()) return
        if (share != null && forge.launchId == null &&
            (!forge.form.managed || profile?.managed != true || profile.provider == null || profile.retainedAccountScope.isNullOrBlank())) return
        if (forge.launchId == null && draft.retained == null && draft.expectedAccount != null && draft.expectedAccount != profile?.accountScope) {
            updateForge { it.copy(failure = ForgeFailure.Unresolved("The selected profile account changed. Choose the profile again.")) }
            return
        }
        if (forge.launchId == null && draft.additionalDirectories.isNotEmpty() && profile?.accountScope == null) {
            updateForge { it.copy(failure = ForgeFailure.Unresolved("The selected profile account is unavailable.")) }
            return
        }
        if (forge.launchId == null && (forge.form.managed && profile?.managed == true && profile.provider == AgentProvider.Claude || shownTrust != null)) {
            val account = profile?.accountScope
            if (profile?.provider != AgentProvider.Claude || account.isNullOrBlank()) {
                updateForge { it.copy(failure = ForgeFailure.Unresolved("The selected Claude profile account is unavailable.")) }
                return
            }
            if (shownTrust == null || shownTrust.phase == WorkspaceTrustPhase.Refused) {
                val selection = WorkspaceTrustSelection(handle, profile.key.encoded, account, draft.cwd, reviewId(), draft.scratch)
                requestForgeWorkspace(forge, handle, null) { GatewayClient.inspectWorkspaceTrust(it, selection, draft.retained != null) }
                return
            }
            if (shownTrust.selection != WorkspaceTrustSelection(handle, profile.key.encoded, account, draft.cwd, shownTrust.selection.launchId, draft.scratch)) {
                updateForge { it.copy(workspaceTrust = null,
                    failure = ForgeFailure.Unresolved("The selected Claude profile account or directory changed. Inspect again.")) }
                return
            }
            if (shownTrust.phase == WorkspaceTrustPhase.ApprovalNeeded) {
                val decision = shownTrust.beginGrant()
                requestForgeWorkspace(forge, handle, decision) { GatewayClient.checkWorkspaceTrust(it, decision, grant = true) }
                return
            }
            if (shownTrust.phase != WorkspaceTrustPhase.Ready) return
        }
        val authority = machine?.inventory?.lastSnapshot()?.lifecycleAuthority ?: return
        val launchKey = forge.launchId?.let {
            (share?.forge?.observationKey() ?: LifecycleOperationKey.parse(it)) ?: run {
                updateForge { active -> active.copy(failure = ForgeFailure.Unresolved("The previous launch belongs to the older gateway protocol.")) }
                return
            }
        } ?: LifecycleOperationKey(authority.storeIncarnation, shownTrust?.selection?.launchId ?: reviewId())
        val launchId = forge.launchId ?: launchKey.toString()
        val historicalShare = share != null && launchKey.storeIncarnation != authority.storeIncarnation
        val parentChoice = draft.parent
        val parentState = parentChoice?.let { machines[it.lifetime.machine] }
        val parentAuthority = parentState?.inventory?.lastSnapshot()?.lifecycleAuthority
        val parentTarget = parentChoice?.live?.takeIf {
            it.address.enrollment == parentAuthority?.enrollment &&
                parentState?.inventory?.observedSessionAt(parentChoice.lifetime)?.lifecycleTargets?.contains(it) == true
        }
        if (parentChoice != null && parentTarget == null && forge.launchId == null) {
            updateForge { it.copy(failure = ForgeFailure.Unresolved("The selected parent changed. Choose an active parent again.")) }
            return
        }
        val parentAuthorityPinned = parentAuthority?.storeIncarnation
        val placement = if (!historicalShare && parentTarget != null && parentAuthorityPinned != null) LifecycleChildAdmission(
            launchKey.id, parentTarget, parentAuthorityPinned, handle, authority.enrollment, launchKey,
        ) else null
        val parentCredential = placement?.let { machines.credential(it.parent.address.host) }
        val submission = when {
            shownTrust != null -> draft.copy(cwd = if (draft.scratch) "" else shownTrust.target.cwd, expectedAccount = shownTrust.target.account)
            selected != null && (draft.retained == null || draft.additionalDirectories.isNotEmpty()) ->
                draft.copy(expectedAccount = selected.enrollmentScope)
            else -> draft
        }
        if (share != null && forge.launchId == null) {
            val pin = ComposerShareForge(launchId, handle, submission.cwd, checkNotNull(profile).key,
                checkNotNull(profile.provider), checkNotNull(profile.retainedAccountScope), draft.parent?.lifetime,
                draft.scratch, draft.newWorktree)
            if (!composerEntry.pinForge(share, pin)) {
                updateForge { it.copy(failure = ForgeFailure.Unresolved("Shared draft changed · reopen it before creating a conversation")) }
                return
            }
        }
        claimNavigation()
        state = current.copy(
            forge = forge.copy(
                pending = true,
                launchId = launchId,
                failure = ForgeFailure.None,
                surface = ForgeSurface.Form,
            ),
        )
        machines.mutate(handle, if (historicalShare) Reservation.None else Reservation.Inventory, call = {
            GatewayClient.executeLifecycleLaunch(it, authority, launchKey, submission, observe = forge.launchId != null, placement, parentCredential)
        }, beforeAccessLoss = { failure ->
            if (forge.launchId == null && gatewayRefusedBeforeDispatch(failure)) {
                if (share != null) composerEntry.releaseForge(share.id, launchId)
                updateForge { active ->
                    if (active.pending && active.form === forge.form) active.copy(launchId = null, workspaceTrust = null)
                    else active
                }
            }
        }) { _, result ->
            if (!historicalShare) machines.refresh(handle)
            val active = (state as? SkidbladnirUiState.Dashboard)?.forge ?: return@mutate
            if (!active.pending || active.form !== forge.form) return@mutate
            when (result) {
                is GatewayResult.Success -> {
                    val session = result.value.session
                    if (session == null) {
                        if (share != null) composerEntry.releaseForge(share.id, launchId)
                        machines.settle(handle)
                        publishDashboard(notice = result.value.warning, carry = ForgeCarry(null, null))
                        return@mutate
                    }
                    val target = SessionTarget(handle, session)
                    result.value.refusal?.let { rejection ->
                        if (share != null) composerEntry.releaseForge(share.id, launchId)
                        machines.settle(handle)
                        updateForge { it.copy(pending = false, launchId = null, workspaceTrust = null,
                            failure = ForgeFailure.InspectTerminal(rejection, target.pane)) }
                        return@mutate
                    }
                    result.value.warning?.let {
                        pendingDashboardNotice = it
                        android.widget.Toast.makeText(applicationContext, it, android.widget.Toast.LENGTH_LONG).show()
                    }
                    val pinnedShare = share?.let { original ->
                        composerEntry.inbox.singleOrNull { it.id == original.id && it.forge?.launchId == launchId }
                    }
                    val pin = pinnedShare?.forge
                    val receiver = target.lifecycleTarget()
                    val binding = receiver?.binding as? LifecycleBinding.Managed
                    if (share != null && (pin == null || binding?.account != pin.account)) {
                        machines.settle(handle)
                        updateForge { it.copy(pending = false, failure = ForgeFailure.Unresolved("Shared draft destination changed · check launch")) }
                        return@mutate
                    }
                    enterCreatedTerminal(target)
                    if (pinnedShare != null) composerEntry.applyShare(pinnedShare, launchKey, checkNotNull(receiver))
                }
                is GatewayResult.Failure -> {
                    val failure = result.failure
                    if (!historicalShare && failure is GatewayFailure.Api && (gatewayRefusedBeforeDispatch(failure) || failure.dispatch == MutationDispatch.PartiallyApplied)) {
                        if (share != null) composerEntry.releaseForge(share.id, launchId)
                        machines.settle(handle)
                        updateForge { it.copy(pending = false, launchId = null, workspaceTrust = null,
                            failure = ForgeFailure.Definite(failure), surface = ForgeSurface.Form) }
                    } else {
                        updateForge { it.copy(pending = false,
                            failure = ForgeFailure.Unresolved((failure as? GatewayFailure.Api)?.takeIf { it.wireCode == "AgentLaunchUnresolved" }?.message
                                ?: "Launch outcome unknown · check launch $launchId")) }
                    }
                }
            }
        }
    }

    private fun requestForgeWorkspace(
        forge: ForgeState, handle: MachineHandle, decision: WorkspaceTrustDecision?,
        request: suspend (MachineCredential) -> GatewayResult<WorkspaceTrustDecision>,
    ) {
        claimNavigation()
        updateForge { it.copy(pending = true, workspaceTrust = decision, failure = ForgeFailure.None) }
        val job = machines.request(handle, request) { result ->
            updateForge { active ->
                if (!active.pending || active.form !== forge.form || active.workspaceTrust !== decision) return@updateForge active
                when (result) {
                    is GatewayResult.Success -> active.copy(pending = false, workspaceTrust = result.value)
                    is GatewayResult.Failure -> active.copy(pending = false,
                        failure = ForgeFailure.Unresolved(gatewayFailureMessage(result.failure)))
                }
            }
        }
        if (job == null) updateForge { it.copy(pending = false) }
    }

    fun inspectRefusedLaunch(pane: PaneRef) {
        val failure = activeForge()?.failure as? ForgeFailure.InspectTerminal ?: return
        if (failure.pane != pane) return
        val lifetime = pane.lifetime
        claimNavigation()
        openSessionReference(NotificationKey(lifetime.machine.encoded, lifetime.tmuxId, lifetime.identityToken, pane.paneId), managed = false)
    }

    private fun excerptDestination(target: SessionTarget): TerminalDraftTarget? {
        val reader = reader(target)
        val page = reader.latest?.takeIf { reader.workCurrent } ?: return null
        val editor = page.editor ?: return null
        return TerminalDraftTarget(target.pane, page.conversation ?: return null, page.epoch ?: return null,
            editor.id, editor.revision)
    }

    fun attachTerminalSelection(attempt: TerminalAttachment, capture: ScreenCapture) {
        val source = state as? SkidbladnirUiState.Terminal ?: return
        val destination = source.excerptDestination ?: return
        val pane = attempt.rawPane ?: return
        if (source.attempt !== attempt || !attempt.rawInputAllowed || !terminalPageLive(attempt.status)) return
        val text = capture.selected
        if (text.isBlank() || text.length > 64_000) {
            notificationFailure("Select 1–64,000 characters of terminal output")
            return
        }
        val citation = capture.citation(attempt.target.lifetime, pane)
        app.launch {
            try {
                val reader = reader(destination.pane)
                reader.poll(destination.conversation, fullPage = true)
                val active = state as? SkidbladnirUiState.Terminal ?: return@launch
                if (active.attempt !== attempt || active.excerptDestination != destination) return@launch
                val boundPane = active.machine.inventory.observedSessionAt(attempt.target.lifetime)?.rawPanes?.any(pane::sameBinding) == true
                if (!boundPane || !active.machine.canMutate || !attempt.rawInputAllowed || !terminalPageLive(attempt.status)) {
                    throw ReviewCallFailure(null, "Shell pane changed · select the excerpt again")
                }
                val latest = reader.latest
                val owner = sessionAt(destination.pane.lifetime.machine, destination.pane.lifetime)
                if (!reader.workCurrent || latest == null || latest.conversation != destination.conversation || latest.epoch != destination.epoch ||
                    latest.editor?.id != destination.editor || latest.editor.revision != destination.revision ||
                    owner?.activePaneId != destination.pane.paneId || !owner.managed) {
                    throw ReviewCallFailure(null, "Original conversation changed · select the excerpt again")
                }
                val draft = drafts(destination.pane)
                draft.observe(latest)
                draft.attachTerminal(citation)
                reader.composer = Composer.Main
                reader.composerFocused = true
                claimNavigation()
                enterTerminal(destination.pane.lifetime.machine, owner, null)
            } catch (failure: ReviewCallFailure) {
                notificationFailure(failure.message ?: "Could not attach terminal selection")
            } catch (_: IOException) {
                notificationFailure("Could not save terminal selection")
            }
        }
    }

    fun newTerminalFrom(attempt: TerminalAttachment, shown: TmuxSession) {
        val source = state as? SkidbladnirUiState.Terminal ?: return
        val remote = shown.connection != null
        if (source.attempt != attempt || source.target.session.activePaneId != shown.activePaneId ||
            remote != (source.target.session.connection != null) ||
            source.shellLaunch != null || source.shellPending || source.close != null || source.rename != null || source.stop != null) return
        if (!terminalActionAdmissible(source.machine.canMutate, attempt.status)) return
        val handle = source.target.machineHandle
        if (!machines.canMutate(handle)) return
        claimNavigation()
        if (remote) {
            attachment?.detach()
            publishDashboard(carry = ForgeCarry(
                ForgeState(
                    ForgeForm(handle, "", LaunchChoice.Terminal(), "", "",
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
        val authority = source.machine.inventory.lastSnapshot()?.lifecycleAuthority ?: return
        val target = source.target.lifecycleTarget(attempt.rawPane)?.takeIf {
            it.address.host == handle && it.address.enrollment == authority.enrollment &&
                (it.binding is LifecycleBinding.Owned || it.binding is LifecycleBinding.Imported)
        } ?: return
        rememberedShellLaunch(target)?.let {
            state = source.copy(shellLaunch = it)
            return
        }
        val launch = SourceShellLaunch(target, LifecycleOperationKey(authority.storeIncarnation, reviewId()))
        launchLocalTerminal(source, launch, observe = false)
    }

    fun checkShellLaunch() {
        val source = state as? SkidbladnirUiState.Terminal ?: return
        val launch = source.shellLaunch ?: return
        if (source.shellPending || source.close != null || source.rename != null || source.stop != null) return
        launchLocalTerminal(source, launch, observe = true)
    }

    fun runOutputCommand(target: SessionTarget, run: ReviewShellRun) {
        val source = state as? SkidbladnirUiState.Conversation ?: return
        val reader = reader(target)
        val handle = target.machineHandle
        if (source.target.pane != target.pane || !reader.workCurrent || reader.latest?.epoch != run.epoch ||
            reader.latest?.target != run.target || source.shellRun != null || !machines.canMutate(handle)) return
        val exact = source.target.lifecycleTarget() ?: return
        val writer = exact.binding as? LifecycleBinding.Managed ?: return
        if (writer.epoch != run.epoch || writer.account != run.target.word("account") || writer.conversation != run.target.word("thread")) return
        val authority = machines[handle]?.inventory?.lastSnapshot()?.lifecycleAuthority ?: return
        if (authority.host != handle || exact.address.enrollment != authority.enrollment) return
        fun ordered(element: JsonElement): JsonElement = when (element) {
            is JsonObject -> JsonObject(element.toSortedMap().mapValues { ordered(it.value) })
            is JsonArray -> JsonArray(element.map(::ordered))
            else -> element
        }
        val canonical = run.copy(target = ordered(run.target) as JsonObject)
        val fingerprint = sha256((exact.encodeLifecycleReference() + "\n" +
            productJson.encodeToString(ReviewShellRun.serializer(), canonical)).encodeToByteArray())
        val localKey = "review/$fingerprint"
        val original = shellLaunchKeys.getString(localKey, null)?.let(LifecycleOperationKey::parse)
        val key = original ?: LifecycleOperationKey(authority.storeIncarnation, reviewId())
        val retryUnobserved = authority.storeIncarnation == key.storeIncarnation
        claimNavigation()
        state = source.copy(shellRun = run)
        machines.mutate(handle, Reservation.None, { credential ->
            val pinned = original != null || withContext(Dispatchers.IO) {
                shellLaunchKeys.edit().putString(localKey, key.toString()).commit()
            }
            if (pinned) GatewayClient.runReviewedShell(credential, exact, canonical, key, original != null, retryUnobserved)
            else GatewayResult.Failure(gatewayApiFailure("ShellLaunchKeyUnavailable", "Could not save the shell command key", MutationDispatch.NotSent))
        }) { _, result ->
            val outcome = (result as? GatewayResult.Success)?.value
            val failure = (result as? GatewayResult.Failure)?.failure
            if (outcome is ReviewedShell.Sent || outcome is ReviewedShell.Status && !outcome.historical && !outcome.paused && outcome.input in setOf("refused", "sent") ||
                original == null && failure != null && gatewayRefusedBeforeDispatch(failure)
            ) shellLaunchKeys.edit().remove(localKey).apply()
            val active = state as? SkidbladnirUiState.Conversation ?: return@mutate
            if (active.target.lifetime != target.lifetime || active.shellRun !== run) return@mutate
            state = active.copy(shellRun = null)
            reader.notice = when (outcome) {
                is ReviewedShell.Sent -> {
                    enterTerminal(handle, outcome.session, excerptDestination = excerptDestination(target))
                    null
                }
                is ReviewedShell.Status -> {
                    val summary = outcome.reason ?: "Command ${outcome.input}"
                    val birth = outcome.birth?.let { "shell $it" }
                    val check = when {
                        outcome.historical -> "historical command receipt"
                        outcome.paused -> "host updating · check this command again"
                        outcome.input == "unresolved" -> "command outcome unknown · inspect before running again"
                        outcome.input in setOf("pending", "sending") -> "select the same output action to check"
                        else -> null
                    }
                    val message = listOfNotNull(summary, birth, check, key.toString()).joinToString(" · ")
                    if (outcome.terminal != null && outcome.input in setOf("refused", "unresolved")) {
                        enterTerminal(handle, outcome.terminal, excerptDestination = excerptDestination(target))
                        notificationFailure(message)
                    }
                    message
                }
                null -> listOfNotNull(failure?.let(::gatewayFailureMessage),
                    "select the same output action to check $key".takeUnless { failure != null && gatewayRefusedBeforeDispatch(failure) }).joinToString(" · ")
            }
        }
    }

    fun dashboardShellLaunches(): List<SourceShellLaunch> = shellLaunchKeys.all.mapNotNull { (reference, stored) ->
        val launch = SourceShellLaunch.restore(reference, stored) ?: return@mapNotNull null
        val snapshot = machines[launch.source.address.host]?.inventory?.lastSnapshot() ?: return@mapNotNull null
        launch.takeIf { it.needsDashboardRecovery(snapshot) }
    }.sortedBy { it.key.toString() }

    fun checkingDashboardShell(launch: SourceShellLaunch): Boolean = launch.source in checkingShellLaunches

    fun checkDashboardShell(launch: SourceShellLaunch) {
        if (state !is SkidbladnirUiState.Dashboard || rememberedShellLaunch(launch.source) != launch) return
        val host = launch.source.address.host
        val machine = machines[host]?.takeIf { it.access == MachineAccess.Ready } ?: return
        val fresh = machine.inventory as? InventoryState.Fresh ?: return
        if (!launch.needsDashboardRecovery(fresh.snapshot)) return
        val authority = fresh.snapshot.lifecycleAuthority ?: return
        val credential = machines.credential(host) ?: return
        if (checkingShellLaunches.putIfAbsent(launch.source, launch) != null) return
        claimNavigation()
        dashboardShellOpen = launch
        app.launch {
            val result = try {
                GatewayClient.observeLostSourceShell(credential, authority, launch)
            } finally {
                checkingShellLaunches.remove(launch.source)
            }
            if (dashboardShellOpen != launch || state !is SkidbladnirUiState.Dashboard) return@launch
            dashboardShellOpen = null
            val latest = machines[host]
            val currentAuthority = latest?.inventory?.lastSnapshot()?.lifecycleAuthority
            if (latest?.access != MachineAccess.Ready || currentAuthority != null && currentAuthority != authority ||
                !sameAuthority(credential, machines.credential(host))
            ) {
                notificationFailure("Could not confirm shell launch under the original host authority.")
                return@launch
            }
            val recovery = when (result) {
                is GatewayResult.Success -> result.value
                is GatewayResult.Failure -> {
                    if (!machines.accessFailure(host, result.failure)) notificationFailure(gatewayFailureMessage(result.failure))
                    return@launch
                }
            }
            when (recovery) {
                is SourceShellRecovery.Opened -> {
                    val display = currentDisplay(recovery.target, "terminal")
                    if (display == null) {
                        notificationFailure("Could not display the recovered shell.")
                        return@launch
                    }
                    enterTerminal(host, display.copy(lifecycleTargets = listOf(recovery.target)))
                    if (state is SkidbladnirUiState.Terminal) forgetShellLaunch(launch)
                }
                is SourceShellRecovery.Pending ->
                    notificationFailure("Shell launch pending (${recovery.phase})" + (recovery.reason?.let { " · $it" } ?: ""))
                SourceShellRecovery.Unobserved ->
                    notificationFailure("No record of this shell launch yet. Checking reads the original key without retrying the launch.")
                is SourceShellRecovery.Refused -> {
                    forgetShellLaunch(launch)
                    notificationFailure("Shell launch refused" + (recovery.reason?.let { " · $it" } ?: ""))
                }
                is SourceShellRecovery.Ended -> {
                    forgetShellLaunch(launch)
                    notificationFailure("The recovered shell has ended" + (recovery.reason?.let { " · $it" } ?: ""))
                }
                is SourceShellRecovery.Historical -> {
                    if (recovery.phase in setOf("opened", "refused", "canceled", "ended")) {
                        forgetShellLaunch(launch)
                    }
                    notificationFailure(if (recovery.phase == null) {
                        "Historical shell launch. The original host enrollment changed."
                    } else {
                        "Historical shell launch (${recovery.phase})" + (recovery.reason?.let { " · $it" } ?: "")
                    })
                }
            }
        }
    }

    private fun rememberedShellLaunch(source: LifecycleLiveTarget): SourceShellLaunch? =
        shellLaunchKeys.getString(source.encodeLifecycleReference(), null)?.let(LifecycleOperationKey::parse)
            ?.let { SourceShellLaunch(source, it) }

    private fun forgetShellLaunch(launch: SourceShellLaunch) {
        if (rememberedShellLaunch(launch.source) == launch) {
            shellLaunchKeys.edit().remove(launch.source.encodeLifecycleReference()).apply()
        }
    }

    fun discardShellPreparation(page: ShellPagePreparation) {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        if (current.stagedShellPage === page) state = current.copy(stagedShellPage = null)
    }

    private fun launchLocalTerminal(source: SkidbladnirUiState.Terminal, launch: SourceShellLaunch, observe: Boolean) {
        val handle = source.target.machineHandle
        if (machines[handle]?.access != MachineAccess.Ready) return
        val credential = machines.credential(handle) ?: return
        if (checkingShellLaunches.putIfAbsent(launch.source, launch) != null) return
        val localKey = launch.source.encodeLifecycleReference()
        val authority = machines[handle]?.inventory?.lastSnapshot()?.lifecycleAuthority
        val mayRetry = machines.canMutate(handle) && authority != null && authority.enrollment == launch.source.address.enrollment &&
            authority.storeIncarnation == launch.key.storeIncarnation
        val page = ShellPagePreparation()
        state = source.copy(shellLaunch = launch, shellPending = true, stagedShellPage = page)
        app.launch {
            var observed = false
            val result = try {
                val pinned = observe || withContext(Dispatchers.IO) {
                    shellLaunchKeys.edit().putString(localKey, launch.key.toString()).commit()
                }
                val outcome = if (pinned) GatewayClient.launchShellFrom(credential, launch, observe, mayRetry)
                else GatewayResult.Failure(gatewayApiFailure("ShellLaunchKeyUnavailable",
                    "Could not save the shell launch key", MutationDispatch.NotSent))
                observed = true
                outcome
            } finally {
                checkingShellLaunches.remove(launch.source)
                if (!observed) {
                    val current = state as? SkidbladnirUiState.Terminal
                    if (current?.shellLaunch == launch) {
                        state = current.copy(shellPending = false, stagedShellPage = null)
                    }
                }
            }
            val failure = (result as? GatewayResult.Failure)?.failure
            val refusedOrEnded = failure != null && gatewayRefusedBeforeDispatch(failure) ||
                (failure as? GatewayFailure.Api)?.wireCode == "ShellLaunchEnded"
            if (refusedOrEnded) forgetShellLaunch(launch)
            val current = state as? SkidbladnirUiState.Terminal
            val finished = current?.takeIf { it.shellLaunch == launch }?.copy(
                shellPending = false, shellLaunch = launch.takeUnless { refusedOrEnded }, stagedShellPage = null,
            )
            if (current?.attempt !== source.attempt || finished == null) {
                if (finished != null) state = finished
                if (result is GatewayResult.Success) notificationFailure("New shell opened on ${credential.machine.label.text}")
                if (failure != null) notificationFailure(gatewayFailureMessage(failure))
                return@launch
            }
            when (result) {
                is GatewayResult.Success -> {
                    val latest = machines[handle]?.inventory?.lastSnapshot()?.lifecycleAuthority
                    if (latest != null && (latest.enrollment != launch.source.address.enrollment || latest.storeIncarnation != launch.key.storeIncarnation)) {
                        state = finished
                        notificationFailure("Shell launch opened before the host authority changed")
                        return@launch
                    }
                    val display = requireNotNull(currentDisplay(result.value, "terminal"))
                    enterTerminal(
                        handle, display.copy(lifecycleTargets = listOf(result.value)),
                        excerptDestination = current.excerptDestination,
                        openedShellPage = current.stagedShellPage?.takeIf { it === page },
                    )
                    if (state === current) state = finished
                    else if (state is SkidbladnirUiState.Terminal) forgetShellLaunch(launch)
                }
                is GatewayResult.Failure -> {
                    state = finished
                    if (!machines.accessFailure(handle, result.failure)) notificationFailure(gatewayFailureMessage(result.failure))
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
        if (observed.openNotice != null) return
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

    fun openNativePrompt(target: SessionTarget) {
        val current = machines[target.machineHandle]?.inventory?.observedSession(target.session) ?: return
        val originalPane = target.session.terminalPane ?: return
        if (current.nativeStatus?.toolConfirmationPending != true || current.terminalPane?.sameBinding(originalPane) != true ||
            current.agent?.startIdentity != target.session.agent?.startIdentity || current.agent?.pid != target.session.agent?.pid ||
            current.nativeStatus?.conversationId != target.session.nativeStatus?.conversationId) return
        openTerminal(target.copy(session = current))
    }

    fun openTerminal(target: SessionTarget) {
        if ((state as? SkidbladnirUiState.Dashboard)?.groupEditor != null) return
        val machine = machines[target.machineHandle] ?: return
        if (!machine.canMutate) return
        val session = machine.inventory.observedSession(target.session) ?: return
        claimNavigation()
        enterTerminal(target.machineHandle, session)
    }

    fun openObservedVisit(target: SessionTarget) {
        val dashboard = state as? SkidbladnirUiState.Dashboard ?: return
        if (dashboard.groupEditor != null || target.visitStore == null) return
        val visit = machines[target.machineHandle]?.observedVisit(target) ?: return
        claimNavigation()
        enterTerminal(visit.machineHandle, visit.session, visitStore = visit.visitStore)
    }

    fun observedVisitFailed(target: SessionTarget, failure: ReviewCallFailure) {
        state.retainedVisitFailure(target, failure)?.let { machines.accessFailure(target.machineHandle, it) }
    }

    fun openAsideChild(target: SessionTarget): Boolean {
        val exact = target.session.managedLiveTarget
        val machine = machines[target.machineHandle] ?: return false
        val session = if (exact == null) machine.inventory.observedSession(target.session) ?: return false else target.session
        if (machine.access != MachineAccess.Ready || exact != null && exact.address.host != target.machineHandle) return false
        claimNavigation()
        enterTerminal(target.machineHandle, session)
        return true
    }

    /** A newer local choice or notification owns navigation, including while the fleet starts. */
    fun claimNavigation() {
        dashboardShellOpen = null
        composerEntry.cancelLink()
        val previous = sessionOpen
        sessionOpen = null
        previous?.read?.cancel()
    }

    fun openNotificationReference(ref: String, decision: NotificationDecision?) {
        claimNavigation()
        if (activeForge()?.quota?.spending != null) {
            notificationFailure("A usage reset is in progress. Open the terminal after the result arrives.")
            return
        }
        val native = nativeNotificationTarget(ref)
        if (native != null && decision == null) {
            openSessionReference(NotificationKey(native), managed = false, native = native)
            return
        }
        val key = notificationReference(ref)
        if (key == null || key.conversationId.isNullOrBlank()) {
            notificationFailure("Select this session again from the current list.")
            return
        }
        openSessionReference(key, managed = true, decision = decision)
    }

    private fun openSessionReference(
        key: NotificationKey, managed: Boolean?, decision: NotificationDecision? = null, native: SessionTarget? = null,
    ) {
        sessionOpen = PendingOpen(key, managed, decision, native)
        if (foreground != null && state != SkidbladnirUiState.Booting) resolveSessionOpen()
    }

    private fun resolveSessionOpen() {
        val open = sessionOpen ?: return
        val handle = MachineHandle(open.key.machine)
        val exact = open.native
        if (exact != null) {
            sessionOpen = null
            val selected = machines[handle]
            if (state is SkidbladnirUiState.FleetConnect || selected?.access != MachineAccess.Ready ||
                machines.credential(handle)?.machine?.origin == null) {
                notificationFailure("That session's machine is unavailable.")
                return
            }
            inspectingClose = null
            enterTerminal(handle, exact.session)
            return
        }
        val machine = machines[handle]?.machine?.takeUnless { state is SkidbladnirUiState.FleetConnect }
        val read = machine?.let {
            machines.read(handle) { result ->
                if (sessionOpen !== open) return@read
                try {
                    when (result) {
                        is GatewayResult.Failure -> notificationFailure(machineError(machine, result.failure))
                        is GatewayResult.Success -> {
                            val session = result.value.sessions.singleOrNull {
                                it.conversationId == open.key.conversationId && it.tmuxId == open.key.tmuxId && it.identityToken == open.key.identityToken &&
                                    it.activePaneId == open.key.paneId && (open.managed == null || it.managed == open.managed)
                            }
                            if (session == null) {
                                notificationFailure("That pane is no longer available.")
                                return@read
                            }
                            open.decision?.let { decision ->
                                val reader = reader(SessionTarget(handle, session))
                                val prompt = reader.noticeRequest(session.agent?.provider, decision)
                                if (sessionOpen !== open) return@read
                                if (prompt == null) {
                                    notificationFailure("This request is no longer pending.")
                                    return@read
                                }
                                reader.notificationPrompt = prompt
                            }
                            inspectingClose = null
                            // A reference names one pane; among several owned shells it opens that pane, not the chooser.
                            val referenced = session.rawPanes.singleOrNull { it.paneId == open.key.paneId }
                            enterTerminal(handle, session, rawPane = referenced.takeIf { session.open.kind == "choosePane" } ?: session.terminalPane)
                        }
                    }
                } catch (e: ReviewCallFailure) {
                    if (sessionOpen === open) notificationFailure(e.message.orEmpty())
                } catch (_: IllegalArgumentException) {
                    if (sessionOpen === open) notificationFailure("Could not read the pending request.")
                } finally {
                    if (sessionOpen === open) sessionOpen = null
                }
            }
        }
        if (read == null) {
            sessionOpen = null
            notificationFailure("that session's machine is unavailable.")
        } else {
            open.read = read
            read.invokeOnCompletion { cause ->
                if (cause is kotlinx.coroutines.CancellationException) app.launch {
                    if (sessionOpen === open) sessionOpen = null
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

    private fun enterTerminal(
        handle: MachineHandle,
        session: TmuxSession,
        rawPane: RawPane? = session.terminalPane,
        excerptDestination: TerminalDraftTarget? = null,
        openedShellPage: ShellPagePreparation? = null,
        visitStore: String? = null,
    ) {
        val machine = machines[handle] ?: return
        session.openNotice?.let {
            notificationFailure(it)
            return
        }
        if (rawPane != null && !session.permitsPane(rawPane) || rawPane == null && session.open.kind == "terminal") {
            notificationFailure("Selected pane is no longer available.")
            return
        }
        attachment?.detach()
        textSize.sheet(open = false)
        val target = SessionTarget(handle, session, visitStore)
        if (session.managed && rawPane == null) {
            state = SkidbladnirUiState.Conversation(target)
            return
        }
        val exact = target.lifecycleTarget(rawPane)
        val checking = exact?.let(checkingShellLaunches::get)
        state = SkidbladnirUiState.Terminal(
            machine = machine,
            machines = machines.all,
            attempt = TerminalAttachment(checkNotNull(machines.credential(handle)), target, rawPane, notifications, openedShellPage) {
                machines.accessFailure(handle, it)
            },
            textSize = textSize.state,
            close = null,
            shellLaunch = checking ?: exact?.let(::rememberedShellLaunch),
            shellPending = checking != null,
            excerptDestination = excerptDestination,
        )
        publish()
        // The saved size is loaded before the page exists; the page is created only once it is Ready.
        if (textSize.state == TerminalTextSizeState.Unavailable) textSize.read()
    }

    private fun enterCreatedTerminal(target: SessionTarget, destination: TerminalDraftTarget? = null) {
        dashboardEntry.followCreatedMembership(target.session.group)
        enterTerminal(target.machineHandle, target.session, excerptDestination = destination)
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

    fun selectRawPane(pane: RawPane, session: TmuxSession? = null) {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        if (!current.machine.canMutate || current.close != null || current.rename != null ||
            current.stop != null || current.shellPending
        ) return
        val observed = current.machine.inventory.observedSession(session ?: current.target.session) ?: return
        val selected = observed.rawPanes.singleOrNull(pane::sameBinding) ?: return
        if (current.attempt.rawPane?.sameBinding(selected) == true && current.attempt.status is TerminalUiStatus.Connected) return
        claimNavigation()
        enterTerminal(current.target.machineHandle, observed, selected, current.excerptDestination)
    }

    fun refreshRawPanes() {
        val target = (state as? SkidbladnirUiState.Terminal)?.target ?: return
        machines.refresh(target.machineHandle)
    }

    fun reattachTerminal() {
        val current = state as? SkidbladnirUiState.Terminal ?: return
        if (!current.attempt.rawPaneAvailable || current.close?.pending == true ||
            !terminalActionAdmissible(current.machine.canMutate, current.attempt.status)
        ) return
        val target = current.target
        val selected = target.lifecycleTarget(current.attempt.rawPane)
        val observed = current.machine.inventory.observedSession(target.session) ?: target.session
        if (selected != null && selected !in observed.lifecycleTargets) {
            notificationFailure("Selected pane changed. Choose it again from Sessions.")
            return
        }
        claimNavigation()
        enterTerminal(target.machineHandle, observed, current.attempt.rawPane, current.excerptDestination)
    }

    fun detachToSessions() {
        if (state is SkidbladnirUiState.Terminal || conversationTarget != null) claimNavigation()
        val presented = attachment?.presented == true
        attachment?.detach()
        publishDashboard()
        if (!presented) verifyVisibleInventory()
    }

    fun stopTerminal(target: SessionTarget) {
        if (target.session.agent != null) return
        val handle = target.machineHandle
        val machine = machines[handle] ?: return
        if (!machines.canMutate(handle)) return
        val session = machine.inventory.observedSession(target.session) ?: return
        if (session.openNotice != null || session.agent != null || session.activePaneId != target.session.activePaneId) return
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
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect, is SkidbladnirUiState.Conversation -> return
        }
        machines.mutate(handle, Reservation.None, { GatewayClient.stopTerminal(it, target) }) { _, result ->
            state = when (val latest = state) {
                is SkidbladnirUiState.Dashboard -> if (latest.stop === stop) latest.copy(stop = null) else latest
                is SkidbladnirUiState.Terminal -> if (latest.stop === stop) latest.copy(stop = null) else latest
                SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect, is SkidbladnirUiState.Conversation -> latest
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

    fun editParent(target: SessionTarget? = null) {
        if (state is SkidbladnirUiState.Booting || state is SkidbladnirUiState.FleetConnect) return
        val choices = machines.all.filter(MachineState::canMutate).flatMap { machine ->
            machine.inventory.lastSnapshot()?.sessions.orEmpty().mapNotNull { session ->
                val selected = SessionTarget(machine.machine.handle, session)
                val slot = session.recoverySlot ?: return@mapNotNull null
                selected.lifecycleTarget()?.let { ParentEditChoice(it, "${session.tmuxName} on ${machine.machine.label.text}", slot.sessionId) }
            }
        }.sortedBy { it.label }
        val child = if (target == null) null else {
            val current = state as? SkidbladnirUiState.Terminal
            val exact = if (current?.target?.sameLifetime(target) == true) target.lifecycleTarget(current.attempt.rawPane) else target.lifecycleTarget()
            if (exact == null || !machines.canMutate(target.machineHandle)) {
                notificationFailure("Select an available session to change its parent")
                return
            }
            val owner = machines[target.machineHandle]?.machine?.label?.text ?: target.machineHandle.encoded
            ParentEditChoice(exact, "${target.session.tmuxName} on $owner", target.session.recoverySlot?.sessionId)
        }
        claimNavigation()
        attachment?.resetInputState()
        parentEdits.open(child, choices)
    }

    private fun closeHostName(handle: MachineHandle): String = machines[handle]?.machine?.label?.text ?: handle.encoded

    fun canOpenClose(target: SessionTarget): Boolean = !closeActions.pending &&
        machines.canMutate(target.machineHandle) && target.lifecycleTarget() != null

    fun requestClose(target: SessionTarget, group: Boolean = false) {
        val machine = machines[target.machineHandle] ?: return
        val observed = machine.inventory.observedSession(target.session) ?: return
        if (closeActions.pending || observed.openNotice != null) return
        val authority = machine.inventory.lastSnapshot()?.lifecycleAuthority ?: return
        val raw = attachment?.takeIf { it.target.sameLifetime(target) }?.rawPane ?: target.session.terminalPane
        val exact = target.lifecycleTarget(raw)?.takeIf {
            it.address.enrollment == authority.enrollment && it in observed.lifecycleTargets
        } ?: run {
            notificationFailure("The exact close target changed. Choose an active session again.")
            return
        }
        val mode = if (exact.binding is LifecycleBinding.Managed) "managed" else "terminal"
        val close = closeActions.outstanding[exact]?.copy(machine = machine.machine, target = target)
            ?: CloseState(machine.machine, target, false, LifecycleCloseSelection(exact, authority.storeIncarnation, mode, group))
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
            is SkidbladnirUiState.Conversation -> if (machine.canMutate && current.target == target && current.close == null) current.copy(close = close) else return
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> return
        }
        claimNavigation()
        if (close.operation == null && (group || exact.binding !is LifecycleBinding.Managed)) confirmClose()
    }

    fun dismissClose() {
        val current = state
        val next = when (current) {
            is SkidbladnirUiState.Dashboard -> if (current.close?.pending == true) current else current.copy(close = null)
            is SkidbladnirUiState.Terminal -> if (current.close?.pending == true) current else current.copy(close = null)
            is SkidbladnirUiState.Conversation -> if (current.close?.pending == true) current else current.copy(close = null)
            SkidbladnirUiState.Booting, is SkidbladnirUiState.FleetConnect -> current
        }
        if (next != current) {
            claimNavigation()
            state = next
        }
    }

    fun confirmClose() {
        val close = when (val current = state) {
            is SkidbladnirUiState.Dashboard -> current.close
            is SkidbladnirUiState.Terminal -> current.close
            is SkidbladnirUiState.Conversation -> current.close
            else -> null
        } ?: return
        val handle = close.target.machineHandle
        val credential = machines.credential(handle) ?: return
        if (closeActions.pending || close.pending || close.operation == null && !machines.canMutate(handle) ||
            machines[handle]?.access != MachineAccess.Ready
        ) return
        val key = close.operation ?: LifecycleOperationKey(close.exact.incarnation, reviewId())
        val pending = close.copy(pending = true, operation = key)
        if (!showClose(close, pending)) return
        claimNavigation()
        closeActions.beginExact()
        app.launch {
            val result = try {
                GatewayClient.executeLifecycleClose(credential, close.exact, key, close.plan, close.operation != null)
            } finally {
                closeActions.finishExact()
            }
            val checked = (result as? GatewayResult.Success)?.value
            val receipt = checked?.receipt
            val ended = checked?.ended.orEmpty()
            val retired = ended + checked?.terminalOnly.orEmpty()
            val summaries = mutableListOf<String>()
            receipt?.effect?.describe()?.takeIf(String::isNotBlank)?.let(summaries::add)
            receipt?.parentCleanup?.takeIf { it == "pending" }?.let { summaries += "parent link cleanup pending" }
            val completedPlan = receipt?.plan?.takeIf { it.verifiedOnly } ?: close.plan
            for (entry in completedPlan?.omitted.orEmpty()) summaries += "${entry.count} ${entry.reason} member(s) skipped"
            for (member in completedPlan?.members.orEmpty()) {
                val observed = checked?.members?.get(member.target)
                summaries += listOfNotNull(member.name + " on " + closeHostName(member.target.address.host),
                    observed?.phase?.name?.lowercase() ?: "unconfirmed",
                    observed?.effect?.describe()?.takeIf(String::isNotBlank)).joinToString(" · ")
            }
            retired.forEach(machines::forget)
            val plan = receipt?.takeIf { !it.historical && it.phase == LifecycleClosePhase.NeedsConfirmation }?.plan
            val definite = result is GatewayResult.Failure && gatewayRefusedBeforeDispatch(result.failure)
            when {
                receipt?.historical == true -> {
                    showClose(pending, null)
                    closeActions.outstanding.remove(close.exact.target)
                    closeActions.recordExact(close, listOf("Historical close · ${receipt.reason ?: receipt.phase}") + summaries)
                }
                plan != null -> {
                    closeActions.outstanding.remove(close.exact.target)
                    showClose(pending, close.copy(plan = plan, planLabels = plan.members.asReversed().map {
                        it.name + " on " + closeHostName(it.target.address.host)
                    }, operation = null))
                }
                receipt?.phase == LifecycleClosePhase.Closed -> {
                    closeActions.outstanding.remove(close.exact.target)
                    showClose(pending, null)
                    if (completedPlan?.omitted?.isNotEmpty() == true) closeActions.recordExact(close, summaries)
                }
                receipt?.phase == LifecycleClosePhase.Refused || definite && close.operation == null -> {
                    closeActions.outstanding.remove(close.exact.target)
                    showClose(pending, null)
                    val message = receipt?.reason?.takeIf(String::isNotBlank)
                        ?: (result as? GatewayResult.Failure)?.let { gatewayFailureMessage(it.failure) }
                    closeActions.recordExact(close, (listOfNotNull(message) + summaries).ifEmpty { listOf("Close refused") })
                }
                else -> {
                    val check = pending.copy(pending = false)
                    closeActions.outstanding[close.exact.target] = check
                    showClose(pending, check)
                    closeActions.recordExact(close, listOf("Closure " + (receipt?.phase ?: "unknown") + " · check $key") + summaries)
                }
            }
            if (result is GatewayResult.Failure) machines.accessFailure(handle, result.failure)
            val terminal = state as? SkidbladnirUiState.Terminal
            if (terminal != null && terminal.target.lifecycleTarget(terminal.attempt.rawPane) in retired) {
                attachment?.detach()
                publishDashboard(close = terminal.close?.takeIf { it.operation == key })
            }
            val reader = state as? SkidbladnirUiState.Conversation
            if (reader != null && reader.target.lifecycleTarget() in ended) publishDashboard()
        }
    }

    private fun showClose(expected: CloseState, next: CloseState?): Boolean {
        state = when (val current = state) {
            is SkidbladnirUiState.Dashboard -> if (current.close === expected) current.copy(close = next) else return false
            is SkidbladnirUiState.Terminal -> if (current.close === expected) current.copy(close = next) else return false
            is SkidbladnirUiState.Conversation -> if (current.close === expected) current.copy(close = next) else return false
            else -> return false
        }
        return true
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
        readers.keys.removeAll { it.lifetime.machine == handle }
        val message = if (failure.wireCode == "SessionStoreChanged") "${machine.machine.label.text} · ${failure.message}" else machineAccessMessage(machine)
        invalidateQuotaRoutes(setOf(handle))
        when (val current = state) {
            is SkidbladnirUiState.Dashboard -> {
                val affectedForge = current.forge?.takeIf { it.form.machineHandle == handle }
                if (affectedForge != null) {
                    cancelDirectorySearch()
                    conversationRead?.cancel()
                }
                state = current.copy(
                    notice = message,
                    forge = affectedForge?.copy(
                        pending = false,
                        failure = ForgeFailure.Definite(failure),
                        surface = affectedForge.surface.takeIf { it is ForgeSurface.Quota } ?: ForgeSurface.Form,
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
            is SkidbladnirUiState.Conversation -> if (current.target.machineHandle == handle) {
                dashboardEntry.resetViewportAfterAccessLoss()
                publishDashboard(notice = message)
            } else pendingDashboardNotice = message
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
            is SkidbladnirUiState.Conversation -> {
                val owner = machines[current.target.machineHandle]
                val observed = owner?.inventory?.observedSession(current.target.session)
                if (current.target.visitStore != null && owner?.canMutate != true) current
                else if (current.target.visitStore != null && owner?.observedVisit(current.target) == null) {
                    return publishDashboard(notice = "Selected conversation changed.")
                } else if (observed?.managed == true) current.copy(target = SessionTarget(current.target.machineHandle, observed)) else current
            }
            is SkidbladnirUiState.Terminal -> all.firstOrNull { it.machine.handle == current.target.machineHandle }?.let { machine ->
                // The inventory can update the current foreground and retire a raw binding.
                val session = (machine.inventory as? InventoryState.Fresh)?.observedSession(current.target.session)?.takeIf {
                    inventoryRead == machine.machine.handle || it.activePaneId == current.target.session.activePaneId
                }
                if (session != null) {
                    current.attempt.observe(session)
                } else if (inventoryRead == machine.machine.handle && machine.inventory is InventoryState.Fresh &&
                    current.attempt.rawPane != null
                ) {
                    current.attempt.observe(current.target.session.copy(rawPanes = emptyList()))
                }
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
        close: CloseState? = null,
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
            close = close,
        )
    }

    private fun machineError(machine: PairedMachine, failure: GatewayFailure): String =
        "${machine.label.text}: ${gatewayFailureMessage(failure)}"
}
