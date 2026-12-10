package dev.niels.skidbladnir

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.Saver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal const val MANAGED_SESSION_PROTOCOL = "managed-orchestration/1"
internal const val COMPOSER_GOAL_CAPABILITY = "review-composer-goal/1"
internal const val COMPOSER_COMPACTION_CAPABILITY = "review-composer-compaction/1"
internal const val FRESH_CONTEXT_CAPABILITY = "review-fresh-context/1"

@Serializable internal data class ReviewSchedule(
    val enabled: Boolean, val threadMode: String, val timing: String, val count: Int,
    val nextAt: String? = null, val lastState: String? = null, val lastError: String? = null,
    val inputId: String? = null, val thread: String? = null,
)

@Serializable internal data class ReviewWork(
    val id: String, val kind: String, val state: String, val parentId: String? = null, val label: String? = null,
    val schedule: ReviewSchedule? = null,
)
@Serializable internal data class ReviewWorkInspection(
    val id: String, val runId: String, val kind: String, val work: List<ReviewInspectedWork>,
    val archiveId: String? = null, val script: String? = null, val result: String? = null, val error: String? = null,
    val logs: List<String> = emptyList(), val omissions: List<String> = emptyList(),
) {
    fun matches(scope: String): Boolean {
        val selected = work.firstOrNull() ?: return false
        if (scope != id || selected.id != id || selected.kind != kind) return false
        return when (kind) {
            "workflow" -> id == runId && selected.parentId == null
            "workflow-definition" -> id == runId && id.startsWith("workflow-file/") &&
                selected.parentId == null && work.size == 1
            "step", "question" -> runId.startsWith("host-workflow/") && selected.parentId == runId &&
                id.startsWith("$runId/$kind/") && work.size == 1 && script == null && result == null && error == null && logs.isEmpty()
            "phase" -> selected.parentId == runId && id.startsWith("$runId/phase/") &&
                script == null && result == null && error == null && logs.isEmpty()
            else -> false
        }
    }
}
@Serializable internal data class ReviewInspectedWork(
    val id: String, val kind: String, val state: String, val parentId: String? = null, val label: String? = null,
    val nativeId: String? = null, val output: String? = null, val detail: String? = null,
)

@Composable
internal fun WorkInspection(inspection: ReviewWorkInspection) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        InspectedWorkRow(inspection.work.first())
        inspection.archiveId?.let { Text("Archive $it", color = Muted) }
        inspection.script?.let { InspectionSection("Script", listOf(it), code = true) }
        inspection.result?.let { InspectionSection("Result", listOf(it)) }
        inspection.error?.let { InspectionSection("Error", listOf(it)) }
        if (inspection.logs.isNotEmpty()) InspectionSection("Log", inspection.logs)
        if (inspection.work.size > 1) {
            Text("Members", color = Gold)
            inspection.work.drop(1).forEach { InspectedWorkRow(it) }
        }
        if (inspection.omissions.isNotEmpty()) InspectionSection("Omissions", inspection.omissions)
    }
}

@Composable
private fun InspectedWorkRow(work: ReviewInspectedWork) {
    Column {
        Text("${work.label ?: work.kind} · ${work.id} · ${work.state}", color = Bone)
        work.parentId?.let { Text("Parent $it", color = Muted) }
        work.nativeId?.takeIf { it != work.id }?.let { Text("Native ID $it", color = Muted) }
        work.detail?.let { Text(it, color = Bone) }
        work.output?.let { Text(it, color = Bone) }
    }
}

@Composable
private fun InspectionSection(label: String, paragraphs: List<String>, code: Boolean = false) {
    Column {
        Text(label, color = Gold)
        paragraphs.forEach { Text(it, color = Bone, fontFamily = NidavellirType.Data.takeIf { code }) }
    }
}

private data class WorkRow(val work: ReviewWork, val depth: Int)

private fun List<ReviewWork>.tree(): List<WorkRow> {
    val ids = groupingBy { it.id }.eachCount()
    val children = groupBy { it.parentId }
    val seen = mutableSetOf<String>()
    return buildList {
        fun visit(work: ReviewWork, depth: Int) {
            if (work.id.isEmpty() || ids[work.id] != 1 || !seen.add(work.id)) return
            add(WorkRow(work, depth))
            children[work.id].orEmpty().forEach { visit(it, depth + 1) }
        }
        this@tree.filter { it.parentId == null || ids[it.parentId] != 1 }.forEach { visit(it, 0) }
        this@tree.forEach { visit(it, 0) }
    }
}

private fun ReviewAvailableAction.isWorkControl() = operation != "direct" && operation != "queue" && operation != "plan.save"

private fun ConversationPage?.offers(id: String?) = this?.availableActions.orEmpty().filter {
    it.target == id && it.isWorkControl()
}.map {
    if (it.reason != null || it.supported) it else it.copy(reason = "control details unavailable in this client")
}

private fun ConversationPage?.workWithTargets(): List<ReviewWork> {
    if (this == null) return emptyList()
    val ids = work.mapTo(mutableSetOf()) { it.id }
    return work + availableActions.mapNotNull { action ->
        val id = action.target?.takeIf { action.isWorkControl() && ids.add(it) } ?: return@mapNotNull null
        val label = when {
            id == target?.word("thread") -> "Conversation"
            action.isMcpCallback || action.operation == "claude.mcp.oauth.start" || action.operation == "codex.mcp.oauth.start" -> action.title
            else -> "Control target"
        }
        ReviewWork(id = id, kind = "control", state = "", label = label)
    }
}

internal fun ConversationPage?.hasWork() = workWithTargets().isNotEmpty() || offers(null).isNotEmpty() || !this?.commands.isNullOrEmpty()

@Composable
private fun WorkActionButton(offer: ReviewAvailableAction, enabled: Boolean, open: (ReviewAvailableAction) -> Unit) {
    if (offer.reason != null) {
        Text("${offer.title} · ${offer.reason}", color = Muted)
    } else {
        TextButton(enabled = enabled, onClick = { open(offer) }) { Text(offer.title) }
    }
}

@Serializable internal data class FeedbackDraft(val text: String, val note: Boolean, val revision: Long?)
@Serializable internal data class WorkControl(
    val id: String, val target: JsonObject, val epoch: String, val offer: ReviewAvailableAction, val arguments: JsonObject? = null, val queuedMessage: QueuedMessage? = null, val queueChanges: QueueEditChanges? = null, val feedbackDraft: FeedbackDraft? = null,
) {
    fun body() = buildJsonObject {
        put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
        put("target", target)
        put("epoch", epoch)
        put("action", buildJsonObject {
            put("operation", offer.operation)
            offer.target?.let { put("targetId", it) }
            arguments?.takeIf { it.isNotEmpty() }?.let { fields ->
                put("arguments", buildJsonObject {
                    fields.forEach { (key, value) -> put(key, value) }
                    queuedMessage?.let { put("base_sha256", it.digest) }
                })
            }
        })
    }

    fun stillOffered(page: ConversationPage?, pane: PaneRef): Boolean =
        page?.epoch == epoch && page.target == target && page.session == pane.lifetime &&
            pane.matches(target) &&
            (offer.target == null || page.workWithTargets().count { it.id == offer.target } == 1) &&
            offer in page.offers(offer.target) && offer.reason == null
}

@Composable
internal fun PassageWorkDialog(api: ReviewGateway, reader: ConversationReader, drafts: SessionDrafts, busy: Boolean,
    act: (suspend () -> Unit) -> Unit, cwd: String, host: String, profileIdentity: (MachineHandle, String, String) -> AgentIdentity,
    openFork: suspend (PassageFork) -> Unit,
    rootChanges: PassageChanges?, activePane: PaneRef, openChanges: (PassageChanges) -> Unit,
    openOutput: (String, ConversationPage) -> Unit, opening: String? = null, onDismiss: () -> Unit) {
    val context = androidx.compose.ui.platform.LocalContext.current
    val page = reader.latest
    val rows = page.workWithTargets().tree()
    var selected by rememberSaveable { mutableStateOf<String?>(null) }
    var showCommands by rememberSaveable { mutableStateOf(false) }
    var confirming by rememberSaveable(reader.pane, stateSaver = Saver<WorkControl?, String>(
        save = { control -> control?.takeUnless { it.offer.isMcpCallback }?.let { productJson.encodeToString(WorkControl.serializer(), it) } },
        restore = { productJson.decodeFromString(WorkControl.serializer(), it) },
    )) { mutableStateOf(opening?.let { productJson.decodeFromString(WorkControl.serializer(), it) }) }
    fun closeEdit() {
        val action = confirming
        if (action?.queueChanges != null) queueAttachmentFile(context, action.id, "").deleteRecursively()
        confirming = null
    }
    val form = confirming?.let { action ->
        rememberSaveable(action.id, saver = ActionFormState.saver(action.offer)) { ActionFormState(action.offer, action.queuedMessage?.let { mapOf("text" to it.text) } ?: action.arguments?.word("reason")?.let { mapOf("reason" to it) }.orEmpty()) }
    }
    val active = rows.firstOrNull { it.work.id == selected }?.work
    val pending = drafts.workPending
    val canControl = !busy && pending == null && reader.workCurrent
    val recallTarget = page?.availableActions.orEmpty().singleOrNull { it.operation == "queue.recall" }?.target
    val recallWork = rows.firstOrNull { it.work.id == recallTarget }?.work
    val recall = recallWork?.let { work -> page.offers(work.id).singleOrNull { it.operation == "queue.recall" } }

    fun open(offer: ReviewAvailableAction) {
        val target = page?.target ?: return
        val epoch = page.epoch?.takeIf(String::isNotBlank) ?: return
        val control = WorkControl(reviewId(), target, epoch, offer)
        if (offer.operation == "queue.edit" && offer.target != null) {
            act {
                val row = reader.queuedMessage(offer.target, page)
                if (control.stillOffered(reader.latest, reader.pane)) {
                    confirming = control.copy(queuedMessage = row, queueChanges = if (row.richEdit)
                        QueueEditChanges(row.attachments.indices.toList(), emptyList(), row.threadReferences, row.model) else null)
                }
            }
        } else {
            confirming = control
        }
    }

    AlertDialog(
        onDismissRequest = { if (!busy) { closeEdit(); onDismiss() } },
        title = {
            Column {
                Text(if (showCommands) "Native commands and skills" else "Work")
                drafts.workNotice?.let {
                    androidx.compose.foundation.text.selection.SelectionContainer {
                        Text(it, color = Gold, style = MaterialTheme.typography.bodyMedium)
                    }
                }
            }
        },
        text = {
            Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (!reader.workCurrent) Text("Live work unavailable · controls paused", color = Gold)
                val action = confirming
                if (action != null && form != null) {
                    PassageActionForm(action.offer, form)
                    if (action.queueChanges != null && action.queuedMessage != null && page != null) {
                        QueueEditControls(action, form, page, api, reader.pane, reader.workCurrent, !busy && reader.workCurrent, act) { changes ->
                            if (confirming != action || changes.added.size > action.queueChanges.added.size &&
                                (!action.stillOffered(reader.latest, reader.pane) || reader.latest?.attachmentRoute("queue") != page.attachmentRoute("queue"))) false else {
                                confirming = action.copy(queueChanges = changes)
                                for (removed in action.queueChanges.added - changes.added.toSet()) {
                                    queueAttachmentFile(context, action.id, removed.id).delete()
                                }
                                true
                            }
                        }
                    }
                    if (action.offer.operation == "session.interrupt") {
                        Text("Affects the turn running when the provider receives it", color = Muted)
                    }
                } else if (showCommands) {
                    for (command in page?.commands.orEmpty()) {
                        Text(listOfNotNull(command.name, command.argumentHint).joinToString(" "))
                        command.description?.let { Text(it, color = Muted, style = MaterialTheme.typography.bodySmall) }
                    }
                } else {
                    rootChanges?.let { pick -> TextButton(onClick = { openChanges(pick) }) { Text("Changes") } }
                    if (recall != null) {
                        recallWork.label?.let { Text(it, color = Muted, maxLines = 2) }
                        WorkActionButton(recall, canControl, ::open)
                    }
                    if (!page?.commands.isNullOrEmpty()) {
                        TextButton(onClick = { showCommands = true }) { Text("Native commands and skills") }
                    }
                    if (rows.isNotEmpty() && page.offers(null).isNotEmpty()) {
                        TextButton(onClick = { selected = null; confirming = null }) {
                            Text(if (selected == null) "› Session controls" else "Session controls")
                        }
                    }
                    for ((work, depth) in rows) {
                        val name = work.label?.takeIf { it.isNotBlank() } ?: work.kind
                        val label = listOfNotNull(work.state, name, work.id.takeUnless { work.kind == "queued input" }).filter(String::isNotEmpty).joinToString(" · ")
                        TextButton(modifier = Modifier.padding(start = (depth.coerceAtMost(5) * 12).dp), onClick = {
                            selected = work.id
                            confirming = null
                        }) {
                            Text(if (active?.id == work.id) "› $label" else label)
                        }
                        if (depth == 0 && work.parentId != null) Text("Parent ${work.parentId}", color = Muted)
                    }
                    for (offer in page.offers(active?.id)) {
                        if (offer != recall) WorkActionButton(offer, canControl, ::open)
                    }
                    if (active != null && page?.work?.count { it.id == active.id } == 1) {
                        TextButton(enabled = !busy && !page.epoch.isNullOrBlank(), onClick = { openOutput(active.id, page) }) {
                            Text(if (active.kind in setOf("workflow", "workflow-definition", "phase", "step", "question")) "Inspect work" else "View work output")
                        }
                        reader.changes(activePane, active.id)?.let { pick ->
                            TextButton(onClick = { openChanges(pick) }) { Text("View work edits") }
                        }
                    }
                }
                drafts.fork?.let { fork ->
                    val trustAction = if (!fork.opening && fork.conversation.provider == "Claude") workspaceTrustAction(fork.workspaceTrust) else null
                    fork.workspaceTrust?.let { WorkspaceTrustDetails(host, profileIdentity, it) }
                    TextButton(enabled = !busy, onClick = {
                        act {
                            if (drafts.fork != fork) return@act
                            try {
                                if (trustAction != null) drafts.advanceForkWorkspace(fork) else openFork(fork)
                            } catch (failure: ReviewCallFailure) {
                                drafts.workNotice = failure.message
                            }
                        }
                    }) {
                        Text(when {
                            fork.opening -> "Check conversation opening"
                            trustAction != null -> trustAction
                            fork.restoreArchive -> "Restore archived conversation"
                            else -> "Open conversation result"
                        })
                    }
                }
                if (pending != null) TextButton(enabled = !busy, onClick = {
                    act { drafts.workControl(pending, submit = false, cwd) }
                }) { Text("Check control receipt") }
            }
        },
        confirmButton = {
            val action = confirming
            if (showCommands) TextButton(onClick = { showCommands = false }) { Text("Back to work") }
            else if (action == null) TextButton(onClick = onDismiss) { Text("Done") }
            else {
                val args = form?.arguments(attachmentOnly = action.queueChanges?.hasFiles == true)
                TextButton(enabled = !busy && args != null, onClick = {
                    val request = action.copy(arguments = args ?: return@TextButton)
                    act {
                        if (!reader.workCurrent) {
                            drafts.workNotice = "Checking live work…"
                            val current = try {
                                reader.poll(fullPage = true)
                                reader.workCurrent
                            } catch (_: ReviewCallFailure) {
                                false
                            } catch (_: IllegalArgumentException) {
                                false
                            }
                            if (!current) {
                                drafts.workNotice = "Live work unavailable · try again"
                                return@act
                            }
                        }
                        if (!action.stillOffered(reader.latest, reader.pane)) {
                            drafts.workNotice = "Control changed · review work again"
                        } else {
                            val prepared = if (action.queueChanges != null && action.queuedMessage != null) {
                                try {
                                    action.queueChanges.prepare(request, action.queuedMessage, requireNotNull(reader.latest), context, api, activePane)
                                } catch (failure: ReviewCallFailure) {
                                    drafts.workNotice = failure.message
                                    return@act
                                } catch (_: java.io.IOException) {
                                    drafts.workNotice = "Could not read the selected file · select it again"
                                    return@act
                                }
                            } else request
                            if (!action.stillOffered(reader.latest, reader.pane)) {
                                drafts.workNotice = "Queued message changed · reopen it"
                                return@act
                            }
                            if (action.queueChanges != null && action.queuedMessage != null) {
                                val parts = action.queueChanges.kept.map { action.queuedMessage.attachments[it] } +
                                    action.queueChanges.added.map { it.descriptor }
                                requireNotNull(reader.latest).attachmentProblem("queue", false, parts)?.let {
                                    drafts.workNotice = it
                                    return@act
                                }
                            }
                            closeEdit()
                            drafts.workControl(prepared, submit = true, cwd)
                        }
                    }
                }) { Text("Confirm") }
            }
        },
        dismissButton = {
            if (confirming != null) TextButton(enabled = !busy, onClick = { closeEdit() }) { Text("Cancel") }
        },
    )
}
