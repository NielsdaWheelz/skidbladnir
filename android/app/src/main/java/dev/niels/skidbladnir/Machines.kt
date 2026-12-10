package dev.niels.skidbladnir

import java.util.Locale
import java.io.IOException
import java.time.Instant
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.cancel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.job
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeoutOrNull

internal sealed interface ExecutionContext {
    val cwd: String? get() = null
    data class Local(override val cwd: String?, val agent: AgentRuntime?) : ExecutionContext
    data class Remote(val machine: PairedMachine, override val cwd: String?, val agent: RemoteAgent?) : ExecutionContext
    data object RemoteUnknown : ExecutionContext
}

internal sealed interface InventoryState {
    data object Reading : InventoryState
    data class Fresh(val snapshot: SessionsResponse) : InventoryState
    /** A mutation landed on this machine and the snapshot has not caught up with it yet. */
    data class Superseded(val snapshot: SessionsResponse, val requiredMutationFence: Long) : InventoryState
    data class Stale(val snapshot: SessionsResponse, val cause: GatewayFailure) : InventoryState
    data class Unreachable(val cause: GatewayFailure) : InventoryState
}

internal sealed interface MachineAccess {
    data object Ready : MachineAccess
    data object AuthRequired : MachineAccess
    data object IdentityChanged : MachineAccess
}

internal fun InventoryState.lastSnapshot(): SessionsResponse? = when (this) {
    is InventoryState.Fresh -> snapshot
    is InventoryState.Superseded -> snapshot
    is InventoryState.Stale -> snapshot
    InventoryState.Reading, is InventoryState.Unreachable -> null
}

/** The last observed state of [session]'s lifetime, if a snapshot holds it. */
internal fun InventoryState.observedSession(session: TmuxSession): TmuxSession? =
    lastSnapshot()?.sessions?.singleOrNull { it.sameLifetime(session) }

internal fun InventoryState.observedSessionAt(ref: SessionLifetime): TmuxSession? =
    lastSnapshot()?.sessions?.singleOrNull { it.lifetime(ref.machine) == ref }

/** Single owner of the read-failure downgrade: a failed read never discards another machine's facts. */
internal fun InventoryState.downgraded(cause: GatewayFailure): InventoryState = when (this) {
    is InventoryState.Fresh -> InventoryState.Stale(snapshot, cause)
    is InventoryState.Superseded -> InventoryState.Stale(snapshot, cause)
    is InventoryState.Stale -> InventoryState.Stale(snapshot, cause)
    InventoryState.Reading, is InventoryState.Unreachable -> InventoryState.Unreachable(cause)
}

internal data class MachineState(
    val machine: PairedMachine,
    val access: MachineAccess,
    val inventory: InventoryState,
    val pressure: PressureState,
    val remoteContexts: Map<String, ExecutionContext.Remote> = emptyMap(),
    val receivedAt: Instant? = null,
) {
    val canMutate: Boolean get() = when (access) {
        MachineAccess.Ready -> inventory is InventoryState.Fresh
        MachineAccess.AuthRequired, MachineAccess.IdentityChanged -> false
    }

    // Opening a retained row requires an exact v2 binding and the store that supplied it.
    fun observedVisit(target: SessionTarget): SessionTarget? {
        if (access != MachineAccess.Ready || target.machineHandle != machine.handle || target.session.openNotice != null) return null
        val snapshot = inventory.lastSnapshot() ?: return null
        val authority = snapshot.lifecycleAuthority ?: return null
        val live = target.lifecycleTarget() ?: return null
        if (live.address.host != authority.host || live.address.enrollment != authority.enrollment ||
            target.visitStore != null && target.visitStore != authority.storeIncarnation) return null
        return snapshot.sessions.asSequence().filter { it.sameLifetime(target.session) }
            .map { SessionTarget(machine.handle, it, authority.storeIncarnation) }
            .singleOrNull { it.lifecycleTarget() == live }
    }

    fun inventoryFailed(cause: GatewayFailure): MachineState = copy(inventory = inventory.downgraded(cause))
}

internal fun MachineState.executionContext(session: TmuxSession, observed: TmuxSession?): ExecutionContext {
    val current = observed.takeIf { inventory is InventoryState.Fresh }
    val row = current ?: session
    return if (row.connection == null) ExecutionContext.Local(row.cwd, row.identityAgent)
    else if (access == MachineAccess.Ready && current != null)
        remoteContexts[session.identityToken] ?: ExecutionContext.RemoteUnknown
    else ExecutionContext.RemoteUnknown
}

/** Same bearer to the same origin: machine state, forge drafts and the open terminal survive a fleet change. */
internal fun sameAuthority(a: MachineCredential?, b: MachineCredential?): Boolean =
    a != null && b != null && a.machine.handle == b.machine.handle && a.bearer == b.bearer && a.machine.origin == b.machine.origin

/** The installed roster is keyed by handle. A repeated handle in the incoming view cannot retain approval. */
internal fun authorityChanges(before: Collection<MachineCredential>, after: List<MachineCredential>): Set<MachineHandle> {
    val remaining = before.associateByTo(mutableMapOf()) { it.machine.handle }
    return buildSet {
        for (credential in after) {
            val handle = credential.machine.handle
            if (!sameAuthority(remaining.remove(handle), credential)) add(handle)
        }
        addAll(remaining.keys)
    }
}

/** What a mutation reserves at submit: nothing (ordered only), a fresh inventory, or that plus a metadata fence. */
internal enum class Reservation { None, Inventory, Metadata }

// tmux and host pressure expose no push; the product fixes a five-second foreground cadence.
private const val CADENCE_MILLIS = 5_000L

/** One machine's serial order of mutations and inventory reads. kotlinx Mutex is fair, so the lane is FIFO. */
internal class MachineLane {
    val mutex = Mutex()
    var reserved = 0L
    var completed = 0L
    var closeFence = 0L

    fun <T> dispatch(scope: CoroutineScope, fence: Long, call: suspend () -> GatewayResult<T>) = scope.async(start = CoroutineStart.UNDISPATCHED) {
        mutex.withLock {
            try { call() } finally { completed = fence }
        }
    }
}

internal class MachineLanes {
    private val lanes = mutableMapOf<MachineHandle, MachineLane>()
    operator fun get(handle: MachineHandle): MachineLane = lanes.getOrPut(handle, ::MachineLane)
}

/** A watch hint or an explicit refresh during a read owes one successor. Only explicit refreshes show progress. */
private enum class InventoryRead(val awaited: Boolean) { Idle(false), Periodic(false), Awaited(true), QueuedPassive(false), Queued(true) }

/** One foreground span's polling of one credential; cancelling [scope] drops every read and completion it owns. */
private class Poll(val credential: MachineCredential, val scope: CoroutineScope) {
    var read = InventoryRead.Idle
    var pressureReading = false
    var contexts: Job? = null
    var currentRevision: LifecycleCurrentRevision? = null
    var currentSubscription = 0L
    var retry: Job? = null
    var backoff = CADENCE_MILLIS
}

/**
 * The phone's machine runtime: per-machine polling, serial mutation lanes and their fences,
 * awaited reads and remote contexts. Main-confined: [app] dispatches on the main thread and
 * nothing here leaves it except suspended http.
 *
 * Two lifetimes: a dispatched mutation's http call lives in [app] and holds its lane until the
 * gateway answers, so no later read overtakes it; its completion, and every read, lives in the
 * poll's scope, which background, credential change and access loss cancel.
 */
internal class Machines(
    private val app: CoroutineScope,
    private val listener: Listener,
    private val lanes: MachineLanes,
) {
    interface Listener {
        /** A machine fact changed outside an accepted inventory read. */
        fun changed()
        fun inventoryReadStarting()
        /** A read was applied as Fresh; publish it before reconciling editors. */
        fun inventoryRead(handle: MachineHandle)
        /** The machine is already downgraded and unpolled. */
        fun accessLost(handle: MachineHandle, failure: GatewayFailure.Api)
    }

    private val credentials = mutableMapOf<MachineHandle, MachineCredential>()
    private val states = mutableMapOf<MachineHandle, MachineState>()
    private val polls = mutableMapOf<MachineHandle, Poll>()
    private val metadataFences = mutableMapOf<MachineHandle, Long>()
    private var foreground: CoroutineScope? = null

    val all: List<MachineState> get() = states.values.sortedBy { it.machine.label.text.lowercase(Locale.ROOT) }

    /** An awaited read is outstanding. */
    val refreshing: Boolean get() = polls.values.any { it.read.awaited }

    /** No Ready machine is still on its first read. */
    val settled: Boolean get() = states.values.none {
        it.access == MachineAccess.Ready && it.inventory == InventoryState.Reading
    }

    operator fun get(handle: MachineHandle): MachineState? = states[handle]
    fun credential(handle: MachineHandle): MachineCredential? = credentials[handle]
    fun credentials(): List<MachineCredential> = credentials.values.toList()
    fun polled(handle: MachineHandle): Boolean = handle in polls
    fun canMutate(handle: MachineHandle): Boolean = handle in polls && states[handle]?.canMutate == true

    /** Polls every Ready machine with an origin. */
    fun start(foreground: CoroutineScope) {
        this.foreground = foreground
        for (credential in credentials.values.toList()) {
            if (states[credential.machine.handle]?.access == MachineAccess.Ready) startPoll(credential)
        }
        listener.changed()
    }

    fun stop() {
        foreground = null
        polls.values.forEach { it.scope.cancel() }
        polls.clear()
        metadataFences.clear()
        listener.changed()
    }

    /** Unchanged authority keeps its state; a changed credential restarts its poll. */
    fun install(stored: List<MachineCredential>, changed: Set<MachineHandle> = authorityChanges(credentials.values, stored)) {
        val next = stored.sortedBy { it.machine.label.text.lowercase(Locale.ROOT) }.associate { credential ->
            val handle = credential.machine.handle
            val current = states[handle]
            handle to when {
                current != null && handle !in changed -> current.copy(machine = credential.machine)
                // Shown, never reachable: no request is ever made without an origin.
                credential.machine.origin == null -> MachineState(credential.machine, MachineAccess.Ready,
                    InventoryState.Unreachable(GatewayFailure.Transport), PressureState(failed = true))
                else -> MachineState(credential.machine, MachineAccess.Ready, InventoryState.Reading, PressureState())
            }
        }
        changed.forEach(::stopPoll)
        credentials.clear()
        stored.forEach { credentials[it.machine.handle] = it }
        states.clear()
        states.putAll(next)
        if (foreground != null) {
            for (credential in stored) {
                val handle = credential.machine.handle
                if (handle !in polls && states.getValue(handle).access == MachineAccess.Ready) startPoll(credential)
            }
        }
        listener.changed()
    }

    /** A fleet (re)connect: every machine starts over. */
    fun replace(connected: List<MachineCredential>) {
        polls.keys.toList().forEach(::stopPoll)
        credentials.clear()
        states.clear()
        install(connected)
    }

    /** Each listed machine owns one awaited read; publish their combined refresh state once. */
    fun refresh(handles: Set<MachineHandle> = polls.keys): Boolean {
        var requested = false
        for (handle in handles) {
            val poll = polls[handle] ?: continue
            requestRead(poll, awaited = true)
            requested = true
        }
        if (requested) listener.changed()
        return requested
    }

    fun refresh(handle: MachineHandle) = refresh(setOf(handle))

    /** Callers admit through [canMutate] in the same main-thread step, so the poll exists. */
    fun <T> mutate(
        handle: MachineHandle,
        reservation: Reservation,
        call: suspend (MachineCredential) -> GatewayResult<T>,
        beforeAccessLoss: ((GatewayFailure.Api) -> Unit)? = null,
        complete: (fence: Long, result: GatewayResult<T>) -> Unit,
    ) {
        val poll = checkNotNull(polls[handle])
        val (fence, outcome) = dispatch(handle, reservation) { call(poll.credential) }
        poll.scope.launch {
            val result = outcome.await()
            if (result is GatewayResult.Failure && accessFailure(handle, result.failure, beforeAccessLoss)) return@launch
            complete(fence, result)
        }
    }

    private fun <T> dispatch(handle: MachineHandle, reservation: Reservation, call: suspend () -> GatewayResult<T>):
        Pair<Long, Deferred<GatewayResult<T>>> {
        val lane = lanes[handle]
        val fence = ++lane.reserved
        when (reservation) {
            Reservation.None -> Unit
            Reservation.Inventory -> supersede(handle, fence)
            Reservation.Metadata -> {
                check(metadataFences.put(handle, fence) == null)
                supersede(handle, fence)
            }
        }
        return fence to lane.dispatch(app, fence, call)
    }

    /** One lane read outside coalescing, applied like a poll read; access loss is routed instead of [complete]. */
    fun read(handle: MachineHandle, complete: suspend (GatewayResult<SessionsResponse>) -> Unit): Job? {
        val poll = polls[handle] ?: return null
        return poll.scope.launch { complete(readInLane(poll)) }
    }

    /** A poll-scoped request outside the lane; access loss is routed before [complete]. Null when unpolled. */
    fun <T> request(
        handle: MachineHandle,
        call: suspend (MachineCredential) -> GatewayResult<T>,
        complete: (GatewayResult<T>) -> Unit,
    ): Job? {
        val poll = polls[handle] ?: return null
        return poll.scope.launch {
            val result = call(poll.credential)
            if (result is GatewayResult.Failure && accessFailure(handle, result.failure)) return@launch
            complete(result)
        }
    }

    /** Unauthenticated and machine identity mismatch end the machine's access and its polling. */
    fun accessFailure(
        handle: MachineHandle, failure: GatewayFailure, beforeDrop: ((GatewayFailure.Api) -> Unit)? = null,
    ): Boolean {
        val api = failure as? GatewayFailure.Api ?: return false
        val access = when (api.code) {
            ApiErrorCode.Unauthenticated -> MachineAccess.AuthRequired
            ApiErrorCode.MachineIdentityMismatch -> MachineAccess.IdentityChanged
            else -> return false
        }
        beforeDrop?.invoke(api)
        clearObservation(handle, access, api)
        return true
    }

    private fun clearObservation(handle: MachineHandle, access: MachineAccess, failure: GatewayFailure.Api) {
        stopPoll(handle)
        update(handle) {
            MachineState(it.machine, access, InventoryState.Unreachable(failure), PressureState(failed = true))
        }
        listener.accessLost(handle, failure)
    }

    /** A definite rejection: the reserved mutation changed nothing. */
    fun settle(handle: MachineHandle) = update(handle) { machine ->
        val inventory = machine.inventory as? InventoryState.Superseded ?: return@update machine
        if (polls[handle]?.currentRevision?.epoch == inventory.snapshot.lifecycleRevision?.epoch)
            machine.copy(inventory = InventoryState.Fresh(inventory.snapshot))
        else machine
    }

    fun settleMetadata(handle: MachineHandle, fence: Long) {
        if (metadataFences[handle] != fence) return
        metadataFences.remove(handle)
        update(handle) { machine ->
            val inventory = machine.inventory
            if (inventory is InventoryState.Superseded && inventory.requiredMutationFence == fence &&
                polls[handle]?.currentRevision?.epoch == inventory.snapshot.lifecycleRevision?.epoch
            ) machine.copy(inventory = InventoryState.Fresh(inventory.snapshot))
            else machine
        }
    }

    fun fail(handle: MachineHandle, failure: GatewayFailure) {
        polls[handle]?.contexts?.cancel()
        update(handle) { it.inventoryFailed(failure).copy(remoteContexts = emptyMap()) }
    }

    /** A closed lifetime leaves the snapshot before the read that confirms it. */
    fun forget(target: LifecycleLiveTarget) {
        val host = target.address.host
        lanes[host].closeFence++
        polls[host]?.contexts?.cancel()
        update(host) { machine ->
            val snapshot = machine.inventory.lastSnapshot() ?: return@update machine
            val trimmed = snapshot.copy(sessions = snapshot.sessions.mapNotNull { row ->
                if (target !in row.lifecycleTargets) row
                else row.lifecycleTargets.filterNot { it == target }.takeIf { it.isNotEmpty() }
                    ?.let { row.copy(lifecycleTargets = it) }
            })
            machine.copy(remoteContexts = machine.remoteContexts - target.lifecycleLifetime().identityToken, inventory = when (val inventory = machine.inventory) {
                is InventoryState.Fresh -> InventoryState.Fresh(trimmed)
                is InventoryState.Superseded -> InventoryState.Superseded(trimmed, inventory.requiredMutationFence)
                is InventoryState.Stale -> InventoryState.Stale(trimmed, inventory.cause)
                InventoryState.Reading, is InventoryState.Unreachable -> inventory
            })
        }
    }

    private fun startPoll(credential: MachineCredential) {
        val span = foreground ?: return
        if (credential.machine.origin == null) return
        val handle = credential.machine.handle
        stopPoll(handle)
        val poll = Poll(credential, CoroutineScope(span.coroutineContext + Job(span.coroutineContext.job)))
        polls[handle] = poll
        poll.scope.launch {
            var backoff = CADENCE_MILLIS
            while (true) {
                try {
                    GatewayClient.watchLifecycleCurrent(credential).collect { revision ->
                        backoff = CADENCE_MILLIS
                        val previous = poll.currentRevision
                        if (previous?.epoch != revision.epoch) poll.currentSubscription++
                        poll.currentRevision = revision
                        val fresh = states[handle]?.inventory as? InventoryState.Fresh
                        if (fresh != null && fresh.snapshot.lifecycleRevision?.epoch != revision.epoch) {
                            update(handle) { it.copy(inventory = InventoryState.Superseded(fresh.snapshot, lanes[handle].completed)) }
                        }
                        if (previous?.epoch != revision.epoch || poll.retry?.isActive != true) requestRead(poll, awaited = false)
                    }
                } catch (e: IOException) {
                    currentCoroutineContext().ensureActive()
                    val failure = (e as? WatchFailure)?.failure ?: GatewayFailure.Transport
                    if (accessFailure(handle, failure)) return@launch
                    poll.currentSubscription++
                    poll.currentRevision = null
                    fail(handle, failure)
                }
                delay(backoff)
                backoff = (backoff * 2).coerceAtMost(30_000L)
            }
        }
        poll.scope.launch {
            while (true) {
                readPressure(handle, poll)
                delay(CADENCE_MILLIS)
            }
        }
    }

    private fun stopPoll(handle: MachineHandle) {
        polls.remove(handle)?.scope?.cancel()
        metadataFences.remove(handle)
    }

    /** Coalesce watch hints and explicit refreshes into a single trailing read. */
    private fun requestRead(poll: Poll, awaited: Boolean) {
        if (poll.read != InventoryRead.Idle) {
            poll.read = if (awaited || poll.read.awaited) InventoryRead.Queued else InventoryRead.QueuedPassive
            return
        }
        poll.read = if (awaited) InventoryRead.Awaited else InventoryRead.Periodic
        poll.scope.launch {
            listener.inventoryReadStarting()
            val subscription = poll.currentSubscription
            val prior = states[poll.credential.machine.handle]?.inventory?.lastSnapshot()?.lifecycleRevision
            val result = readInLane(poll)
            poll.retry?.cancel()
            val version = (result as? GatewayResult.Success)?.value?.lifecycleRevision
            val pending = poll.currentRevision
            val behind = pending != null && version != null && version.epoch == pending.epoch && version.revision < pending.revision
            val replaced = pending != null && subscription != poll.currentSubscription
            val retryLater = pending != null && !replaced && (result is GatewayResult.Failure || behind && version == prior)
            if (retryLater) {
                val wait = poll.backoff
                poll.backoff = (wait * 2).coerceAtMost(30_000L)
                poll.retry = poll.scope.launch {
                    delay(wait)
                    if (poll.currentRevision != null) requestRead(poll, awaited = false)
                }
            } else if (result is GatewayResult.Success) poll.backoff = CADENCE_MILLIS
            val finished = poll.read
            poll.read = InventoryRead.Idle
            if (finished == InventoryRead.Queued || !retryLater && (finished == InventoryRead.QueuedPassive || behind || replaced))
                requestRead(poll, awaited = finished.awaited)
            listener.changed()
        }
    }

    /** Access loss inside the lane cancels the poll, so this returns only while the poll lives. */
    private suspend fun readInLane(poll: Poll): GatewayResult<SessionsResponse> {
        val handle = poll.credential.machine.handle
        val lane = lanes[handle]
        while (true) {
            val subscription = poll.currentSubscription
            val closeFence = lane.closeFence
            val (fence, result) = lane.mutex.withLock { lane.completed to GatewayClient.readLifecycleCurrent(poll.credential) }
            currentCoroutineContext().ensureActive()
            // Access belongs to the live credential even if this inventory predates a close.
            if (subscription != poll.currentSubscription) return GatewayResult.Failure(GatewayFailure.Transport)
            val newest = poll.currentRevision
            if (result is GatewayResult.Success && newest != null) {
                val version = result.value.lifecycleRevision ?: return GatewayResult.Failure(GatewayFailure.Transport)
                if (version.epoch != newest.epoch) return GatewayResult.Failure(GatewayFailure.Transport)
                val prior = states[handle]?.inventory?.lastSnapshot()?.lifecycleRevision
                if (prior != null && prior.epoch == version.epoch && version.revision < prior.revision)
                    return GatewayResult.Failure(GatewayFailure.Transport)
            }
            when (result) {
                is GatewayResult.Failure -> accessFailure(handle, result.failure)
                is GatewayResult.Success -> {
                    val previous = states[handle]?.inventory?.lastSnapshot()?.lifecycleAuthority
                    val current = result.value.lifecycleAuthority
                    if (result.value.machine.handle != handle || previous != null && previous.enrollment != current?.enrollment)
                        accessFailure(handle, identityMismatch())
                    else if (previous != null && previous.storeIncarnation != current?.storeIncarnation) {
                        clearObservation(handle, MachineAccess.Ready, gatewayApiFailure("SessionStoreChanged", "session store changed · refreshing sessions"))
                        startPoll(poll.credential)
                    }
                }
            }
            currentCoroutineContext().ensureActive()
            if (closeFence != lane.closeFence) continue
            applyRead(handle, fence, result)
            currentCoroutineContext().ensureActive()
            return result
        }
    }

    /** [fence] is the lane's completed mutation fence when the read started. */
    private fun applyRead(handle: MachineHandle, fence: Long, result: GatewayResult<SessionsResponse>) {
        val machine = states[handle] ?: return
        val inventory = machine.inventory
        // Started before a reserved mutation finished: it may not show that mutation.
        if (inventory is InventoryState.Superseded && fence < inventory.requiredMutationFence) return
        when (result) {
            is GatewayResult.Failure -> {
                polls[handle]?.contexts?.cancel()
                // A satisfied metadata fence waits for its own read; a failed read does not downgrade it.
                if (metadataFences[handle]?.let { fence >= it } != true) fail(handle, result.failure)
            }
            is GatewayResult.Success -> {
                val response = result.value
                states[handle] = machine.copy(
                    access = MachineAccess.Ready,
                    inventory = InventoryState.Fresh(response), receivedAt = Instant.now(),
                    remoteContexts = carried(machine.remoteContexts, inventory.lastSnapshot(), response),
                )
                metadataFences[handle]?.let { if (fence >= it) metadataFences.remove(handle) }
                listener.inventoryRead(handle)
                resolveContexts(handle, response)
            }
        }
    }

    /** A resolved remote context stays valid while its session keeps the same tmux id and connection. */
    private fun carried(
        contexts: Map<String, ExecutionContext.Remote>,
        from: SessionsResponse?,
        to: SessionsResponse,
    ): Map<String, ExecutionContext.Remote> = contexts.filterKeys { token ->
        val old = from?.sessions?.firstOrNull { it.identityToken == token }
        val now = to.sessions.firstOrNull { it.identityToken == token }
        old != null && now != null && old.tmuxId == now.tmuxId && old.connection == now.connection
    }

    private fun supersede(handle: MachineHandle, fence: Long) {
        polls[handle]?.contexts?.cancel()
        update(handle) { machine ->
            val inventory = machine.inventory as? InventoryState.Fresh ?: return@update machine
            machine.copy(inventory = InventoryState.Superseded(inventory.snapshot, fence))
        }
    }

    private fun readPressure(handle: MachineHandle, poll: Poll) {
        if (poll.pressureReading) return
        poll.pressureReading = true
        poll.scope.launch {
            val result = GatewayClient.readPressure(poll.credential)
            poll.pressureReading = false
            when (result) {
                is GatewayResult.Success -> update(handle) { it.copy(pressure = PressureState(result.value)) }
                is GatewayResult.Failure -> if (!accessFailure(handle, result.failure)) {
                    update(handle) { it.copy(pressure = it.pressure.copy(failed = true)) }
                }
            }
        }
    }

    /**
     * Follows each connected session through at most eight peer hops to the machine that runs it,
     * within one two-second budget per pass; partial results are kept. Cancelling the job is the fence.
     */
    private fun resolveContexts(handle: MachineHandle, inventory: SessionsResponse) {
        val poll = polls[handle] ?: return
        poll.contexts?.cancel()
        if (inventory.sessions.none { it.connection?.id != null }) return
        val peers = credentials.values.filter { it.machine.origin != null }
        val closeFences = peers.associate { it.machine.handle to lanes[it.machine.handle].closeFence }
        poll.contexts = poll.scope.launch {
            val found = mutableMapOf<String, ExecutionContext.Remote>()
            val lookups = mutableMapOf<String, Pair<PairedMachine, TerminalContext>?>()
            // Exactly one peer must claim the connection id; none or several is unknown.
            suspend fun lookup(id: String): Pair<PairedMachine, TerminalContext>? {
                if (id in lookups) return lookups[id]
                val match = coroutineScope {
                    peers.map { peer ->
                        async { (GatewayClient.readTerminalContext(peer, id) as? GatewayResult.Success)?.let { peer.machine to it.value } }
                    }.awaitAll().filterNotNull().singleOrNull()
                }
                lookups[id] = match
                return match
            }
            withTimeoutOrNull(2_000) {
                for (session in inventory.sessions) {
                    var connection = session.connection
                    val seen = mutableSetOf<String>()
                    while (seen.size < 8) {
                        val id = connection?.id ?: break
                        if (!seen.add(id)) break
                        val (machine, context) = lookup(id) ?: break
                        if (context.connection == null) {
                            found[session.identityToken] = ExecutionContext.Remote(machine, context.cwd, context.agent)
                            break
                        }
                        connection = context.connection
                    }
                }
            }
            currentCoroutineContext().ensureActive()
            if (peers != credentials.values.filter { it.machine.origin != null } ||
                closeFences.any { (peer, fence) -> lanes[peer].closeFence != fence }) return@launch
            update(handle) { machine ->
                val current = machine.inventory as? InventoryState.Fresh ?: return@update machine
                machine.copy(remoteContexts = carried(found, inventory, current.snapshot))
            }
        }
    }

    private fun update(handle: MachineHandle, transform: (MachineState) -> MachineState) {
        val machine = states[handle] ?: return
        states[handle] = transform(machine)
        listener.changed()
    }

    private fun identityMismatch() =
        GatewayFailure.Api(code = ApiErrorCode.MachineIdentityMismatch, message = "The machine identity changed. Fleet reset is required.")
}
