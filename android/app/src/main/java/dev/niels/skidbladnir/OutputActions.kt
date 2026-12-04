package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject

@Serializable internal data class ReviewShellCommand(val turn: String, val item: String, val id: String,
    val command: String, val checkout: String)
@Serializable internal data class ReviewShellRun(val target: JsonObject, val epoch: String, val block: ReviewShellCommand)

@Composable internal fun OutputActionButton(block: ReviewBlock, epoch: String, enabled: Boolean,
    onTemplate: (ReviewTemplate) -> Unit, onRun: (ReviewShellCommand) -> Unit) {
    if (block.shellCommands.isEmpty() && block.templates.isEmpty()) return
    var open by remember(epoch, block.id, block.shellCommands, block.templates) { mutableStateOf(false) }
    TextButton(enabled = enabled, onClick = { open = true }) { Text("Output actions") }
    if (open) AlertDialog(onDismissRequest = { open = false }, title = { Text("Output actions") }, text = {
        Column(Modifier.verticalScroll(rememberScrollState())) {
            for (template in block.templates) {
                TextButton(enabled = enabled, onClick = { open = false; onTemplate(template) }) {
                    Column { Text("Use template · ${template.label}"); Text(template.text) }
                }
            }
            for (shell in block.shellCommands) {
                TextButton(enabled = enabled, onClick = { open = false; onRun(shell) }) {
                    Column { Text("Run in terminal · ${shell.checkout}"); Text(shell.command) }
                }
            }
        }
    }, confirmButton = { TextButton(onClick = { open = false }) { Text("Close") } })
}
