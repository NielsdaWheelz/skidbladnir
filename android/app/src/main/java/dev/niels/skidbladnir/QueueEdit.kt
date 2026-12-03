package dev.niels.skidbladnir

import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.Checkbox
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import java.io.File
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

@Serializable internal data class QueuePickedFile(val uri: String, val name: String)

@Serializable internal data class QueueEditChanges(
    val kept: List<Int>,
    val added: List<QueuePickedFile>,
    val references: List<ReviewThreadReference>,
    val model: String,
) {
    val hasFiles get() = kept.isNotEmpty() || added.isNotEmpty()

    suspend fun prepare(request: WorkControl, row: QueuedMessage, page: ConversationPage, context: Context,
        api: ReviewGateway, pane: PaneRef): WorkControl {
        val text = requireNotNull(request.arguments?.word("text"))
        val refs = references.usedIn(text)
        if (!validThreadReferences(refs, text)) throw ReviewCallFailure(null, "Choose the referenced conversation again")
        val args = requireNotNull(request.arguments).toMutableMap()
        if (refs != row.threadReferences) args["threadReferences"] = productJson.encodeToJsonElement(refs)
        if (model != row.model) args["model"] = JsonPrimitive(model)
        if (added.isEmpty() && kept == row.attachments.indices.toList()) {
            return request.copy(arguments = JsonObject(args), queueChanges = null)
        }

        // A retry can change the final slots. Each preparation gets its own action id.
        val id = reviewId()
        val targetRun = requireNotNull(request.offer.target)
        val temporary = mutableListOf<File>()
        try {
            val originals = kept.map { index -> row.attachments[index] }
            val addedParts = added.map { selected ->
                val file = File.createTempFile("skid-queue-edit-", null, context.cacheDir)
                temporary += file
                val part = readAttachment(context.contentResolver, Uri.parse(selected.uri), file, reviewId(),
                    page.attachmentTypesFor("queue")).descriptor
                if (part.name != selected.name) throw ReviewCallFailure(null, "File changed · select it again")
                part
            }
            val parts = originals + addedParts
            page.attachmentProblem("queue", false, parts)?.let { throw ReviewCallFailure(null, it) }
            kept.forEachIndexed { position, source ->
                api.stageRecalledAttachment(pane.lifetime.machine, id, request.target, request.epoch, position, row.attachments[source],
                    ReviewAttachmentSource(targetRun, source, queue = true))
            }
            addedParts.forEachIndexed { position, part ->
                api.uploadAttachment(pane.lifetime.machine, id, request.target, request.epoch, originals.size + position,
                    part, temporary[position])
            }
            args["attachments"] = productJson.encodeToJsonElement(parts)
            return request.copy(id = id, arguments = JsonObject(args), queueChanges = null)
        } finally {
            temporary.forEach { it.delete() }
        }
    }
}

@Composable
internal fun QueueEditControls(action: WorkControl, form: ActionFormState, page: ConversationPage,
    api: ReviewGateway, pane: PaneRef, enabled: Boolean, change: (QueueEditChanges) -> Unit) {
    val row = requireNotNull(action.queuedMessage)
    val edit = requireNotNull(action.queueChanges)
    val context = androidx.compose.ui.platform.LocalContext.current
    val types = page.attachmentTypesFor("queue")
    var notice by remember(action.id) { mutableStateOf<String?>(null) }
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null && enabled) {
            val name = try {
                context.contentResolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
                    if (it.moveToFirst()) it.getString(0) else null
                }
            } catch (_: SecurityException) { null }
            if (name == null) notice = "Could not read the selected file"
            else {
                notice = null
                change(edit.copy(added = edit.added + QueuePickedFile(uri.toString(), name)))
            }
        }
    }
    if (row.models.isNotEmpty() || row.model.isNotEmpty()) {
        ActionChoices("Model", listOf("") + row.models, edit.model, enabled) { change(edit.copy(model = it)) }
    }
    row.attachments.forEachIndexed { index, part ->
        Row {
            Checkbox(index in edit.kept, enabled = enabled, onCheckedChange = { checked ->
                change(edit.copy(kept = if (checked) (edit.kept + index).sorted() else edit.kept - index))
            })
            Text("Keep ${part.name}")
        }
    }
    edit.added.forEachIndexed { index, file ->
        TextButton(enabled = enabled, onClick = { change(edit.copy(added = edit.added.filterIndexed { i, _ -> i != index })) }) {
            Text("Remove ${file.name}")
        }
    }
    if (types.isNotEmpty()) TextButton(enabled = enabled, onClick = {
        pick.launch(if (FILE_MEDIA_TYPE in types) arrayOf("*/*") else types.toTypedArray())
    }) { Text("Add file") }
    notice?.let { Text(it, color = Gold) }

    val field = form.form.fields.first { it.key == "text" }
    val prompt = form.value(field)
    val refs = edit.references.usedIn(prompt)
    var chooseThread by remember(action.id) { mutableStateOf(false) }
    for (reference in refs) {
        TextButton(enabled = enabled, onClick = {
            val text = threadReferenceLinks(prompt).filter { it.groupValues[1] == reference.contextId }
                .asReversed().fold(prompt) { value, match -> value.removeRange(match.range) }
            form.setValue(field, text)
        }) { Text("Remove reference · ${reference.title}") }
    }
    val environment = page.environmentId
    if (environment != null && THREAD_REFERENCE_CAPABILITY in page.capabilities && refs.size < THREAD_REFERENCE_LIMIT) {
        TextButton(enabled = enabled, onClick = { chooseThread = true }) { Text("Reference thread") }
        if (chooseThread) {
            val picker = ThreadReferencePick(action.target, action.epoch, false, environment, refs, null, LocalText())
            ThreadReferenceDialog(api, pane.lifetime.machine, picker, enabled, { chooseThread = false }) { option ->
                if (picker.accepts(option)) {
                    val ref = ReviewThreadReference(reviewId(), option.environmentId, option.threadId, option.title)
                    form.setValue(field, prompt + (if (prompt.isEmpty()) "" else " ") + ref.token + " ")
                    if (form.promptError == null) change(edit.copy(references = refs + ref))
                    chooseThread = false
                }
            }
        }
    }
}
