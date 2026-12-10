package dev.niels.skidbladnir

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Intent
import android.os.PersistableBundle
import android.provider.DocumentsContract
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement

private val attachmentId = Regex("[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}")

private fun DraftJournal.frozenMain(send: PendingSend): List<ReviewSegment>? = base?.takeIf {
    send.request.word("scope") == "main" && target != null && epoch != null &&
        send.request.objectAt("target") == target && send.request["epoch"] == JsonPrimitive(epoch) &&
        send.request["editorRevision"] == JsonPrimitive(it.revision)
}?.segments

private fun PendingSend.frozenNote(): List<ReviewSegment>? {
    if (request.word("scope") != "note") return null
    val segments = request["segments"] ?: return null
    return try {
        productJson.decodeFromJsonElement<List<ReviewSegment>>(segments)
            .takeIf { list -> list.all { listOf(it.text, it.citation, it.pullRequest, it.reviewComment).count { field -> field != null } == 1 } }
    } catch (_: IllegalArgumentException) { null }
}

private fun List<ReviewSegment>.recoveryWords() = joinToString("") { it.text ?: it.citation?.text ?: it.reviewComment?.prompt() ?: it.pullRequest?.prompt().orEmpty() }

@Composable
internal fun DraftRecoveryEntry(recovery: DraftRecovery, profileIdentity: (MachineHandle, String, String) -> AgentIdentity, priorVisit: Boolean = false) {
    if (recovery.drafts.isEmpty() && !recovery.incomplete) return
    var open by rememberSaveable { mutableStateOf(false) }
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var exporting by rememberSaveable { mutableStateOf<String?>(null) }
    var saveStatus by rememberSaveable { mutableStateOf<String?>(null) }
    val saveFile = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val key = exporting ?: return@rememberLauncherForActivityResult
        exporting = null
        val uri = result.data?.data ?: return@rememberLauncherForActivityResult
        if (result.resultCode != Activity.RESULT_OK) return@rememberLauncherForActivityResult
        val draft = recovery.drafts.firstOrNull { it.name == key.substringBefore('/') } ?: return@rememberLauncherForActivityResult
        val id = key.substringAfter('/')
        val attachment = draft.journal?.savedAttachments?.firstOrNull {
            it.id == id && it.source == null
        } ?: return@rememberLauncherForActivityResult
        val file = draftAttachmentsDirectory(draft.file).resolve(attachment.id)
        scope.launch {
            saveStatus = withContext(Dispatchers.IO) {
                val resolver = context.contentResolver
                try {
                    val descriptor = attachment.descriptor
                    if (file.length() != descriptor.length.toLong() || file.draftAttachmentDigest() != descriptor.sha256) {
                        throw IOException("attachment does not match the saved draft")
                    }
                    val output = resolver.openOutputStream(uri, "wt") ?: throw IOException()
                    output.use { destination ->
                        file.inputStream().use { if (it.copyTo(destination) != descriptor.length.toLong()) throw IOException() }
                    }
                    "Saved ${descriptor.name}"
                } catch (_: IOException) {
                    runCatching { DocumentsContract.deleteDocument(resolver, uri) }
                    "Could not save the recovered attachment"
                } catch (_: SecurityException) {
                    runCatching { DocumentsContract.deleteDocument(resolver, uri) }
                    "Could not access the selected file"
                }
            }
        }
    }
    TextButton(onClick = { open = true }) { Text("Recover drafts") }
    if (!open) return
    val clipboard = context.getSystemService(ClipboardManager::class.java)
    val copy: (String) -> Unit = { words ->
        clipboard.setPrimaryClip(ClipData.newPlainText("Recovered draft", words).apply {
            description.extras = PersistableBundle().apply {
                putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true)
            }
        })
        open = false
    }
    AlertDialog(
        onDismissRequest = { open = false },
        title = { Text("Recovered drafts") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                if (recovery.incomplete) Text("Draft recovery could not finish. Restart the app to retry.")
                for (recovered in recovery.drafts) {
                    Text(recovered.name, style = MaterialTheme.typography.titleSmall)
                    val journal = recovered.journal
                    if (journal == null) {
                        Text("Original draft retained. Its contents could not be read.")
                        continue
                    }
                    val pending = listOfNotNull(journal.edit?.let { "Editor change ${it.id}" },
                        journal.mainSend?.let { "Message ${it.id}" }, journal.noteSend?.let { "Note ${it.id}" },
                        journal.work?.let { "Control ${it.id}" },
                        journal.providerSwitch?.let { "Provider switch ${it.id}" },
                        journal.sideChat?.let { "Side chat ${it.id}" },
                        journal.sideChat?.delivery?.let { "Side chat delivery ${it.id}" },
                        journal.fork?.let { "Fork result ${it.id}" },
                        journal.child?.takeIf { it.confirmed }?.let { "Child question ${it.aside} · ${it.action}" }) +
                        journal.queuedAttachments.filter { !it.recoverable }.map { "Queued delivery ${it.action}" } +
                        journal.outbox.map { "Outbox delivery ${it.send.id}" }
                    if (pending.isNotEmpty() || journal.answers.isNotEmpty()) {
                        Text(if (priorVisit) "These actions belong to the original provider visit. Their outcomes remain unresolved."
                            else "Check these outcomes with the previous release before using their words again.")
                        pending.forEach { Text(it, style = MaterialTheme.typography.bodySmall) }
                    }

                    RecoveryWords("main draft", journal.main.segments.recoveryWords(), copy)
                    RecoveryWords("private note", journal.note.segments.recoveryWords(), copy)
                    for (message in journal.outbox) {
                        RecoveryWords("outbox delivery ${message.send.id}", message.words.recoveryWords(), copy)
                    }
                    journal.edit?.request?.segments?.takeUnless { it == journal.main.segments }?.let {
                        RecoveryWords("pending editor change", it.recoveryWords(), copy)
                    }
                    journal.mainSend?.let { send ->
                        val segments = journal.frozenMain(send)
                        if (segments == null) Text("The frozen message revision is unavailable in this draft.")
                        else if (segments != journal.main.segments) RecoveryWords("pending message", segments.recoveryWords(), copy)
                    }
                    journal.noteSend?.let { send ->
                        val segments = send.frozenNote()
                        if (segments == null) Text("The frozen note could not be read.")
                        else if (segments != journal.note.segments) RecoveryWords("pending note", segments.recoveryWords(), copy)
                    }
                    journal.lost.forEach { RecoveryWords("unsaved words", it.segments.recoveryWords(), copy) }
                    journal.child?.let { RecoveryWords("child question", it.question.segments.recoveryWords(), copy) }
                    for (entry in journal.queuedAttachments) {
                        val segments = entry.originalNote ?: continue
                        if (entry.scope != "note") continue
                        Text("Original private note · ${entry.action}", style = MaterialTheme.typography.bodySmall)
                        RecoveryWords("original private note", segments.recoveryWords(), copy)
                    }
                    for (answer in journal.answers.values) {
                        Text("Saved answer ${answer.actionId}", style = MaterialTheme.typography.bodySmall)
                        RecoveryWords("saved answer", answer.answer, copy)
                        RecoveryWords("answer note", answer.note, copy)
                    }
                    journal.fork?.let { fork ->
                        val profile = journal.recordedPane()?.let { profileIdentity(it.lifetime.machine, fork.profile, fork.conversation.provider) }
                        Text((profile ?: AgentIdentity.provider(fork.conversation.provider)).mark(), style = MaterialTheme.typography.bodySmall)
                        RecoveryWords("fork conversation id", fork.conversation.thread, copy)
                        RecoveryWords("fork directory", fork.cwd, copy)
                    }

                    for (attachment in journal.savedAttachments.distinct()) {
                        val descriptor = attachment.descriptor
                        Text("${descriptor.name} · ${descriptor.length} bytes")
                        val source = attachment.source
                        val file = draftAttachmentsDirectory(recovered.file).resolve(attachment.id)
                        if (source != null) {
                            RecoveryWords("attachment reference", "${source.action} · attachment ${source.index + 1}", copy)
                        } else if (attachmentId.matches(attachment.id) && file.isFile && file.length() == descriptor.length.toLong()) {
                            TextButton(enabled = exporting == null, onClick = {
                                exporting = "${recovered.name}/${attachment.id}"
                                saveStatus = null
                                try {
                                    saveFile.launch(Intent(Intent.ACTION_CREATE_DOCUMENT).apply {
                                        addCategory(Intent.CATEGORY_OPENABLE)
                                        type = descriptor.mediaType
                                        putExtra(Intent.EXTRA_TITLE, descriptor.name)
                                        putExtra(Intent.EXTRA_LOCAL_ONLY, true)
                                    })
                                } catch (_: ActivityNotFoundException) {
                                    exporting = null
                                    saveStatus = "File picker unavailable"
                                }
                            }) { Text("Save ${descriptor.name}") }
                        } else Text("Local file unavailable.")
                    }
                }
            }
        },
        confirmButton = {
            saveStatus?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
            TextButton(onClick = { open = false }) { Text("Done") }
        },
    )
}

@Composable
private fun RecoveryWords(label: String, words: String, copy: (String) -> Unit) {
    if (words.isEmpty()) return
    Text(words)
    TextButton(onClick = { copy(words) }) { Text("Copy $label") }
}
