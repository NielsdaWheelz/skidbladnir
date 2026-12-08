package dev.niels.skidbladnir

import java.util.UUID
import kotlinx.serialization.Serializable

@Serializable internal data class PassageFork(
    val id: String,
    val profile: String,
    val cwd: String,
    val conversation: ReviewConversation,
    val restoreArchive: Boolean = false,
    val workspaceTrust: WorkspaceTrustDecision? = null,
    val opening: Boolean = false,
    val operation: LifecycleOperationKey? = null,
    val enrollment: String? = null,
    val launchDirectory: String? = null,
    val predecessor: Boolean = true,
) {
    fun expectedConversation() = conversation.takeIf { it.thread.isNotEmpty() }
    fun workspaceSelection(machine: MachineHandle) = WorkspaceTrustSelection(machine, profile, conversation.account, cwd, id)

    suspend fun claim(api: ReviewGateway, machine: MachineHandle, pin: (PassageFork) -> Unit): LifecycleLiveTarget {
        val authority = api.lifecycleAuthority(machine)
        val credential = api.paired(machine)
        if (operation != null && enrollment != authority.enrollment) throw ReviewCallFailure(null, "Fork host enrollment changed · select the conversation again")
        if (operation == null && predecessor) {
            val digest = sha256(("skid workflow predecessor lifecycle namespace\u0000" + machine.encoded).encodeToByteArray())
            val namespace = listOf(digest.substring(0, 8), digest.substring(8, 12), digest.substring(12, 16),
                digest.substring(16, 20), digest.substring(20, 32)).joinToString("-")
            val historical = LifecycleOperationKey(namespace, id)
            when (val result = GatewayClient.passageForkLaunch(credential, authority, this, historical, null, observe = true, retryUnobserved = false)) {
                is GatewayResult.Success -> return result.value
                is GatewayResult.Failure -> {
                    val failure = result.failure as? GatewayFailure.Api
                    if (failure?.wireCode == "OperationUnobserved" && failure.httpStatus == 404) {
                        throw ReviewCallFailure(null, "Older fork has no verified launch receipt · select it from saved conversations")
                    }
                    throw result.failure.reviewCallFailure()
                }
            }
        }
        val key = operation ?: LifecycleOperationKey(authority.storeIncarnation, id)
        if (key.id != id) throw ReviewCallFailure(null, "Fork launch key changed")
        val recoveringOldScope = key.storeIncarnation != authority.storeIncarnation
        val directory = when {
            recoveringOldScope -> null
            operation != null -> launchDirectory
            conversation.provider != "Claude" -> cwd
            else -> {
                val proof = workspaceTrust
                if (proof?.phase != WorkspaceTrustPhase.Ready || proof.selection != workspaceSelection(machine)) {
                    throw ReviewCallFailure(null, "Check workspace trust before opening this conversation.")
                }
                proof.target.cwd
            }
        }
        if (operation == null) {
            api.requireManagedSession(machine)
            pin(copy(opening = true, operation = key, enrollment = authority.enrollment, launchDirectory = directory, predecessor = false))
        }
        return when (val result = GatewayClient.passageForkLaunch(credential, authority, this, key, directory,
            observe = operation != null, retryUnobserved = !recoveringOldScope)) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> throw result.failure.reviewCallFailure()
        }
    }

    companion object {
        fun from(control: WorkControl, receipt: ReviewReceipt, cwd: String): PassageFork? {
            val provider = when (control.offer.operation) {
                "thread.fork", "thread.side", "thread.change_cwd", "thread.archive" -> "Codex"
                "fork_conversation" -> "Claude"
                else -> return null
            }
            val source = control.target
            val thread = source.word("thread")
            val account = source.word("account") ?: return null
            val profile = source.word("profile")?.takeIf(String::isNotBlank) ?: return null
            val native = receipt.nativeId ?: return null
            if (receipt.state != "applied" || thread == null || control.offer.target != thread ||
                provider != source.objectAt("foreground")?.word("provider") ||
                account.length != 64 || account.any { it !in "0123456789abcdef" }) return null
            if (control.offer.operation == "thread.archive") {
                if (!native.startsWith("codex-rpc/") || !isUuid(thread)) return null
                return PassageFork(UUID.randomUUID().toString(), profile, cwd, ReviewConversation(provider, account, thread), restoreArchive = true, predecessor = false)
            }
            val destination = if (control.offer.operation == "thread.change_cwd") {
                control.arguments?.word("cwd")?.takeIf { it.startsWith("/") } ?: return null
            } else cwd
            val child = if (control.offer.operation == "thread.change_cwd" && native == "codex-cwd/new") {
                ""
            } else native.takeIf { it != thread && isUuid(it) } ?: return null
            return PassageFork(control.id, profile, destination, ReviewConversation(provider, account, child), predecessor = false)
        }

        private fun isUuid(value: String): Boolean =
            runCatching { UUID.fromString(value).toString() }.getOrNull() == value
    }
}
