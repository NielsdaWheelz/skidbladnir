package dev.niels.skidbladnir

import android.content.Context
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Row
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.material3.Checkbox
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import java.io.File
import androidx.compose.runtime.saveable.rememberSaveable
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

@Serializable internal data class QueuePickedFile(val uri: String, val name: String)

internal fun queueAttachmentFile(context: Context, action: String, part: String) =
    File(File(context.cacheDir, "queue-attachments/$action"), part)

@Serializable internal data class QueueEditChanges(
    val kept: List<Int>,
    @SerialName("prepared") val added: List<PickedAttachment> = emptyList(),
    val references: List<ReviewThreadReference>,
    val model: String,
    @SerialName("added") val legacy: List<QueuePickedFile> = emptyList(),
) {
    val hasFiles get() = kept.isNotEmpty() || added.isNotEmpty()

    suspend fun prepare(request: WorkControl, row: QueuedMessage, page: ConversationPage, context: Context,
        api: ReviewGateway, pane: PaneRef): WorkControl {
        if (legacy.isNotEmpty()) throw ReviewCallFailure(null, "remove and reattach files selected by the previous app")
        val parts = kept.map { row.attachments[it] } + added.map { it.descriptor }
        page.attachmentProblem("queue", false, parts)?.let { throw ReviewCallFailure(null, it) }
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
        kept.forEachIndexed { position, source ->
            api.stageRecalledAttachment(pane.lifetime.machine, id, request.target, request.epoch, position, row.attachments[source],
                ReviewAttachmentSource(targetRun, source, queue = true))
        }
        added.forEachIndexed { position, part ->
            api.uploadAttachment(pane.lifetime.machine, id, request.target, request.epoch, kept.size + position,
                part.descriptor, queueAttachmentFile(context, request.id, part.id))
        }
        args["attachments"] = productJson.encodeToJsonElement(parts)
        return request.copy(id = id, arguments = JsonObject(args), queueChanges = null)
    }
}

@Composable
internal fun QueueEditControls(action: WorkControl, form: ActionFormState, page: ConversationPage,
    api: ReviewGateway, pane: PaneRef, live: Boolean, enabled: Boolean, act: (suspend () -> Unit) -> Unit, change: (QueueEditChanges) -> Boolean) {
    val row = requireNotNull(action.queuedMessage)
    val edit = requireNotNull(action.queueChanges)
    val context = androidx.compose.ui.platform.LocalContext.current
    val route = page.attachmentRoute("queue")
    var notice by remember(action.id) { mutableStateOf<String?>(null) }
    var pickerOwner by rememberSaveable { mutableStateOf<String?>(null) }
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        val owner = pickerOwner
        pickerOwner = null
        if (owner == action.id && enabled && uris.isNotEmpty() && route != null) act {
            val directory = queueAttachmentFile(context, action.id, "").absoluteFile
            val prior = edit.kept.map { row.attachments[it] } + edit.added.map { it.descriptor }
            try {
                val added = readAttachments(context.contentResolver, uris, directory, listOf(route), prior)
                if (!change(edit.copy(added = edit.added + added))) {
                    added.forEach { File(directory, it.id).delete() }
                    notice = "queue edit changed · select the files again"
                } else notice = null
            } catch (failure: ReviewCallFailure) {
                notice = failure.message
            } catch (_: java.io.IOException) {
                notice = "could not save the selected files"
            }
        }
    }
    if (row.models.isNotEmpty() || row.model.isNotEmpty()) {
        ActionChoices("Model", listOf("") + row.models, edit.model, enabled) { change(edit.copy(model = it)) }
    }
    row.attachments.forEachIndexed { index, part ->
        Row {
            Checkbox(index in edit.kept, enabled = enabled, modifier = Modifier.semantics { contentDescription = "Keep ${part.name}" }, onCheckedChange = { checked ->
                change(edit.copy(kept = if (checked) (edit.kept + index).sorted() else edit.kept - index))
            })
            key(action.id, index, part, page.target, page.epoch, live) {
                AttachmentPreviewChip(part.name, part, host = true, remove = null) { output ->
                    if (!live) throw java.io.IOException("Reconnect to preview")
                    if (page.target != action.target || page.epoch != action.epoch) throw java.io.IOException("Queued message changed")
                    val source = ReviewAttachmentSource(requireNotNull(action.offer.target), index, queue = true)
                    api.readRetainedAttachment(pane, action.target, action.epoch, source, part, output)
                }
            }
        }
    }
    for (file in edit.added) key(action.id, file) {
        val remove: () -> Unit = { change(edit.copy(added = edit.added - file)) }
        AttachmentPreviewChip(file.displayLabel, file.descriptor, host = false, remove = remove.takeIf { enabled }) { output ->
            readPrivateAttachment(queueAttachmentFile(context, action.id, file.id), file.descriptor, output)
        }
    }
    for (old in edit.legacy) TextButton(enabled = enabled, onClick = { change(edit.copy(legacy = edit.legacy - old)) }) {
        Text("Remove ${old.name} · reattach to use")
    }
    if (route != null) TextButton(enabled = enabled, onClick = {
        pickerOwner = action.id
        pick.launch(pickerTypes(route.types))
    }) { Text("Attach file") }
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
