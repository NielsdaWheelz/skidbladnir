package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import kotlinx.serialization.Serializable

@Serializable internal data class ArchivedThreadDraft(val conversation: ReviewConversation, val version: String,
    val text: String, val hasContent: Boolean, val title: String? = null)

internal data class ArchivedPrompt(val link: ThreadPromptLink, val draft: ArchivedThreadDraft, val saving: Boolean = false,
    val notice: String? = null) {
    val asksReplace get() = link.text != null && draft.hasContent && draft.text != link.text && !saving
}

@Composable
internal fun ArchivedDraftDialog(entry: ComposerEntry, shown: ArchivedPrompt, machine: String) {
    val saved = shown.draft
    AlertDialog(onDismissRequest = { entry.closeArchived(shown) },
        title = { Text("Archived conversation") },
        text = {
            SelectionContainer {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    saved.title?.takeIf { it.isNotBlank() && it != saved.conversation.thread }?.let { Text(it) }
                    Text("$machine · ${AgentIdentity.provider(saved.conversation.provider).mark()}")
                    Text(saved.conversation.account)
                    Text(saved.conversation.thread)
                    Text("Saved draft")
                    Text(saved.text.ifEmpty { if (saved.hasContent) "Saved content without text" else "Empty draft" })
                    if (shown.asksReplace) {
                        Text("Replace this draft with the linked prompt?")
                        if (shown.link.removed > 0) Text(promptNotice(shown.link.removed))
                        Text(requireNotNull(shown.link.text))
                    }
                    if (shown.saving) Text("Saving draft…")
                    shown.notice?.let { Text(it) }
                }
            }
        },
        dismissButton = {
            if (shown.asksReplace) TextButton(onClick = { entry.keepArchived(shown) }) { Text("Keep mine") }
        },
        confirmButton = {
            if (shown.asksReplace) TextButton(onClick = { entry.replaceArchived(shown) }) { Text("Replace") }
            else TextButton(onClick = { entry.closeArchived(shown) }) { Text("Close") }
        })
}
