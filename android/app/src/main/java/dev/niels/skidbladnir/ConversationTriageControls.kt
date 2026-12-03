package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter

@Composable
internal fun TriageFeedback(triage: ConversationTriage, onChanged: () -> Unit) {
    val actions = triage.latest
    if (actions.isNotEmpty()) TextButton(enabled = !triage.busy, onClick = { triage.run(triage.claimUndo(), onChanged) }) {
        Text("Undo ${actions.last().operation} (${actions.size})")
    }
    if (triage.summary.isNotEmpty()) Text(triage.summary)
    if (triage.retry.isNotEmpty()) TextButton(enabled = !triage.busy, onClick = { triage.run(triage.retry, onChanged) }) {
        Text("Retry unconfirmed")
    }
}

@Composable
internal fun BulkTriage(
    request: ForgeConversationRequest, rows: List<RetainedConversation>, triage: ConversationTriage,
    clear: () -> Unit, changed: () -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf(false) }
    var custom by remember { mutableStateOf(false) }
    var entry by remember { mutableStateOf("") }
    var problem by remember { mutableStateOf("") }
    TextButton(enabled = !triage.busy, onClick = { open = true }) { Text("Actions (${rows.size})") }
    if (!open) return
    fun run(operation: String, until: Instant? = null) {
        val actions = rows.mapNotNull { row ->
            val seen = row.lifecycle ?: return@mapNotNull null
            if (operation == "unpin" && seen.pinnedAt == null || operation == "settle" && seen.state == "settled") return@mapNotNull null
            val selection = SavedVisibilityScope(request.scope.profile.encoded, row.conversation.account, row.cwd)
            val change = visibilityChange(operation, selection, until?.toString())
            val body = if (operation=="mark-unread" && seen.completedRevision!=null)
                kotlinx.serialization.json.JsonObject(change + ("completedRevision" to kotlinx.serialization.json.JsonPrimitive(seen.completedRevision)))
                else change
            TriageAction(request.scope.machine, row.conversation.thread, body, seen)
        }
        open = false
        clear()
        triage.run(actions, changed)
    }
    AlertDialog(onDismissRequest = {open = false}, title = { Text(if (deleting) "Delete ${rows.size} app histories?" else "Selected conversations (${rows.size})") },
        text = { Column(Modifier.verticalScroll(rememberScrollState())) {
            if (deleting) Text("Permanently clears the selected conversations and their attached side chats.")
            else {
                if (rows.any { it.lifecycle?.state != "settled" }) TextButton(onClick = { run("settle") }) {Text("Settle")}
                if (rows.all { it.lifecycle?.canQueueSnooze == true }) {
                    TextButton(onClick = { run("snooze", Instant.now().plusSeconds(3600)) }) {Text("Snooze for an hour")}
                    TextButton(onClick = {
                        val zone=ZoneId.systemDefault()
                        run("snooze", Instant.now().atZone(zone).toLocalDate().plusDays(1).atTime(9,0).atZone(zone).toInstant())
                    }) {Text("Snooze until tomorrow at 9")}
                    TextButton(onClick = {custom = true}) {Text("Choose wake time")}
                    if (custom) {
                        OutlinedTextField(entry, {entry=it}, label={Text("Local time · yyyy-mm-dd hh:mm")}, singleLine=true)
                        if (problem.isNotEmpty()) Text(problem)
                        TextButton(onClick={
                            val at=runCatching {LocalDateTime.parse(entry, DateTimeFormatter.ofPattern("uuuu-MM-dd HH:mm").withResolverStyle(java.time.format.ResolverStyle.STRICT)).atZone(ZoneId.systemDefault()).toInstant()}.getOrNull()
                            if (at == null || !at.isAfter(Instant.now())) problem="Enter a future wake time." else run("snooze",at)
                        }) {Text("Snooze")}
                    }
                }
                if (rows.any { it.lifecycle?.pinnedAt != null }) TextButton(onClick = { run("unpin") }) {Text("Unpin")}
                TextButton(onClick = { run("mark-unread") }) {Text("Mark unread")}
                TextButton(onClick = { run("regenerate-title") }) {Text("Regenerate titles")}
                TextButton(onClick = { deleting = true }) {Text("Delete app histories…")}
            }
        }},
        confirmButton = { if (deleting) TextButton(onClick = {run("delete")}) {Text("Delete permanently")} },
        dismissButton = {TextButton(onClick = {open=false}) {Text("Cancel")}},
    )
}
