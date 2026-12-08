package dev.niels.skidbladnir

import java.util.UUID
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.mutableStateListOf
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.withContext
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
@Serializable private data class Admission(
    val id: String, val parent: SessionLifetime, val machine: MachineHandle, val disposition: String,
    val grant: kotlinx.serialization.json.JsonObject? = null, val birthRevision: String? = null, val registration: Registration? = null,
)

internal data class ParentRegistration(val parent: SessionLifetime, val registration: Registration)

internal data class BranchMember(
    val lifetime: SessionLifetime, val node: BranchNode, val machineName: String,
    val inbound: ParentRegistration?, val obsolete: List<Registration>, val managed: PeerForeground?,
    val generation: String?,
) {
    fun closeMode(terminalOnly: Boolean) = if (managed != null) "managed" else if (terminalOnly) "terminal" else "interrupt"
    val label: String get() = "${node.name} on $machineName"
}

internal data class BranchPlan(val members: List<BranchMember>, val terminalOnly: Boolean)

internal data class BranchMemberOutcome(
    val member: BranchMember, val terminal: TerminalClosure?, val interrupt: TerminalInterrupt?, val failure: GatewayFailure?,
)

internal data class CloseFenceFailure(val member: BranchMember, val failure: GatewayFailure)

internal class BranchOutcome(
    val plan: BranchPlan,
    val members: List<BranchMemberOutcome>,
    val operationFailure: GatewayFailure?,
    val parentCleanupFailure: GatewayFailure?,
    val fenceFailures: List<CloseFenceFailure>,
) {
    val closed = members.filter { it.terminal == TerminalClosure.Closed }.map { it.member.lifetime }.toSet()
    val complete get() = members.isNotEmpty() && members.all {
        it.terminal == TerminalClosure.Closed && (it.member.closeMode(plan.terminalOnly) != "interrupt" || it.interrupt == TerminalInterrupt.Written)
    } && operationFailure == null && parentCleanupFailure == null && fenceFailures.isEmpty()
}

internal data class CloseDetail(
    val id: Long, val root: SessionLifetime, val name: String, val host: String,
    val terminalOnly: Boolean, val previewFailure: GatewayFailure? = null, val outcome: BranchOutcome? = null,
) {
    val label get() = "$name on $host"
}

/** Confirmed work and its receipts survive activity replacement. All state belongs to the main thread. */
internal class CloseActions {
    val lanes = MachineLanes()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    val latest = MutableStateFlow<BranchOutcome?>(null)
    val details = mutableStateListOf<CloseDetail>()
    var pending by mutableStateOf(false)
        private set
    private var nextId = 0L
    var announcedThrough = 0L
        private set

    fun markAnnounced(id: Long) { announcedThrough = maxOf(announcedThrough, id) }

    fun previewFailed(close: CloseState, failure: GatewayFailure) {
        details.add(0, CloseDetail(++nextId, close.target.lifetime, close.target.session.tmuxName,
            close.machine.label.text, close.terminalOnly, previewFailure = failure))
    }

    fun submit(plan: BranchPlan, credentials: List<MachineCredential>) {
        check(!pending)
        pending = true
        val hosts = credentials.associateBy { it.machine.handle }
        scope.launch {
            val result = Branches(hosts::get).close(plan) { handle, change ->
                val lane = lanes[handle]
                val fence = ++lane.reserved
                lane.closeFence = fence
                lane.dispatch(scope, fence, change).await()
            }
            if (!result.complete) {
                val root = plan.members.last()
                details.add(0, CloseDetail(++nextId, root.lifetime, root.node.name, root.machineName,
                    plan.terminalOnly, outcome = result))
            }
            pending = false
            latest.value = result
        }
    }
}
internal data class CreatedChild(val session: TmuxSession?, val warning: String? = null, val refusal: GatewayFailure.Api? = null)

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

    private fun TmuxSession.closeWriter(ref: SessionLifetime, terminalOnly: Boolean): PeerForeground? {
        if (parentUnresolved || openNotice != null) refuse("the session changed. review the branch again.")
        if (ref.conversationId == null) {
            if (!terminalOnly && agent != null) refuse("this branch includes an agent. use close terminal only.")
            return null
        }
        val foreground = agent?.takeIf { managed && !managedCloseUnqualified && it.pid > 0 && it.startIdentity.isNotEmpty() }
            ?: refuse("the managed writer could not be verified.")
        return PeerForeground(foreground)
    }

    private fun TmuxSession.closeGeneration(pane: String): String? =
        rawPanes.singleOrNull { it.paneId == pane }?.generation

    private suspend fun closeRow(
        ref: SessionLifetime, target: BranchTarget, generation: String?, legacy: MutableMap<MachineHandle, SessionsResponse>,
    ): TmuxSession {
        val row = legacy[ref.machine]?.sessions?.singleOrNull { it.lifetime(ref.machine) == ref }
            ?: when (val scoped = GatewayClient.observeSession(credential(ref.machine), target, generation)) {
                is GatewayResult.Success -> scoped.value
                is GatewayResult.Failure -> {
                    if (!scoped.failure.missingSessionObservation()) throw BranchFailure(scoped.failure)
                    legacy.getOrPut(ref.machine) { checkWriter(ref.machine) }.sessions.singleOrNull { it.lifetime(ref.machine) == ref }
                }
            }
        if (row == null || row.lifetime(ref.machine) != ref || row.activePaneId != target.paneId ||
            row.open.target?.root != target.root || generation != null && row.closeGeneration(target.paneId) != generation)
            refuse("the selected pane changed. review the session again.")
        return row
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

    suspend fun create(destination: MachineCredential, draft: ForgeDraft): GatewayResult<CreatedChild> {
        val parent = draft.parent?.lifetime
        if (parent == null) return when (val result = GatewayClient.createTerminal(destination, draft)) {
            is GatewayResult.Success -> GatewayResult.Success(CreatedChild(result.value))
            is GatewayResult.Failure -> result
        }
        try {
            checkWriter(parent.machine, parent)
            if (destination.machine.handle != parent.machine) checkWriter(destination.machine.handle)
        } catch (failure: BranchFailure) { return GatewayResult.Failure(failure.failure) }
        val id = operationId()
        suspend fun complete(child: SessionLifetime?) = settle(parent) { current ->
            change(current, BranchRequest("complete", current.identityToken, id = id, registration = child?.let { Registration(it, id) }))
        }
        try {
            request(parent, BranchRequest("reserve", parent.identityToken, machine = destination.machine.handle, id = id), 200) {
                val receipt = branchJson.decodeFromString<Admission>(it)
                require(receipt == Admission(id, parent, destination.machine.handle, "reserved"))
            }
        } catch (failure: BranchFailure) {
            if (gatewayRefusedBeforeDispatch(failure.failure)) return GatewayResult.Failure(failure.failure)
            val cleanup = try { complete(null); "" } catch (lost: BranchFailure) {
                " parent admission cleanup unconfirmed: ${lost.message}"
            }
            return GatewayResult.Failure(GatewayFailure.Api(ApiErrorCode.InvalidRequest,
                "no session created. ${failure.message}$cleanup", MutationDispatch.NotSent))
        }
        return when (val created = GatewayClient.createTerminal(destination, draft, id)) {
            is GatewayResult.Success -> {
                val ref = SessionTarget(destination.machine.handle, created.value).lifetime
                val warning = try { complete(ref); null } catch (lost: BranchFailure) {
                    "created ${created.value.tmuxName}; parent registration unconfirmed: ${lost.message}"
                }
                GatewayResult.Success(CreatedChild(created.value, warning))
            }
            is GatewayResult.Failure -> {
                if (gatewayRefusedBeforeDispatch(created.failure)) {
                    try { complete(null) } catch (lost: BranchFailure) {
                        return GatewayResult.Failure(GatewayFailure.Api(ApiErrorCode.InvalidRequest,
                            "${gatewayFailureMessage(created.failure)} parent admission cleanup unconfirmed: ${lost.message}",
                            MutationDispatch.NotSent))
                    }
                }
                created
            }
        }
    }

    suspend fun createAgent(
        destination: MachineCredential, draft: ForgeDraft, launchId: String, observe: Boolean,
    ): GatewayResult<CreatedChild> {
        val parent = draft.parent?.lifetime
        val machine = destination.machine.handle
        val choice = draft.launch as LaunchChoice.Agent
        val admission = launchId.replace("-", "")
        var observing = observe
        var restored = false
        fun unknown() = GatewayResult.Failure(gatewayApiFailure("AgentLaunchUnresolved",
            (if (restored) "Native archive restored. " else "") + "Launch outcome unknown · check launch $launchId", MutationDispatch.Unknown))
        suspend fun complete(child: SessionLifetime?) {
            if (parent == null) return
            settle(parent) { current -> change(current, BranchRequest(
                "complete", current.identityToken, id = admission,
                registration = child?.let { Registration(it, admission) },
            )) }
        }
        if (!observe) {
            var reserving = false
            try {
                val support = GatewayClient.checkAgentLaunch(destination, choice.mode).requireSuccess()
                val profiles = support.profiles ?: GatewayClient.listSessions(destination).requireSuccess().let {
                    if (it.machine.handle != machine) refuse("the machine identity changed.")
                    it.profiles
                }
                if (profiles.none { choice in it.launches }) {
                    refuse("The execution host no longer offers this interface for the selected profile.")
                }
                if (parent != null) {
                    if (parent.machine != machine) GatewayClient.checkAgentLaunch(credential(parent.machine), LaunchMode.Managed).requireSuccess()
                    checkWriter(parent.machine, parent)
                    if (parent.machine != machine) checkWriter(machine)
                    reserving = true
                    request(parent, BranchRequest("reserve", parent.identityToken, machine = machine, id = admission), 200) {
                        require(branchJson.decodeFromString<Admission>(it) == Admission(admission, parent, machine, "reserved"))
                    }
                }
            } catch (lost: BranchFailure) {
                if (gatewayRefusedBeforeDispatch(lost.failure)) return GatewayResult.Failure(lost.failure)
                val warning = if (reserving) {
                    try { complete(null); "" }
                    catch (_: BranchFailure) { " · parent admission cleanup unconfirmed" }
                } else ""
                return GatewayResult.Failure(gatewayApiFailure("InvalidRequest",
                    "Launch preparation failed · ${lost.message}$warning", MutationDispatch.NotSent))
            }
        }
        var result = GatewayClient.agentLaunch(destination, launchId,
            draft.takeUnless { observe }, admission.takeIf { parent != null && !observe })
        restored = (result as? GatewayResult.Success)?.value?.let { it.mode == choice.mode.wire && it.nativeArchiveRestored } == true
        if (!observe) {
            val rejection = (result as? GatewayResult.Failure)?.failure as? GatewayFailure.Api
            if (rejection != null && (gatewayRefusedBeforeDispatch(rejection) ||
                    rejection.wireCode == "AgentSessionProtocolMismatch")) {
                val warning = try { complete(null); "" } catch (_: BranchFailure) { " · parent admission cleanup unconfirmed" }
                val message = if (rejection.wireCode == "AgentSessionProtocolMismatch") {
                    agentLaunchUpgrade(destination.machine.label.text)
                } else rejection.message
                return GatewayResult.Failure(rejection.copy(
                    message = message + warning, dispatch = MutationDispatch.NotSent))
            }
            if (result is GatewayResult.Failure || (result as? GatewayResult.Success)?.value?.state in setOf("claimed", "unknown")) {
                observing = true
                result = GatewayClient.agentLaunch(destination, launchId)
            }
        }
        // The host records a worker start before the provider supplies its conversation id.
        val receipt = withTimeoutOrNull(12_000L) {
            var current = (result as? GatewayResult.Success)?.value
            while (current?.mode == choice.mode.wire && current.state in setOf("claimed", "unknown")) {
                if (current.nativeArchiveRestored) restored = true
                delay(300)
                current = (GatewayClient.agentLaunch(destination, launchId) as? GatewayResult.Success)?.value
            }
            current
        } ?: return unknown()
        if (receipt.mode != choice.mode.wire) return unknown()
        val refusal = receipt.refusal()
        if (refusal != null && receipt.terminal == null) {
            val warning = try { if (!observing) complete(null); "" }
            catch (_: BranchFailure) { " · parent admission cleanup unconfirmed" }
            return GatewayResult.Failure(refusal.copy(message = refusal.message + warning))
        }
        val target = receipt.target ?: receipt.terminal ?: return unknown()
        if (receipt.mode == LaunchMode.Native.wire && receipt.open?.kind == "unsupported") {
            val registration = if (parent != null) " Parent registration is unconfirmed." else ""
            return GatewayResult.Success(CreatedChild(null, "Session created. The terminal’s current conversation could not be verified.$registration"))
        }
        val child = target.lifetime(machine)
        return try {
            if (parent != null) {
                if (receipt.state == "reattached") return unknown()
                if (observing) {
                    val node = inspect(child)
                    if (node.target != target || node.birthAdmission != admission ||
                        node.relationship != Relationship(parent, admission)) return unknown()
                }
                complete(child)
            }
            val generation = receipt.open?.takeIf { it.kind == "terminal" }?.let {
                if (it.paneId != target.paneId || it.generation == null) return unknown()
                it.generation
            }
            val session = when (val scoped = GatewayClient.observeSession(destination, target, generation)) {
                is GatewayResult.Success -> scoped.value
                is GatewayResult.Failure -> {
                    if (!scoped.failure.missingSessionObservation()) return unknown()
                    val inventory = GatewayClient.listSessions(destination).requireSuccess()
                    if (inventory.machine.handle != machine) return unknown()
                    inventory.sessions.singleOrNull { it.lifetime(machine) == child } ?: return unknown()
                }
            }
            if (session.lifetime(machine) != child || session.activePaneId != target.paneId ||
                session.open.target?.root != target.root || session.managed != (choice.mode == LaunchMode.Managed && refusal == null) ||
                generation != null && session.closeGeneration(target.paneId) != generation) return unknown()
            GatewayResult.Success(CreatedChild(session, refusal = refusal))
        } catch (_: BranchFailure) {
            unknown()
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

    private suspend fun inspectChild(inbound: ParentRegistration, previousParents: List<SessionLifetime>): BranchNode? {
        val edge = inbound.registration
        val node = try { inspect(edge.child) } catch (missing: BranchFailure) {
            if ((missing.failure as? GatewayFailure.Api)?.code == ApiErrorCode.SessionNotFound) return null
            throw missing
        }
        node.resolve(edge.child)
        val owner = node.relationship.parent ?: return null
        return node.takeIf { node.relationship.revision == edge.revision && (owner == inbound.parent || owner in previousParents) }
    }

    suspend fun preview(target: SessionTarget, terminalOnly: Boolean): GatewayResult<BranchPlan> = try {
        if (target.session.parentUnresolved) refuse("parent relationship unresolved.")
        val members = mutableListOf<BranchMember>()
        val seen = mutableSetOf<SessionLifetime>()
        val checked = mutableMapOf<MachineHandle, SessionsResponse>()
        suspend fun visit(inbound: ParentRegistration?, previousParents: List<SessionLifetime>): Boolean {
            val ref = inbound?.registration?.child ?: target.lifetime
            val node = if (inbound == null) inspect(ref) else inspectChild(inbound, previousParents) ?: return false
            val current = node.target.lifetime(ref.machine)
            if (inbound == null && current != ref) refuse("session replaced. review the branch again.")
            if (!seen.add(current)) refuse("the branch changed. review it again.")
            if (node.pending) refuse("${node.name} has an unresolved child creation. nothing closed.")
            if (inbound == null && (node.target.root != target.session.open.target?.root || (!terminalOnly || target.session.direct) && node.target.paneId != target.session.activePaneId)) refuse("the selected pane changed. review the session again.")
            val machineName = credential(ref.machine).machine.label.text
            val obsolete = node.children.filterNot { visit(ParentRegistration(current, it), node.previous) }
            val expectedGeneration = if (inbound == null)
                target.session.closeGeneration(node.target.paneId) else null
            val row = closeRow(current, node.target, expectedGeneration, checked)
            val managed = row.closeWriter(current, terminalOnly)
            if (inbound == null && managed != null && managed != target.session.agent?.let(::PeerForeground))
                refuse("the managed writer changed. review it again.")
            members += BranchMember(current, node, machineName, inbound, obsolete, managed, row.closeGeneration(node.target.paneId))
            return true
        }
        visit(null, emptyList())
        GatewayResult.Success(BranchPlan(members, terminalOnly))
    } catch (lost: BranchFailure) { GatewayResult.Failure(lost.failure) }

    suspend fun close(
        plan: BranchPlan,
        changeInventory: suspend (MachineHandle, suspend () -> GatewayResult<TerminalClosure>) -> GatewayResult<TerminalClosure>,
    ): BranchOutcome {
        val closeId = operationId()
        val prepared = mutableListOf<BranchMember>()
        val outcomes = mutableMapOf<SessionLifetime, TerminalClosure>()
        val interrupts = mutableMapOf<SessionLifetime, TerminalInterrupt>()
        val failures = mutableMapOf<SessionLifetime, GatewayFailure>()
        var operationFailure: GatewayFailure? = null
        var parentCleanupFailure: GatewayFailure? = null
        val fenceFailures: List<CloseFenceFailure>
        try {
            val legacy = mutableMapOf<MachineHandle, SessionsResponse>()
            for (member in plan.members) {
                val row = closeRow(member.lifetime, member.node.target, member.generation, legacy)
                if (row.closeWriter(member.lifetime, plan.terminalOnly) != member.managed)
                    refuse("the managed writer changed. review it again.")
            }
            for (member in plan.members.asReversed()) {
                val ref = member.lifetime
                try {
                    change(ref, BranchRequest("prepare", ref.identityToken, closeId = closeId, mode = member.closeMode(plan.terminalOnly), expected = member.node))
                } catch (lost: BranchFailure) {
                    // Only an uncertain reply can have installed our fence.
                    if (!gatewayRefusedBeforeDispatch(lost.failure)) prepared += member
                    throw lost
                }
                prepared += member
            }
            for (member in plan.members) {
                for (stale in member.obsolete) {
                    if (inspectChild(ParentRegistration(member.lifetime, stale), member.node.previous) != null) refuse("the branch changed. review the targets again.")
                }
            }
            // Prune every obsolete registration before the first interrupt or terminal close.
            for (member in plan.members) {
                for (stale in member.obsolete) {
                    change(member.lifetime, BranchRequest("unlink", member.lifetime.identityToken, registration = stale, closeId = closeId))
                }
            }
            for (member in plan.members) {
                val ref = member.lifetime
                val host = credential(ref.machine)
                val result = changeInventory(ref.machine) {
                    if (member.closeMode(plan.terminalOnly) != "interrupt") {
                        when (val closed = GatewayClient.closeSession(host, ref, closeId, member.managed)) {
                            is GatewayResult.Failure -> closed
                            is GatewayResult.Success -> GatewayResult.Success(TerminalClosure.Closed)
                        }
                    } else when (val closed = GatewayClient.interruptAndCloseTerminal(host, ref, member.node.target, closeId)) {
                        is GatewayResult.Failure -> closed
                        is GatewayResult.Success -> {
                            interrupts[ref] = closed.value.interrupt
                            GatewayResult.Success(closed.value.terminal)
                        }
                    }
                }
                if (result is GatewayResult.Failure) {
                    failures[ref] = result.failure
                    val notSent = gatewayRefusedBeforeDispatch(result.failure)
                    outcomes[ref] = if (notSent) TerminalClosure.NotClosed else TerminalClosure.Unknown
                    if (member.closeMode(plan.terminalOnly) == "interrupt") interrupts[ref] = if (notSent) TerminalInterrupt.NotSent else TerminalInterrupt.Unknown
                    throw BranchFailure(result.failure)
                }
                val closed = result.requireSuccess()
                outcomes[ref] = closed
                if (closed != TerminalClosure.Closed) break
                if (member.node.relationship.parent != null) {
                    try {
                        inspect(ref)
                        refuse("${member.label} closed, but its host still resolves its lifetime. branch close stopped.")
                    } catch (lost: BranchFailure) {
                        if ((lost.failure as? GatewayFailure.Api)?.code != ApiErrorCode.SessionNotFound) throw lost
                    }
                }
                val inbound = member.inbound
                if (inbound != null) {
                    settle(inbound.parent) { current ->
                        change(current, BranchRequest("unlink", current.identityToken, registration = inbound.registration, closeId = closeId))
                    }
                } else if (member.node.relationship.parent != null) {
                    try {
                        unlinkFromParent(member.node.relationship.parent, ref, member.node.previous, member.node.relationship.revision)
                    } catch (lost: BranchFailure) {
                        parentCleanupFailure = lost.failure
                        break
                    }
                }
                if (interrupts[ref] == TerminalInterrupt.Unknown) break
            }
        } catch (lost: BranchFailure) {
            operationFailure = lost.failure
        } finally {
            fenceFailures = withContext(NonCancellable) {
                prepared.filter { outcomes[it.lifetime] != TerminalClosure.Closed }.map { member ->
                    async {
                        val ref = member.lifetime
                        try {
                            val released = withTimeoutOrNull(3_000) {
                                settle(ref) { current -> change(current, BranchRequest("release", current.identityToken, closeId = closeId)) }
                                true
                            }
                            if (released == true) null else CloseFenceFailure(member, GatewayFailure.Transport)
                        } catch (lost: BranchFailure) {
                            if ((lost.failure as? GatewayFailure.Api)?.code == ApiErrorCode.SessionNotFound) null
                            else CloseFenceFailure(member, lost.failure)
                        }
                    }
                }.awaitAll().filterNotNull()
            }
        }
        return BranchOutcome(plan, plan.members.map { BranchMemberOutcome(it, outcomes[it.lifetime], interrupts[it.lifetime], failures[it.lifetime]) },
            operationFailure, parentCleanupFailure, fenceFailures)
    }
}
