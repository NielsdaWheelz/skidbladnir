package dev.niels.skidbladnir

import java.util.UUID
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json

internal const val BRANCH_PROTOCOL = 3
// Clearing encodes the desired parent as null. The host rejects an omitted field.
private val branchJson = Json(productJson) { explicitNulls = true }

@Serializable internal data class Relationship(val parent: SessionLifetime?, val revision: String)
@Serializable internal data class Registration(val child: SessionLifetime, val revision: String)
@Serializable private data class ParentEdit(
    val id: String, val child: SessionLifetime, val expected: Relationship, val parent: SessionLifetime?,
)
@Serializable private data class EditReceipt(val disposition: String, val edit: ParentEdit? = null)
@Serializable internal data class BranchTarget(
    val tmuxId: String = "", val identityToken: String = "", val paneId: String = "",
    val root: String? = null, val conversationId: String? = null,
) {
    val managed get() = conversationId != null && runCatching { UUID.fromString(conversationId).toString() }.getOrNull() == conversationId &&
        tmuxId.isEmpty() && identityToken.isEmpty() && paneId.isEmpty() && root == null
    fun lifetime(machine: MachineHandle) = SessionLifetime(machine, tmuxId, identityToken, conversationId)
}
@Serializable internal data class BranchNode(
    val target: BranchTarget, val name: String,
    val relationship: Relationship, val children: List<Registration>,
    val pending: Boolean, val previous: List<SessionLifetime> = emptyList(), val birthAdmission: String? = null,
)
@Serializable private data class BranchRequest(
    val action: String, val identityToken: String,
    val machine: MachineHandle? = null, val id: String? = null, val registration: Registration? = null,
    val closeId: String? = null, val mode: String? = null, val expected: BranchNode? = null,
    val edit: ParentEdit? = null, @kotlinx.serialization.Required val protocol: Int = BRANCH_PROTOCOL,
)
private fun operationId() = UUID.randomUUID().toString().replace("-", "")
private class BranchFailure(val failure: GatewayFailure) : Exception(gatewayFailureMessage(failure))
private fun refuse(message: String): Nothing =
    throw BranchFailure(GatewayFailure.Api(ApiErrorCode.InvalidRequest, message, MutationDispatch.NotSent))
private fun <T> GatewayResult<T>.requireSuccess(): T = when (this) {
    is GatewayResult.Success -> value
    is GatewayResult.Failure -> throw BranchFailure(failure)
}

/** Each request goes directly to its owning machine. A plan holds exact observations through confirmation. */
internal class Branches(private val credentialFor: (MachineHandle) -> MachineCredential?) {
    private fun credential(machine: MachineHandle): MachineCredential =
        credentialFor(machine)?.takeIf { it.machine.origin != null } ?: refuse("branch machine unavailable: ${machine.encoded}")

    private suspend inline fun <T> request(
        ref: SessionLifetime, body: BranchRequest, status: Int, crossinline decode: (String) -> T,
    ): T = GatewayClient.call(credential(ref.machine), "POST", listOf("v1", "sessions", ref.address, "branch"),
        branchJson.encodeToString(body), status, { decode(it) }).requireSuccess()

    private suspend fun change(ref: SessionLifetime, body: BranchRequest) =
        request(ref, body, 204) { Unit }

    private suspend fun checkWriter(machine: MachineHandle, subject: SessionLifetime? = null): SessionsResponse {
        val host = credential(machine)
        val inventory = GatewayClient.listSessions(host).requireSuccess()
        val advertised = inventory.machine
        if (advertised.handle != machine) refuse("the machine identity changed.")
        if (advertised.branchProtocol != BRANCH_PROTOCOL) throw BranchFailure(GatewayFailure.Api(
            ApiErrorCode.BranchProtocolMismatch, "${host.machine.label.text} needs an upgrade for session branches.", MutationDispatch.NotSent))
        if (subject != null && inventory.sessions.any { it.lifetime(machine) == subject && it.parentUnresolved }) refuse("parent relationship unresolved.")
        return inventory
    }

    // A restore can move bookkeeping to a replacement. A refused write plus a proven mapping
    // permits the same settlement there. Terminal effects and set-parent stay on their reviewed lifetime.
    private suspend fun <T> settle(ref: SessionLifetime, write: suspend (SessionLifetime) -> T): T {
        try { return write(ref) } catch (lost: BranchFailure) {
            val api = lost.failure as? GatewayFailure.Api
            if (api?.code != ApiErrorCode.BranchChanged || !gatewayRefusedBeforeDispatch(api)) throw lost
            val replacement = inspect(ref).resolve(ref)
            if (replacement == ref) throw lost
            return write(replacement)
        }
    }

    suspend fun clearParent(target: SessionTarget): GatewayResult<String?> {
        val ref = target.lifetime
        return try {
            if (target.session.parentUnresolved) refuse("parent relationship unresolved.")
            val parent = target.session.parent ?: return GatewayResult.Success(null)
            checkWriter(ref.machine, ref)
            val revision = target.session.parentRevision ?: refuse("parent revision unavailable. refresh before making this session top-level.")
            val edit = ParentEdit(operationId(), ref, Relationship(parent, revision), null)
            suspend fun decide(at: SessionLifetime, action: String): EditReceipt =
                request(at, BranchRequest(action, at.identityToken, edit = edit), 200) { branchJson.decodeFromString(it) }
            val receipt = try {
                decide(ref, "set-parent")
            } catch (lost: BranchFailure) {
                if (gatewayRefusedBeforeDispatch(lost.failure)) throw lost
                // Fence a delayed set under the same edit id. A restored child settles the original tuple.
                try {
                    settle(ref) { decide(it, "abort-edit") }
                } catch (_: BranchFailure) {
                    try {
                        request(ref, BranchRequest("edit-status", ref.identityToken, id = edit.id), 200) {
                            branchJson.decodeFromString<EditReceipt>(it)
                        }
                    } catch (_: BranchFailure) { null }
                }
            }
            if (receipt?.edit == edit && receipt.disposition == "aborted") refuse("parent change aborted.")
            if (receipt?.edit != edit || receipt.disposition != "committed") {
                throw BranchFailure(GatewayFailure.Api(ApiErrorCode.InvalidRequest, "parent change unconfirmed.", MutationDispatch.Unknown))
            }
            val warning = try {
                val node = inspect(ref)
                unlinkFromParent(parent, node.resolve(ref), node.previous, revision)
                null
            } catch (_: BranchFailure) { "parent changed · former parent cleanup pending" }
            GatewayResult.Success(warning)
        } catch (lost: BranchFailure) { GatewayResult.Failure(lost.failure) }
    }

    private suspend fun inspect(ref: SessionLifetime): BranchNode =
        request(ref, BranchRequest("inspect", ref.identityToken), 200) { branchJson.decodeFromString<BranchNode>(it) }

    private fun BranchNode.resolve(ref: SessionLifetime): SessionLifetime {
        val current = target.lifetime(ref.machine)
        if (ref != current && ref !in previous) refuse("session identity unresolved. review the branch again.")
        return current
    }

    private suspend fun unlinkFromParent(parent: SessionLifetime, child: SessionLifetime, previous: List<SessionLifetime>, revision: String) {
        checkWriter(parent.machine)
        val node = try { inspect(parent) } catch (lost: BranchFailure) {
            if ((lost.failure as? GatewayFailure.Api)?.code == ApiErrorCode.SessionNotFound) return
            throw lost
        }
        val current = node.resolve(parent)
        val childLifetimes = setOf(child) + previous
        val listed = node.children.filter { it.revision == revision && it.child in childLifetimes }
        // A pending completion may still register the generation under a pre-restore lifetime.
        val retiring = if (listed.isEmpty() && node.pending) {
            childLifetimes.map { Registration(it, revision) }
        } else listed
        for (edge in retiring) {
            change(current, BranchRequest("unlink", current.identityToken, registration = edge))
        }
    }
}
