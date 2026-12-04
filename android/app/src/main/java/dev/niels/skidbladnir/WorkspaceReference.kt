package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal const val WORKSPACE_REFERENCE_CAPABILITY = "review-workspace/1"

internal data class WorkspaceReferencePick(val target: JsonObject, val epoch: String, val note: Boolean, val draft: LocalText)

@Serializable private data class WorkspaceEntry(val path: String, val kind: String)
@Serializable private data class WorkspaceDirectory(val directory: String, val parent: String? = null, val entries: List<WorkspaceEntry>)
@Serializable private data class WorkspaceSelection(val insert: String)

@Composable internal fun WorkspaceReferenceDialog(api: ReviewGateway, machine: MachineHandle,
    pick: WorkspaceReferencePick, current: Boolean, onClose: () -> Unit, onInsert: (String) -> Unit) {
    val scope = rememberCoroutineScope()
    var listing by remember { mutableStateOf<WorkspaceDirectory?>(null) }
    var input by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    fun query(key: String, value: String) = buildJsonObject {
        put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
        put("target", pick.target)
        put("epoch", pick.epoch)
        put(key, value)
    }
    suspend fun request(block: suspend () -> Unit) {
        if (busy || !current) return
        busy = true
        notice = null
        try { block() }
        catch (e: ReviewCallFailure) { notice = e.message }
        catch (_: IOException) { notice = "Could not save the draft" }
        catch (_: IllegalArgumentException) { notice = "Could not read the workspace response" }
        finally { busy = false }
    }
    suspend fun browse(path: String) = request {
        listing = api.read<WorkspaceDirectory>(machine, "POST", listOf("review-workspace"), query("directory", path))
    }
    fun select(path: String) {
        scope.launch {
            request {
                val selected = api.read<WorkspaceSelection>(machine, "POST", listOf("review-workspace"), query("path", path))
                if (selected.insert.isBlank()) throw ReviewCallFailure(null, "Workspace reference is empty")
                onInsert(selected.insert)
            }
        }
    }

    LaunchedEffect(Unit) { browse(".") }
    val enabled = current && !busy
    val canInsert = enabled && input.isNotEmpty()
    AlertDialog(onDismissRequest = onClose, title = { Text("Reference workspace file") }, text = {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedTextField(input, { input = it }, Modifier.fillMaxWidth(), enabled = enabled,
                label = { Text("Workspace-relative path") }, singleLine = true,
                keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { if (canInsert) select(input) }))
            listing?.let { directory ->
                Text(directory.directory)
                if (directory.parent != null) Row {
                    TextButton(enabled = enabled, onClick = { scope.launch { browse(directory.parent) } }) { Text("Up") }
                    TextButton(enabled = enabled, onClick = { select(directory.directory) }) { Text("Reference this folder") }
                }
                LazyColumn(Modifier.heightIn(max = 240.dp)) {
                    items(directory.entries) { entry ->
                        val label = entry.path.substringAfterLast('/')
                        when (entry.kind) {
                            "directory" -> TextButton(enabled = enabled, onClick = { scope.launch { browse(entry.path) } }) { Text("$label/") }
                            "file" -> TextButton(enabled = enabled, onClick = { select(entry.path) }) { Text(label) }
                        }
                    }
                }
            }
            if (listing == null && notice != null && enabled) TextButton(onClick = { scope.launch { browse(".") } }) { Text("Retry listing") }
            when {
                !current -> Text("Conversation or draft changed · reopen the picker", color = Gold)
                busy -> Text("Reading workspace…")
                notice != null -> Text(notice.orEmpty(), color = Gold)
                listing?.entries?.isEmpty() == true -> Text("No files in this folder")
            }
        }
    }, confirmButton = {
        TextButton(enabled = canInsert, onClick = { select(input) }) { Text("Insert reference") }
    }, dismissButton = { TextButton(onClick = onClose) { Text("Cancel") } })
}
