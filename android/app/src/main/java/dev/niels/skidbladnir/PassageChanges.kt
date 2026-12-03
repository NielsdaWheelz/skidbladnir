package dev.niels.skidbladnir

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import java.nio.file.Paths
import java.text.NumberFormat
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal data class PassageChanges(
    val pane: PaneRef, val conversation: ReviewConversation, val epoch: String,
    val checkoutCwd: String?, val edits: Boolean, val workId: String?, val target: JsonObject?,
    val liveWorkspace: String?, val hostEditor: Boolean,
)

internal fun PassageChanges.editorControl(file: ChangedPath?): WorkControl? {
    if (!hostEditor || target == null || liveWorkspace == null) return null
    val args = buildJsonObject {
        put("workspace", liveWorkspace)
        file?.root?.takeIf { it.isNotEmpty() }?.let { put("worktree", it) }
        put("path", file?.path ?: ".")
    }
    return WorkControl(reviewId(), target, epoch, ReviewAvailableAction("workspace.open"), args)
}

internal fun ConversationReader.changes(activePane: PaneRef, workId: String? = null): PassageChanges? {
    val page = latest ?: return null
    if (activePane != pane || page.session != pane.lifetime) return null
    val live = workCurrent && MANAGED_SESSION_PROTOCOL in page.capabilities
    val retained = page.activity == "offline" && page.target == null
    if (!live && !retained) return null
    val conversation = page.conversation ?: return null
    val epoch = page.epoch?.takeIf(String::isNotBlank) ?: return null
    val edits = "edits" in page.capabilities
    if (workId != null && (!edits || page.work.singleOrNull { it.id == workId }?.kind !in setOf("agent", "child", "subagent"))) return null
    val checkout = page.workspaceCwd?.takeIf { live && workId == null && it.isNotBlank() && "workspace-diff" in page.capabilities }
    if (checkout == null && !edits) return null
    return PassageChanges(pane, conversation, epoch, checkout, edits, workId, page.target,
        page.workspaceCwd?.takeIf { live }, live && "review-workspace-editor/1" in page.capabilities)
}

@Serializable
private data class ChangesPage(
    val session: SessionLifetime, val conversation: ReviewConversation, val epoch: String,
    val workspaceCwd: String? = null, val workId: String? = null, val turn: String? = null,
    val olderCursor: String? = null, val newerCursor: String? = null,
    val clippedBefore: Boolean = false, val clippedAfter: Boolean = false, val omittedBefore: Boolean = false,
    val filePreview: WorkspaceFilePreview? = null,
    val gaps: List<String> = emptyList(), val blocks: List<ReviewBlock>, val capabilities: List<String> = emptyList(),
)

internal data class ChangedPath(val root: String, val path: String) {
    fun inside(workspace: String): Boolean =
        runCatching { Paths.get(root.ifEmpty { workspace }).resolve(path).normalize().startsWith(Paths.get(workspace)) }.getOrDefault(false)
}

private fun ReviewBlock.currentFile(): ChangedPath? {
    val root = source.word("worktree") ?: if (source.word("kind") == "workspace-file") "" else return null
    return source.word("newPath")?.takeIf(String::isNotBlank)?.let { ChangedPath(root, it) }
}

private fun ReviewBlock.nativeFiles(workspace: String?): List<ChangedPath> {
    if (workspace == null) return emptyList()
    return editFiles.mapNotNull { name ->
        runCatching {
            val root = Paths.get(workspace)
            val target = root.resolve(name).normalize()
            if (target != root && target.startsWith(root)) ChangedPath("", root.relativize(target).toString()) else null
        }.getOrNull()
    }
}

private data class ChangesRead(val checkout: Boolean, val turn: String? = null, val cursor: String? = null,
    val file: ChangedPath? = null, val expectedNext: String? = null) {
    fun request(pick: PassageChanges, preview: WorkspaceFilePreview? = null): JsonObject {
        val cwd = if (file != null) pick.liveWorkspace else pick.checkoutCwd.takeIf { checkout }
        return buildJsonObject {
            if (file != null && (preview == null || preview.rendersSource)) put("completeSource", true)
            preview?.let {
                put("fileRevision", it.revision)
                it.assets?.let { assets -> put("fileAssets", assets) }
            }
            put("target", pick.pane.wire())
            put("conversation", productJson.encodeToJsonElement(ReviewConversation.serializer(), pick.conversation))
            put("epoch", pick.epoch)
            put("kind", when {
                file != null -> "workspace-file"
                checkout -> "workspace-diff"
                else -> "edits"
            })
            file?.let {
                if (it.root.isNotEmpty()) put("worktree", it.root)
                put("file", buildJsonObject {
                    put("code", "")
                    put("path", it.path)
                })
            }
            if (checkout) put("workspaceCwd", requireNotNull(cwd))
            else {
                pick.workId?.let { put("workId", it) }
                turn?.let { put("turn", it) }
                if (cursor == null) put("latest", true)
            }
            cursor?.let { put("cursor", it) }
        }
    }

    suspend fun fetch(gateway: ReviewGateway, pick: PassageChanges): ChangesPage {
        val cwd = if (file != null) pick.liveWorkspace else pick.checkoutCwd.takeIf { checkout }
        val page = gateway.read<ChangesPage>(pick.pane.lifetime.machine, "POST", listOf("review-pages"), request(pick))
        val provider = pick.conversation.provider.lowercase()
        val itemKind = when (provider) {
            "codex" -> "fileChange"
            "claude" -> "file_change"
            else -> null
        }
        if (expectedNext != null && page.newerCursor != expectedNext) {
            throw ReviewCallFailure(409, "File changed · reload to read the current copy")
        }
        if (page.session != pick.pane.lifetime || page.conversation != pick.conversation || page.epoch != pick.epoch ||
            page.workspaceCwd != cwd || page.workId != pick.workId.takeUnless { checkout } || page.turn != turn || page.blocks.any { block ->
                val source = block.source
                if (file != null) {
                    block.workId != null || source.word("kind") != "workspace-file" || block.currentFile() != file
                } else if (checkout) {
                    block.workId != null || source.word("kind") != "checkout" || source.word("scope") != "uncommitted" ||
                        source.word("worktree")?.startsWith("/") != true
                } else {
                    source.word("kind") != "item" || source.word("provider") != provider || itemKind == null ||
                        source.word("itemKind") != itemKind || source.word("thread") != pick.conversation.thread ||
                        source.word("account") != pick.conversation.account || (pick.workId != null && block.workId != pick.workId) ||
                        (turn != null && source.word("turn") != turn)
                }
            }) {
            val label = if (checkout) "Checkout diff" else "Provider edit"
            throw ReviewCallFailure(409, "$label identity changed · reopen Changes")
        }
        return page
    }
}

@Composable
internal fun PassageChangesDialog(gateway: ReviewGateway, pick: PassageChanges, current: Boolean, exactTurn: String?,
    canOpen: Boolean, notice: String?, openEditor: (ChangedPath?) -> Unit, onClose: () -> Unit) {
    var selected by remember(pick) { mutableStateOf<String?>(null) }
    var chooseFile by remember(pick) { mutableStateOf(false) }
    var parentPage by remember(pick) { mutableStateOf<ChangesRead?>(null) }
    var read by remember(pick) { mutableStateOf(ChangesRead(checkout = pick.checkoutCwd != null)) }
    var priorFilePages by remember(pick, read.file) { mutableStateOf(emptyList<ChangesRead>()) }
    var retry by remember(pick) { mutableIntStateOf(0) }
    var page by remember(pick, current, read, retry) { mutableStateOf<ChangesPage?>(null) }
    var failure by remember(pick, current, read, retry) { mutableStateOf<String?>(null) }
    LaunchedEffect(pick, current, read, retry) {
        if (!current) return@LaunchedEffect
        try {
            page = read.fetch(gateway, pick)
        } catch (error: ReviewCallFailure) {
            failure = error.message
        } catch (_: IllegalArgumentException) {
            failure = "Could not read Changes"
        }
    }
    var visual by remember(pick, read, retry) { mutableStateOf(false) }
    val shown = page
    val rows = shown?.blocks.orEmpty()
    val currentBlock = if (read.checkout && read.file == null) {
        val path = selected ?: rows.firstNotNullOfOrNull { it.source.word("newPath") ?: it.source.word("oldPath") }
        path?.let { name ->
            rows.lastOrNull { it.source.word("newPath") == name } ?: rows.lastOrNull { it.source.word("oldPath") == name }
        } ?: rows.firstOrNull()
    } else null
    val nativeFiles = remember(rows, pick.liveWorkspace, read.checkout) {
        if (read.checkout) emptyList() else rows.flatMap { it.nativeFiles(pick.liveWorkspace) }.distinct()
    }
    val currentFile = read.file ?: currentBlock?.currentFile() ?: nativeFiles.firstOrNull { it.path == selected } ?: nativeFiles.firstOrNull()
    val choices = when {
        currentBlock != null -> rows.mapNotNull { it.source.word("newPath") ?: it.source.word("oldPath") }.distinct()
        nativeFiles.size > 1 -> nativeFiles.map { it.path }
        else -> emptyList()
    }
    val choice = currentBlock?.let { it.source.word("newPath") ?: it.source.word("oldPath") } ?: currentFile?.path
    val hasEditor = current && canOpen && pick.hostEditor
    val horizontal = key(shown) { rememberScrollState() }
    val chunks = remember(shown, currentBlock) {
        (currentBlock?.let(::listOf) ?: rows).flatMap { block ->
            block.visibleText.lineSequence().chunked(48).map { it.joinToString("\n") }.toList()
        }
    }
    val visualFile = read.file
    if (visual && current && shown?.filePreview != null && visualFile != null) {
        WorkspaceVisualDialog(gateway, pick.pane.lifetime.machine, read.request(pick, shown.filePreview),
            visualFile.path.substringAfterLast('/'), shown.filePreview) { visual = false }
        return
    }
    AlertDialog(
        onDismissRequest = onClose,
        title = {
            Text(when {
                read.file != null -> "Current working copy"
                pick.workId != null -> "Provider edits · ${pick.workId}"
                pick.checkoutCwd == null -> "Provider edits"
                !pick.edits -> "Checkout diff"
                else -> "Changes"
            })
        },
        text = {
            Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (read.file == null && pick.checkoutCwd != null && pick.edits) {
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        FilterChip(selected = read.checkout, enabled = current,
                            onClick = { read = ChangesRead(checkout = true) }, label = { Text("Checkout diff") })
                        FilterChip(selected = !read.checkout, enabled = current,
                            onClick = { read = ChangesRead(checkout = false) }, label = { Text("Provider edits") })
                    }
                }
                if (read.checkout) {
                    val preview = read.file
                    if (preview != null) Text(preview.path, color = Bone)
                    else pick.checkoutCwd?.let { Text(it, color = Muted, maxLines = 1, overflow = TextOverflow.Ellipsis) }
                }
                else if (current && (exactTurn != null || read.turn != null)) {
                    Row(Modifier.horizontalScroll(rememberScrollState())) {
                        if (read.turn != null) {
                            TextButton(onClick = { read = ChangesRead(checkout = false) }) { Text("All turns") }
                        } else {
                            TextButton(onClick = { read = ChangesRead(checkout = false, turn = exactTurn) }) {
                                Text(if (pick.workId == null) "Current turn" else "Visible turn")
                            }
                        }
                    }
                    read.turn?.let { Text("Turn $it", color = Muted) }
                }
                notice?.let { Text(it, color = Gold, style = MaterialTheme.typography.bodySmall) }
                when {
                    !current -> Text("Conversation changed or unavailable · reopen Changes", color = Gold)
                    failure != null -> {
                        Text(failure.orEmpty(), color = Gold)
                        TextButton(onClick = { priorFilePages = emptyList(); read = read.copy(cursor = null, expectedNext = null); retry++ }) { Text("Reload") }
                    }
                    shown == null -> Text("Loading changes…", color = Muted)
                    else -> {
                        if (read.file == null && !read.checkout && nativeFiles.size == 1) {
                            SelectionContainer { Text(nativeFiles.single().path, color = Bone) }
                        }
                        if (choice != null && choice in choices) {
                            Box {
                                TextButton(onClick = { chooseFile = true }) {
                                    Text("${choices.indexOf(choice) + 1}/${choices.size}  $choice  ▾", maxLines = 1,
                                        overflow = TextOverflow.Ellipsis)
                                }
                                DropdownMenu(expanded = chooseFile, onDismissRequest = { chooseFile = false }) {
                                    for (name in choices) {
                                        DropdownMenuItem(text = { Text(name) }, onClick = {
                                            selected = name
                                            chooseFile = false
                                        })
                                    }
                                }
                            }
                        }
                        if (shown.gaps.isNotEmpty() || shown.omittedBefore) {
                            Text("Earlier agent edits may be missing", color = Gold)
                        }
                        if (shown.clippedAfter && read.checkout) {
                            val size = shown.filePreview?.length?.let { NumberFormat.getIntegerInstance().format(it) }
                            Text(if (read.file == null) "Checkout diff truncated" else
                                "Showing the first 1 MiB of " + (size?.let { "$it bytes" } ?: "this file"), color = Gold)
                        }
                        if (chunks.isEmpty()) {
                            Text(if (read.checkout) "No checkout changes" else "No provider edits in this window", color = Muted)
                        } else key(shown) {
                            LazyColumn(Modifier.fillMaxWidth().weight(1f, fill = false).heightIn(max = 360.dp)
                                .horizontalScroll(horizontal)) {
                                items(chunks) { chunk ->
                                    SelectionContainer {
                                        Text(remember(chunk, read.file) {
                                            buildAnnotatedString {
                                                chunk.lines().forEachIndexed { index, line ->
                                                    if (index > 0) append('\n')
                                                    val color = when {
                                                        read.file != null -> Bone
                                                        line.startsWith("+++ ") || line.startsWith("--- ") || line.startsWith("diff --git ") -> Muted
                                                        line.startsWith("+") -> Moss
                                                        line.startsWith("-") -> Ember
                                                        line.startsWith("@@") -> Frost
                                                        else -> Bone
                                                    }
                                                    withStyle(SpanStyle(color = color)) { append(line) }
                                                }
                                            }
                                        }, color = Bone, fontFamily = NidavellirType.Data, softWrap = false,
                                            style = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "'liga' 0, 'calt' 0"))
                                    }
                                }
                            }
                        }
                        if (horizontal.maxValue in 1 until Int.MAX_VALUE) {
                            Text("Swipe sideways for long lines", color = Muted, style = MaterialTheme.typography.labelSmall)
                        }
                        FlowRow {
                            if (read.file != null) {
                                if (shown.filePreview != null && shown.filePreview.kind != "text") {
                                    TextButton(onClick = { visual = true }, contentPadding = PaddingValues(end = 12.dp)) { Text("Preview on this device") }
                                }
                                if (hasEditor) TextButton(onClick = { openEditor(null) }) { Text("Open folder on host") }
                            } else if (currentFile != null && pick.liveWorkspace != null && currentFile.inside(pick.liveWorkspace)) {
                                TextButton(onClick = { parentPage = read; read = ChangesRead(true, file = currentFile) }) { Text("View file") }
                            }
                            if (hasEditor && currentFile != null) {
                                TextButton(onClick = { openEditor(currentFile) }) {
                                    Text(if (read.checkout) "Open in editor on host" else "Open working file in host editor")
                                }
                            }
                            if (read.file != null && priorFilePages.isNotEmpty()) {
                                TextButton(onClick = {
                                    read = priorFilePages.last()
                                    priorFilePages = priorFilePages.dropLast(1)
                                }) { Text("Previous page") }
                            }
                            if (read.checkout && shown.clippedBefore && (read.file == null || priorFilePages.size > 1)) {
                                TextButton(onClick = {
                                    read = priorFilePages.firstOrNull() ?: read.copy(cursor = null)
                                    priorFilePages = emptyList()
                                }) { Text("First page") }
                            }
                            shown.olderCursor?.takeIf { read.file == null || priorFilePages.isEmpty() }?.let { cursor ->
                                TextButton(onClick = { read = read.copy(cursor = cursor) }) { Text(if (read.file == null) "Earlier" else "Previous page") }
                            }
                            shown.newerCursor?.let { cursor ->
                                TextButton(onClick = {
                                    if (read.file != null) priorFilePages = priorFilePages + read.copy(expectedNext = cursor)
                                    read = read.copy(cursor = cursor, expectedNext = null)
                                }) { Text(if (read.file == null) "Later" else "Next page") }
                            }
                        }
                    }
                }
            }
        },
        dismissButton = when {
            read.file != null -> { { TextButton(onClick = { read = parentPage ?: ChangesRead(true); parentPage = null }) { Text("Back to changes") } } }
            hasEditor -> { { TextButton(onClick = { openEditor(null) }) { Text("Open folder on host") } } }
            else -> null
        },
        confirmButton = { TextButton(onClick = onClose) { Text("Close") } },
    )
}
