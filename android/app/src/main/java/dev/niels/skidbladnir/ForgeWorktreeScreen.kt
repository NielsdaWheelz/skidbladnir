package dev.niels.skidbladnir

import android.content.ClipData
import android.content.ClipboardManager
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.unit.dp

@Composable
internal fun ForgeWorktreeScreen(picker: ForgeSurface.Conversations, profileMark: String, enabled: Boolean, controller: SkidbladnirController) {
    val request = picker.request
    val context = LocalContext.current
    val focus = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    var query by rememberSaveable(request.pickerLease) { mutableStateOf("") }
    var selected by remember(request) { mutableStateOf<ForgeWorktree?>(null) }
    var confirmation by remember(request) { mutableStateOf<ForgeWorktreeRemoval?>(null) }
    val recent = controller.forgeWorktreeRemoval
    val attempt = recent?.takeIf { it.receipt == null }
    confirmation?.let { input ->
        val live = input.confirmHoldersOf != null
        val holders = recent?.takeIf { it.id == input.confirmHoldersOf }?.receipt?.offeredHolders.orEmpty()
        AlertDialog(
            onDismissRequest = { confirmation = null },
            title = { Text(if (live) "Remove worktree while these sessions are live?" else "Remove worktree?") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(input.root)
                    if (input.ownerThread == null) {
                        Text("Owner · No attached conversation")
                    } else {
                        Text("Owner · ${selected?.owner?.title ?: profileMark}")
                        Text(input.ownerThread)
                    }
                    Text("Permanently deletes this checkout and its files.")
                    if (live) {
                        holders.forEach { Text("Session ${it.tmuxId} · pane ${it.paneId}") }
                        Text("Removal may disrupt these sessions. Their saved history is kept.")
                    }
                }
            },
            dismissButton = { TextButton(onClick = { confirmation = null }) { Text("Cancel") } },
            confirmButton = {
                TextButton(
                    enabled = enabled && attempt == null && (!live || holders.isNotEmpty()),
                    onClick = {
                        confirmation = null
                        controller.removeForgeWorktree(request, input)
                    },
                ) { Text(if (live) "Remove despite live session" else "Remove permanently", color = MaterialTheme.colorScheme.error) }
            },
        )
    }
    ModalBackHandler(controller::closeForgeConversations)
    Column(Modifier.fillMaxSize().padding(horizontal = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        TextButton(onClick = controller::closeForgeConversations) { Text("Back to launch") }
        SheetTitle("Worktrees")
        Text(request.cwd.orEmpty(), color = Muted)
        ProjectLayoutCommands(request, enabled, controller)
        OutlinedTextField(query, {
            query = it
            selected = null
        }, modifier = Modifier.fillMaxWidth(), singleLine = true,
            label = { Text("Search worktrees") })
        val source = (picker.result as? GatewayResult.Success)?.value?.worktreeSource
        if (recent != null && request.scope == recent.scope && (request.cwd == recent.request.cwd || source == recent.input.cwd)) {
            recent.receipt?.let { receipt ->
                val notice = buildString {
                    append(when (receipt.state) {
                        "applied" -> "Worktree removed"
                        "observed" -> "Worktree removal observed"
                        "retained" -> "Worktree retained"
                        else -> "Removal refused"
                    })
                    receipt.reason?.takeUnless { it.isBlank() || it.hasDisplayUnsafeCodePoint() }?.let {
                        append(" · ").append(worktreeRemovalReason(it))
                    }
                    (receipt.offeredHolders.ifEmpty { listOfNotNull(receipt.holder) }).forEach {
                        append(" · holder ").append(it.tmuxId).append(" ").append(it.paneId)
                    }
                    append("\n").append(recent.input.root)
                }
                Text(notice, color = Muted)
            }
        }
        if (attempt != null) {
            val label = when {
                !attempt.running -> "Removal outcome unknown"
                attempt.observing -> "Checking removal…"
                else -> "Removing worktree…"
            }
            Text("$label\n${attempt.input.root}", color = Muted)
            if (!attempt.running) {
                TextButton(onClick = controller::observeForgeWorktreeRemoval) { Text("Check removal") }
            }
        }
        when (val result = picker.result) {
            null -> Text("Reading worktrees…")
            is GatewayResult.Failure -> Text("Worktrees unavailable for this profile and folder.")
            is GatewayResult.Success -> {
                val rows = result.value.worktrees.orEmpty().filter {
                    it.root.contains(query, ignoreCase = true) || it.owner?.title?.contains(query, ignoreCase = true) == true
                }
                if (rows.isEmpty()) Text("No matching worktrees.")
                LazyColumn(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    items(rows, key = { it.root }) { row ->
                        Column {
                            Column(Modifier.fillMaxWidth().selectable(selected == row, onClick = {
                                selected = row
                                focus.clearFocus()
                                keyboard?.hide()
                            }).padding(vertical = 8.dp)) {
                                Text(row.owner?.title ?: if (row.state == "unowned") "No attached conversation" else "Owner could not be verified",
                                    style = MaterialTheme.typography.titleSmall,
                                    color = if (selected == row) Gold else MaterialTheme.colorScheme.onSurface)
                                Text(row.root)
                                if (row.state == "archived") Text("Archived", color = Muted)
                            }
                            val selectable = enabled && !(attempt?.scope == request.scope && attempt.input.root == row.root)
                            Row {
                                row.owner?.takeIf { row.state == "resumable" }?.let { owner ->
                                    TextButton(enabled = selectable, onClick = { controller.selectForgeConversation(request, owner) }) { Text("Resume owner") }
                                }
                                if (row.state != "unavailable") {
                                    TextButton(enabled = selectable, onClick = { controller.selectForgeWorktreeDirectory(request, row) }) { Text("Use folder") }
                                }
                                TextButton(onClick = { context.getSystemService(ClipboardManager::class.java)
                                    .setPrimaryClip(ClipData.newPlainText("Worktree", row.root)) }) { Text("Copy path") }
                            }
                            if (selected == row && enabled && attempt == null) {
                                row.removal(request.scope, result.value.worktreeSource)?.let { selection ->
                                    val input = selection.withLiveConfirmation(request, recent)
                                    TextButton(onClick = { confirmation = input }) {
                                        Text(if (input.confirmHoldersOf == null) "Remove worktree" else "Remove despite live session")
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

private fun worktreeRemovalReason(reason: String): String = when (reason) {
    "selection_changed" -> "checkout changed"
    "checkout_retained" -> "checkout could not be removed cleanly"
    "checkout_in_use" -> "checkout has a live holder"
    "holders_changed" -> "live holders changed"
    "holder_confirmation_invalid" -> "live holder confirmation unavailable"
    "writer_unconfirmed" -> "could not verify that the checkout is idle"
    "owner_unavailable" -> "could not verify the owner"
    "inventory_unavailable" -> "could not refresh the checkout list"
    "removal_unavailable", "manager_unavailable" -> "removal unavailable for this profile or host"
    else -> reason.replace('_', ' ')
}
