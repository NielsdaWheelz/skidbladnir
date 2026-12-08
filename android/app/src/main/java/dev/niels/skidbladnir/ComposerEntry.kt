package dev.niels.skidbladnir

import android.content.Context
import android.net.Uri
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import java.io.IOException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable private data class ConversationLocation(val conversation: ReviewConversation, val pane: BranchTarget, val launchId: String)
internal data class PromptReplacement(val target: SessionTarget, val pick: MainEditorPick, val text: String, val removed: Int)

internal class ComposerEntry(context: Context, private val controller: SkidbladnirController, private val scope: CoroutineScope) {
    private val files = ComposerShares(context)
    var inbox by mutableStateOf(emptyList<ComposerShare>())
        private set
    var offer by mutableStateOf<String?>(null)
    var notice by mutableStateOf<String?>(null)
    var replacement by mutableStateOf<PromptReplacement?>(null)
        private set
    var archived by mutableStateOf<ArchivedPrompt?>(null)
        private set
    var showMain by mutableStateOf<PaneRef?>(null)
    private var linkJob: Job? = null
    private var link: ThreadPromptLink? = null
    private var importing: String? = null

    init { showInbox() }

    fun showInbox() {
        cancelLink()
        try {
            inbox = files.pending()
            offer = inbox.firstOrNull()?.id
        } catch (failure: IOException) { notice = failure.message }
    }

    var pickingInitial by mutableStateOf(false)
        private set

    fun pickInitial(uris: List<Uri>, provider: AgentProvider, form: ForgeForm) {
        if (pickingInitial || uris.isEmpty()) return
        pickingInitial = true
        scope.launch {
            try {
                val share = files.pickInitial(uris, provider)
                val active = (controller.state as? SkidbladnirUiState.Dashboard)?.forge
                if (active?.form == form && !active.pending && active.launchId == null) {
                    inbox = files.pending()
                    controller.openShareForge(share)
                } else {
                    files.remove(share)
                    notice = "destination changed · select the files again"
                }
            } catch (failure: ReviewCallFailure) { notice = failure.message }
            catch (_: IOException) { notice = "could not save selected files" }
            finally { pickingInitial = false }
        }
    }

    fun attachmentFile(share: ComposerShare, part: PickedAttachment) = files.file(share, part)

    fun removeInitialAttachment(share: ComposerShare, part: PickedAttachment) {
        if (importing == share.id || share !in inbox || share.forge != null || part !in share.attachments) return
        if (share.attachments.size == 1 && share.text.isEmpty() && share.sources.isEmpty()) {
            controller.discardForgeShare(share)
            return
        }
        try {
            files.removeAttachment(share, part)
            inbox = files.pending()
        } catch (failure: ReviewCallFailure) { notice = failure.message }
        catch (failure: IOException) { notice = failure.message }
    }

    fun removeShare(share: ComposerShare): Boolean {
        if (importing == share.id) return false
        return try {
            files.remove(share)
            inbox = files.pending()
            if (offer == share.id) offer = null
            true
        } catch (failure: ReviewCallFailure) { notice = failure.message; false }
        catch (failure: IOException) { notice = failure.message; false }
    }

    fun pinForge(share: ComposerShare, launch: ComposerShareForge): Boolean = try {
        files.pinForge(share, launch).also { inbox = files.pending() }
    } catch (failure: IOException) { notice = failure.message; false }

    fun releaseForge(shareId: String, launchId: String) {
        try {
            files.releaseForge(shareId, launchId)
            inbox = files.pending()
        } catch (failure: IOException) { notice = failure.message }
    }

    private suspend fun locate(machine: MachineHandle, thread: String): ConversationLocation {
        val location = controller.reviewGateway.read<ConversationLocation>(machine, "GET", listOf("agent-conversations", thread, "pane"))
        if (location.conversation.thread != thread) throw ReviewCallFailure(null, "The linked conversation changed")
        return location
    }

    private fun selected(target: SessionTarget) =
        controller.conversationTarget?.pane == target.pane

    fun applyShare(share: ComposerShare, target: SessionTarget) {
        val pin = share.forge ?: return
        if (importing != null || share !in inbox || target.machineHandle != pin.machine) return
        importing = share.id
        scope.launch {
            try {
                val reader = controller.reader(target)
                reader.poll(expected = null, fullPage = true)
                val page = reader.latest ?: throw ReviewCallFailure(null, "The destination draft is unavailable")
                val thread = page.conversation?.thread ?: throw ReviewCallFailure(null, "The destination conversation is unavailable")
                val lifecycle = target.session.managedLiveTarget?.binding as? LifecycleBinding.Managed
                val currentBirth = if (lifecycle != null && LifecycleOperationKey.parse(pin.launchId) != null) {
                    lifecycle.conversation == thread && lifecycle.epoch == page.epoch && lifecycle.account == pin.account
                } else {
                    val location = locate(pin.machine, thread)
                    location.conversation == page.conversation && location.launchId == pin.launchId &&
                        location.pane.lifetime(target.machineHandle) == target.lifetime && location.pane.paneId == target.pane.paneId
                }
                if (!reader.workCurrent || !currentBirth || page.environmentId != pin.machine.encoded ||
                    page.conversation.account != pin.account || page.conversation.provider != pin.provider.name ||
                    page.target?.word("profile") != pin.profile.encoded || !selected(target)) {
                    throw ReviewCallFailure(null, "The destination changed · the share is still in your inbox")
                }
                val draft = controller.drafts(target)
                draft.observe(page)
                draft.importShare(share, files) { selected(target) && share in inbox }
                files.remove(share)
                inbox = files.pending()
                showMain = target.pane
            } catch (failure: ReviewCallFailure) { notice = failure.message }
            catch (failure: IOException) { notice = failure.message }
            catch (_: IllegalArgumentException) { notice = "Could not verify the shared draft" }
            finally { importing = null }
        }
    }

    fun cancelLink() {
        linkJob?.cancel()
        linkJob = null
        link = null
        replacement = null
        archived = null
    }

    fun takeLink(uri: Uri?) {
        controller.claimNavigation()
        link = try { parseThreadPromptLink(requireNotNull(uri)) }
        catch (failure: IllegalArgumentException) { notice = failure.message; null }
        resolveLink()
    }

    fun resolveLink() {
        val pending = link ?: return
        if (!controller.entryReady || linkJob?.isActive == true) return
        linkJob = scope.launch {
            try {
                val saved = try { archivedDraft(pending) } catch (failure: ReviewCallFailure) {
                    // Older paired gateways answer an unregistered route with 400 InvalidRequest.
                    if (!(failure.status == 404 && failure.wireCode == "ArchivedDraftUnavailable" ||
                            failure.status == 400 && failure.wireCode == "InvalidRequest")) throw failure
                    null
                }
                if (link !== pending) return@launch
                if (saved != null) {
                    val shown = ArchivedPrompt(pending, saved)
                    archived = shown
                    when {
                        pending.text == null -> Unit
                        pending.text == saved.text -> archived = shown.copy(link = pending.copy(text = null), notice = promptNotice(pending.removed))
                        !saved.hasContent -> writeArchived(shown)
                    }
                    return@launch
                }
                val route = locate(pending.machine, pending.thread)
                val ref = route.pane.lifetime(pending.machine)
                val session = controller.awaitSession(ref) { it.managed && it.activePaneId == route.pane.paneId }
                    ?: throw ReviewCallFailure(null, "The linked conversation is no longer available")
                val target = SessionTarget(pending.machine, session)
                val reader = controller.reader(target)
                reader.poll(expected = route.conversation, fullPage = true)
                val page = reader.latest
                if (link !== pending || !reader.workCurrent || page?.environmentId != pending.machine.encoded ||
                    page.conversation != route.conversation || page.target?.word("thread") != pending.thread) {
                    throw ReviewCallFailure(null, "The linked conversation changed")
                }
                controller.showEntryTarget(target)
                if (!selected(target)) throw ReviewCallFailure(null, "Could not open the exact linked conversation")
                showMain = target.pane
                val words = pending.text ?: return@launch
                val draft = controller.drafts(target)
                draft.observe(page)
                val pick = draft.mainEditorPick() ?: throw ReviewCallFailure(null, "The linked draft is not ready to edit")
                val current = draft.main.value.text
                when {
                    current == words -> notice = promptNotice(pending.removed)
                    current.isBlank() -> {
                        draft.replaceMainText(pick, words)
                        notice = promptNotice(pending.removed)
                    }
                    else -> replacement = PromptReplacement(target, pick, words, pending.removed)
                }
            } catch (failure: ReviewCallFailure) { notice = failure.message }
            catch (failure: IOException) { notice = failure.message }
            catch (_: IllegalArgumentException) { notice = "Could not verify the linked conversation" }
            finally { if (link === pending) link = null }
        }
    }

    private suspend fun archivedDraft(link: ThreadPromptLink, previous: ArchivedThreadDraft? = null): ArchivedThreadDraft {
        val body = previous?.let { buildJsonObject {
            put("version", it.version)
            put("text", requireNotNull(link.text))
        } }
        val result = controller.reviewGateway.read<ArchivedThreadDraft>(link.machine, if (body == null) "GET" else "PUT",
            listOf("app-conversations", link.thread, "archived-draft"), body)
        if (result.conversation.thread != link.thread || result.conversation.account.isBlank() || result.conversation.provider.isBlank() ||
            !result.version.matches(Regex("[0-9a-f]{64}")) || !result.hasContent && result.text.any { !it.isPromptSpace() } ||
            previous != null && (result.conversation != previous.conversation || result.text != link.text)) {
            throw ReviewCallFailure(null, "Could not verify the archived draft")
        }
        return result
    }

    fun closeArchived(shown: ArchivedPrompt) {
        if (archived === shown) cancelLink()
    }

    fun keepArchived(shown: ArchivedPrompt) {
        if (archived === shown && shown.asksReplace) archived = shown.copy(link = shown.link.copy(text = null))
    }

    fun replaceArchived(shown: ArchivedPrompt) {
        if (archived === shown && shown.asksReplace) linkJob = scope.launch { writeArchived(shown) }
    }

    private suspend fun writeArchived(shown: ArchivedPrompt) {
        if (archived !== shown) return
        val busy = shown.copy(saving = true)
        archived = busy
        try {
            val (current, message) = try {
                archivedDraft(shown.link, shown.draft) to promptNotice(shown.link.removed)
            } catch (failure: ReviewCallFailure) {
                if (failure.status != 409 || failure.wireCode != "ArchivedDraftChanged") throw failure
                // A conflict retires the proposal. Read the saved draft again without retrying the edit.
                archivedDraft(shown.link) to "The saved draft changed. Your linked prompt was not applied."
            }
            if (current.conversation != shown.draft.conversation) throw ReviewCallFailure(null, "The archived conversation changed")
            if (archived === busy) archived = ArchivedPrompt(shown.link.copy(text = null), current, notice = message)
        } catch (failure: Exception) {
            if (failure is kotlinx.coroutines.CancellationException) throw failure
            if (archived === busy) {
                archived = null
                notice = if (failure is ReviewCallFailure || failure is IOException) failure.message else "Could not verify the archived draft"
            }
        }
    }

    fun keepMine() { replacement = null }

    fun replace(shown: PromptReplacement) {
        if (replacement !== shown) return
        replacement = null
        if (!selected(shown.target)) return
        linkJob = scope.launch {
            try {
                val reader = controller.reader(shown.target)
                reader.poll(fullPage = true)
                if (!selected(shown.target)) return@launch
                val draft = controller.drafts(shown.target)
                draft.observe(requireNotNull(reader.latest))
                draft.replaceMainText(shown.pick, shown.text)
                notice = promptNotice(shown.removed)
            } catch (failure: ReviewCallFailure) { notice = failure.message }
            catch (failure: IOException) { notice = failure.message }
            catch (_: IllegalArgumentException) { notice = "Could not verify the linked draft" }
        }
    }
}

internal fun promptNotice(removed: Int) = if (removed == 0) "Prompt from a link · ready to review"
    else "Prompt from a link · removed $removed hidden characters"

@Composable
internal fun ComposerEntryDialogs(controller: SkidbladnirController) {
    val entry = controller.composerEntry
    entry.notice?.let {
        AlertDialog(onDismissRequest = { entry.notice = null }, text = { Text(it) },
            confirmButton = { TextButton(onClick = { entry.notice = null }) { Text("Close") } })
        return
    }
    entry.archived?.let { shown ->
        ArchivedDraftDialog(entry, shown, controller.machineLabel(shown.link.machine))
        return
    }
    entry.replacement?.let { shown ->
        AlertDialog(onDismissRequest = entry::keepMine, title = { Text("Replace this draft?") },
            text = { Text(promptNotice(shown.removed) + "\n\n" + shown.text, maxLines = 10) },
            dismissButton = { TextButton(onClick = entry::keepMine) { Text("Keep mine") } },
            confirmButton = { TextButton(onClick = { entry.replace(shown) }) { Text("Replace") } })
        return
    }
    val share = entry.inbox.find { it.id == entry.offer } ?: return
    if (controller.state is SkidbladnirUiState.Dashboard || controller.state is SkidbladnirUiState.Terminal || controller.conversationTarget != null) {
        AlertDialog(onDismissRequest = { entry.offer = null }, title = { Text("Shared content") },
            text = { Text((listOf(share.text) + share.fileLabels + share.warnings)
                .filter { it.isNotEmpty() }.joinToString("\n"), maxLines = 12) },
            dismissButton = { TextButton(onClick = { entry.removeShare(share) }) { Text("Discard") } },
            confirmButton = { TextButton(onClick = {
                entry.offer = null
                controller.openShareForge(share)
            }) { Text(if (share.forge == null) "New conversation" else "Check launch") } })
    }
}
