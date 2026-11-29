package dev.niels.skidbladnir

import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.time.ZoneId
import java.time.format.DateTimeFormatter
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

internal fun String.utf8ByteCountWithin(maximum: Int): Int? {
    if (length > maximum) return null
    var byteCount = 0
    var index = 0
    while (index < length) {
        val character = this[index]
        val increment = when {
            character.code <= 0x7f -> 1
            character.code <= 0x7ff -> 2
            character.isHighSurrogate() &&
                index + 1 < length &&
                this[index + 1].isLowSurrogate() -> {
                index += 1
                4
            }
            character.isSurrogate() -> return null
            else -> 3
        }
        byteCount += increment
        if (byteCount > maximum) return null
        index += 1
    }
    return byteCount
}

internal sealed interface LaunchChoice {
    data class Agent(val profile: ProfileKey, val managed: Boolean = false) : LaunchChoice
    data object Terminal : LaunchChoice
}

internal data class ForgeDraft(
    val machineHandle: MachineHandle,
    val cwd: String,
    val launch: LaunchChoice,
    val optionalTmuxName: String,
    val objective: String,
    val group: GroupLabel? = null,
    val parent: ParentChoice? = null,
)

internal fun compareCaseInsensitiveUtf8(first: String, second: String): Int {
    val folded = compareAsciiFoldedUtf8(first, second)
    return if (folded != 0) folded else compareUtf8(first, second)
}

private fun compareAsciiFoldedUtf8(first: String, second: String): Int {
    val firstBytes = first.toByteArray(StandardCharsets.UTF_8)
    val secondBytes = second.toByteArray(StandardCharsets.UTF_8)
    for (index in 0 until minOf(firstBytes.size, secondBytes.size)) {
        val firstByte = asciiLowercase(firstBytes[index].toInt() and 0xff)
        val secondByte = asciiLowercase(secondBytes[index].toInt() and 0xff)
        if (firstByte != secondByte) return firstByte - secondByte
    }
    return firstBytes.size - secondBytes.size
}

private fun asciiLowercase(byte: Int): Int = if (byte in 0x41..0x5a) byte + 0x20 else byte

private fun compareUtf8(first: String, second: String): Int {
    val firstBytes = first.toByteArray(StandardCharsets.UTF_8)
    val secondBytes = second.toByteArray(StandardCharsets.UTF_8)
    for (index in 0 until minOf(firstBytes.size, secondBytes.size)) {
        val difference = (firstBytes[index].toInt() and 0xff) - (secondBytes[index].toInt() and 0xff)
        if (difference != 0) return difference
    }
    return firstBytes.size - secondBytes.size
}

internal data class ParentChoice(val lifetime: SessionLifetime, val label: String)

internal data class ForgeForm(
    val machineHandle: MachineHandle?,
    val cwd: String,
    val launch: LaunchChoice?,
    val optionalTmuxName: String,
    val objective: String,
    val group: GroupDraft = GroupDraft.Chosen(""),
    val parent: ParentChoice? = null,
    val parentQuery: String = "",
) {
    constructor(draft: ForgeDraft) : this(
        draft.machineHandle,
        draft.cwd,
        draft.launch,
        draft.optionalTmuxName,
        draft.objective,
        GroupDraft.Chosen(draft.group?.text.orEmpty()),
        draft.parent,
    )

    fun submission(): ForgeDraft? {
        if (machineHandle == null || launch == null || parentQuery.isNotEmpty()) return null
        val directory = when (val input = classifyWorkingDirectory(cwd)) {
            WorkingDirectoryInput.Home -> "~"
            is WorkingDirectoryInput.Literal -> input.path.encoded
            is WorkingDirectoryInput.Query, WorkingDirectoryInput.Invalid -> return null
        }
        val chosen = group as? GroupDraft.Chosen ?: return null
        return ForgeDraft(machineHandle, directory, launch, optionalTmuxName, objective, groupLabelOf(chosen.text), parent)
    }
}

/**
 * Single owner of the Forge draft transition: a machine change clears the machine-scoped working
 * directory and agent profile while preserving terminal choice and the independent metadata.
 */
internal fun changeForgeDraft(current: ForgeForm, proposed: ForgeForm): ForgeForm =
    if (proposed.machineHandle == current.machineHandle) proposed else proposed.copy(
        cwd = "",
        launch = proposed.launch.takeIf { it == LaunchChoice.Terminal },
    )

/**
 * Single owner of destructive copy: the close confirmation's title and body name the verb and its
 * exact target from this one string, so the dialog cannot name a different session from the one acted on.
 */
internal fun closeActionLabel(label: MachineLabel, target: SessionTarget, terminalOnly: Boolean = false): String =
    "${if (terminalOnly) TERMINAL_ONLY_CLOSE_ACTION else TERMINAL_CLOSE_ACTION}: ${target.session.tmuxName} on ${label.text}"
internal fun closeConfirmationTitle(label: MachineLabel, target: SessionTarget, terminalOnly: Boolean = false): String =
    closeActionLabel(label, target, terminalOnly) + "?"

/**
 * Single classifier for what a machine can currently do. Every machine-state message, colour,
 * and Forge affordance reads this one derivation, so a new access or inventory variant breaks the
 * build in exactly one place.
 */
internal sealed interface MachineAvailability {
    data object Ready : MachineAvailability
    data object Refreshing : MachineAvailability
    data object AuthRequired : MachineAvailability
    data object IdentityChanged : MachineAvailability
    data object Reading : MachineAvailability
    data class Stale(val cause: GatewayFailure) : MachineAvailability
    data class Unavailable(val cause: GatewayFailure) : MachineAvailability
}

internal fun machineAvailability(machine: MachineState): MachineAvailability = when (machine.access) {
    MachineAccess.AuthRequired -> MachineAvailability.AuthRequired
    MachineAccess.IdentityChanged -> MachineAvailability.IdentityChanged
    MachineAccess.Ready -> when (val inventory = machine.inventory) {
        InventoryState.Reading -> MachineAvailability.Reading
        is InventoryState.Fresh -> MachineAvailability.Ready
        is InventoryState.Superseded -> MachineAvailability.Refreshing
        is InventoryState.Stale -> MachineAvailability.Stale(inventory.cause)
        is InventoryState.Unreachable -> MachineAvailability.Unavailable(inventory.cause)
    }
}

internal data class MachineNotice(val message: String, val tone: NoticeTone)

internal data class SessionAvailabilityContent(val label: String, val tone: NoticeTone)

/**
 * Single owner of the availability tone. Trust events are its only failures: a broken bearer
 * or a changed identity means we no longer know who we are talking to. Everything else is absent or
 * ageing knowledge, and architecture.md treats one host being out as normal federated operation, so
 * an outage withdraws the alarm colour while its message still names it literally.
 */
internal fun availabilityTone(availability: MachineAvailability): NoticeTone = when (availability) {
    MachineAvailability.AuthRequired, MachineAvailability.IdentityChanged -> NoticeTone.Failure
    MachineAvailability.Ready,
    MachineAvailability.Refreshing,
    MachineAvailability.Reading,
    is MachineAvailability.Stale,
    is MachineAvailability.Unavailable,
    -> NoticeTone.Degraded
}

/** The one word that names a machine's availability beside a card or a Forge machine choice. */
internal fun availabilityWord(availability: MachineAvailability): String? = when (availability) {
    MachineAvailability.Ready -> null
    MachineAvailability.Refreshing -> "REFRESHING"
    MachineAvailability.AuthRequired -> "AUTH REQUIRED"
    MachineAvailability.IdentityChanged -> "IDENTITY CHANGED"
    MachineAvailability.Reading -> "READING"
    is MachineAvailability.Stale -> "STALE"
    is MachineAvailability.Unavailable -> "UNAVAILABLE"
}

/**
 * Single owner of the retained-card availability marker. A card can remain visible while actions
 * are fenced, but the marker must name the actual reason instead of collapsing every fence into
 * staleness. Reading and unavailable inventories have no retained card to annotate.
 */
internal fun sessionAvailabilityContent(machine: MachineState): SessionAvailabilityContent? {
    val availability = machineAvailability(machine)
    if (availability == MachineAvailability.Reading || availability is MachineAvailability.Unavailable) return null
    return availabilityWord(availability)?.let { SessionAvailabilityContent("$it · actions disabled", availabilityTone(availability)) }
}

/**
 * Single owner of availability/pressure prose and severity: one `when` over [MachineAvailability] yields
 * both, so a message and a tone read at different granularities stop being representable.
 */
internal fun machineNotice(machine: MachineState): MachineNotice? {
    val label = machine.machine.label.text
    val availability = machineAvailability(machine)
    val tone = availabilityTone(availability)
    return when (availability) {
        MachineAvailability.AuthRequired ->
            MachineNotice("$label: authentication required. Actions disabled.", tone)
        MachineAvailability.IdentityChanged ->
            MachineNotice("$label: identity changed. Fleet reset is required.", tone)
        MachineAvailability.Refreshing ->
            MachineNotice("$label: confirming the latest tmux inventory. Actions disabled.", tone)
        MachineAvailability.Reading -> MachineNotice("$label: reading tmux sessions.", tone)
        is MachineAvailability.Stale -> MachineNotice(
            "$label: ${gatewayFailureMessage(availability.cause)} Prior sessions are STALE; actions disabled. " +
                "Pull down to check again.",
            tone,
        )
        is MachineAvailability.Unavailable ->
            MachineNotice("$label: ${gatewayFailureMessage(availability.cause)} Pull down to check again.", tone)
        MachineAvailability.Ready -> when (machine.pressure) {
            is PressureState.Stale ->
                MachineNotice("$label: pressure is STALE. Sessions remain current.", tone)
            is PressureState.Unavailable ->
                MachineNotice("$label: pressure unavailable. Sessions remain current.", tone)
            PressureState.Reading, is PressureState.Fresh -> null
        }
    }
}

internal fun workspaceRecoveryNotice(machine: MachineState): MachineNotice? {
    if (machine.access != MachineAccess.Ready) return null
    val recovery = (machine.inventory as? InventoryState.Fresh)?.snapshot?.inventory?.recovery ?: return null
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
    val machine: PairedMachine,
    val target: SessionTarget,
    val context: ExecutionContext,
    val status: SessionStatusContent,
) {
    val cardKey: DashboardCardKey = dashboardCardKey(target)
}

internal fun dashboardCardKey(target: SessionTarget): DashboardCardKey {
    val digest = MessageDigest.getInstance("SHA-256")
    digest.update("skidbladnir.dashboard-card.v1".encodeToByteArray())
    listOf(
        target.machineHandle.encoded,
        target.session.tmuxId,
        target.session.identityToken,
    ).forEach { value ->
        val bytes = value.encodeToByteArray()
        digest.update(
            byteArrayOf(
                (bytes.size ushr 24).toByte(),
                (bytes.size ushr 16).toByte(),
                (bytes.size ushr 8).toByte(),
                bytes.size.toByte(),
            ),
        )
        digest.update(bytes)
    }
    val hexadecimal = "0123456789abcdef"
    return DashboardCardKey(buildString(64) {
        digest.digest().forEach { byte ->
            val value = byte.toInt() and 0xff
            append(hexadecimal[value ushr 4])
            append(hexadecimal[value and 0x0f])
        }
    })
}

internal enum class ApiErrorCode {
    Unauthenticated, InvalidRequest, RequestTooLarge,
    WorkingDirectoryInvalid, WorkingDirectoryUnavailable,
    DirectoryListingUnavailable, DirectoryListingTooLarge,
    DirectorySearchUnavailable, DirectorySearchTooLarge,
    TerminalContextUnavailable,
    TerminalTargetChanged, TerminalUnavailable, TerminalInputBlocked,
    ProfileUnknown, SessionNameInvalid, ObjectiveInvalid, GroupInvalid,
    SessionNameConflict, SessionNameChanged, SessionNotFound,
    SessionIdentityMismatch, BranchProtocolMismatch, BranchChanged,
    MachineIdentityMismatch, InternalError,
    ReconnectRequired,
    TerminalConfigurationUnsupported,
}

internal fun apiErrorMessage(code: ApiErrorCode): String = when (code) {
    ApiErrorCode.Unauthenticated -> "Authentication required."
    ApiErrorCode.InvalidRequest -> "The request is not valid."
    ApiErrorCode.RequestTooLarge -> "The request is too large."
    ApiErrorCode.WorkingDirectoryInvalid -> "Choose a valid working directory."
    ApiErrorCode.WorkingDirectoryUnavailable -> "That directory does not exist or cannot be opened."
    ApiErrorCode.DirectoryListingUnavailable ->
        "This directory cannot be browsed. Enter the path instead."
    ApiErrorCode.DirectoryListingTooLarge ->
        "This directory has too many folders to show. Enter the path instead."
    ApiErrorCode.DirectorySearchUnavailable -> "Directory search is unavailable on this machine."
    ApiErrorCode.DirectorySearchTooLarge -> "Too many directory search results. Narrow the search."
    ApiErrorCode.TerminalContextUnavailable -> "Remote context is unavailable."
    ApiErrorCode.TerminalTargetChanged -> "the terminal changed. refresh before trying again."
    ApiErrorCode.TerminalUnavailable -> "the terminal is unavailable. open it to inspect before trying again."
    ApiErrorCode.TerminalInputBlocked -> "send unavailable for this screen. open the terminal or use text/keys."
    ApiErrorCode.ProfileUnknown -> "Choose an available profile."
    ApiErrorCode.SessionNameInvalid -> "use 1–64 letters, numbers, underscores, or hyphens; start with a letter or number."
    ApiErrorCode.GroupInvalid -> "use 1–64 nfc characters; only interior ordinary spaces, without display controls."
    ApiErrorCode.ObjectiveInvalid -> "Use 1–240 characters without terminal controls."
    ApiErrorCode.SessionNameConflict -> "another session on this machine uses that name."
    ApiErrorCode.SessionNameChanged -> RENAME_STALE_EDIT
    ApiErrorCode.SessionNotFound -> "That session no longer exists."
    ApiErrorCode.BranchChanged -> "the branch changed. review it again."
    ApiErrorCode.BranchProtocolMismatch -> "upgrade required for session branches."
    ApiErrorCode.SessionIdentityMismatch -> "The session changed. Refresh and try again."
    ApiErrorCode.MachineIdentityMismatch -> "The machine identity changed. Fleet reset is required."
    ApiErrorCode.InternalError -> "Skíðblaðnir could not complete the request."
    ApiErrorCode.ReconnectRequired -> "Reconnect required."
    ApiErrorCode.TerminalConfigurationUnsupported ->
        "tmux requires window-size latest, destroy-unattached off, and detach-on-destroy on."
}

/** Declared in needs-input order: the first four queue. The host never sends Ready. */
@Serializable internal enum class SessionSign {
    @SerialName("request") Request,
    @SerialName("error") Error,
    @SerialName("ready") Ready,
    @SerialName("interrupted") Interrupted,
    @SerialName("menu") Menu,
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
    val queued: Boolean get() = sign <= SessionSign.Interrupted
}

/** The host's presentation and the phone's overlays for the card, queue and session sheet. */
internal fun sessionStatusContent(machine: MachineState, target: SessionTarget): SessionStatusContent {
    val session = target.session
    val status = session.status
    val notification = machine.notifications[NotificationKey(target)] ?: NotificationPresentation()
    val held = when (machineAvailability(machine)) {
        MachineAvailability.Ready, MachineAvailability.Refreshing -> true
        MachineAvailability.AuthRequired, MachineAvailability.IdentityChanged, MachineAvailability.Reading,
        is MachineAvailability.Stale, is MachineAvailability.Unavailable -> false
    }
    val ready = session.isTopLevel && held && status.sign == SessionSign.Idle && notification.ready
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
        detail = status.detail ?: session.activeCommand.takeIf { status.evidence == null && session.connection == null },
        evidence = status.evidence,
        secondary = when {
            session.parentUnresolved -> "parent relationship unresolved"
            session.isTopLevel && notification.unavailable -> "notifications unavailable"
            else -> null
        },
    )
}

/** An agent's profile as the owner reads it: the host's configured [label], else its provider. */
internal fun agentLabel(provider: AgentProvider, label: String?): String = label ?: "${provider.name} · profile unknown"
