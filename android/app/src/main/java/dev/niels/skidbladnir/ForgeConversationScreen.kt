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
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.rememberCoroutineScope
import kotlinx.coroutines.launch
import okio.utf8Size
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.DialogWindowProvider

@Composable
internal fun ForgeConversationScreen(
    picker: ForgeSurface.Conversations,
    profileMark: String,
    canMatchDirectory: Boolean,
    enabled: Boolean,
    controller: SkidbladnirController,
    triageEnabled: Boolean,
) {
    val request = picker.request
    if (request.worktrees) {
        ForgeWorktreeScreen(picker, profileMark, enabled, controller)
        return
    }
    var opening by remember(request.pickerLease) { mutableStateOf(picker.result == null) }
    if (opening && picker.result == null) {
        // Commit the opening feedback before composing the search field and full picker.
        val view = LocalView.current
        DisposableEffect(view) {
            val ready = Runnable { opening = false }
            if (view.isHardwareAccelerated) view.viewTreeObserver.registerFrameCommitCallback(ready)
            else view.postOnAnimation(ready)
            onDispose {
                if (view.viewTreeObserver.isAlive) view.viewTreeObserver.unregisterFrameCommitCallback(ready)
                view.removeCallbacks(ready)
            }
        }
        Text("Loading conversations…", color = Muted, modifier = Modifier.padding(16.dp))
        return
    }
    if (opening) SideEffect { opening = false }
    val triage=controller.reviewGateway.triage
    var selected by remember(request.scope) {mutableStateOf(emptyMap<String,RetainedConversation>())}
    val cached = remember(request.pickerLease) { androidx.compose.runtime.mutableStateMapOf<Triple<String?,String,String>, RetainedConversations>() }
    val key = Triple(request.cwd, request.query, request.shelf)
    val source = (picker.result as? GatewayResult.Success)?.value
    if (source != null) androidx.compose.runtime.SideEffect { cached[key] = source }
    val offline = (picker.result as? GatewayResult.Failure)?.failure == GatewayFailure.Transport && triageEnabled && cached.isNotEmpty()
    val local = triage.queued(request.scope.machine)
    val page = source ?: cached[key] ?: RetainedConversations(emptyList(), emptyList())
    val rows = buildList {
        for (row in page.conversations) {
            val queued = local[row.conversation.thread]?.pending()?.lifecycle
            if (queued == null) add(row) else if (queued.state == request.shelf) add(row.copy(lifecycle=queued, pinned=queued.pinnedAt!=null))
        }
        for ((other, record) in cached) if (other!=key && other.first==request.cwd && other.second==request.query) {
            for (row in record.conversations) {
                val queued = local[row.conversation.thread]?.pending()?.lifecycle ?: continue
                if (queued.state == request.shelf && none { it.conversation.thread == row.conversation.thread })
                    add(row.copy(lifecycle=queued, pinned=queued.pinnedAt!=null))
            }
        }
    }
    val shelf = request.shelf
    val directoryMatched = request.cwd != null
    var reading by remember(request) { mutableStateOf<RetainedConversation?>(null) }
    reading?.let { row ->
        SavedHistory(controller.reviewGateway, request.scope.machine, controller.machineLabel(request.scope.machine), row) { reading = null }
    }
    var deleteSelection by remember(request) { mutableStateOf<RetainedConversation?>(null) }
    deleteSelection?.takeIf { enabled }?.let { row ->
        val root = row.archivedDeleteRoot ?: return@let
        AlertDialog(
            onDismissRequest = { deleteSelection = null },
            title = { Text("Permanently delete archived conversation?") },
            text = { Text("${row.title}\n#$root\nCodex deletes its saved history and may also delete chats spawned from this one.") },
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
            Text(profileMark, color = Muted, style = MaterialTheme.typography.labelLarge)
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
        TriageFeedback(triage) {controller.refineForgeConversations(request)}
        if (selected.isNotEmpty()) BulkTriage(request, selected.values.toList(), triage, {selected=emptyMap()}) {controller.refineForgeConversations(request)}
        picker.notice?.let { Text(it, color = Muted) }
        LazyColumn(
            Modifier.fillMaxWidth().weight(1f),
            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
        ) {
            if (!triageEnabled) {
                item { Text("This profile changed or is unavailable.", color = Muted) }
                return@LazyColumn
            }
            if (offline) item {Text("Offline · last observed conversations", color=Muted)}
            when {
                picker.result == null -> item { Text("Loading conversations…", color = Muted) }
                picker.result is GatewayResult.Failure && !offline -> item {
                    Text("Could not list conversations.", color = Muted)
                    TextButton(onClick = { controller.refineForgeConversations(request) }) {
                        Text("Try again")
                    }
                }
                else -> {
                    for (reason in page.partialReasons) item { Text(reason.notice, color = Muted) }
                    if (rows.isEmpty() && page.partialReasons.isEmpty()) item { Text("No matching $shelf conversations.", color = Muted) }
                    if (page.truncated) item { Text("More conversations match. Refine the search.", color = Muted) }
                    items(rows, key = { it.conversation.thread }) { row ->
                        if (row.lifecycle!=null && !row.archived) {
                            val id=row.conversation.thread
                            androidx.compose.material3.FilterChip(selected=id in selected, onClick={
                                selected=if(id in selected) selected-id else selected+(id to row)
                            }, label={Text(if(id in selected) "Selected" else "Select ${row.title}")})
                        }
                        if (page.canReorder && shelf == "active" && row.lifecycle?.state == "active" && (row.pinned != true || row.lifecycle.pinnedAt != null)) {
                            val index = rows.indexOf(row)
                            Row {
                                for ((delta, label) in listOf(-1 to "Move up", 1 to "Move down")) {
                                    val neighbor = rows.getOrNull(index + delta) ?: continue
                                    if ((row.pinned == true) != (neighbor.pinned == true) || row.pinned == true && neighbor.lifecycle?.pinnedAt == null) continue
                                    TextButton(enabled = enabled && !picker.ordering && !triage.busy,
                                        onClick = { controller.moveForgeConversation(request, row, neighbor) }) { Text(label) }
                                }
                            }
                        }
                        TextButton(enabled = enabled, onClick = { reading = row }) { Text("Read history") }
                        Row(Modifier.fillMaxWidth()) {
                            ConversationChoice(row, row.detail + (if (row.conversation.thread in local) " · waiting to sync" else ""),
                                enabled && request.scope.canReopen(row), Modifier.weight(1f)) { controller.selectForgeConversation(request, row) }
                            if (row.lifecycle != null && (!row.archived || row.lifecycle.state == "archived")) ConversationVisibilityButton(
                                controller.reviewGateway, request.scope.machine, row.conversation.thread, row.lifecycle, triageEnabled, selection = SavedVisibilityScope(request.scope.profile.encoded, row.conversation.account, row.cwd),
                            ) { controller.refineForgeConversations(request) }
                            if (row.lifecycle == null && !row.archived) TextButton(
                                enabled = enabled && picker.pendingAction?.running != true,
                                onClick = { controller.changeForgeConversation(request, row, archive = true) },
                            ) { Text("Archive") }
                            if (row.pinOperation in setOf("thread.pin", "thread.unpin", "app.pin", "app.unpin")) TextButton(
                                enabled = enabled && picker.pendingAction?.running != true,
                                onClick = { controller.changeForgeConversation(request, row) },
                            ) { Text(if (row.pinned == true) "Unpin" else "Pin") }
                            if (row.archived && row.archivedDeleteRoot != null) TextButton(
                                enabled = enabled && picker.pendingAction?.running != true,
                                onClick = { deleteSelection = row },
                            ) { Text("Delete archive") }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ConversationChoice(row: RetainedConversation, detail: String, enabled: Boolean, modifier: Modifier, choose: () -> Unit) {
    TextButton(enabled = enabled, onClick = choose, modifier = modifier.heightIn(min = 48.dp)) {
        Column(Modifier.fillMaxWidth()) {
            Text(row.title, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(detail, color = Muted, style = MaterialTheme.typography.labelMedium)
        }
    }
}

@Composable
internal fun RecoverySelection(
    authority: HostIdentity, current: LifecycleCurrentRow, discard: Boolean, liveSessions: List<TmuxSession>?,
    controller: SkidbladnirController, dismiss: () -> Unit,
) {
    val slot = current.slot
    val scope = rememberCoroutineScope()
    val chooseSettings = (current.state as? RecoveryState.Choose)?.value?.reason == "choose_reopen_settings"
    var query by remember(slot) { mutableStateOf(current.candidate?.nativeThread ?: if (chooseSettings) current.name.replace('-', ' ') else "") }
    var selected by remember(slot) { mutableStateOf<RetainedConversation?>(null) }
    var shelf by remember(slot) { mutableStateOf("recent") }
    var cursor by remember(slot, query, shelf) { mutableStateOf<String?>(null) }
    var result by remember(slot, query, shelf, cursor, liveSessions != null) { mutableStateOf<GatewayResult<RetainedConversations>?>(null) }
    var status by remember(slot) { mutableStateOf<String?>(null) }
    var sending by remember(slot) { mutableStateOf(false) }
    LaunchedEffect(authority, slot, query, shelf, cursor, liveSessions != null) {
        if (!discard && liveSessions != null) result = controller.recoveryCatalog(authority, slot, query, shelf, cursor)
    }
    fun submit(conversation: ReviewConversation?) {
        if (sending || status != null) return
        sending = true
        val key = LifecycleOperationKey(authority.storeIncarnation, java.util.UUID.randomUUID().toString())
        scope.launch {
            status = controller.changeRecovery(authority, slot, key, conversation, conversation != null && chooseSettings)
            sending = false
        }
    }
    AlertDialog(onDismissRequest = dismiss,
        title = {
            val window = (LocalView.current.parent as? DialogWindowProvider)?.window
            SideEffect {
                if (window != null && window.attributes.windowAnimations != 0) window.setWindowAnimations(0)
            }
            Text(if (discard) "Discard this recovery slot?" else "Choose a conversation")
        },
        text = {
            Column {
                Text(current.name)
                when {
                    status != null -> Text(checkNotNull(status))
                    sending -> Text("Checking recovery…")
                    liveSessions == null -> Text("Recovery changed. Select the session again.")
                    !discard && selected != null -> {
                        val choice = requireNotNull(selected)
                        Text(choice.title)
                        Text(choice.conversation.thread)
                        val matches = liveSessions.filter { it.matchesRecovery(choice.conversation) }
                        for (session in matches) key(session.recoverySlot, session.lifecycleTargets) {
                            TextButton(onClick = {
                                if (controller.visitRecovery(authority, slot, choice.conversation, session)) dismiss()
                                else status = "The selected terminal changed. Select the session again."
                            }) { Text("Visit ${session.tmuxName} · ${session.activePaneId}") }
                        }
                        if (matches.isEmpty()) TextButton(onClick = { submit(choice.conversation) }) {
                            Text(if (chooseSettings) "Use ${current.scope?.profile} current permissions and defaults" else "Reopen with original settings")
                        }
                        TextButton(onClick = { selected = null }) { Text("Choose another conversation") }
                    }
                    !discard -> {
                        OutlinedTextField(query, { if (it.utf8Size() <= 256 && !it.hasDisplayUnsafeCodePoint()) query = it }, label = { Text("Search conversations") })
                        Row { for (value in listOf("recent", "settled", "snoozed", "archived")) TextButton(onClick = { shelf = value }, enabled = shelf != value) { Text(value) } }
                        when (val page = result) {
                            null -> Text("Loading conversations…")
                            is GatewayResult.Failure -> Text("Catalog unavailable. Refresh the host and select this session again.")
                            is GatewayResult.Success -> {
                                for (reason in page.value.partialReasons) Text(reason.notice)
                                if (page.value.truncated && page.value.nextCursor == null) Text("More conversations match. Refine the search.")
                                Row {
                                    if (cursor != null) TextButton(onClick = { cursor = null }) { Text("First page") }
                                    page.value.nextCursor?.let { next ->
                                        TextButton(onClick = { cursor = next }) { Text("Next page") }
                                    }
                                }
                                if (page.value.conversations.isEmpty()) Text("No matching conversations")
                                LazyColumn(Modifier.heightIn(max = 360.dp)) {
                                    items(page.value.conversations, key = { it.conversation.thread }) { row ->
                                        ConversationChoice(row, row.detail + " · " + row.updatedAt + "\n" + row.conversation.thread,
                                            !sending && !row.archived && row.lifecycle?.state !in setOf("archived", "deleted"), Modifier.fillMaxWidth()) { selected = row }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        },
        confirmButton = {
            if (discard && status == null) TextButton(onClick = { submit(null) }, enabled = !sending && liveSessions != null) { Text("Discard slot") }
        },
        dismissButton = { TextButton(onClick = dismiss) { Text(if (status == null) "Back" else "Done") } },
    )
}
