package dev.niels.skidbladnir

import android.os.SystemClock
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Modifier
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.ResolverStyle
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class ConversationVisibility(
    val state: String,
    val autoSettleDisabled: Boolean = false,
    val triageStamp: String? = null,
    val canQueueSettle: Boolean = false,
    val canQueueSnooze: Boolean = false,
    val pinnedAt: String? = null,
    val pinOrderKey: String? = null,
    val activeOrderKey: String? = null,
    val snoozedUntil: String? = null,
    val observedAt: String? = null,
    val latestRunId: String? = null,
    val read: Boolean? = null,
    val completedRevision: String? = null,
) {
    val label: String
        get() {
            if (state != "snoozed" || snoozedUntil == null) return state.replaceFirstChar(Char::uppercase)
            val wake = runCatching { Instant.parse(snoozedUntil).atZone(ZoneId.systemDefault()) }.getOrNull()
            return wake?.format(DateTimeFormatter.ofPattern("'Snoozed until' EEE d MMM HH:mm")) ?: "Snoozed"
        }
}

@Serializable
internal data class VisibilityReceipt(
    val id: String,
    val thread: String,
    val state: String,
    val lifecycle: ConversationVisibility,
    val reason: String? = null,
    val titleOutcome: String? = null,
)

internal data class SavedVisibilityScope(val profile: String, val account: String, val cwd: String)

@Composable
internal fun ConversationVisibilityButton(
    gateway: ReviewGateway,
    machine: MachineHandle,
    thread: String,
    initial: ConversationVisibility,
    enabled: Boolean = true,
    selection: SavedVisibilityScope? = null,
    onOpenChanged: (Boolean) -> Unit = {},
    onChanged: () -> Unit = {},
) {
    var opened by rememberSaveable(machine.encoded, thread) { mutableStateOf(false) }
    var id by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var pending by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var wake by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var expected by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var clock by remember(machine.encoded, thread) { mutableStateOf<Instant?>(Instant.now()) }
    var sampled by remember(machine.encoded, thread) { mutableLongStateOf(SystemClock.elapsedRealtime()) }
    var entry by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var selected by remember(machine.encoded, thread) { mutableStateOf(initial) }
    var busy by remember(machine.encoded, thread) { mutableStateOf(false) }
    var confirmDelete by rememberSaveable(machine.encoded, thread) { mutableStateOf(false) }
    var custom by remember(machine.encoded, thread) { mutableStateOf(false) }
    var missing by remember(machine.encoded, thread) { mutableStateOf(false) }
    var notice by remember(machine.encoded, thread) { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    val path = listOf("app-conversations", thread, "lifecycle")
    val openChanged by rememberUpdatedState(onOpenChanged)
    DisposableEffect(machine.encoded, thread, opened) {
        openChanged(opened)
        onDispose { if (opened) openChanged(false) }
    }

    fun check(op: String = "", at: String = "", observe: Boolean = false) {
        if (busy) return
        if (op.isNotEmpty()) {
            id = UUID.randomUUID().toString()
            pending = op
            wake = at
            expected = when (op) {
                "settle" -> selected.latestRunId.orEmpty()
                "mark-read", "mark-unread" -> selected.completedRevision.orEmpty()
                else -> ""
            }
        }
        busy = true
        missing = false
        scope.launch {
            try {
                if (id.isEmpty()) {
                    val local = gateway.triage.pending(machine, thread)
                    selected = local?.lifecycle ?: gateway.read(machine, "GET", path)
                    if (local==null) {
                        clock = selected.observedAt?.let(Instant::parse)
                        sampled = SystemClock.elapsedRealtime()
                    }
                    notice = local?.reason.orEmpty()
                } else {
                    val body = if (observe) null else buildJsonObject {
                        put("operation", pending)
                        if (pending == "delete") put("confirm", true)
                        if (selection != null) put("selection", buildJsonObject {
                            put("profile", selection.profile)
                            put("account", selection.account)
                            put("cwd", selection.cwd)
                        })
                        if (wake.isNotEmpty()) put("until", wake)
                        if (expected.isNotEmpty()) put(if (pending == "settle") "expectedLatestRunId" else "completedRevision", expected)
                    }
                    val action = body?.let { TriageAction(machine, thread, it, selected, id) }
                    var reply = if (action != null) gateway.triage.apply(action) else gateway.read<VisibilityReceipt>(machine, "GET", path + id)
                    while (reply.id == id && reply.thread == thread && pending == "regenerate-title" && reply.state == "pending") {
                        notice = "Generating title…"
                        kotlinx.coroutines.delay(1500)
                        reply = gateway.read(machine, "GET", path + id)
                    }
                    if (reply.state in setOf("applied", "queued")) {
                        gateway.triage.remembered(action ?: TriageAction(machine, thread, visibilityChange(pending, selection, wake.ifEmpty { null }), selected, id))
                    }
                    kotlin.check(reply.id == id && reply.thread == thread && reply.state in setOf("applied", "refused", "queued"))
                    selected = reply.lifecycle
                    notice = reply.reason.orEmpty()
                    id = ""
                    pending = ""
                    wake = ""
                    expected = ""
                }
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                missing = observe && id.isNotEmpty() && failure is ReviewCallFailure &&
                    failure.status == 404 && failure.wireCode == "LifecycleNotFound"
                notice = when {
                    missing -> "The host has no record of this change."
                    id.isEmpty() -> "Could not read visibility."
                    else -> "Change unconfirmed. Check the saved action."
                }
            } finally {
                busy = false
            }
        }
    }
    fun close() {
        opened = false
        confirmDelete = false
        custom = false
        onChanged()
    }

    TextButton(enabled = enabled, onClick = {
        opened = true
        check(observe = true)
    }) {
        Text("Visibility")
    }
    if (!opened) return
    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            title = { Text("Delete app conversation?") },
            text = { Text("This permanently deletes this app conversation and its attached side chats. Native provider history is kept.") },
            confirmButton = { TextButton(onClick = { confirmDelete = false; check("delete") }) { Text("Delete") } },
            dismissButton = { TextButton(onClick = { confirmDelete = false }) { Text("Cancel") } },
        )
        return
    }
    AlertDialog(
        onDismissRequest = ::close,
        title = { Text("Conversation visibility") },
        confirmButton = { TextButton(onClick = ::close) { Text("Done") } },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                Text(selected.label)
                Text(when (selected.state) {
                    "snoozed" -> "Work keeps running. Find this chat in Saved conversations → Snoozed. Wake now returns it to Active."
                    "deleted" -> "The app conversation was deleted."
                    "archived" -> "Restore before reopening or sending."
                    "settled" -> "The session is closed. Find this chat in Saved conversations → Settled. Return it to Active, then reopen it to continue."
                    else -> "Snooze keeps work running. Settle closes the idle session. Find both lists in Saved conversations."
                })
                if (notice.isNotBlank()) Text(notice)
                if (!busy && id.isEmpty() && selected.state != "deleted") {
                    TextButton(onClick = { confirmDelete = true }) { Text("Delete app conversation") }
                }
                if (!busy && id.isEmpty() && selected.state !in setOf("archived", "deleted")) {
                    if (selection != null && selected.read != null) {
                        val read = selected.read == true
                        TextButton(onClick = { check(if (read) "mark-unread" else "mark-read") }) {
                            Text(if (read) "Mark unread" else "Mark read")
                        }
                    }
                    TextButton(onClick = { check(if (selected.pinnedAt == null) "pin" else "unpin") }) {
                        Text(if (selected.pinnedAt == null) "Pin" else "Unpin")
                    }
                    TextButton(onClick = { check(if (selected.autoSettleDisabled) "auto-settle-follow" else "auto-settle-never") }) {
                        Text(if (selected.autoSettleDisabled) "Follow auto-settle settings" else "Never auto-settle this conversation")
                    }
                    TextButton(onClick = { check("regenerate-title") }) { Text("Regenerate title") }
                    TextButton(onClick = { check("archive") }) { Text("Archive conversation") }
                }
                TriageFeedback(gateway.triage, onChanged = { check(observe = true); onChanged() })
                when {
                    busy -> Text("Checking…")
                    missing -> TextButton(onClick = { check() }) { Text("Retry the same change") }
                    id.isNotEmpty() -> TextButton(onClick = { check(observe = true) }) { Text("Check saved action") }
                    selected.state == "deleted" -> Unit
                    selected.state == "archived" -> TextButton(onClick = { check("restore") }) { Text("Restore conversation") }
                    selected.state == "settled" -> TextButton(onClick = { check("unsettle") }) { Text("Return to active") }
                    else -> {
                        TextButton(onClick = { check("settle") }) { Text("Settle when idle") }
                        if (selected.snoozedUntil != null) {
                            TextButton(onClick = { check("unsnooze") }) { Text("Wake now") }
                        }
                        TextButton(enabled = clock != null, onClick = {
                            clock?.plusMillis(SystemClock.elapsedRealtime() - sampled)?.let { now ->
                                check("snooze", now.plusSeconds(3600).toString())
                            }
                        }) {
                            Text("Snooze for an hour")
                        }
                        TextButton(enabled = clock != null, onClick = {
                            val zone = ZoneId.systemDefault()
                            clock?.plusMillis(SystemClock.elapsedRealtime() - sampled)?.let { now ->
                                val tomorrow = now.atZone(zone).toLocalDate().plusDays(1).atTime(9, 0).atZone(zone)
                                check("snooze", tomorrow.toInstant().toString())
                            }
                        }) { Text("Snooze until tomorrow at 9") }
                        TextButton(onClick = { custom = !custom }) { Text("Choose wake time") }
                        if (custom) {
                            OutlinedTextField(
                                entry, { entry = it }, Modifier.fillMaxWidth(),
                                label = { Text("Local date and time") },
                                placeholder = { Text("yyyy-mm-dd hh:mm") },
                                singleLine = true,
                            )
                            TextButton(onClick = {
                                val format = DateTimeFormatter.ofPattern("uuuu-MM-dd HH:mm").withResolverStyle(ResolverStyle.STRICT)
                                val parsed = runCatching { LocalDateTime.parse(entry, format).atZone(ZoneId.systemDefault()).toInstant() }.getOrNull()
                                if (parsed != null) {
                                    // The server checks the effective deadline on its own clock.
                                    custom = false
                                    check("snooze", parsed.toString())
                                } else {
                                    notice = "Enter a future local date and time."
                                }
                            }) { Text("Snooze") }
                        }
                    }
                }
            }
        },
    )
}
