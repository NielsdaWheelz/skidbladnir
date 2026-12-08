package dev.niels.skidbladnir

import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Arrays
import java.util.Locale
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

internal fun String.hasDisplayUnsafeCodePoint(): Boolean = codePoints().anyMatch { codePoint ->
    Character.isISOControl(codePoint) ||
        codePoint in 0xd800..0xdfff ||
        codePoint == 0x061c ||
        codePoint in 0x200e..0x200f ||
        codePoint in 0x2028..0x202e ||
        codePoint in 0x2066..0x2069
}

internal sealed interface LaunchChoice {
    data class Agent(val profile: ProfileKey, val mode: LaunchMode, val enrollmentScope: String?) : LaunchChoice
    data class Terminal(val profile: ProfileKey? = null, val expectedAccount: String? = null) : LaunchChoice
}

internal const val FORGE_ENROLLMENT_CHANGED = "profile enrollment changed · choose it again"

@Serializable internal data class ComposerShareForge(
    val launchId: String,
    val machine: MachineHandle,
    val cwd: String,
    val profile: ProfileKey,
    val provider: AgentProvider,
    val account: String,
    val parent: SessionLifetime?,
    val scratch: Boolean,
    val newWorktree: Boolean,
) {
    fun observationKey() = LifecycleOperationKey.parse(launchId) ?: LifecycleOperationKey.predecessor(machine, launchId)
}

internal data class ForgeDraft(
    val machineHandle: MachineHandle,
    val cwd: String,
    val launch: LaunchChoice,
    val optionalTmuxName: String,
    val objective: String,
    val group: GroupLabel? = null,
    val parent: ParentChoice? = null,
    val retained: RetainedConversation? = null,
    val newWorktree: Boolean = false,
    val scratch: Boolean = false,
    val expectedAccount: String? = null,
    val additionalDirectories: List<String> = emptyList(),
    val trustAdditionalDirs: Boolean = false,
    val scopedDefaults: ScopedThreadDefaults? = null,
    val options: ReviewedThreadSelection? = null,
    val shareId: String? = null,
)

internal fun compareCaseInsensitiveUtf8(first: String, second: String): Int {
    val firstBytes = first.encodeToByteArray()
    val secondBytes = second.encodeToByteArray()
    for (index in 0 until minOf(firstBytes.size, secondBytes.size)) {
        val firstByte = asciiLowercase(firstBytes[index].toInt() and 0xff)
        val secondByte = asciiLowercase(secondBytes[index].toInt() and 0xff)
        if (firstByte != secondByte) return firstByte - secondByte
    }
    if (firstBytes.size != secondBytes.size) return firstBytes.size - secondBytes.size
    return Arrays.compareUnsigned(firstBytes, secondBytes)
}

private fun asciiLowercase(byte: Int): Int = if (byte in 0x41..0x5a) byte + 0x20 else byte

internal data class ParentChoice(val lifetime: SessionLifetime, val label: String, val live: LifecycleLiveTarget? = null)

internal data class ForgeForm(
    val machineHandle: MachineHandle?,
    val cwd: String,
    val launch: LaunchChoice?,
    val optionalTmuxName: String,
    val objective: String,
    val group: GroupDraft = GroupDraft.Chosen(""),
    val parent: ParentChoice? = null,
    val parentQuery: String = "",
    val retained: RetainedConversation? = null,
    val newWorktree: Boolean = false,
    val scratch: Boolean = false,
    val additionalDirectoryText: String = "",
    val trustAdditionalDirs: Boolean = false,
    val scopedDefaults: ScopedThreadDefaults? = null,
    val options: ReviewedThreadSelection? = null,
    val shareId: String? = null,
) {
    val defaults: NewThreadDefaults?
        get() = scopedDefaults?.takeIf { it.machine == machineHandle && it.cwd == defaultsDirectory && it.profile == launch }?.report

    val managed get() = (launch as? LaunchChoice.Agent)?.mode == LaunchMode.Managed

    val profileKey get() = when (val selected = launch) {
        is LaunchChoice.Agent -> selected.profile
        is LaunchChoice.Terminal -> selected.profile
        null -> null
    }

    val defaultsDirectory: String?
        get() = if (scratch) "" else when (val input = classifyWorkingDirectory(cwd)) {
            WorkingDirectoryInput.Home -> "~"
            is WorkingDirectoryInput.Literal -> input.path.encoded
            else -> null
        }

    constructor(draft: ForgeDraft) : this(
        draft.machineHandle,
        draft.cwd.takeIf { draft.retained == null }.orEmpty(),
        draft.launch,
        draft.optionalTmuxName,
        draft.objective,
        GroupDraft.Chosen(draft.group?.text.orEmpty()),
        draft.parent,
        retained = draft.retained,
        newWorktree = draft.newWorktree, scratch = draft.scratch,
        additionalDirectoryText = draft.additionalDirectories.joinToString("\n"),
        trustAdditionalDirs = draft.trustAdditionalDirs,
        options = draft.options, scopedDefaults = draft.scopedDefaults, shareId = draft.shareId,
    )

    fun submission(): ForgeDraft? {
        val selected = launch ?: return null
        if (machineHandle == null) return null
        if (retained?.nativePrior != null) {
            if (selected !is LaunchChoice.Agent || shareId != null) return null
            return ForgeDraft(machineHandle, retained.cwd, selected.copy(mode = LaunchMode.Native), "", "", retained = retained)
        }
        if (parentQuery.isNotEmpty()) return null
        if (shareId != null && (selected !is LaunchChoice.Agent || retained != null)) return null
        if (newWorktree && retained != null && retained.archived) return null
        if (scratch && (retained != null || newWorktree || selected !is LaunchChoice.Agent)) return null
        val directory = if (scratch) "" else retained?.cwd ?: when (val input = classifyWorkingDirectory(cwd)) {
            WorkingDirectoryInput.Home -> "~"
            is WorkingDirectoryInput.Literal -> input.path.encoded
            is WorkingDirectoryInput.Query, WorkingDirectoryInput.Invalid -> return null
        }
        val chosen = group as? GroupDraft.Chosen ?: return null
        val extraDirectories = additionalDirectoryText.lineSequence().filter { it.isNotEmpty() }.toList()
        if (extraDirectories.any { !it.startsWith('/') } || extraDirectories.toSet().size != extraDirectories.size) return null
        return ForgeDraft(machineHandle, directory, selected, optionalTmuxName, objective.takeIf { retained == null }.orEmpty(),
            groupLabelOf(chosen.text), parent, retained, newWorktree, scratch = scratch, additionalDirectories = extraDirectories,
            trustAdditionalDirs = trustAdditionalDirs,
            scopedDefaults = scopedDefaults?.takeIf { defaults != null && retained == null },
            expectedAccount = (selected as? LaunchChoice.Terminal)?.expectedAccount ?: (options?.selection?.account ?: defaults?.effective?.selection?.account)?.takeIf { retained == null && selected is LaunchChoice.Agent },
            options = options.takeIf { retained == null }, shareId = shareId)
    }
}

internal data class ForgeState(
    val form: ForgeForm,
    val pending: Boolean,
    val failure: ForgeFailure,
    val surface: ForgeSurface,
    val directorySearch: DirectorySearchState = DirectorySearchState.Idle,
    val launchId: String? = null,
    val workspaceTrust: WorkspaceTrustDecision? = null,
    val quota: ForgeQuotaState? = form.quotaTarget()?.let(::ForgeQuotaState),
) {
    fun admissibleSubmission(): ForgeDraft? =
        if (!pending && surface == ForgeSurface.Form) form.submission() else null

    fun withForm(proposed: ForgeForm): ForgeState {
        val machineChanged = proposed.machineHandle != form.machineHandle
        val profileChanged = proposed.launch != form.launch
        val conversationContextChanged = machineChanged || profileChanged || proposed.cwd != form.cwd
        val scoped = when {
            machineChanged -> proposed.copy(
                cwd = "", launch = proposed.launch.takeIf { it == LaunchChoice.Terminal() }, retained = null,
                newWorktree = false, scratch = false, additionalDirectoryText = "", trustAdditionalDirs = false,
            )
            profileChanged -> proposed.copy(retained = null, newWorktree = false, scratch = false, additionalDirectoryText = "", trustAdditionalDirs = false)
            conversationContextChanged -> proposed.copy(retained = null)
            else -> proposed
        }
        val next = if (conversationContextChanged || scoped.scratch != form.scratch) {
            scoped.copy(scopedDefaults = null, options = null)
        } else scoped
        val target = next.quotaTarget()
        val nextQuota = quota?.takeIf { it.target == target } ?: target?.let(::ForgeQuotaState)
        val leaveSurface = machineChanged || (surface == ForgeSurface.Quota && nextQuota !== quota) ||
            (surface is ForgeSurface.Conversations && conversationContextChanged)
        val sameSelection = !machineChanged && next.launch == form.launch && next.retained == form.retained
        val retainAttention = sameSelection && failure.launchRejection?.launchAttention != null
        return copy(
            form = next,
            workspaceTrust = workspaceTrust.takeIf { !conversationContextChanged && next.retained == form.retained },
            quota = nextQuota,
            failure = if (retainAttention) failure else ForgeFailure.None,
            surface = if (leaveSurface) ForgeSurface.Form else surface,
            directorySearch = if (machineChanged || next.cwd != form.cwd) DirectorySearchState.Idle else directorySearch,
        )
    }
}

/**
 * Single owner of destructive copy: the close confirmation's title and body name the verb and its
 * exact target from this one string, so the dialog cannot name a different session from the one acted on.
 */
internal fun closeActionLabel(label: MachineLabel, target: SessionTarget, terminalOnly: Boolean = false): String =
    "${if (target.session.managed) MANAGED_CLOSE_ACTION else if (terminalOnly) TERMINAL_ONLY_CLOSE_ACTION else TERMINAL_CLOSE_ACTION}: ${target.session.tmuxName} on ${label.text}"
internal fun closeConfirmationTitle(label: MachineLabel, target: SessionTarget, terminalOnly: Boolean = false): String =
    closeActionLabel(label, target, terminalOnly) + "?"

/** Every restriction has copy for the inventory and forge. Only loss of trust uses the failure tone. */
internal sealed class MachineRestriction(
    val word: String,
    val inventoryWait: String,
    val forgeWarning: String,
    val tone: NoticeTone = NoticeTone.Degraded,
) {
    data object Refreshing : MachineRestriction(
        "REFRESHING", "confirming the latest session inventory.",
        "is confirming its latest session inventory. Draft fields and Create are disabled.",
    )
    data object AuthRequired : MachineRestriction(
        "AUTH REQUIRED", "authentication required; its sessions may be out of date.",
        "needs the fleet reconnected. Draft fields and Create are disabled.", NoticeTone.Failure,
    )
    data object IdentityChanged : MachineRestriction(
        "IDENTITY CHANGED", "identity changed; fleet reset is required.",
        "identity changed. Fleet reset is required; draft fields and Create are disabled.", NoticeTone.Failure,
    )
    data object Reading : MachineRestriction(
        "READING", "reading sessions.",
        "is reading sessions. Draft fields and Create are disabled until the inventory is fresh.",
    )
    data class Stale(val cause: GatewayFailure) : MachineRestriction(
        "STALE", "showing its last inventory; it is STALE and actions are disabled.",
        "inventory is STALE. Draft fields and Create are disabled until a fresh read succeeds.",
    )
    data class Unavailable(val cause: GatewayFailure) : MachineRestriction(
        "UNAVAILABLE", "unavailable; its sessions cannot be read.",
        "is unavailable. Draft fields and Create are disabled until it reconnects.",
    )
}

internal fun machineRestriction(machine: MachineState): MachineRestriction? = when (machine.access) {
    MachineAccess.AuthRequired -> MachineRestriction.AuthRequired
    MachineAccess.IdentityChanged -> MachineRestriction.IdentityChanged
    MachineAccess.Ready -> when (val inventory = machine.inventory) {
        InventoryState.Reading -> MachineRestriction.Reading
        is InventoryState.Fresh -> null
        is InventoryState.Superseded -> MachineRestriction.Refreshing
        is InventoryState.Stale -> MachineRestriction.Stale(inventory.cause)
        is InventoryState.Unreachable -> MachineRestriction.Unavailable(inventory.cause)
    }
}

internal data class MachineNotice(val message: String, val tone: NoticeTone)

/**
 * Single owner of the retained-card availability marker. A card can remain visible while actions
 * are fenced, but the marker must name the actual reason instead of collapsing every fence into
 * staleness. Reading and unavailable inventories have no retained card to annotate.
 */
internal fun sessionAvailabilityContent(machine: MachineState): MachineNotice? {
    val restriction = machineRestriction(machine) ?: return null
    if (restriction == MachineRestriction.Reading || restriction is MachineRestriction.Unavailable) return null
    return MachineNotice("${restriction.word} · actions disabled", restriction.tone)
}

/**
 * Single owner of availability/pressure prose and severity: one `when` over [MachineRestriction] yields
 * both, so a message and a tone read at different granularities stop being representable.
 */
internal fun machineNotice(machine: MachineState): MachineNotice? {
    val label = machine.machine.label.text
    val availability = machineRestriction(machine)
    val tone = availability?.tone ?: NoticeTone.Degraded
    return when (availability) {
        MachineRestriction.AuthRequired ->
            MachineNotice("$label: authentication required. Actions disabled.", tone)
        MachineRestriction.IdentityChanged ->
            MachineNotice("$label: identity changed. Fleet reset is required.", tone)
        MachineRestriction.Refreshing ->
            MachineNotice("$label: confirming the latest session inventory. Actions disabled.", tone)
        MachineRestriction.Reading -> MachineNotice("$label: reading sessions.", tone)
        is MachineRestriction.Stale -> MachineNotice(
            "$label: ${gatewayFailureMessage(availability.cause)} Prior sessions are STALE; actions disabled. " +
                "Pull down to check again.",
            tone,
        )
        is MachineRestriction.Unavailable ->
            MachineNotice("$label: ${gatewayFailureMessage(availability.cause)} Pull down to check again.", tone)
        null -> when {
            !machine.pressure.failed -> null
            machine.pressure.response != null ->
                MachineNotice("$label: pressure is STALE. Sessions remain current.", tone)
            else ->
                MachineNotice("$label: pressure unavailable. Sessions remain current.", tone)
        }
    }
}

internal fun workspaceRecoveryNotice(machine: MachineState): MachineNotice? {
    if (machine.access != MachineAccess.Ready) return null
    val recovery = (machine.inventory as? InventoryState.Fresh)?.snapshot?.recovery ?: return null
    val notice = recovery.notice ?: return null
    val label = machine.machine.label.text
    val tone = if (recovery.state == WorkspaceRecoveryState.Broken) NoticeTone.Failure else NoticeTone.Degraded
    val action = notice.action ?: return MachineNotice("$label: ${notice.summary}", tone)
    // The save time reads in this device's zone, which the host cannot know.
    val saved = recovery.savedAt?.let {
        "last confirmed save: " + DateTimeFormatter.ofPattern("uuuu-MM-dd HH:mm:ss 'utc'xxx", Locale.ROOT)
            .withZone(ZoneId.systemDefault()).format(it)
    } ?: "no confirmed save"
    return MachineNotice("$label: ${notice.summary}. $saved. $action", tone)
}

internal data class VisibleSession(
    val owner: MachineState,
    val target: SessionTarget,
    val status: SessionStatusContent,
) {
    val cardKey: DashboardCardKey = target.session.recoverySlot?.let { recoveryCardKey(target.machineHandle, it) } ?: dashboardCardKey(target.lifetime)
}

internal fun dashboardCardKey(lifetime: SessionLifetime) = DashboardCardKey(
    if (lifetime.conversationId != null) dashboardFingerprint("skidbladnir.conversation-card.v1", lifetime.machine.encoded, lifetime.conversationId)
    else dashboardFingerprint("skidbladnir.dashboard-card.v1", lifetime.machine.encoded, lifetime.tmuxId, lifetime.identityToken),
)

internal enum class ApiErrorCode {
    Unauthenticated, InvalidRequest, RequestTooLarge,
    WorkingDirectoryInvalid, WorkingDirectoryUnavailable,
    DirectoryListingUnavailable, DirectoryListingTooLarge,
    DirectorySearchUnavailable, DirectorySearchTooLarge,
    TerminalContextUnavailable,
    TerminalTargetChanged, TerminalUnavailable,
    ProfileUnknown, SessionNameInvalid, ObjectiveInvalid, GroupInvalid,
    SessionNameConflict, SessionNameChanged, SessionNotFound,
    SessionIdentityMismatch, BranchProtocolMismatch, BranchChanged,
    MachineIdentityMismatch, InternalError,
    ReconnectRequired,
    TerminalCapabilityMissing, TerminalSizeUnsupported,
}

/** Declared in needs-input order: the first three queue. The host never sends Ready. */
@Serializable internal enum class SessionSign {
    @SerialName("request") Request,
    @SerialName("error") Error,
    @SerialName("ready") Ready,
    @SerialName("working") Working,
    @SerialName("idle") Idle,
    @SerialName("unknown") Unknown,
    @SerialName("terminal") Terminal,
}

internal data class SessionStatusContent(
    val sign: SessionSign,
    val workContinues: Boolean,
    val label: String,
    val detail: String?,
    val evidence: String?,
    val secondary: String?,
) {
    val queued: Boolean get() = sign <= SessionSign.Ready
}

/** The host's presentation and the phone's overlays for the card, queue and session sheet. */
internal fun sessionStatusContent(
    machine: MachineState, target: SessionTarget, notifications: NotificationView, observedPane: TmuxSession?,
): SessionStatusContent {
    val session = target.session
    val status = session.status
    val held = when (machineRestriction(machine)) {
        null, MachineRestriction.Refreshing -> true
        MachineRestriction.AuthRequired, MachineRestriction.IdentityChanged, MachineRestriction.Reading,
        is MachineRestriction.Stale, is MachineRestriction.Unavailable -> false
    }
    val ready = session.isTopLevel && held && status.sign == SessionSign.Idle &&
        observedPane != null && notifications.hasPendingReady(NotificationKey(target), observedPane)
    return SessionStatusContent(
        sign = when {
            !held -> SessionSign.Unknown
            ready -> SessionSign.Ready
            else -> status.sign
        },
        workContinues = held && status.workContinues,
        label = when {
            !held -> "${status.label} · stale"
            ready -> "ready"
            else -> status.label
        },
        detail = session.nativeStatus?.let { native -> machine.inventory.lastSnapshot()?.let { reportedAge(native.observedAt, it.observedAt) } }
            ?: status.detail ?: session.activeCommand.takeIf { status.evidence == null && session.connection == null },
        evidence = status.evidence,
        secondary = listOfNotNull(
            when (session.recoveryReadiness) {
                RecoveryReadiness.Choose -> "Would need a conversation choice"
                RecoveryReadiness.Blocked -> "Recovery blocked"
                else -> null
            },
            if (session.isTopLevel && notifications.rows == null && observedPane?.agent != null) "notifications unavailable" else null,
        ).joinToString(" · ").ifEmpty { null },
    )
}

/** An agent's profile as the owner reads it: the host's configured [label], else its provider. */
internal val ExecutionContext.profile: String? get() = when (this) {
    is ExecutionContext.Local -> agent?.let { agentLabel(it.provider, it.profile, it.label) }
    is ExecutionContext.Remote -> agent?.let { agentLabel(it.provider, it.profile, it.label) }
    ExecutionContext.RemoteUnknown -> null
}

internal val ExecutionContext.remotePlace: String? get() = when (this) {
    is ExecutionContext.Local -> null
    is ExecutionContext.Remote -> "running on ${machine.label.text}"
    ExecutionContext.RemoteUnknown -> "remote context unknown"
}

private fun agentLabel(provider: AgentProvider, profile: ProfileKey?, label: String?): String = when (provider) {
    AgentProvider.Antigravity -> if (profile == null) "agy · account unverified" else label ?: profile.encoded
    AgentProvider.Unsupported -> "unsupported session"
    else -> label ?: "${provider.name} · profile unknown"
}

/** Both instants are host clock readings, so the age needs no phone clock and stays as of the latest inventory. */
private fun reportedAge(reported: Instant, inventoryAt: Instant): String {
    val minutes = Duration.between(reported, inventoryAt).toMinutes().coerceAtLeast(0)
    return "reported " + when {
        minutes < 1 -> "just now"
        minutes < 60 -> "${minutes}m ago"
        minutes < 24 * 60 -> "${minutes / 60}h ago"
        else -> "${minutes / (24 * 60)}d ago"
    }
}


internal fun recoveryCardKey(host: MachineHandle, slot: RecoverySlot) = DashboardCardKey(
    dashboardFingerprint("skidbladnir.recovery-session", host.encoded, slot.sessionId),
)

internal val RecoveryState.label: String get() = when (this) {
    is RecoveryState.Open -> when (value.readiness) {
        RecoveryReadiness.Ready -> "Ready to reopen"
        RecoveryReadiness.Choose -> "Would need a conversation choice"
        RecoveryReadiness.Blocked -> "Recovery blocked"
    }
    is RecoveryState.Opening -> "Reopening…"
    is RecoveryState.Choose -> "Choose a conversation"
    is RecoveryState.Blocked -> "Blocked · " + value.reason.replace('_', ' ')
    is RecoveryState.Unverified -> "Opened terminal · conversation unverified"
}
