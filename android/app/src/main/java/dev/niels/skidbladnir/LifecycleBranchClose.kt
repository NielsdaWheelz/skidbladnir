package dev.niels.skidbladnir

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable internal data class LifecycleCloseAttempt(
    val root: LifecycleLiveAddress,
    val plan: LifecycleOperationKey,
    val id: String,
    val digest: String,
)

@Serializable private data class LifecycleCloseDecision(
    val historical: Boolean = false,
    val attempt: LifecycleCloseAttempt,
    val plan: LifecycleClosePlan,
    val decision: String,
)

/** Resume the authority recorded by the root. Members never act on a local decision. */
internal suspend fun GatewayClient.advanceLifecycleBranch(
    selection: LifecycleCloseSelection,
    key: LifecycleOperationKey,
    plan: LifecycleClosePlan,
    observed: LifecycleCloseReceipt,
    credentials: (MachineHandle) -> MachineCredential?,
): GatewayResult<LifecycleCloseReceipt> {
    fun unresolved() = GatewayResult.Failure(gatewayApiFailure("CloseUnresolved",
        "Branch close unconfirmed · check $key", MutationDispatch.Unknown))

    val attempt = observed.attempt ?: return unresolved()
    if (attempt.root != selection.target.address || attempt.plan != LifecycleOperationKey(selection.incarnation, plan.id) ||
        attempt.id != key.id || key.storeIncarnation != selection.incarnation || attempt.digest != plan.digest ||
        plan.members.firstOrNull()?.target != selection.target
    ) return unresolved()

    val root = credentials(attempt.root.host)?.takeIf { it.machine.handle == attempt.root.host } ?: return unresolved()
    val planPath = listOf("v2", "plans", attempt.plan.toString())
    val attemptJSON = productJson.encodeToString(LifecycleCloseAttempt.serializer(), attempt)
    fun decisionFrom(raw: String): LifecycleCloseDecision = productJson.decodeFromString<LifecycleCloseDecision>(raw).also {
        require(it.attempt == attempt && it.plan == plan)
    }

    suspend fun decision(): LifecycleCloseDecision? {
        val response = call(root, "GET", planPath, null, 200, ::decisionFrom,
            query = mapOf("query" to fleetBase64(attemptJSON.encodeToByteArray())), maximumResponseBytes = 1 shl 20)
        return (response as? GatewayResult.Success)?.value
    }

    suspend fun participant(member: LifecycleCloseMember, action: String): LifecycleCloseMemberReceipt? {
        val host = member.target.address.host
        val credential = credentials(host)?.takeIf { it.machine.handle == host } ?: return null
        val selected = LifecycleParticipant(attempt, member.target.address.instance, member.incarnation)
        val path = planPath + listOf("participants", selected.instance)
        val encoded = productJson.encodeToString(LifecycleParticipant.serializer(), selected)
        fun decode(raw: String) = productJson.decodeFromString<LifecycleCloseMemberReceipt>(raw).also {
            require(!it.historical && it.participant == selected)
        }
        val command = buildJsonObject {
            put("participant", productJson.encodeToJsonElement(LifecycleParticipant.serializer(), selected))
            put("action", action)
        }.toString()
        val response = call(credential, "PUT", path, command, 200, ::decode, AGENT_CALL_TIMEOUT_MILLIS)
        if (response is GatewayResult.Success) return response.value
        if (response !is GatewayResult.Failure || gatewayRefusedBeforeDispatch(response.failure)) return null
        // A lost reply can be replaced by the same participant's durable receipt.
        val checked = call(credential, "GET", path, null, 200, ::decode,
            query = mapOf("query" to fleetBase64(encoded.encodeToByteArray())))
        return (checked as? GatewayResult.Success)?.value
    }

    var recorded = decision() ?: return unresolved()
    if (recorded.historical) return GatewayResult.Success(observed.copy(historical = true))
    if (observed.phase == "closed" && observed.parentCleanup != "pending") return GatewayResult.Success(observed)
    if (recorded.decision == "preparing") {
        var choice = "commit"
        for (member in plan.members) {
            if (participant(member, "prepare")?.phase != "prepared") {
                choice = "abort"
                break
            }
        }
        val command = buildJsonObject {
            put("attempt", productJson.encodeToJsonElement(LifecycleCloseAttempt.serializer(), attempt))
            put("decision", choice)
        }.toString()
        val response = call(root, "PUT", planPath + listOf("attempts", attempt.id, "decision"), command, 200, ::decisionFrom,
            maximumResponseBytes = 1 shl 20)
        recorded = (response as? GatewayResult.Success)?.value ?: decision() ?: return unresolved()
        if (recorded.historical) return GatewayResult.Success(observed.copy(historical = true))
    }
    var released: List<LifecycleCloseMemberReceipt>? = null
    when (recorded.decision) {
        "abort" -> {
            val confirmed = mutableListOf<LifecycleCloseMemberReceipt>()
            for (member in plan.members) {
                participant(member, "abort")?.takeIf { it.phase == "aborted" }?.let(confirmed::add)
            }
            if (confirmed.size != plan.members.size) return unresolved()
            released = confirmed
        }
        "commit" -> {
            val outcomes = mutableSetOf<LifecycleLiveTarget>()
            for (member in plan.members.asReversed()) {
                if (!outcomes.containsAll(member.children.orEmpty())) continue
                when (participant(member, "execute")?.phase) {
                    // The server can record a parent refusal once its child has a definitive non-close.
                    "closed", "refused", "observed_ended", "partial" -> outcomes += member.target
                }
            }
        }
        else -> return unresolved()
    }
    val result = executeLifecycleClose(root, selection, key, plan, observe = true)
    if (result is GatewayResult.Success && released != null && result.value.attempt == attempt) {
        return GatewayResult.Success(result.value.copy(members = released))
    }
    return result
}
