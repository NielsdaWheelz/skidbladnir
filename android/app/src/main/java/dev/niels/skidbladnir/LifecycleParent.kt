package dev.niels.skidbladnir

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.Serializable
import kotlinx.serialization.descriptors.elementNames
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonObject

@Serializable internal data class LifecycleParentEndpoint(val target: LifecycleLiveTarget, val incarnation: String, val sessionId: String? = null) {
    init { LifecycleOperationKey(incarnation, sessionId ?: incarnation) }
}

@Serializable internal data class LifecycleParentBinding(
    val child: LifecycleParentEndpoint, val parent: LifecycleParentEndpoint?, val revision: String, val ended: Boolean = false,
) {
    init { require(revision.isNotBlank() && revision.encodeToByteArray().size <= 256) }
}

@Serializable internal data class LifecycleParentRequest(
    val hub: HostIdentity, val fleet: String, val expected: LifecycleParentBinding, val next: LifecycleParentEndpoint?,
) {
    init {
        require(fleet.matches(Regex("[a-f0-9]{64}")) && !expected.ended && (expected.parent != null || next != null))
        val members = members()
        require(members.map { it.target.address }.distinct().size == members.size)
    }
    fun members() = listOfNotNull(expected.child, expected.parent, next)
    fun encode() = parentJson.encodeToString(serializer(), this)
}

@Serializable internal data class LifecycleParentAttempt(val operation: LifecycleOperationKey, val request: LifecycleParentRequest) {
    init { require(operation.storeIncarnation == request.hub.storeIncarnation) }
}

@Serializable internal data class LifecycleParentReceipt(
    val hub: HostIdentity, val operation: LifecycleOperationKey, val request: LifecycleParentRequest,
    val phase: String, val reason: String? = null, val historical: Boolean = false,
) {
    init {
        require(hub == request.hub && operation.storeIncarnation == hub.storeIncarnation)
        require(phase in setOf("checking", "preparing", "aborting", "committing", "releasing", "done", "aborted"))
    }
    val settled get() = phase == "done" || phase == "aborted"
    fun attempt() = LifecycleParentAttempt(operation, request)
}

internal enum class ParentEditAction { Observe, Continue, Cancel }
private val parentJson = Json(productJson) { explicitNulls = true }

@OptIn(ExperimentalSerializationApi::class)
internal fun decodeSavedParentAttempt(raw: String): LifecycleParentAttempt? {
    val attempt = productJson.parseToJsonElement(raw).jsonObject
    val hub = attempt["request"]?.jsonObject?.get("hub")?.jsonObject
    // The hub refused attempts with extra hub fields before recording a grant.
    val identityKeys = HostIdentity.serializer().descriptor.elementNames.toSet()
    if (hub != null && !identityKeys.containsAll(hub.keys)) return null
    return productJson.decodeFromJsonElement<LifecycleParentAttempt>(attempt)
}

internal suspend fun GatewayClient.readLifecycleParent(
    credential: MachineCredential, target: LifecycleLiveTarget,
): GatewayResult<LifecycleParentBinding> {
    require(credential.machine.handle == target.address.host)
    val encoded = productJson.encodeToString(LifecycleLiveTarget.serializer(), target)
    return call(credential, "GET", listOf("v2", "instances", target.address.instance, "parent"), null, 200, { raw ->
        parentJson.decodeFromString<LifecycleParentBinding>(raw).also { require(it.child.target == target && it.child.sessionId != null && (it.parent == null || it.parent.sessionId != null)) }
    }, query = mapOf("query" to fleetBase64(encoded.encodeToByteArray())))
}

internal suspend fun GatewayClient.parentEdit(
    credential: MachineCredential, authority: HostIdentity, fleet: String,
    attempt: LifecycleParentAttempt?, action: ParentEditAction,
): GatewayResult<LifecycleParentReceipt> {
    require(credential.machine.handle == authority.host)
    if (action != ParentEditAction.Observe && (attempt == null || attempt.request.hub != authority || attempt.request.fleet != fleet)) {
        return GatewayResult.Failure(gatewayApiFailure("ParentAuthorityChanged", "The fleet's parent authority changed", MutationDispatch.NotSent))
    }
    val path = listOf("v2", "parent-edits", attempt?.operation?.toString() ?: "active")
    val body = when (action) {
        ParentEditAction.Observe -> null
        ParentEditAction.Continue, ParentEditAction.Cancel -> requireNotNull(attempt).request.encode()
    }
    return call(credential, if (body == null) "GET" else "PUT",
        if (action == ParentEditAction.Cancel) path + "abort" else path, body, 200, { raw ->
            parentJson.decodeFromString<LifecycleParentReceipt>(raw).also {
                require(it.historical || it.hub == authority && it.request.fleet == fleet)
                require(attempt == null || it.attempt() == attempt)
            }
        }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)
}

internal fun GatewayFailure.parentEditUnobserved(): Boolean =
    this is GatewayFailure.Api && wireCode == "OperationUnobserved" && httpStatus == 404
