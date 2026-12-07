package dev.niels.skidbladnir

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.io.IOException
import java.nio.file.Paths
import java.text.NumberFormat
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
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
    val codeRevision: String? = null, val reviewComment: ReviewComment? = null,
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

    /** Reads this page again; with [quote], the host also verifies those lines and returns them as a reviewComment. */
    suspend fun fetch(gateway: ReviewGateway, pick: PassageChanges, quote: CodeQuote? = null): ChangesPage {
        val cwd = if (file != null) pick.liveWorkspace else pick.checkoutCwd.takeIf { checkout }
        val body = request(pick).let { if (quote == null) it else JsonObject(it + ("codeQuote" to quote.wire())) }
        val page = gateway.read<ChangesPage>(pick.pane.lifetime.machine, "POST", listOf("review-pages"), body)
        val provider = pick.conversation.provider.lowercase()
        val itemKind = when (provider) {
            "codex" -> "fileChange"
            "claude" -> "file_change"
            else -> null
        }
        // A capture returns the verified lines and no window, so it has no next page to compare.
        if (quote == null && expectedNext != null && page.newerCursor != expectedNext) {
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

@Serializable private data class CodeSelector(val reader: String, val start: CodePoint, val end: CodePoint)
@Serializable private data class CurrentLinesPage(val session: SessionLifetime, val conversation: ReviewConversation? = null,
    val epoch: String? = null, val codeRevision: String? = null, val blocks: List<ReviewBlock> = emptyList(),
    val reviewComment: ReviewComment? = null)

/**
 * Reads a saved quote's lines as they stand now. The quote's `source.code` names the reader that first showed them
 * and the bytes chosen there; this session's own pane and conversation carry the read. The host returns the lines
 * with their context only while the source still has the quote's revision. A session that cannot rebuild that
 * read says why before anything is sent, and the caller keeps showing the saved excerpt.
 */
internal suspend fun ConversationReader.currentLines(gateway: ReviewGateway, activePane: PaneRef, quote: ReviewComment): CurrentLines {
    fun unavailable(why: String): Nothing = throw ReviewCallFailure(null, "$why · saved lines shown", notSent = true)
    val code = quote.source.objectAt("code") ?: unavailable("This quote does not record where its lines live")
    val selector = try { productJson.decodeFromJsonElement<CodeSelector>(code) }
        catch (_: IllegalArgumentException) { unavailable("This quote does not record where its lines live") }
    // A workspace or provider-edit reader belongs to a conversation. A checkout reader needs only the pane.
    val bound = selector.reader in setOf("workspace-file", "workspace-diff", "edits")
    if (!bound && selector.reader !in setOf("checkout", "diff")) unavailable("This app cannot reopen that kind of source")
    if (activePane != pane || latest?.session != pane.lifetime) unavailable("This session is not open")
    val pick = if (!bound) null else changes(activePane, code.word("workId").takeIf { selector.reader == "edits" })
        ?: unavailable("This session cannot read that source now")
    if (pick != null && selector.reader == "edits") {
        if (!pick.edits || quote.source.word("account") != pick.conversation.account || quote.source.word("thread") != pick.conversation.thread) {
            unavailable("These provider edits belong to another conversation or account")
        }
    } else if (pick != null) {
        val workspace = (if (selector.reader == "workspace-diff") pick.checkoutCwd else pick.liveWorkspace)
            ?: unavailable("This session cannot read its workspace now")
        if (workspace != quote.workspace) unavailable("These lines were saved in ${quote.workspace}, not this session's workspace")
    }
    val page = gateway.read<CurrentLinesPage>(pane.lifetime.machine, "POST", listOf("review-pages"), buildJsonObject {
        put("target", pane.wire())
        put("kind", selector.reader)
        if (pick != null) {
            put("conversation", productJson.encodeToJsonElement(ReviewConversation.serializer(), pick.conversation))
            put("epoch", pick.epoch)
            if (selector.reader == "edits" && code.word("cursor") == null) put("latest", true)
        }
        for (key in listOf("worktree", "workspaceCwd", "file", "checkout", "workId", "turn", "diffBase", "cursor")) code[key]?.let { put(key, it) }
        put("codeQuote", buildJsonObject {
            put("id", quote.id); put("revision", quote.revision); put("comment", quote.comment)
            put("start", code.getValue("start")); put("end", code.getValue("end")); put("open", true)
        })
    })
    if (page.session != pane.lifetime || pick != null && (page.conversation != pick.conversation || page.epoch != pick.epoch)) {
        throw ReviewCallFailure(null, "Session changed while reading · saved lines shown")
    }
    if (page.codeRevision != quote.revision || page.reviewComment != quote) throw ReviewCallFailure(409, "source changed")
    if (page.blocks.isEmpty()) unavailable("This host verified the lines but cannot show them · update its gateway")
    val rows = codeRows(page.blocks, moreAfter = false, whole = true)
    fun rowAt(point: CodePoint) = rows.indexOfLast { page.blocks[it.block].codeIndex == point.block && it.byte <= point.byte }
    val first = rowAt(selector.start)
    val last = rowAt(selector.end)
    if (first < 0 || last < first) throw ReviewCallFailure(null, "Could not find the quoted lines in the host's reply · saved lines shown")
    // The window opens beside the quote, so rows it cannot number take their lines from the saved endpoints.
    return CurrentLines(page.blocks, rows.mapIndexed { index, row ->
        when {
            row.point != null -> row
            quote.start.side == "file" && row.block == rows[first].block -> row.copy(point = ReviewCodeLine("file", quote.start.line + index - first))
            index == first -> row.copy(point = quote.start)
            index == last -> row.copy(point = quote.end)
            else -> row
        }
    }, first..last)
}

@Composable
internal fun PassageChangesDialog(gateway: ReviewGateway, pick: PassageChanges, current: Boolean, exactTurn: String?,
    canOpen: Boolean, notice: String?, openEditor: (ChangedPath?) -> Unit, quoteNote: String, onQuoteNote: (String) -> Unit,
    quoteInto: () -> CodeQuotePick?, addQuote: (CodeQuotePick, ReviewComment) -> Unit, onClose: () -> Unit) {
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
    val shownBlocks = remember(shown, currentBlock) { currentBlock?.let(::listOf) ?: rows }
    val lines = remember(shown, currentBlock) {
        codeRows(shownBlocks, (shown?.newerCursor != null || shown?.clippedAfter == true) && shownBlocks.lastOrNull() === rows.lastOrNull())
    }
    var selection by remember(shown, currentBlock) { mutableStateOf<CodeSelection?>(null) }
    // The typed note belongs to the caller: it outlives a stale read, a changed draft and this dialog. Only a completed add clears it.
    var quoteStatus by remember(pick) { mutableStateOf<String?>(null) }
    var stale by remember(pick) { mutableStateOf(false) }
    var adding by remember(pick) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    // The one draft Add would reach now. The button names it, and the press takes the same answer.
    val destination = if (current) quoteInto()?.let { if (it.note) "note" else "message" } else null
    fun captureLines() {
        val reading = read
        val chosen = selection ?: return
        val into = quoteInto() ?: return
        val quote = codeQuote(shownBlocks, lines, chosen, shown?.codeRevision, quoteNote) ?: return
        if (codeNoteProblem(quoteNote) != null) return
        adding = true
        scope.launch {
            try {
                val page = reading.fetch(gateway, pick, quote)
                val captured = page.reviewComment
                if (page.codeRevision != quote.revision || !quote.accepts(captured)) throw ReviewCallFailure(409, "capture changed")
                // The draft takes the lines only as it stood at the press. Otherwise nothing is added and the note stays.
                addQuote(into, requireNotNull(captured))
                quoteStatus = "Added ${captured.chip()} to the ${if (into.note) "note" else "message"}"
                stale = false
                onQuoteNote("")
                selection = null
            } catch (failure: ReviewCallFailure) {
                stale = failure.status == 409
                quoteStatus = if (stale) "Source changed · reload and select the lines again · note kept" else "${failure.message} · note kept"
            } catch (_: IOException) {
                quoteStatus = "Private draft could not be saved · note kept"
            } catch (_: IllegalArgumentException) {
                quoteStatus = "Could not read the added lines · note kept"
            } finally {
                adding = false
            }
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
                quoteStatus?.let { status ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(status, Modifier.weight(1f), color = Gold, style = MaterialTheme.typography.bodySmall)
                        if (stale && current) TextButton(onClick = { stale = false; retry++ }) { Text("Reload") }
                    }
                }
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
                        if (lines.isEmpty()) {
                            Text(if (read.checkout) "No checkout changes" else "No provider edits in this window", color = Muted)
                        } else key(shown) {
                            CodeLines(shownBlocks, lines, CodeCapture(selection, { selection = it }, shown.codeRevision, quoteNote,
                                onQuoteNote, destination, adding, ::captureLines), null, horizontal,
                                Modifier.fillMaxWidth().weight(1f, fill = false).heightIn(max = 360.dp))
                        }
                        if (selection == null && lines.any { it.selectable }) {
                            Text("Tap a line number to choose its line · long-press another to extend", color = Muted,
                                style = MaterialTheme.typography.labelSmall)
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
