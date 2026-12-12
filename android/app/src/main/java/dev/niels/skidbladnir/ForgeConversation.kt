package dev.niels.skidbladnir

import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeParseException
import java.util.UUID
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
internal data class RetainedConversation(
    val conversation: ReviewConversation,
    val cwd: String,
    val archived: Boolean,
    val updatedAt: String,
    val name: String? = null,
    val project: String? = null,
    val tag: String? = null,
    val pinned: Boolean? = null,
    val read: Boolean? = null,
    val pinOperation: String? = null,
    val readRevision: String? = null,
    val archivedDeleteRoot: String? = null,
    val lifecycle: ConversationVisibility? = null,
    val nativePrior: LifecycleOperationKey? = null,
) {
    val title get() = label(name) ?: "Unnamed conversation"

    val detail get() = listOfNotNull(
        if (archived) "Archived" else lifecycle?.label ?: "Retained",
        if (nativePrior != null) "native terminal" else null,
        threadDiscriminator,
        if (pinned == true) "Pinned" else null,
        if (read == false) "Unread" else null,
        updatedDate(),
        label(project),
        label(tag),
    ).joinToString(" · ")

    val selectionLabel get() = "$title · $threadDiscriminator"

    private val threadDiscriminator get() = reviewDigest(conversation.thread).take(8)

    private fun label(value: String?): String? = value?.takeIf {
        it.isNotBlank() && !it.hasDisplayUnsafeCodePoint() && '/' !in it && '\\' !in it &&
            conversation.account !in it
    }?.take(96)

    private fun updatedDate(): String? = try {
        DateTimeFormatter.ISO_LOCAL_DATE.withZone(ZoneId.systemDefault()).format(Instant.parse(updatedAt))
    } catch (_: DateTimeParseException) {
        null
    }
}

@Serializable
internal data class ConversationMove(val thread: String, val neighbor: String, val visible: List<String>)

@Serializable
internal data class OrderAssignment(val thread: String, val key: String, val previous: String)

@Serializable
internal enum class CatalogPartialReason(val notice: String) {
    @SerialName("writer_state_unknown") WriterStateUnknown("Some chats were omitted because their writer status could not be verified."),
    @SerialName("thread_metadata_unresolved") MetadataUnresolved("Some chats were omitted because their metadata could not be verified."),
    @SerialName("catalog_read_incomplete") ReadIncomplete("The catalog read was incomplete."),
}

@Serializable
internal data class RetainedConversations(
    val conversations: List<RetainedConversation>,
    val partialReasons: List<CatalogPartialReason>,
    val truncated: Boolean = false,
    val nextCursor: String? = null,
    val orderPlan: List<OrderAssignment> = emptyList(),
    @kotlinx.serialization.Transient val worktrees: List<ForgeWorktree>? = null,
    @kotlinx.serialization.Transient val worktreeSource: String? = null,
) {
    val canReorder get() = !truncated && partialReasons.isEmpty()

    init {
        require(conversations.size <= 60 && partialReasons.size <= CatalogPartialReason.entries.size &&
            partialReasons.distinct().size == partialReasons.size && (orderPlan.isEmpty() || canReorder))
    }
}

@Serializable
internal data class SavedConversationAction(
    val profile: String,
    val cwd: String,
    val conversation: ReviewConversation,
    val operation: String,
    val revision: String? = null,
    val confirm: Boolean = false,
    val archivedDeleteRoot: String? = null,
)

@Serializable
internal data class SavedConversationReceipt(val actionId: String, val state: String, val nativeId: String? = null, val conversation: ReviewConversation? = null)

internal data class PendingSavedConversationAction(val id: String, val action: SavedConversationAction, val running: Boolean)
internal data class ForgeConversationScope(
    val machine: MachineHandle,
    val profile: ProfileKey,
    val provider: AgentProvider,
    val account: String,
    val mode: LaunchMode,
    val nativeAvailable: Boolean,
) {
    fun accepts(row: RetainedConversation): Boolean =
        row.conversation.provider == provider.name && row.conversation.account == account &&
            row.conversation.thread.isNotBlank() && row.cwd.startsWith('/') &&
            WorkingDirectoryPath.parse(row.cwd) != null &&
            (row.nativePrior == null || provider == AgentProvider.Antigravity) &&
            (!row.archived || provider == AgentProvider.Codex || row.lifecycle?.state == "archived") &&
            (row.archivedDeleteRoot?.let { root ->
                row.archived && provider == AgentProvider.Codex &&
                    runCatching { UUID.fromString(root).toString() }.getOrNull() == root
            } ?: true)

    fun canReopen(row: RetainedConversation): Boolean = accepts(row) &&
        if (row.nativePrior == null) mode == LaunchMode.Managed else nativeAvailable && !row.archived
}

internal fun ForgeForm.conversationScope(machine: MachineState?, allowCached: Boolean = false): ForgeConversationScope? {
    val launch = launch as? LaunchChoice.Agent ?: return null
    if (launch.enrollmentScope == null) return null
    val handle = machineHandle ?: return null
    if (machine?.machine?.handle != handle || !machine.canMutate && !(allowCached && machine.access == MachineAccess.Ready && machine.inventory is InventoryState.Stale && machine.inventory.cause == GatewayFailure.Transport)) return null
    val profile = machine.inventory.lastSnapshot()?.profiles?.singleOrNull { it.key == launch.profile } ?: return null
    val provider = profile.provider ?: return null
    if (launch !in profile.launches || launch.mode == LaunchMode.Native && provider != AgentProvider.Antigravity) return null
    return ForgeConversationScope(handle, profile.key, provider, profile.retainedAccountScope ?: return null,
        launch.mode, profile.launch(LaunchMode.Native) in profile.launches)
}

internal fun ForgeForm.conversationDirectoryFilter(): String? = WorkingDirectoryPath.parse(cwd)?.encoded

/** Every list attempt owns its reply and the row clicks it produces. */
internal class ForgeConversationRequest(
    val scope: ForgeConversationScope,
    val cwd: String?,
    val query: String,
    val pickerLease: Any = Any(),
    val worktrees: Boolean = false,
    val shelf: String = "active",
)

internal fun ForgeState.completeConversations(
    request: ForgeConversationRequest,
    result: GatewayResult<RetainedConversations>,
): ForgeState {
    val picker = surface as? ForgeSurface.Conversations ?: return this
    if (picker.request !== request || picker.result != null) return this
    val scoped = when (result) {
        is GatewayResult.Success -> result.value.let { page ->
            if (request.worktrees != (page.worktrees != null) ||
                page.worktrees.orEmpty().any { !it.matches(request.scope) } ||
                page.conversations.any { !request.scope.accepts(it) } ||
                page.conversations.distinctBy(RetainedConversation::conversation).size != page.conversations.size) {
                GatewayResult.Failure(gatewayApiFailure("CatalogScopeChanged", "The conversation catalog scope changed."))
            } else GatewayResult.Success(page)
        }
        is GatewayResult.Failure -> result
    }
    return copy(surface = picker.copy(result = scoped))
}

internal fun ForgeState.selectConversation(request: ForgeConversationRequest, row: RetainedConversation): ForgeState {
    val picker = surface as? ForgeSurface.Conversations ?: return this
    val page = (picker.result as? GatewayResult.Success)?.value ?: return this
    val offered = if (request.worktrees) page.worktrees.orEmpty().any { it.state == "resumable" && it.owner == row }
        else row in page.conversations
    if (picker.request !== request || !offered || !request.scope.canReopen(row)) return this
    return copy(
        form = if (row.nativePrior != null) form.copy(retained = row)
            else form.copy(retained = row, newWorktree = false, scratch = false, scopedDefaults = null, options = null),
        workspaceTrust = workspaceTrust.takeIf { row.nativePrior == null && row == form.retained },
        failure = ForgeFailure.None,
        surface = ForgeSurface.Form,
    )
}
