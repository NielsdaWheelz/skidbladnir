package dev.niels.skidbladnir

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.CancellationException
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable private data class SavedHistoryMessage(val id: String, val role: String, val text: String,
    val linkedFiles: List<LinkedFileLink> = emptyList())
@Serializable private data class SavedHistoryPage(val thread: ThreadReferenceOption, val messages: List<SavedHistoryMessage>,
    val source: String, val next: String = "")

@Composable
internal fun SavedHistory(api: ReviewGateway, machine: MachineHandle, host: String, row: RetainedConversation, close: () -> Unit) {
    val thread = row.conversation.thread
    var cursors by remember(thread) { mutableStateOf(listOf("")) }
    val after = cursors.last()
    var page by remember(after) { mutableStateOf<SavedHistoryPage?>(null) }
    var error by remember(after) { mutableStateOf<String?>(null) }
    LaunchedEffect(thread, after) {
        try {
            val result = api.read<SavedHistoryPage>(machine, "POST", listOf("app-history"), buildJsonObject {
                put("thread", thread)
                if (after.isNotEmpty()) put("after", after)
            })
            require(result.source == "app" && result.thread.threadId == thread) { "Selected conversation changed" }
            page = result
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) { error = e.message ?: "Saved history unavailable" }
    }
    Dialog(onDismissRequest = close, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) { Column(Modifier.safeDrawingPadding().padding(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) { Text(row.title); Text("Saved history · $host", style = MaterialTheme.typography.labelMedium) }
                TextButton(onClick = close) { Text("Close") }
            }
            val current = page
            val problem = error
            when {
                problem != null -> Text("Saved history unavailable · $problem")
                current == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
                current.messages.isEmpty() -> Text("No saved messages")
                else -> key(after) { LazyColumn(Modifier.weight(1f)) {
                    items(current.messages) { msg ->
                        Column(Modifier.fillMaxWidth().padding(vertical = 6.dp)) {
                            Text(msg.role, style = MaterialTheme.typography.labelMedium)
                            SelectionContainer { Text(msg.text) }
                            LinkedFileButtons(api, machine, host, "app-history", buildJsonObject {
                                put("thread", thread); put("item", msg.id)
                            }, msg.linkedFiles)
                        }
                    }
                } }
            }
            Row {
                if (cursors.size > 1) TextButton(onClick = { cursors = cursors.dropLast(1) }) { Text("Earlier") }
                if (current != null && current.next.isNotEmpty()) TextButton(onClick = { cursors += current.next }) { Text("Later") }
            }
        } }
    }
}
