package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.io.File
import java.time.Instant
import java.util.UUID
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class TriageAction(
    val machine: MachineHandle,
    val thread: String,
    val body: JsonObject,
    val seen: ConversationVisibility,
    val id: String = UUID.randomUUID().toString(),
    val sending: Boolean = false,
) {
    val operation get() = body.word("operation").orEmpty()
    val path get() = listOf("app-conversations", thread, "lifecycle")
    fun pending(): VisibilityReceipt {
        val visible = if (operation == "settle") seen.copy(state = "settled", pinnedAt = null, snoozedUntil = null)
            else seen.copy(state = "snoozed", snoozedUntil = body.word("until"))
        return VisibilityReceipt(id, thread, "queued", visible, "Waiting to sync")
    }
}

internal fun visibilityChange(operation: String, selection: SavedVisibilityScope?, until: String? = null) = buildJsonObject {
    put("operation", operation)
    if (selection != null) put("selection", buildJsonObject {
        put("profile", selection.profile)
        put("account", selection.account)
        put("cwd", selection.cwd)
    })
    if (until != null) put("until", until)
    if (operation == "delete") put("confirm", true)
}

private val inverse = mapOf("settle" to "unsettle", "snooze" to "unsnooze", "unpin" to "pin", "archive" to "restore")

internal class ConversationTriage(private val gateway: ReviewGateway, private val directory: File, private val app: CoroutineScope) {
    private val pendingByMachine = mutableStateMapOf<MachineHandle, Map<String, TriageAction>>()
    fun queued(machine: MachineHandle) = pendingByMachine[machine].orEmpty()
    private val locks = mutableMapOf<MachineHandle, Mutex>()
    private fun lock(machine: MachineHandle) = locks.getOrPut(machine) { Mutex() }
    private fun file(machine: MachineHandle) = PrivateFile(File(directory, "conversation-triage/${machine.encoded}.json"))
    private suspend fun load(machine: MachineHandle): MutableMap<String, TriageAction> = withContext(Dispatchers.IO) {
        file(machine).read()?.let { productJson.decodeFromString<MutableMap<String, TriageAction>>(it.decodeToString()) } ?: mutableMapOf()
    }
    private suspend fun store(machine: MachineHandle, entries: Map<String, TriageAction>) {
        withContext(Dispatchers.IO) { file(machine).write(productJson.encodeToString(entries).encodeToByteArray()) }
        pendingByMachine[machine] = entries.toMap()
    }

    private suspend fun observe(action: TriageAction): VisibilityReceipt {
        val receipt = gateway.read<VisibilityReceipt>(action.machine, "GET", action.path + action.id)
        check(receipt.id == action.id && receipt.thread == action.thread &&
            (receipt.state in setOf("applied", "refused") || action.operation == "regenerate-title" && receipt.titleOutcome == "pending" && receipt.state == "pending"))
        return receipt
    }

    private suspend fun send(action: TriageAction): VisibilityReceipt {
        val reply = gateway.read<VisibilityReceipt>(action.machine, "PUT", action.path + action.id, action.body)
        check(reply.thread == action.thread && reply.id == action.id && (reply.state in setOf("applied", "refused") || action.operation=="regenerate-title" && reply.state=="pending" && reply.titleOutcome=="pending"))
        return reply
    }
    suspend fun pending(machine: MachineHandle, thread: String) = lock(machine).withLock { load(machine)[thread]?.pending() }
    suspend fun apply(action: TriageAction): VisibilityReceipt = lock(action.machine).withLock {
        val machine = action.machine
        val entries = load(machine)
        val queued = entries[action.thread]
        val undoOf = action.body.word("undoOf")
        if (undoOf != null && queued != null && undoOf == queued.id) {
            if (!queued.sending) {
                entries.remove(action.thread)
                store(machine, entries)
                return@withLock VisibilityReceipt(action.id, action.thread, "applied", queued.seen, "Cancelled on this device")
            }
        }
        if (queued != null && queued.sending && queued.id != action.id) send(queued)
        val seen = if (queued != null && !queued.sending) queued.seen else action.seen
        val canQueue = seen.triageStamp != null && (action.operation == "settle" && seen.canQueueSettle ||
            action.operation == "snooze" && seen.canQueueSnooze)
        var bound = action
        if (canQueue) {
            val live = try {
                gateway.read<ConversationVisibility>(machine, "GET", action.path)
                true
            } catch (e: ReviewCallFailure) {
                if (!e.transport) throw e
                false
            }
            if (!live && queued?.operation == "settle" && action.operation == "snooze")
                return@withLock VisibilityReceipt(action.id, action.thread, "refused", seen, "Settlement is waiting to sync")
            bound = if (queued?.id == action.id) queued.copy(sending = queued.sending || live) else
                action.copy(seen=seen, body = JsonObject(action.body + buildJsonObject { put("expectedTriage", seen.triageStamp) }), sending = live)
            entries[action.thread] = bound
            store(machine, entries)
            if (!live) return@withLock bound.pending()
        }
        val reply = try { send(bound) } catch (e: ReviewCallFailure) {
            if (canQueue && (e.transport || e.wireCode == "LifecycleUnknown")) return@withLock bound.pending()
            throw e
        }
        if (canQueue || queued != null && reply.state == "applied" && action.operation in listOf("unsettle","unsnooze","archive","delete","pin")) {
            entries.remove(action.thread)
            store(machine, entries)
        }
        reply
    }

    private val syncing = mutableSetOf<MachineHandle>()
    fun sync(machine: MachineHandle, updated: () -> Unit) {
        if (!syncing.add(machine)) return
        app.launch {
            try {
                lock(machine).withLock {
                    val entries = load(machine)
                    pendingByMachine[machine] = entries.toMap()
                    for ((thread, action) in entries.toMap()) {
                        try {
                            val applied = if (!action.sending) false else try {
                                observe(action)
                                true
                            } catch(e:ReviewCallFailure){
                                if(e.wireCode!="LifecycleNotFound") throw e
                                false
                            }
                            if (!applied) {
                                val current = gateway.read<ConversationVisibility>(machine, "GET", action.path)
                                val future = action.body.word("until")?.let { Instant.parse(it).isAfter(Instant.now()) } ?: true
                                if (current.triageStamp == action.body.word("expectedTriage") && future) {
                                    entries[thread] = action.copy(sending = true)
                                    store(machine, entries)
                                    send(action)
                                }
                            }
                        } catch (e: ReviewCallFailure) {
                            if (e.wireCode != "LifecycleUnavailable") continue
                        }
                        entries.remove(thread)
                        store(machine, entries)
                        updated()
                    }
                }
            } catch (e: kotlinx.coroutines.CancellationException) { throw e }
            catch (_: Exception) {
                summary = "Could not verify pending conversation changes. The next connection will check again."
            } finally { syncing.remove(machine) }
        }
    }

    private var clearSummary: Job? = null
    private var expiry: Job? = null
    private var claims by mutableStateOf(emptyList<TriageAction>())
    val latest get() = claims.lastOrNull()?.let { last -> claims.takeLastWhile { it.operation == last.operation } }.orEmpty()
    fun remembered(action: TriageAction) {
        claims = claims.filterNot { old ->
            old.machine == action.machine && old.thread == action.thread && (action.operation == old.operation || action.operation == "reorder-pinned" && old.operation == "unpin" ||
                action.operation == inverse[old.operation] || action.operation in setOf("settle","archive","delete") ||
                action.operation == "pin" && old.operation != "archive")
        }
        if (action.operation !in inverse || action.body.word("undoOf") != null) return
        claims += action
        expiry?.cancel()
        expiry = app.launch { delay(5000); claims = emptyList() }
    }

    fun claimUndo(): List<TriageAction> {
        val group = latest
        claims = claims.dropLast(group.size)
        return group.map { source ->
            val body = buildJsonObject {
                put("operation", inverse.getValue(source.operation))
                put("undoOf", source.id)
                source.body["selection"]?.let { put("selection", it) }
            }
            TriageAction(source.machine, source.thread, body, source.seen)
        }
    }
    var summary by mutableStateOf("")
        private set
    var retry by mutableStateOf(emptyList<TriageAction>())
        private set
    var busy by mutableStateOf(false)
        private set
    fun run(actions: List<TriageAction>, changed: () -> Unit) {
        if (busy || actions.isEmpty()) return
        val previous = retry.map { it.id }.toSet()
        busy = true
        retry = emptyList()
        clearSummary?.cancel()
        app.launch {
            var applied = 0
            var pending = 0
            var unchanged = 0
            val failures = mutableListOf<String>()
            val results = mutableListOf<Pair<TriageAction, VisibilityReceipt>>()
            fun unconfirmed(action: TriageAction) {
                failures += "${action.thread} · unconfirmed"
                retry += action
            }
            try {
                for (action in actions) {
                    try {
                        val result = if (action.operation == "regenerate-title" && action.id in previous) {
                            try {
                                observe(action)
                            } catch (failure: ReviewCallFailure) {
                                if (failure.wireCode != "LifecycleNotFound") throw failure
                                apply(action)
                            }
                        } else apply(action)
                        results += action to result
                    } catch (cancelled: kotlinx.coroutines.CancellationException) {
                        throw cancelled
                    } catch (_: Exception) {
                        unconfirmed(action)
                    }
                }
                for ((action, first) in results) {
                    try {
                        var reply = first
                        while (reply.state == "pending") {
                            delay(500)
                            reply = observe(action)
                        }
                        when {
                            reply.state == "refused" -> failures += "${action.thread} · ${reply.reason}"
                            reply.titleOutcome == "unchanged" -> unchanged++
                            else -> {
                                if (reply.state == "queued") pending++ else applied++
                                remembered(action)
                            }
                        }
                    } catch (cancelled: kotlinx.coroutines.CancellationException) {
                        throw cancelled
                    } catch (_: Exception) {
                        unconfirmed(action)
                    }
                }
                summary = buildList {
                    add("Applied $applied")
                    if (unchanged > 0) add("unchanged $unchanged")
                    if (pending > 0) add("waiting to sync $pending")
                    if (failures.isNotEmpty()) add("failed ${failures.size} · ${failures.joinToString()}")
                }.joinToString(" · ")
                if (failures.isEmpty()) clearSummary = app.launch { delay(5000); summary = "" }
                changed()
            } finally {
                busy = false
            }
        }
    }
}
