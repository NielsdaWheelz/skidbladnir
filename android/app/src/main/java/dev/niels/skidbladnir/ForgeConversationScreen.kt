package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

@Composable
internal fun ForgeConversationScreen(
    picker: ForgeSurface.Conversations,
    profileLabel: String,
    canMatchDirectory: Boolean,
    enabled: Boolean,
    controller: SkidbladnirController,
) {
    val request = picker.request
    if (request.worktrees) {
        ForgeWorktreeScreen(picker, enabled, controller)
        return
    }
    val shelf = request.shelf
    val directoryMatched = request.cwd != null
    var deleteSelection by remember(request) { mutableStateOf<RetainedConversation?>(null) }
    deleteSelection?.takeIf { enabled }?.let { row ->
        AlertDialog(
            onDismissRequest = { deleteSelection = null },
            title = { Text("Permanently delete archived conversation?") },
            text = { Text("${row.selectionLabel}\nRemoves its saved native history.") },
            dismissButton = { TextButton(onClick = { deleteSelection = null }) { Text("Cancel") } },
            confirmButton = {
                TextButton(onClick = {
                    deleteSelection = null
                    controller.changeForgeConversation(request, row, confirmedDelete = true)
                }) { Text("Delete permanently") }
            },
        )
    }
    ModalBackHandler(controller::closeForgeConversations)
    Column(Modifier.fillMaxSize()) {
        Column(
            Modifier.fillMaxWidth().padding(horizontal = 16.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            TextButton(onClick = controller::closeForgeConversations) { Text("Back to launch") }
            SheetTitle("Conversations")
            Text(profileLabel, color = Muted, style = MaterialTheme.typography.labelLarge)
            OutlinedTextField(
                request.query,
                { controller.refineForgeConversations(request, query = it) },
                modifier = Modifier.fillMaxWidth(),
                enabled = enabled,
                label = { Text("Search conversations") },
                singleLine = true,
                keyboardOptions = KeyboardOptions(autoCorrectEnabled = false),
            )
            if (canMatchDirectory) FilterChip(
                selected = directoryMatched,
                onClick = { controller.refineForgeConversations(request, matchDirectory = !directoryMatched) },
                enabled = enabled,
                label = { Text("Match working directory") },
            )
        }
        Row {
            for (value in listOf("active", "snoozed", "settled", "archived")) FilterChip(
                selected=shelf==value, onClick={controller.refineForgeConversations(request, shelf=value)}, label={Text(value.replaceFirstChar(Char::uppercase))},
            )
        }
        picker.notice?.let { Text(it, color = Muted) }
        LazyColumn(
            Modifier.fillMaxWidth().weight(1f),
            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
        ) {
            if (!enabled) {
                item { Text("This profile changed or is unavailable.", color = Muted) }
                return@LazyColumn
            }
            when (val result = picker.result) {
                null -> item { Text("Loading conversations…", color = Muted) }
                is GatewayResult.Failure -> item {
                    Text("Could not list conversations.", color = Muted)
                    TextButton(onClick = { controller.refineForgeConversations(request) }) {
                        Text("Try again")
                    }
                }
                is GatewayResult.Success -> {
                    val rows = result.value.conversations
                    if (rows.isEmpty()) item { Text("No matching $shelf conversations.", color = Muted) }
                    if (result.value.truncated) item { Text("More conversations match. Refine the search.", color = Muted) }
                    items(rows, key = { it.conversation.thread }) { row ->
                        Row(Modifier.fillMaxWidth()) {
                            TextButton(
                                onClick = { controller.selectForgeConversation(request, row) },
                                modifier = Modifier.weight(1f).heightIn(min = 48.dp),
                            ) {
                                Column(Modifier.fillMaxWidth()) {
                                    Text(row.title, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    Text(row.detail, color = Muted, style = MaterialTheme.typography.labelMedium,
                                        maxLines = 2, overflow = TextOverflow.Ellipsis)
                                }
                            }
                            if (row.lifecycle != null && (!row.archived || row.lifecycle.state == "archived")) ConversationVisibilityButton(
                                controller.reviewGateway, request.scope.machine, row.conversation.thread, row.lifecycle, enabled, selection = SavedVisibilityScope(request.scope.profile.encoded, row.conversation.account, row.cwd),
                            ) { controller.refineForgeConversations(request) }
                            if (row.lifecycle == null && !row.archived) TextButton(
                                enabled = picker.pendingAction?.running != true,
                                onClick = { controller.changeForgeConversation(request, row, archive = true) },
                            ) { Text("Archive") }
                            if (row.pinOperation in setOf("thread.pin", "thread.unpin", "app.pin", "app.unpin")) TextButton(
                                enabled = picker.pendingAction?.running != true,
                                onClick = { controller.changeForgeConversation(request, row) },
                            ) { Text(if (row.pinned == true) "Unpin" else "Pin") }
                            if (row.archived && row.deleteArchived) TextButton(
                                enabled = picker.pendingAction?.running != true,
                                onClick = { deleteSelection = row },
                            ) { Text("Delete archive") }
                        }
                    }
                }
            }
        }
    }
}
