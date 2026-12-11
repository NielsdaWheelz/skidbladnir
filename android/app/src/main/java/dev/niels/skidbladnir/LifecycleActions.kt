package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.delay
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.Required
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonClassDiscriminator
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable private data class LifecycleLaunchReceipt(
    val operation: LifecycleOperationKey,
    val phase: String,
    val target: LifecycleLiveTarget? = null,
    val saved: LifecycleSavedAddress? = null,
    val reason: String? = null,
    val effects: AgentLaunchReceipt? = null,
)

private fun LifecycleLaunchReceipt.requireSavedIdentity() {
    val live = target ?: return
    val managed = live.binding as? LifecycleBinding.Managed ?: return
    if (phase != "opened") return
    val address = requireNotNull(saved)
    require(address.host == live.address.host && address.enrollment == live.address.enrollment &&
        address.conversation.thread == managed.conversation && address.conversation.account == managed.account)
}

internal data class SourceShellLaunch(val source: LifecycleLiveTarget, val key: LifecycleOperationKey) {
    fun matchesEnrollment(authority: HostIdentity): Boolean =
        authority.host == source.address.host && authority.enrollment == source.address.enrollment

    fun matchesAuthority(authority: HostIdentity): Boolean =
        matchesEnrollment(authority) && authority.storeIncarnation == key.storeIncarnation

    fun needsDashboardRecovery(snapshot: SessionsResponse): Boolean {
        val authority = snapshot.lifecycleAuthority ?: return false
        return authority.host == source.address.host &&
            (!matchesAuthority(authority) || snapshot.sessions.none { source in it.lifecycleTargets })
    }

    companion object {
        fun restore(reference: String, stored: Any?): SourceShellLaunch? {
            val key = (stored as? String)?.let(LifecycleOperationKey::parse) ?: return null
            val source = decodeLifecycleReference(reference) as? LifecycleLiveTarget ?: return null
            if (source.binding !is LifecycleBinding.Owned && source.binding !is LifecycleBinding.Imported) return null
            return SourceShellLaunch(source, key)
        }
    }
}

internal sealed interface SourceShellRecovery {
    data class Opened(val target: LifecycleLiveTarget) : SourceShellRecovery
    data class Pending(val phase: String, val reason: String?) : SourceShellRecovery
    data class Refused(val reason: String?) : SourceShellRecovery
    data class Ended(val reason: String?) : SourceShellRecovery
    data object Unobserved : SourceShellRecovery
    data class Historical(val phase: String?, val reason: String? = null) : SourceShellRecovery
}

internal suspend fun GatewayClient.passageForkLaunch(
    credential: MachineCredential, capabilities: HostAdvertisement, fork: PassageFork, key: LifecycleOperationKey,
    directory: String?, observe: Boolean, retryUnobserved: Boolean,
): GatewayResult<LifecycleLiveTarget> {
    val authority = capabilities.identity
    val route = listOf("v2", "launches", key.toString())
    suspend fun read(body: String?) = call(credential, if (body == null) "GET" else "PUT", route, body, null, { raw ->
        productJson.decodeFromString<LifecycleLaunchReceipt>(raw).also {
            require(it.operation == key)
            it.requireSavedIdentity()
            it.target?.let { target ->
                val binding = target.binding
                require(binding is LifecycleBinding.Managed && target.address.host == authority.host && target.address.enrollment == authority.enrollment &&
                    binding.account == fork.conversation.account && (fork.conversation.thread.isEmpty() || binding.conversation == fork.conversation.thread))
            }
        }
    }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)
    val result = if (directory == null) read(null) else {
        val enrollment = capabilities.launchProfiles[fork.profile]
            ?: return GatewayResult.Failure(gatewayApiFailure("PassageForkUnavailable", "Choose an available enrolled profile."))
        val expected = fork.expectedConversation()
        val command = buildJsonObject {
            put("kind", if (expected == null) "agent" else "resume")
            put("value", buildJsonObject {
                if (expected != null) put("saved", productJson.encodeToJsonElement(LifecycleSavedAddress.serializer(),
                    LifecycleSavedAddress(authority.enrollment, authority.host, expected)))
                put("options", encodePassageAgentOptions(fork, directory, enrollment))
            })
        }.toString()
        shellReceipt(command, observe, retryUnobserved, request = ::read)
    }
    return when (result) {
        is GatewayResult.Failure -> result
        is GatewayResult.Success -> {
            val receipt = result.value
            if (receipt.phase == "opened" && receipt.target != null) GatewayResult.Success(receipt.target)
            else GatewayResult.Failure(gatewayApiFailure("PassageForkUnavailable", listOfNotNull(
                receipt.reason ?: "Conversation launch ${receipt.phase}",
                "open again to check $key".takeIf { receipt.phase in setOf("reserved", "dispatching", "unresolved", "partial") },
            ).joinToString(" · ")))
        }
    }
}

private suspend fun <Receipt> shellReceipt(
    command: String, observe: Boolean, retryUnobserved: Boolean,
    resumePending: (Receipt) -> Boolean = { false },
    request: suspend (String?) -> GatewayResult<Receipt>,
): GatewayResult<Receipt> {
    fun unconfirmed(failure: GatewayFailure) = GatewayResult.Failure(gatewayApiFailure(
        "ShellOperationUnconfirmed", gatewayFailureMessage(failure), MutationDispatch.Unknown))
    suspend fun replay(): GatewayResult<Receipt> = when (val retried = request(command)) {
        is GatewayResult.Success -> retried
        is GatewayResult.Failure -> unconfirmed(retried.failure)
    }
    val result = request(command.takeUnless { observe })
    if (observe && retryUnobserved && result is GatewayResult.Success && resumePending(result.value)) return replay()
    val failure = (result as? GatewayResult.Failure)?.failure ?: return result
    return when {
        observe && retryUnobserved && failure is GatewayFailure.Api &&
            failure.wireCode == "OperationUnobserved" && failure.httpStatus == 404 -> replay()
        !observe && !gatewayRefusedBeforeDispatch(failure) -> when (val checked = request(null)) {
            is GatewayResult.Success -> checked
            is GatewayResult.Failure -> unconfirmed(checked.failure)
        }
        observe -> unconfirmed(failure)
        else -> result
    }
}

private fun sourceShellReceipt(raw: String, launch: SourceShellLaunch): LifecycleLaunchReceipt =
    productJson.decodeFromString<LifecycleLaunchReceipt>(raw).also {
        require(it.operation == launch.key)
        val target = it.target
        val source = launch.source.address
        require(target == null || target.address.host == source.host && target.address.enrollment == source.enrollment &&
            target.address != source && target.binding is LifecycleBinding.Owned)
    }

// Dashboard observes the existing operation only. A lost source cannot authorize replay.
internal suspend fun GatewayClient.observeLostSourceShell(
    credential: MachineCredential, authority: HostIdentity, launch: SourceShellLaunch,
): GatewayResult<SourceShellRecovery> {
    if (credential.machine.handle != launch.source.address.host || authority.host != credential.machine.handle) {
        return GatewayResult.Failure(gatewayApiFailure("MachineIdentityMismatch", "Original shell launch host changed"))
    }
    if (!launch.matchesEnrollment(authority)) return GatewayResult.Success(SourceShellRecovery.Historical(null))
    val current = when (val result = readHostAdvertisement(credential)) {
        is GatewayResult.Failure -> return result
        is GatewayResult.Success -> result.value.identity
    }
    if (!launch.matchesEnrollment(current)) return GatewayResult.Success(SourceShellRecovery.Historical(null))
    val historical = !launch.matchesAuthority(current)
    val receipt = when (val result = call(credential, "GET", listOf("v2", "launches", launch.key.toString()), null, null,
        { sourceShellReceipt(it, launch) }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)) {
        is GatewayResult.Success -> result.value
        is GatewayResult.Failure -> {
            val failure = result.failure as? GatewayFailure.Api
            if (failure?.wireCode == "OperationUnobserved" && failure.httpStatus == 404) {
                return GatewayResult.Success(
                    if (historical) SourceShellRecovery.Historical("no record") else SourceShellRecovery.Unobserved,
                )
            }
            return result
        }
    }
    if (historical) return GatewayResult.Success(SourceShellRecovery.Historical(receipt.phase, receipt.reason))
    val recovery = when (receipt.phase) {
        "opened" -> {
            val target = receipt.target ?: return GatewayResult.Failure(GatewayFailure.Transport)
            val instance = call(credential, "GET", listOf("v2", "instances", target.address.instance), null, 200, {
                productJson.decodeFromString<LifecycleLiveTarget>(it).also { currentTarget -> require(currentTarget == target) }
            }, AGENT_CALL_TIMEOUT_MILLIS)
            val confirmedTarget = when (instance) {
                is GatewayResult.Success -> SourceShellRecovery.Opened(instance.value)
                is GatewayResult.Failure -> {
                    val failure = instance.failure as? GatewayFailure.Api
                    if (failure?.wireCode != "InstanceEnded" || failure.httpStatus != 410) return instance
                    SourceShellRecovery.Ended(failure.message)
                }
            }
            when (val confirmed = readHostAdvertisement(credential)) {
                is GatewayResult.Failure -> return confirmed
                is GatewayResult.Success -> if (!launch.matchesAuthority(confirmed.value.identity)) {
                    return GatewayResult.Success(SourceShellRecovery.Historical(receipt.phase, receipt.reason))
                }
            }
            confirmedTarget
        }
        "refused", "canceled" -> SourceShellRecovery.Refused(receipt.reason)
        "ended" -> SourceShellRecovery.Ended(receipt.reason)
        "reserved", "dispatching", "unresolved", "partial" -> SourceShellRecovery.Pending(receipt.phase, receipt.reason)
        else -> return GatewayResult.Failure(GatewayFailure.Transport)
    }
    return GatewayResult.Success(recovery)
}

internal suspend fun GatewayClient.launchShellFrom(
    credential: MachineCredential, launch: SourceShellLaunch, observe: Boolean, retryUnobserved: Boolean,
): GatewayResult<LifecycleLiveTarget> {
    val source = launch.source
    val key = launch.key
    val route = listOf("v2", "launches", key.toString())
    val command = buildJsonObject {
        put("kind", "shell_from")
        put("value", buildJsonObject {
            put("source", productJson.encodeToJsonElement(LifecycleLiveTarget.serializer(), source))
        })
    }.toString()
    suspend fun receipt(body: String?) = call(credential, if (body == null) "GET" else "PUT", route, body, null,
        { sourceShellReceipt(it, launch) }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)
    fun unresolved(message: String?) = GatewayResult.Failure(gatewayApiFailure("AgentLaunchUnresolved",
        listOfNotNull(message, "check shell launch $key").joinToString(" · "), MutationDispatch.Unknown))
    if (source.address.host != credential.machine.handle) return GatewayResult.Failure(gatewayApiFailure(
        "MachineIdentityMismatch", "Shell launch host changed", MutationDispatch.NotSent))
    val result = shellReceipt(command, observe, retryUnobserved, request = ::receipt)
    val launchReceipt = when (result) {
        is GatewayResult.Success -> result.value
        is GatewayResult.Failure -> return if (gatewayRefusedBeforeDispatch(result.failure)) result
            else unresolved(gatewayFailureMessage(result.failure))
    }
    return when (launchReceipt.phase) {
        "opened" -> launchReceipt.target?.let { GatewayResult.Success(it) } ?: unresolved("Shell launch has no open target")
        "refused", "canceled" -> GatewayResult.Failure(gatewayApiFailure("InvalidRequest",
            launchReceipt.reason ?: "Shell launch ${launchReceipt.phase}", MutationDispatch.NotSent))
        "ended" -> GatewayResult.Failure(gatewayApiFailure("ShellLaunchEnded",
            launchReceipt.reason ?: "The new shell has ended", MutationDispatch.PartiallyApplied))
        else -> unresolved(launchReceipt.reason ?: "Shell launch ${launchReceipt.phase}")
    }
}

@Serializable internal data class LifecycleChildAdmission(
    val id: String,
    val parent: LifecycleLiveTarget,
    val parentIncarnation: String,
    val destinationHost: MachineHandle,
    val destinationEnrollment: String,
    val launch: LifecycleOperationKey,
)

@Serializable private data class LifecycleChildDisposition(
    val historical: Boolean = false,
    val admission: LifecycleChildAdmission,
    val phase: String,
)

internal suspend fun GatewayClient.executeLifecycleLaunch(
    credential: MachineCredential,
    authority: HostIdentity,
    key: LifecycleOperationKey,
    draft: ForgeDraft,
    observe: Boolean,
    placement: LifecycleChildAdmission?,
    parent: MachineCredential?,
): GatewayResult<CreatedChild> {
    fun failure(message: String, dispatch: MutationDispatch = MutationDispatch.NotSent) =
        GatewayResult.Failure(gatewayApiFailure(if (dispatch == MutationDispatch.Unknown) "AgentLaunchUnresolved" else "InvalidRequest", message, dispatch))
    fun unresolved() = failure("Launch outcome unknown · check launch $key", MutationDispatch.Unknown)
    if (authority.host != credential.machine.handle) return failure("launch host changed")
    if (!observe && (draft.launch as? LaunchChoice.Terminal)?.profile != null) {
        return failure("This host cannot apply a profile to a plain shell. Choose a shell or a provider launch.")
    }
    val selected = draft.retained
    val prior = selected?.nativePrior
    if (!observe && selected != null) {
        val native = (draft.launch as? LaunchChoice.Agent)?.mode == LaunchMode.Native
        val agy = selected.conversation.provider == AgentProvider.Antigravity.name
        if ((prior != null && !native) || (native && agy && prior == null)) {
            return failure("Choose a saved conversation for this interface.")
        }
        if (prior != null && (prior == key || !agy ||
                selected.archived || draft.parent != null || placement != null ||
                draft.scratch || draft.newWorktree || draft.additionalDirectories.isNotEmpty() || draft.trustAdditionalDirs ||
                draft.optionalTmuxName.isNotBlank() || draft.objective.isNotBlank() || draft.group != null || draft.options != null)) {
            return failure("Reopen the native conversation with its original settings.")
        }
    }
    if (placement != null && parent == null || draft.parent != null && placement == null && !observe) return failure("Select an available exact parent before starting.")
    val route = listOf("v2", "launches", key.toString())
    val command = if (observe) null else buildJsonObject {
        if (prior != null) {
            val saved = runCatching {
                LifecycleSavedAddress(authority.enrollment, authority.host, checkNotNull(selected).conversation)
            }.getOrNull() ?: return failure("Choose a verified saved conversation.")
            put("kind", "resume_exact")
            put("value", buildJsonObject {
                put("prior", productJson.encodeToJsonElement(LifecycleOperationKey.serializer(), prior))
                put("expected", productJson.encodeToJsonElement(LifecycleSavedAddress.serializer(), saved))
                put("runAs", productJson.encodeToJsonElement(LaunchAuthority.serializer(), LaunchAuthority.SelectedLogin()))
            })
            return@buildJsonObject
        }
        val shell = draft.launch is LaunchChoice.Terminal
        val resume = !shell && selected != null && !draft.newWorktree
        put("kind", when { shell -> "shell"; resume -> "resume"; else -> "agent" })
        put("value", buildJsonObject {
            if (shell) {
                put("cwd", draft.cwd)
                if (draft.optionalTmuxName.isNotBlank()) put("name", draft.optionalTmuxName)
                draft.group?.let { put("group", it.text) }
            } else {
                val options = encodeForgeAgentOptions(draft)
                    ?: return failure("Choose an available enrolled profile.")
                put("options", options)
                if (resume) {
                    put("saved", productJson.encodeToJsonElement(LifecycleSavedAddress.serializer(),
                        LifecycleSavedAddress(authority.enrollment, authority.host, selected.conversation)))
                }
            }
            placement?.let { put("child", productJson.encodeToJsonElement(LifecycleChildAdmission.serializer(), it)) }
        })
    }.toString()
    suspend fun status(input: String?) = call(credential, if (input == null) "GET" else "PUT", route,
        input, null, { raw ->
            productJson.decodeFromString<LifecycleLaunchReceipt>(raw).also {
                require(it.operation == key)
                it.requireSavedIdentity()
                require(it.target == null || it.target.address.host == authority.host && it.target.address.enrollment == authority.enrollment)
                require(prior == null || it.target == null || it.target.binding is LifecycleBinding.Owned)
            }
        }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)

    suspend fun disposition(host: MachineCredential, action: String, path: List<String>) = call(host, "PUT", path,
        buildJsonObject {
            put("action", action)
            put("admission", productJson.encodeToJsonElement(LifecycleChildAdmission.serializer(), requireNotNull(placement)))
        }.toString(), 200, { raw ->
            productJson.decodeFromString<LifecycleChildDisposition>(raw).also { require(it.admission == placement && !it.historical) }
        })
    val parentPath = placement?.takeIf { prior == null }?.let { listOf("v2", "instances", it.parent.address.instance, "admissions", it.id) }
    if (!observe && parent != null && parentPath != null) {
        val reserved = disposition(parent, "reserve", parentPath)
        if ((reserved as? GatewayResult.Success)?.value?.phase != "reserved") {
            return if (reserved is GatewayResult.Failure && gatewayRefusedBeforeDispatch(reserved.failure)) reserved else unresolved()
        }
    }
    var result = status(command)
    if (result is GatewayResult.Failure && gatewayRefusedBeforeDispatch(result.failure) && !observe) {
        if (placement != null && parent != null && parentPath != null) {
            disposition(credential, "cancel", listOf("v2", "admissions", placement.id))
            disposition(parent, "settle", parentPath)
        }
        return result
    }
    val receipt = withTimeoutOrNull(12_000L) {
        var latest = (result as? GatewayResult.Success)?.value
        while (latest == null || latest.phase in setOf("reserved", "dispatching")) {
            delay(300)
            result = status(null)
            latest = (result as? GatewayResult.Success)?.value
        }
        latest
    } ?: return unresolved()
    val warning = if (parent != null && parentPath != null && receipt.phase in setOf("opened", "canceled", "refused", "ended")) {
        val settled = disposition(parent, "settle", parentPath)
        if (settled is GatewayResult.Failure) "parent registration unconfirmed · check launch $key" else null
    } else null
    val existing = receipt.phase == "refused" && receipt.reason == "writer_in_use"
    if (receipt.phase == "opened" || existing && draft.shareId == null) {
        val target = receipt.target ?: return unresolved()
            val name = if (prior != null) checkNotNull(selected).title
                else draft.optionalTmuxName.ifBlank { (draft.launch as? LaunchChoice.Agent)?.profile?.encoded ?: "shell" }
        val display = currentDisplay(target, name, group = draft.group?.text, workspace = draft.cwd) ?: return unresolved()
        val notice = if (existing) "The conversation is already open." else warning
        return GatewayResult.Success(CreatedChild(display.copy(lifecycleTargets = listOf(target)), notice))
    }
    return when (receipt.phase) {
        "canceled", "refused", "ended" -> {
            val message = when (receipt.reason) {
                "workspace_placement_unavailable" -> profileReadiness(receipt.reason)
                "writer_in_use" -> "The conversation is already open. The shared draft stays in your inbox."
                else -> receipt.reason
            }
            val reason = receipt.effects?.refusal()?.takeUnless { it.launchAttention == null && message != null }
                ?: gatewayApiFailure("InvalidRequest", message ?: "Launch " + receipt.phase, MutationDispatch.NotSent)
            GatewayResult.Failure(reason.copy(message = listOfNotNull(reason.message, warning).joinToString(" · ")))
        }
        "partial" -> GatewayResult.Failure(gatewayApiFailure("AgentLaunchUnresolved",
            listOfNotNull(receipt.reason, "Launch partially applied", "check launch $key").joinToString(" · "), MutationDispatch.Unknown))
        else -> unresolved()
    }
}


internal sealed interface ReviewedShell {
    data class Sent(val session: TmuxSession) : ReviewedShell
    data class Status(val input: String, val birth: String?, val reason: String?, val historical: Boolean,
        val terminal: TmuxSession? = null, val paused: Boolean = false) : ReviewedShell
}

@Serializable private data class ReviewedShellReceipt(
    val operation: LifecycleOperationKey, val birth: LifecycleLaunchReceipt? = null,
    val input: String, val reason: String? = null, val historical: Boolean = false, val paused: Boolean = false,
)

internal suspend fun GatewayClient.runReviewedShell(
    credential: MachineCredential, source: LifecycleLiveTarget, run: ReviewShellRun,
    key: LifecycleOperationKey, observe: Boolean, retryUnobserved: Boolean,
): GatewayResult<ReviewedShell> {
    if (source.address.host != credential.machine.handle || source.binding !is LifecycleBinding.Managed) {
        return GatewayResult.Failure(gatewayApiFailure("MachineIdentityMismatch", "The shell host changed.", MutationDispatch.NotSent))
    }
    val route = listOf("v2", "review-shells", key.toString())
    val command = buildJsonObject {
        put("source", productJson.encodeToJsonElement(LifecycleLiveTarget.serializer(), source))
        put("run", productJson.encodeToJsonElement(ReviewShellRun.serializer(), run))
    }.toString()
    suspend fun receipt(body: String?): GatewayResult<ReviewedShell> =
        call(credential, if (body == null) "GET" else "PUT", route, body, 200, { raw ->
            val receipt = productJson.decodeFromString<ReviewedShellReceipt>(raw)
            require(receipt.operation == key && receipt.input in setOf("pending", "sending", "sent", "refused", "unresolved"))
            val birth = receipt.birth
            val target = birth?.target
            require(birth == null || birth.operation.storeIncarnation == key.storeIncarnation)
            require(target == null || target.address.host == source.address.host &&
                target.address.enrollment == source.address.enrollment && target.binding is LifecycleBinding.Owned)
            val terminal = if (!receipt.historical && !receipt.paused && birth?.phase == "opened") {
                require(target != null)
                currentDisplay(target, "terminal", workspace = run.block.checkout)?.copy(lifecycleTargets = listOf(target))
            } else null
            if (receipt.input == "sent" && terminal != null) ReviewedShell.Sent(terminal)
            else ReviewedShell.Status(receipt.input, birth?.phase, receipt.reason ?: birth?.reason, receipt.historical, terminal, receipt.paused)
        }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)
    return shellReceipt(command, observe, retryUnobserved,
        resumePending = { it is ReviewedShell.Status && !it.historical && !it.paused && it.input == "pending" }, request = ::receipt)
}

internal data class LifecycleCloseSelection(val target: LifecycleLiveTarget, val incarnation: String, val mode: String, val group: Boolean = false)
@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
internal sealed interface LifecycleCloseAuthority {
    @Serializable data object Empty
    @Serializable
    @SerialName("selectedLogin")
    data class SelectedLogin(@Required val value: Empty = Empty) : LifecycleCloseAuthority
}

@Serializable internal data class LifecycleCloseOmission(val at: LifecycleSessionAddress, val reason: String, val count: Int) {
    init { require(reason in setOf("historical", "unverified") && count > 0) }
}

@Serializable internal data class LifecycleClosePlan(
    val id: String, val digest: String, val members: List<LifecycleCloseMember>,
    val runAs: LifecycleCloseAuthority? = null,
    val verifiedOnly: Boolean = false, val omitted: List<LifecycleCloseOmission> = emptyList(),
) {
    init {
        require(verifiedOnly || omitted.isEmpty())
        require(LifecycleOperationKey.parse("$id.$id") != null && digest.matches(Regex("[0-9a-f]{64}")) && members.isNotEmpty())
        require(members.map { it.target.address.instance }.toSet().size == members.size)
        val seen = mutableSetOf<LifecycleLiveTarget>()
        for (member in members.asReversed()) {
            require(seen.containsAll(member.children.orEmpty()))
            seen += member.target
        }
    }
}
@Serializable internal data class LifecycleCloseMember(
    val name: String, val target: LifecycleLiveTarget, val incarnation: String,
    val revision: Long, val children: List<LifecycleLiveTarget>? = null, val mode: String,
) {
    init { LifecycleOperationKey(incarnation, incarnation) }
}
@Serializable internal enum class LifecycleCloseEffectPhase {
    @SerialName("closed") Closed,
    @SerialName("refused") Refused,
    @SerialName("unresolved") Unresolved,
}

@Serializable internal data class LifecycleCloseEffect(
    val phase: LifecycleCloseEffectPhase, val terminal: String? = null, val exitProof: String? = null,
    val interrupt: String? = null, val writer: String? = null, val reason: String? = null,
) {
    fun describe(): String = when (terminal) {
        "outer_closed" -> if (exitProof.isNullOrEmpty()) "terminal exit unconfirmed" else "terminal closed · conversation exit unconfirmed"
        else -> listOfNotNull(terminal?.let { "terminal: " + it.replace('_', ' ') },
            interrupt?.let { "interrupt: " + it.replace('_', ' ') }, writer?.let { "writer: " + it.replace('_', ' ') },
            reason?.replace('_', ' ')).joinToString(" · ")
    }
}
@Serializable internal enum class LifecycleClosePhase(val effectPhase: LifecycleCloseEffectPhase? = null) {
    @SerialName("needs_confirmation") NeedsConfirmation,
    @SerialName("closing") Closing,
    @SerialName("closed") Closed(LifecycleCloseEffectPhase.Closed),
    @SerialName("refused") Refused(LifecycleCloseEffectPhase.Refused),
    @SerialName("unresolved") Unresolved(LifecycleCloseEffectPhase.Unresolved),
}

@Serializable internal data class LifecycleCloseAttempt(
    val root: LifecycleLiveAddress, val plan: LifecycleOperationKey, val id: String, val digest: String,
)

@Serializable internal data class LifecycleCloseReceipt(
    val phase: LifecycleClosePhase,
    val root: LifecycleLiveAddress,
    val historical: Boolean = false,
    val reason: String? = null,
    val plan: LifecycleClosePlan? = null,
    val attempt: LifecycleCloseAttempt? = null,
    val effect: LifecycleCloseEffect? = null,
    val members: List<LifecycleCloseMemberReceipt> = emptyList(),
    val parentCleanup: String? = null,
)
@Serializable internal enum class LifecycleCloseMemberPhase(val effectPhase: LifecycleCloseEffectPhase? = null) {
    @SerialName("prepared") Prepared,
    @SerialName("dispatching") Dispatching,
    @SerialName("unavailable") Unavailable,
    @SerialName("aborted") Aborted,
    @SerialName("observed_ended") ObservedEnded,
    @SerialName("partial") Partial,
    @SerialName("closed") Closed(LifecycleCloseEffectPhase.Closed),
    @SerialName("refused") Refused(LifecycleCloseEffectPhase.Refused),
    @SerialName("unresolved") Unresolved(LifecycleCloseEffectPhase.Unresolved),
}

@Serializable internal data class LifecycleCloseMemberReceipt(
    val participant: LifecycleParticipant, val phase: LifecycleCloseMemberPhase, val effect: LifecycleCloseEffect? = null,
    val historical: Boolean = false,
)
@Serializable internal data class LifecycleParticipant(
    val attempt: LifecycleCloseAttempt, val instance: String, val incarnation: String,
)

internal class CheckedLifecycleClose private constructor(
    val receipt: LifecycleCloseReceipt,
    val ended: Set<LifecycleLiveTarget> = emptySet(),
    val terminalOnly: Set<LifecycleLiveTarget> = emptySet(),
    val members: Map<LifecycleLiveTarget, LifecycleCloseMemberReceipt> = emptyMap(),
) {
    companion object {
        fun check(
            receipt: LifecycleCloseReceipt, selection: LifecycleCloseSelection, key: LifecycleOperationKey,
            plan: LifecycleClosePlan?,
        ): CheckedLifecycleClose {
            val target = selection.target
            require(receipt.root == target.address)
            if (receipt.historical) return CheckedLifecycleClose(receipt)
            require(receipt.parentCleanup == null || receipt.parentCleanup == "pending")
            if (receipt.phase == LifecycleClosePhase.NeedsConfirmation) {
                val offered = requireNotNull(receipt.plan)
                require(!selection.group && plan == null && offered.id == key.id && offered.members.size > 1 &&
                    offered.members.first().target == target && offered.members.first().incarnation == key.storeIncarnation &&
                    offered.runAs == LifecycleCloseAuthority.SelectedLogin() &&
                    receipt.attempt == null && receipt.effect == null && receipt.members.isEmpty())
                return CheckedLifecycleClose(receipt)
            }
            val sealed = if (selection.group) receipt.plan else plan
            require(selection.group || receipt.plan == null)
            val attempt = receipt.attempt
            if (attempt == null) {
                require(sealed == null && receipt.members.isEmpty())
                checkEffect(receipt.effect, receipt.phase.effectPhase, target)
                return CheckedLifecycleClose(receipt,
                    ended = if (receipt.phase == LifecycleClosePhase.Closed) setOf(target) else emptySet(),
                    terminalOnly = if (terminalExit(receipt.effect, target)) setOf(target) else emptySet(),
                )
            }
            require(sealed != null && sealed.verifiedOnly == selection.group && (selection.group || sealed.members.size > 1) &&
                (!selection.group || sealed.id == key.id) && sealed.members.first().target == target &&
                sealed.members.first().incarnation == key.storeIncarnation && receipt.effect == null &&
                attempt.root == target.address && attempt.id == key.id &&
                attempt.plan == LifecycleOperationKey(key.storeIncarnation, sealed.id) && attempt.digest == sealed.digest)

            val expected = sealed.members.associateBy { LifecycleParticipant(attempt, it.target.address.instance, it.incarnation) }.toMutableMap()
            require(expected.size == sealed.members.size)
            val members = mutableMapOf<LifecycleLiveTarget, LifecycleCloseMemberReceipt>()
            val ended = mutableSetOf<LifecycleLiveTarget>()
            val terminalOnly = mutableSetOf<LifecycleLiveTarget>()
            for (member in receipt.members) {
                val original = requireNotNull(expected.remove(member.participant)).target
                members[original] = member
                if (member.historical) continue
                checkEffect(member.effect, member.phase.effectPhase, original)
                if (member.phase == LifecycleCloseMemberPhase.Closed) ended += original
                if (terminalExit(member.effect, original)) terminalOnly += original
            }
            if (receipt.phase == LifecycleClosePhase.Closed) require(ended.size == sealed.members.size)
            if (receipt.phase == LifecycleClosePhase.Refused) require(receipt.members.isEmpty())
            return CheckedLifecycleClose(receipt, ended, terminalOnly, members)
        }

        private fun terminalExit(effect: LifecycleCloseEffect?, target: LifecycleLiveTarget): Boolean =
            target.binding !is LifecycleBinding.Managed && effect?.phase == LifecycleCloseEffectPhase.Unresolved &&
                effect.terminal == "outer_closed" && !effect.exitProof.isNullOrEmpty()

        private fun checkEffect(effect: LifecycleCloseEffect?, phase: LifecycleCloseEffectPhase?, target: LifecycleLiveTarget) {
            when (phase) {
                LifecycleCloseEffectPhase.Closed -> require(effect?.phase == LifecycleCloseEffectPhase.Closed && !effect.exitProof.isNullOrEmpty() &&
                    (effect.writer == "provider_released" || target.binding !is LifecycleBinding.Managed && effect.terminal == "closed"))
                LifecycleCloseEffectPhase.Refused -> require(effect == null || effect.phase == LifecycleCloseEffectPhase.Refused &&
                    effect.exitProof.isNullOrEmpty() && (effect.interrupt.isNullOrEmpty() || effect.interrupt == "not_sent") &&
                    (effect.terminal.isNullOrEmpty() || effect.terminal == "not_sent") &&
                    (effect.writer.isNullOrEmpty() || effect.writer == "retirement_refused"))
                LifecycleCloseEffectPhase.Unresolved -> require(effect == null || effect.phase == LifecycleCloseEffectPhase.Unresolved)
                null -> require(effect == null)
            }
        }
    }
}

internal suspend fun GatewayClient.executeLifecycleClose(
    credential: MachineCredential, selection: LifecycleCloseSelection, key: LifecycleOperationKey,
    plan: LifecycleClosePlan?, observe: Boolean,
): GatewayResult<CheckedLifecycleClose> {
    val route = listOf("v2", "closes", key.toString())
    val authority = LifecycleCloseAuthority.SelectedLogin()
    if (!observe && plan != null && plan.runAs != authority) {
        return GatewayResult.Failure(gatewayApiFailure("CloseChanged", "Close plan changed · review again", MutationDispatch.NotSent))
    }
    val command = if (observe) null else buildJsonObject {
        val native = selection.target.binding !is LifecycleBinding.Managed
        if (!native || plan != null) put("runAs", productJson.encodeToJsonElement(LifecycleCloseAuthority.serializer(), authority))
        if (plan == null) {
            put("kind", if (selection.group) "group" else if (native) "single" else "leaf")
            put("target", productJson.encodeToJsonElement(LifecycleLiveTarget.serializer(), selection.target))
            put("mode", selection.mode)
        } else {
            put("kind", "confirm")
            put("plan", plan.id)
            put("digest", plan.digest)
        }
    }.toString()
    suspend fun request(body: String?) = call(credential, if (body == null) "GET" else "PUT", route, body, null, { raw ->
        CheckedLifecycleClose.check(productJson.decodeFromString<LifecycleCloseReceipt>(raw), selection, key, plan)
    }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)
    val result = request(command)
    if (observe || result !is GatewayResult.Failure || gatewayRefusedBeforeDispatch(result.failure)) return result
    return when (val checked = request(null)) {
        is GatewayResult.Success -> checked
        is GatewayResult.Failure -> GatewayResult.Failure(gatewayApiFailure("CloseUnresolved",
            "Close reply lost · check the original operation $key", MutationDispatch.Unknown))
    }
}


internal data class CreatedChild(val session: TmuxSession?, val warning: String? = null, val refusal: GatewayFailure.Api? = null)
internal data class CloseDetail(
    val id: Long, val root: SessionLifetime, val name: String, val host: String,
    val summary: List<String>,
) {
    val label get() = "$name on $host"
}

internal class CloseActions {
    val lanes = MachineLanes()
    val details = mutableStateListOf<CloseDetail>()
    val outstanding = mutableMapOf<LifecycleLiveTarget, CloseState>()
    var pending by mutableStateOf(false)
        private set
    private var nextId = 0L
    var announcedThrough = 0L
        private set

    fun markAnnounced(id: Long) { announcedThrough = maxOf(announcedThrough, id) }
    fun beginExact() {
        check(!pending)
        pending = true
    }
    fun finishExact() { pending = false }

    fun recordExact(close: CloseState, lines: List<String>) {
        val previous = details.firstOrNull()
        if (previous?.root == close.target.lifetime && previous.summary == lines) return
        details.add(0, CloseDetail(++nextId, close.target.lifetime, close.target.session.tmuxName,
            close.machine.label.text, lines))
    }
}

@Serializable private data class PendingCloseResult(val phase: String, val reason: String)
internal suspend fun GatewayClient.changeRecovery(
    credential: MachineCredential, authority: HostIdentity, slot: RecoverySlot, key: LifecycleOperationKey, conversation: ReviewConversation?, useProfileSettings: Boolean,
): GatewayResult<String> {
    val result = buildJsonObject {
        if (conversation == null) {
            put("kind", "discard_recovery")
            put("sessionId", slot.sessionId)
            put("expectedRevision", slot.revision)
        } else {
            put("kind", "resolve_recovery")
            put("value", buildJsonObject {
                put("sessionId", slot.sessionId)
                put("expectedRevision", slot.revision)
                if (useProfileSettings) put("useProfileSettings", true)
                put("saved", productJson.encodeToJsonElement(LifecycleSavedAddress.serializer(), LifecycleSavedAddress(authority.enrollment, authority.host, conversation)))
            })
        }
    }.toString()
    return if (conversation == null) call(credential, "PUT", listOf("v2", "closes", key.toString()), result, null, { raw ->
        val close = productJson.decodeFromString<PendingCloseResult>(raw)
        require(close.phase in setOf("closed", "refused"))
        close.reason.replace('_', ' ')
    }) else call(credential, "PUT", listOf("v2", "launches", key.toString()), result, null, { raw ->
        val launch = productJson.decodeFromString<LifecycleLaunchReceipt>(raw)
        require(launch.operation == key && (launch.target == null || launch.target.address.host == authority.host && launch.target.address.enrollment == authority.enrollment))
        if (launch.phase == "opened") { require(launch.target != null); "Conversation reopened" }
        else launch.reason?.replace('_', ' ') ?: "Reopening…"
    }, AGENT_CALL_TIMEOUT_MILLIS, maximumResponseBytes = 1 shl 20)
}
