package dev.niels.skidbladnir

import java.util.UUID
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable internal data class PassageFork(
    val id: String,
    val profile: String,
    val cwd: String,
    val conversation: ReviewConversation,
    val restoreArchive: Boolean = false,
    val workspaceTrust: WorkspaceTrustDecision? = null,
    val opening: Boolean = false,
) {
    fun expectedConversation() = conversation.takeIf { it.thread.isNotEmpty() }
    fun workspaceSelection(machine: MachineHandle) = WorkspaceTrustSelection(machine, profile, conversation.account, cwd, id)

    suspend fun claim(api: ReviewGateway, machine: MachineHandle, beforePut: () -> Unit): PaneRef {
        val path = listOf("agent-sessions", id)
        val launch = if (opening) {
            api.read<ForkLaunch>(machine, "GET", path)
        } else {
            val claude = conversation.provider == "Claude"
            val directory = if (claude) {
                val proof = workspaceTrust
                if (proof?.phase != WorkspaceTrustPhase.Ready || proof.selection != workspaceSelection(machine)) {
                    throw ReviewCallFailure(null, "Check workspace trust before opening this conversation.")
                }
                proof.target.cwd
            } else cwd
            api.requireManagedSession(machine)
            if (claude) beforePut()
            val submitted = api.read<ForkLaunch>(machine, "PUT", path, buildJsonObject {
                put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
                put("profile", profile)
                put("cwd", directory)
                put("expectedAccount", conversation.account)
                expectedConversation()?.let { put("conversation", productJson.encodeToJsonElement(ReviewConversation.serializer(), it)) }
                if (restoreArchive) put("restoreArchive", true)
            })
            if (submitted.launchId == id && submitted.state in setOf("unknown", "claimed")) {
                api.read<ForkLaunch>(machine, "GET", path)
            } else submitted
        }
        val target = launch.target
        if (launch.launchId != id) throw ReviewCallFailure(null, "Fork launch identity changed")
        if (launch.state in setOf("unknown", "claimed")) throw ReviewCallFailure(null, "Fork launch pending · open again to check")
        if (launch.state !in setOf("created", "reattached") || target == null) {
            throw ReviewCallFailure(null, launch.reason ?: "Fork launch pending · open again to check")
        }
        return PaneRef(SessionLifetime(machine, target.tmuxId, target.identityToken), target.paneId)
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
                return PassageFork(UUID.randomUUID().toString(), profile, cwd, ReviewConversation(provider, account, thread), true)
            }
            val destination = if (control.offer.operation == "thread.change_cwd") {
                control.arguments?.word("cwd")?.takeIf { it.startsWith("/") } ?: return null
            } else cwd
            val child = if (control.offer.operation == "thread.change_cwd" && native == "codex-cwd/new") {
                ""
            } else native.takeIf { it != thread && isUuid(it) } ?: return null
            return PassageFork(control.id, profile, destination, ReviewConversation(provider, account, child))
        }

        private fun isUuid(value: String): Boolean =
            runCatching { UUID.fromString(value).toString() }.getOrNull() == value
    }
}

@Serializable private data class ForkLaunch(
    val launchId: String, val state: String, val target: ForkTarget? = null, val reason: String? = null,
)

@Serializable private data class ForkTarget(val tmuxId: String, val identityToken: String, val paneId: String)
