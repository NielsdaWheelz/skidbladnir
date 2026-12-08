package dev.niels.skidbladnir

import java.util.UUID
import kotlinx.serialization.Serializable

@Serializable internal data class BranchTarget(
    val tmuxId: String = "", val identityToken: String = "", val paneId: String = "",
    val root: String? = null, val conversationId: String? = null,
) {
    val managed get() = conversationId != null && runCatching { UUID.fromString(conversationId).toString() }.getOrNull() == conversationId &&
        tmuxId.isEmpty() && identityToken.isEmpty() && paneId.isEmpty() && root == null
    fun lifetime(machine: MachineHandle) = SessionLifetime(machine, tmuxId, identityToken, conversationId)
}
