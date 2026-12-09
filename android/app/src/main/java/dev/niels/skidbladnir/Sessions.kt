package dev.niels.skidbladnir

import java.time.DateTimeException
import java.time.Instant
import java.util.UUID
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.descriptors.PrimitiveKind
import kotlinx.serialization.descriptors.PrimitiveSerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.JsonClassDiscriminator

@JvmInline @Serializable internal value class ProfileKey(val encoded: String)
@Serializable(with = AgentProviderSerializer::class)
internal enum class AgentProvider { Codex, Claude, Antigravity, Unsupported }

internal object AgentProviderSerializer : KSerializer<AgentProvider> {
    override val descriptor = PrimitiveSerialDescriptor("AgentProvider", PrimitiveKind.STRING)
    override fun deserialize(decoder: Decoder): AgentProvider {
        val name = decoder.decodeString()
        return AgentProvider.entries.firstOrNull { it.name == name } ?: AgentProvider.Unsupported
    }
    override fun serialize(encoder: Encoder, value: AgentProvider) = encoder.encodeString(value.name)
}

internal enum class LaunchMode(val wire: String) { Native("native"), Managed("managed") }

internal enum class WorkspacePlacement(val wire: String) {
    Folder("folder"), Scratch("scratch"), Worktree("worktree"),
}

@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
internal sealed interface ExtraDirectoryCapability {
    @Serializable data object Empty
    @Serializable data class Reason(val reason: String)
    @Serializable @SerialName("allowed") data class Allowed(val value: Empty) : ExtraDirectoryCapability
    @Serializable @SerialName("unavailable") data class Unavailable(val value: Reason) : ExtraDirectoryCapability
}

@Serializable internal enum class LaunchAccessPolicy {
    @SerialName("provider_settings") ProviderSettings,
    @SerialName("sandboxed_review") SandboxedReview,
}

@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
internal sealed interface LaunchAccess {
    @Serializable data class Levels(val levels: List<String>)
    @Serializable data class Policy(val policy: LaunchAccessPolicy)
    @Serializable @SerialName("selectable") data class Selectable(val value: Levels) : LaunchAccess
    @Serializable @SerialName("fixed") data class Fixed(val value: Policy) : LaunchAccess
}

@Serializable internal data class ProfileChoice(
    val key: ProfileKey,
    val label: String,
    val provider: AgentProvider? = null,
    val interfaces: List<String> = emptyList(),
    val accountScope: String? = null,
    val managedAccountScope: String? = null,
    val unavailable: Map<String, String> = emptyMap(),
    val placements: Map<String, List<String>> = emptyMap(),
    val extraDirectories: Map<String, ExtraDirectoryCapability> = emptyMap(),
    val access: Map<String, LaunchAccess> = emptyMap(),
) {
    val retainedAccountScope get() = managedAccountScope ?: accountScope
    fun launch(mode: LaunchMode) = LaunchChoice.Agent(key, mode, accountScope)
    val launches get() = if (provider == AgentProvider.Unsupported) emptyList() else
        LaunchMode.entries.filter { it.wire in interfaces && (it == LaunchMode.Native || provider != null) }.map(::launch)
    val managed get() = LaunchMode.Managed.wire in interfaces && provider != null && provider != AgentProvider.Unsupported
}

internal fun profileReadiness(reason: String): String = when (reason) {
    "enrollment_missing" -> "login enrollment missing"
    "enrollment_mismatch" -> "login enrollment differs"
    "executable_unavailable" -> "stock agy unavailable"
    "observer_conflict" -> "native status line conflicts"
    "observer_unavailable" -> "native observer unavailable"
    "worker_unavailable" -> "managed worker unavailable"
    "settings_missing" -> "managed settings missing"
    "settings_invalid" -> "managed settings invalid"
    "workspace_placement_unavailable" -> "Choose an existing folder."
    "workspace_untrusted" -> "workspace trust required"
    "account_unverified" -> "subscriber identity unverified"
    else -> "unavailable"
}
@Serializable internal data class CharacterSummary(val key: String, val displayName: String)
@Serializable internal data class MachineSummary(val handle: MachineHandle, val branchProtocol: Int = 0)

@Serializable internal data class PeerForeground(val provider: AgentProvider, val pid: Long, val startIdentity: String) {
    constructor(agent: AgentRuntime) : this(agent.provider, agent.pid, agent.startIdentity)
}

@Serializable internal data class AgentRuntime(
    val provider: AgentProvider,
    val pid: Long,
    val startIdentity: String,
    val sessionProtocol: String? = null,
    val paneId: String? = null,
    val profile: ProfileKey? = null,
    /** The host's configured label for [profile]; absent when unset or unconfigured. */
    val label: String? = null,
)

@Serializable internal enum class NameMode {
    @SerialName("automatic") Automatic,
    @SerialName("manual") Manual,
}

internal sealed interface SessionNaming {
    data object Automatic : SessionNaming
    data class Manual(val name: String) : SessionNaming
}

internal fun TmuxSession.naming(): SessionNaming = when (nameMode) {
    NameMode.Automatic -> SessionNaming.Automatic
    NameMode.Manual -> SessionNaming.Manual(tmuxName)
}

@Serializable internal enum class RemoteTransport { @SerialName("ssh") Ssh, @SerialName("mosh") Mosh }
@Serializable internal data class RemoteConnection(val transport: RemoteTransport, val id: String? = null)
@Serializable internal data class RemoteAgent(val provider: AgentProvider, val profile: ProfileKey? = null, val label: String? = null)
@Serializable internal data class TerminalContext(
    val cwd: String? = null,
    val agent: RemoteAgent? = null,
    val connection: RemoteConnection? = null,
)

@Serializable internal data class SessionLifetime(
    val machine: MachineHandle, val tmuxId: String = "", val identityToken: String = "", val conversationId: String? = null,
) {
    val address get() = conversationId ?: tmuxId
}

@Serializable internal data class RawPane(
    val paneId: String,
    val generation: String,
    val windowId: String,
    val windowIndex: Int,
    val paneIndex: Int,
    val cwd: String,
    val command: String,
) {
    val label: String get() = "$windowIndex:$paneIndex · $command · $cwd"

    fun sameBinding(other: RawPane): Boolean = paneId == other.paneId && generation == other.generation
}

@Serializable internal data class TerminalStatus(val source: String, val reason: String, val native: NativeStatus? = null)

@Serializable internal data class NativeStatus(
    val state: String,
    @Serializable(with = InstantSerializer::class) val observedAt: Instant,
    val conversationId: String? = null,
    val model: String? = null,
    val effort: String? = null,
    val contextUsedPercent: Double? = null,
    val toolConfirmationPending: Boolean? = null,
) {
    fun details() = listOfNotNull(
        "activity · ${state.replace('_', ' ')}",
        model?.let { "model · $it" }, effort?.let { "effort · $it" },
        contextUsedPercent?.let { "context · ${it.toBigDecimal().stripTrailingZeros().toPlainString()}% used" },
        conversationId?.let { "conversation · $it" },
    )
}

/** A direct terminal has a real tmux pane but no Skid-owned raw generation. */
internal sealed interface TerminalBinding {
    val paneId: String
    val header: String
    val otherHeader: String
    val value: String

    data class Owned(override val paneId: String, val generation: String) : TerminalBinding {
        override val header get() = "Skidbladnir-Pane-Generation"
        override val otherHeader get() = "Skidbladnir-Pane-Process"
        override val value get() = generation
    }

    data class Imported(override val paneId: String, val rootPidStart: String) : TerminalBinding {
        override val header get() = "Skidbladnir-Pane-Process"
        override val otherHeader get() = "Skidbladnir-Pane-Generation"
        override val value get() = rootPidStart
    }
}

@Serializable internal data class SessionOpen(
    val kind: String,
    val target: BranchTarget? = null,
    val paneId: String? = null,
    val generation: String? = null,
)

/** An [agent] is always the local foreground: the host never reports one beside a [connection]. */
@Serializable internal data class TmuxSession(
    val tmuxId: String = "",
    val activePaneId: String = "",
    val tmuxName: String,
    val nameMode: NameMode,
    val identityToken: String = "",
    val character: CharacterSummary,
    val objective: String? = null,
    val group: GroupLabel? = null,
    @SerialName("parent") private val reportedParent: SessionLifetime? = null,
    val parentUnresolved: Boolean = false,
    val parentRevision: String? = null,
    val previous: List<SessionLifetime> = emptyList(),
    val cwd: String? = null,
    val activeCommand: String? = null,
    val agent: AgentRuntime? = null,
    val status: StatusPresentation,
    val terminalStatus: TerminalStatus? = null,
    val connection: RemoteConnection? = null,
    val open: SessionOpen,
    val rawPanes: List<RawPane> = emptyList(),
    @kotlinx.serialization.Transient val recoverySlot: RecoverySlot? = null,
    @kotlinx.serialization.Transient val recoverySurface: RecoverySurface? = null,
    @kotlinx.serialization.Transient val recoveryReadiness: RecoveryReadiness? = null,
    @kotlinx.serialization.Transient val recoveryFamily: LifecycleCurrentFamily? = null,
    @kotlinx.serialization.Transient val lifecycleTargets: List<LifecycleLiveTarget> = emptyList(),
    val managedCloseUnqualified: Boolean = false,
) {
    val nativeStatus: NativeStatus? get() = terminalStatus?.native?.takeIf {
        terminalStatus.source == "native" && terminalStatus.reason == "recognized" && agent?.provider == AgentProvider.Antigravity
    }
    val parent: SessionLifetime? get() = reportedParent.takeUnless { parentUnresolved }
    val managedLiveTarget: LifecycleLiveTarget? get() = lifecycleTargets.singleOrNull {
        it.binding is LifecycleBinding.Managed && it.binding.conversation == conversationId
    }

    /** A managed agent renders its conversation; other panes stay terminals. */
    val managed: Boolean get() =
        open.kind == "managed" && open.target?.managed == true && tmuxId.isEmpty() && identityToken.isEmpty() && activePaneId.isEmpty() &&
            (managedLiveTarget != null || agent?.sessionProtocol == MANAGED_SESSION_PROTOCOL &&
                agent.provider != AgentProvider.Unsupported)
    val direct: Boolean get() = open.kind == "direct" && agent == null && connection == null && rawPanes.isEmpty() &&
        open.target?.let { !it.root.isNullOrBlank() && it == BranchTarget(tmuxId, identityToken, activePaneId, it.root) } == true && open.paneId == null && open.generation == null
    fun terminalBinding(pane: RawPane?): TerminalBinding? = when {
        pane != null && permitsPane(pane) -> TerminalBinding.Owned(pane.paneId, pane.generation)
        pane == null && direct -> TerminalBinding.Imported(activePaneId, requireNotNull(open.target?.root))
        else -> null
    }
    val terminalPane: RawPane? get() = if (open.kind == "terminal") rawPanes.singleOrNull {
        it.paneId == open.paneId && it.generation == open.generation && it.generation.isNotBlank()
    } else null
    /** Why the phone may only observe this row; null when its [open] descriptor is usable here. */
    val openNotice: String? get() = when {
        agent?.provider == AgentProvider.Unsupported -> "unsupported session"
        open.kind == "managed" -> if (managed) null else "Update Skid on the execution host to open this conversation."
        open.kind == "direct" -> if (direct) null else "Selected terminal changed."
        open.kind == "terminal" -> if (terminalPane == null) "selected pane unavailable" else null
        open.kind == "choosePane" -> null
        // Without an owned pane the host grants no input or close authority, agent or not.
        open.kind == "external" -> "observing only"
        else -> "unsupported session"
    }
    fun permitsPane(pane: RawPane): Boolean = openNotice == null && when (open.kind) {
        "terminal" -> terminalPane?.sameBinding(pane) == true
        else -> rawPanes.any(pane::sameBinding)
    }

    val isTopLevel: Boolean get() = !parentUnresolved && parent == null

    val conversationId get() = open.target?.takeIf { it.managed }?.conversationId
    fun lifetime(machine: MachineHandle) = SessionLifetime(machine, tmuxId, identityToken, conversationId)

    /** tmux reuses session ids, so one lifetime is the id plus the gateway's identity token. */
    fun sameLifetime(other: TmuxSession): Boolean =
        conversationId == other.conversationId && tmuxId == other.tmuxId && identityToken == other.identityToken
}

/** The host's presentation for one observation, before the phone's ready and stale overlays. */
@Serializable internal data class StatusPresentation(
    val sign: SessionSign,
    val workContinues: Boolean,
    val label: String,
    val detail: String? = null,
    val evidence: String? = null,
)

internal data class SessionTarget(val machineHandle: MachineHandle, val session: TmuxSession) {
    val lifetime: SessionLifetime get() = session.lifetime(machineHandle)

    fun lifecycleTarget(rawPane: RawPane? = session.terminalPane): LifecycleLiveTarget? {
        if (rawPane == null) session.managedLiveTarget?.let { return it.takeIf { it.address.host == machineHandle } }
        val pane = session.terminalBinding(rawPane) ?: return null
        return session.lifecycleTargets.singleOrNull { it.address.host == machineHandle && it.matches(session, pane) }
    }

    fun sameLifetime(other: SessionTarget): Boolean =
        machineHandle == other.machineHandle && session.sameLifetime(other.session)
}

@Serializable internal data class SessionsResponse(
    val machine: MachineSummary,
    @Serializable(with = InstantSerializer::class) val observedAt: Instant,
    val recovery: WorkspaceRecovery?,
    val profiles: List<ProfileChoice>,
    val sessions: List<TmuxSession>,
    @kotlinx.serialization.Transient val lifecycleRevision: LifecycleCurrentRevision? = null,
    @kotlinx.serialization.Transient val lifecycleAuthority: LifecycleAuthority? = null,
    @kotlinx.serialization.Transient val pendingRecovery: List<LifecycleCurrentRow> = emptyList(),
) {
    val sessionsByTmuxId by lazy { sessions.sortedWith(compareBy<TmuxSession> { it.conversationId != null }
        .thenBy { it.tmuxId.removePrefix("$").toBigIntegerOrNull() }.thenBy { it.conversationId }) }
}

@Serializable internal enum class WorkspaceRecoveryState {
    @SerialName("tracking") Tracking,
    @SerialName("recovered") Recovered,
    @SerialName("delayed") Delayed,
    @SerialName("broken") Broken,
}

/** The host's recovery copy without the machine label and the save time, which the phone renders in its own zone. */
@Serializable internal data class RecoveryNotice(val summary: String, val action: String? = null)

/** [notice] is absent exactly while the host is tracking. */
@Serializable internal data class WorkspaceRecovery(
    val state: WorkspaceRecoveryState,
    @Serializable(with = InstantSerializer::class) val savedAt: Instant? = null,
    val notice: RecoveryNotice? = null,
)

private val profileKey = Regex("[a-z][a-z0-9_-]{0,31}")
private val tmuxSessionId = Regex("\\$[0-9]+")
private val tmuxPaneId = Regex("%[0-9]+")

private fun TmuxSession.validInventoryAddress(): Boolean {
    val target = open.target
    val terminal = tmuxSessionId.matches(tmuxId) && identityToken.isNotEmpty() && tmuxPaneId.matches(activePaneId)
    val detached = target?.managed == true && tmuxId.isEmpty() && identityToken.isEmpty() && activePaneId.isEmpty()
    if (!terminal && !detached) return false
    val samePane = target != null && target == BranchTarget(tmuxId, identityToken, activePaneId, target.root)
    val noPane = open.paneId == null && open.generation == null
    return when (open.kind) {
        "managed" -> noPane && (detached || samePane && target?.root == null)
        "direct" -> noPane && samePane && !target?.root.isNullOrBlank() && rawPanes.isEmpty() && connection == null
        "terminal" -> target == null && terminalPane?.let { pane ->
            tmuxPaneId.matches(pane.paneId) && runCatching { UUID.fromString(pane.generation).toString() }.getOrNull() == pane.generation
        } == true
        "choosePane" -> noPane && target == null && rawPanes.size >= 2
        "external" -> noPane && target == null
        "" -> false
        else -> target == null || target == BranchTarget() || detached || samePane
    }
}

internal fun decodeSessionsResponse(encoded: String): SessionsResponse {
    val inventory = productJson.decodeFromString<SessionsResponse>(encoded)
    val keys = HashSet<ProfileKey>(inventory.profiles.size)
    require(inventory.profiles.all { profileKey.matches(it.key.encoded) && it.label.isNotBlank() && keys.add(it.key) }) { "invalid profile identity" }
    val ids = HashSet<String>(inventory.sessions.size)
    require(inventory.sessions.all { it.validInventoryAddress() && ids.add(it.conversationId ?: it.tmuxId) }) { "invalid session address" }
    return inventory
}

internal object InstantSerializer : KSerializer<Instant> {
    override val descriptor = PrimitiveSerialDescriptor("dev.niels.skidbladnir.Instant", PrimitiveKind.STRING)
    override fun deserialize(decoder: Decoder): Instant = try {
        Instant.parse(decoder.decodeString())
    } catch (_: DateTimeException) {
        throw SerializationException("instant is not ISO-8601")
    }
    override fun serialize(encoder: Encoder, value: Instant) = encoder.encodeString(value.toString())
}
