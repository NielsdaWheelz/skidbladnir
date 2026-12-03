package dev.niels.skidbladnir

import android.content.ClipData
import android.content.ClipboardManager
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

internal fun ReviewBlock.isProposedPlan() = detail != null && source.word("kind") == "item" &&
    (source.word("provider") == "codex" && source.word("itemKind") == "plan" ||
        source.word("provider") == "claude" && source.word("itemKind") == "proposed_plan")

internal data class SelectedPlan(val detail: ReviewItemDetail, val page: ConversationPage, val export: ReviewPlanExport)

@Composable
internal fun ProposedPlanDialog(plan: SelectedPlan, reader: ConversationReader, drafts: SessionDrafts, busy: Boolean,
    act: (suspend () -> Unit) -> Unit, cwd: String, close: () -> Unit) {
    val context = LocalContext.current
    var editing by remember(plan) { mutableStateOf(false) }
    var path by remember(plan) { mutableStateOf(TextFieldValue("plan.md", TextRange(0, 7))) }
    var notice by remember(plan) { mutableStateOf("") }
    val page = reader.latest
    val current = reader.workCurrent && page?.conversation == plan.page.conversation && page?.epoch == plan.page.epoch
    val offer = page?.availableActions?.firstOrNull { it.operation == "plan.save" && it.target.isNullOrEmpty() && it.reason == null }
    val target = plan.page.target
    val epoch = plan.page.epoch
    val canSave = current && offer != null && target != null && page?.target == target && epoch != null && !busy && drafts.workPending == null
    val destination = path.text.trim()
    if (editing) {
        AlertDialog(onDismissRequest = { editing = false }, title = { Text("Save plan to workspace") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Text("Enter a path relative to this workspace. An existing file at that path will be replaced.")
                    OutlinedTextField(value = path, onValueChange = { path = it }, singleLine = true,
                        label = { Text("Workspace path") }, modifier = Modifier.fillMaxWidth())
                }
            },
            confirmButton = { TextButton(enabled = canSave && destination.isNotEmpty(), onClick = {
                if (offer != null && target != null && epoch != null) {
                    val args = buildJsonObject {
                        put("detail", productJson.encodeToJsonElement(plan.detail))
                        put("path", destination)
                    }
                    val control = WorkControl(reviewId(), target, epoch, offer, args)
                    editing = false
                    act { drafts.workControl(control, true, cwd); notice = drafts.workNotice.orEmpty() }
                }
            }) { Text("Save") } },
            dismissButton = { TextButton(onClick = { editing = false }) { Text("Cancel") } })
        return
    }
    AlertDialog(onDismissRequest = close, title = { Text("Proposed plan") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SelectionContainer {
                    Text(plan.export.markdown, Modifier.heightIn(max = 300.dp).verticalScroll(rememberScrollState()),
                        color = Bone, fontFamily = NidavellirType.Data)
                }
                TextButton(enabled = current && !busy, onClick = {
                    val clipboard = context.getSystemService(ClipboardManager::class.java)
                    clipboard.setPrimaryClip(ClipData.newPlainText("Proposed plan", plan.export.markdown))
                    notice = "Copied plan"
                }) { Text("Copy plan") }
                TextButton(enabled = canSave, onClick = { editing = true }) { Text("Save to workspace") }
                val pending = drafts.workPending
                if (pending?.offer?.operation == "plan.save" && pending.target == target &&
                    pending.arguments?.get("detail") == productJson.encodeToJsonElement(plan.detail)) {
                    TextButton(enabled = !busy, onClick = { act {
                        drafts.workControl(pending, false, cwd)
                        notice = drafts.workNotice.orEmpty()
                    } }) { Text("Check receipt") }
                }
                if (!current) Text("Conversation changed", color = Gold)
                else if (notice.isNotEmpty()) Text(notice, color = Gold)
            }
        },
        confirmButton = { TextButton(onClick = close) { Text("Close") } })
}
