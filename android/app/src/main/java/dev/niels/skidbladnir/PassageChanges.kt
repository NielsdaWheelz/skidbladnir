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
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal data class PassageChanges(
    val pane: PaneRef, val conversation: ReviewConversation, val epoch: String,
    val checkoutCwd: String?, val edits: Boolean, val workId: String?,
)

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
    return PassageChanges(pane, conversation, epoch, checkout, edits, workId)
}

@Serializable
private data class ChangesPage(
    val session: SessionLifetime, val conversation: ReviewConversation, val epoch: String,
    val workspaceCwd: String? = null, val workId: String? = null, val turn: String? = null,
    val olderCursor: String? = null, val newerCursor: String? = null,
    val clippedBefore: Boolean = false, val clippedAfter: Boolean = false, val omittedBefore: Boolean = false,
    val gaps: List<String> = emptyList(), val blocks: List<ReviewBlock>,
)

private data class ChangesRead(val checkout: Boolean, val turn: String? = null, val cursor: String? = null) {
    suspend fun fetch(gateway: ReviewGateway, pick: PassageChanges): ChangesPage {
        val cwd = pick.checkoutCwd.takeIf { checkout }
        val body = buildJsonObject {
            put("target", pick.pane.wire())
            put("conversation", productJson.encodeToJsonElement(ReviewConversation.serializer(), pick.conversation))
            put("epoch", pick.epoch)
            put("kind", if (checkout) "workspace-diff" else "edits")
            if (checkout) put("workspaceCwd", requireNotNull(cwd))
            else {
                pick.workId?.let { put("workId", it) }
                turn?.let { put("turn", it) }
                if (cursor == null) put("latest", true)
            }
            cursor?.let { put("cursor", it) }
        }
        val page = gateway.read<ChangesPage>(pick.pane.lifetime.machine, "POST", listOf("review-pages"), body)
        val provider = pick.conversation.provider.lowercase()
        val itemKind = when (provider) {
            "codex" -> "fileChange"
            "claude" -> "file_change"
            else -> null
        }
        if (page.session != pick.pane.lifetime || page.conversation != pick.conversation || page.epoch != pick.epoch ||
            page.workspaceCwd != cwd || page.workId != pick.workId || page.turn != turn || page.blocks.any { block ->
                val source = block.source
                if (checkout) {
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
    onClose: () -> Unit) {
    var read by remember(pick) { mutableStateOf(ChangesRead(checkout = pick.checkoutCwd != null)) }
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
    val shown = page
    val chunks = remember(shown) {
        shown?.blocks.orEmpty().flatMap { block ->
            block.visibleText.lineSequence().chunked(48).map { it.joinToString("\n") }.toList()
        }
    }
    AlertDialog(
        onDismissRequest = onClose,
        title = {
            Text(when {
                pick.workId != null -> "Provider edits · ${pick.workId}"
                pick.checkoutCwd == null -> "Provider edits"
                !pick.edits -> "Checkout diff"
                else -> "Changes"
            })
        },
        text = {
            Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (pick.checkoutCwd != null && pick.edits) {
                    Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        FilterChip(selected = read.checkout, enabled = current,
                            onClick = { read = ChangesRead(checkout = true) }, label = { Text("Checkout diff") })
                        FilterChip(selected = !read.checkout, enabled = current,
                            onClick = { read = ChangesRead(checkout = false) }, label = { Text("Provider edits") })
                    }
                }
                if (read.checkout) pick.checkoutCwd?.let { Text(it, color = Muted) }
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
                when {
                    !current -> Text("Conversation changed or unavailable · reopen Changes", color = Gold)
                    failure != null -> {
                        Text(failure.orEmpty(), color = Gold)
                        TextButton(onClick = { read = read.copy(cursor = null); retry++ }) { Text("Reload") }
                    }
                    shown == null -> Text("Loading changes…", color = Muted)
                    else -> {
                        if (shown.gaps.isNotEmpty()) {
                            Text("Provider edits incomplete · " + shown.gaps.joinToString { it.replace('_', ' ') }, color = Gold)
                        }
                        if (shown.omittedBefore) Text("Unavailable edits before this window", color = Gold)
                        if (read.checkout && shown.clippedAfter) Text("Checkout diff truncated", color = Gold)
                        if (chunks.isEmpty()) {
                            Text(if (read.checkout) "No checkout changes" else "No provider edits in this window", color = Muted)
                        } else key(shown) {
                            LazyColumn(Modifier.fillMaxWidth().weight(1f, fill = false).heightIn(max = 360.dp)
                                .horizontalScroll(rememberScrollState())) {
                                items(chunks) { chunk ->
                                    SelectionContainer {
                                        Text(chunk, color = Bone, fontFamily = NidavellirType.Data, softWrap = false,
                                            style = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "'liga' 0, 'calt' 0"))
                                    }
                                }
                            }
                        }
                        Row(Modifier.horizontalScroll(rememberScrollState())) {
                            if (read.checkout && shown.clippedBefore) {
                                TextButton(onClick = { read = read.copy(cursor = null) }) { Text("First page") }
                            }
                            shown.olderCursor?.let { cursor ->
                                TextButton(onClick = { read = read.copy(cursor = cursor) }) { Text("Earlier") }
                            }
                            shown.newerCursor?.let { cursor ->
                                TextButton(onClick = { read = read.copy(cursor = cursor) }) { Text("Later") }
                            }
                        }
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = onClose) { Text("Close") } },
    )
}
