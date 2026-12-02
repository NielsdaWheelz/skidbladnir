package dev.niels.skidbladnir

import kotlinx.serialization.Serializable

@Serializable
internal data class ForgeWorktreesRequest(val profile: String, val account: String, val cwd: String, val after: String)

@Serializable
internal data class ForgeWorktreePage(
    val account: String,
    val cwd: String,
    val worktrees: List<ForgeWorktree>,
    val next: String = "",
)

@Serializable
internal data class ForgeWorktree(
    val root: String,
    val head: String,
    val state: String,
    val owner: RetainedConversation? = null,
    val registration: String? = null,
) {
    fun removal(scope: ForgeConversationScope, source: String?): ForgeWorktreeRemoval? {
        if (state == "unavailable" || registration.isNullOrBlank() || source == null || !matches(scope)) return null
        return ForgeWorktreeRemoval(scope.profile.encoded, scope.account, source, root, head, registration,
            owner?.conversation?.thread, confirm = true)
    }

    fun matches(scope: ForgeConversationScope): Boolean {
        if (!root.startsWith('/') || WorkingDirectoryPath.parse(root) == null ||
            head.length !in setOf(40, 64) || head.any { it !in '0'..'9' && it !in 'a'..'f' }) return false
        return when (state) {
            "unowned", "unavailable" -> owner == null
            "resumable", "archived" -> owner != null && scope.accepts(owner) && owner.archived == (state == "archived")
            else -> false
        }
    }
}

internal fun ForgeState.selectWorktreeDirectory(request: ForgeConversationRequest, row: ForgeWorktree): ForgeState {
    val picker = surface as? ForgeSurface.Conversations ?: return this
    val page = (picker.result as? GatewayResult.Success)?.value ?: return this
    if (picker.request !== request || !request.worktrees || row.state == "unavailable" || row !in page.worktrees.orEmpty()) return this
    return copy(form = form.copy(cwd = row.root, retained = null, newWorktree = false, scratch = false),
        workspaceTrust = null, failure = ForgeFailure.None, surface = ForgeSurface.Form)
}

@Serializable
internal data class ForgeWorktreeRemoval(
    val profile: String,
    val account: String,
    val cwd: String,
    val root: String,
    val head: String,
    val registration: String,
    val ownerThread: String? = null,
    val confirm: Boolean,
    val confirmHoldersOf: String? = null,
) {
    fun withLiveConfirmation(request: ForgeConversationRequest, recent: ForgeWorktreeRemovalAttempt?): ForgeWorktreeRemoval {
        if (recent == null || recent.scope != request.scope || recent.input.copy(confirmHoldersOf = null) != this ||
            recent.receipt?.offeredHolders.isNullOrEmpty()) return this
        return copy(confirmHoldersOf = recent.id)
    }
}

@Serializable
internal data class ForgeWorktreeRemovalReceipt(
    val actionId: String,
    val state: String,
    val reason: String? = null,
    val holder: ForgeWorktreeHolder? = null,
    val holders: List<ForgeWorktreeHolder> = emptyList(),
) {
    val offeredHolders: List<ForgeWorktreeHolder> get() = holders.takeIf {
        state == "refused" && (reason == "checkout_in_use" || reason == "holders_changed") &&
            it.distinctBy(ForgeWorktreeHolder::paneId).size == it.size && it.all(ForgeWorktreeHolder::isExact)
    }.orEmpty()
}

@Serializable
internal data class ForgeWorktreeHolder(val tmuxId: String, val paneId: String, val identityToken: String? = null) {
    fun isExact(): Boolean = tmuxId.matches(Regex("[$][0-9]+")) && paneId.matches(Regex("%[0-9]+")) && !identityToken.isNullOrBlank()
}

internal data class ForgeWorktreeRemovalAttempt(
    val id: String,
    val request: ForgeConversationRequest,
    val input: ForgeWorktreeRemoval,
    val running: Boolean = true,
    val observing: Boolean = false,
    val receipt: ForgeWorktreeRemovalReceipt? = null,
) {
    val scope get() = request.scope
}
