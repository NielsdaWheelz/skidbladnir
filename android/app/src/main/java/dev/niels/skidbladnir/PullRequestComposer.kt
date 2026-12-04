package dev.niels.skidbladnir

import android.content.ClipData
import android.content.ClipboardManager
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import java.text.BreakIterator
import java.time.Instant

@Serializable internal data class PullRequestContext(
    val number: Int, val title: String, val url: String, val headBranch: String,
    val baseBranch: String, val state: String, val isDraft: Boolean, val updatedAt: String? = null,
    val remark: PullWatchRemark? = null,
) {
    val stateLabel get() = if (isDraft && state == "open") "draft" else state

    fun valid(): Boolean {
        val match = pullUrl.matchEntire(url) ?: return false
        if (match.groupValues[1] in setOf(".", "..") || number <= 0 || match.groupValues[2].toIntOrNull() != number ||
            state !in setOf("open", "closed", "merged")) return false
        if (updatedAt != null && runCatching { Instant.parse(updatedAt) }.isFailure) return false
        return remark?.validFor(url) != false && listOf(title, url, headBranch, baseBranch).all {
            it.isNotBlank() && it.codePointCount(0, it.length) <= 2048 && it.none(Char::isISOControl)
        }
    }

    fun prompt(): String {
        fun quoted(s: String) = "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\""
        val asOf = updatedAt?.let { " at $it" }.orEmpty()
        val base = "pull request #$number (forge data, $stateLabel$asOf, title ${quoted(title)}, branch ${quoted(headBranch)} targeting ${quoted(baseBranch)}, $url)"
        val source = remark ?: return base
        return "$base\nselected ${source.kind} by ${source.author} at ${source.at} (${source.url}, sha256 ${source.sha256})\n${source.body}\n[end selected comment ${source.sha256}]"
    }
}

private val pullUrl = Regex("""https://github\.com/[A-Za-z0-9_-]+/([A-Za-z0-9._-]+)/pull/([1-9][0-9]*)""")

@Serializable internal data class PullWatchRemark(
    val id: String, val kind: String, val author: String, val at: String, val url: String,
    val excerpt: String, val path: String = "", val reviewState: String = "", val clipped: Boolean = false,
    val version: String = "", val body: String = "", val sha256: String = "",
) {
    fun validFor(address: String) = id.isNotEmpty() && author.isNotEmpty() &&
        kind in setOf("issue-comment", "review", "review-comment") && runCatching { Instant.parse(at) }.isSuccess &&
        (url == address || url.startsWith("$address#") || url.startsWith("$address/")) &&
        listOf(id, author, url, path, excerpt, reviewState).all { it.codePointCount(0, it.length) <= 2048 && it.none(Char::isISOControl) } &&
        excerpt.codePointCount(0, excerpt.length) <= 200 &&
        sha256 == reviewDigest(body) && '\u0000' !in body &&
        version == reviewDigest(listOf(kind, id, author, at, url, path, reviewState, sha256).joinToString("\u0000"))
}

// Unicode subdivision flags use tag letters that are otherwise invisible.
private val pullCommentFlags = listOf("gbeng", "gbsct", "gbwls").map { region ->
    buildString {
        appendCodePoint(0x1f3f4)
        for (letter in region) appendCodePoint(0xe0000 + letter.code)
        appendCodePoint(0xe007f)
    }
}.toSet()

// Copy and send use the frozen body. Only the detail view calls this formatter.
internal fun pullCommentDisplay(text: String): String = buildString {
    val it = BreakIterator.getCharacterInstance().apply { setText(text) }
    var start = it.first()
    var end = it.next()
    while (end != BreakIterator.DONE) {
        val first = text.codePointAt(start)
        when {
            first == '\n'.code || first == '\r'.code && end == start + 2 ||
                first == 0x2028 || first == 0x2029 -> append('\n')
            first == '\t'.code -> append("    ")
            first == 0x1f3f4 && text.substring(start, end) in pullCommentFlags -> append(text, start, end)
            else -> {
                var index = start
                while (index < end) {
                    val cp = text.codePointAt(index)
                    val next = index + Character.charCount(cp)
                    if (Character.isISOControl(cp) || Character.getType(cp) == Character.FORMAT.toInt() &&
                        !(cp == 0x200d && index > start && next < end)) {
                        append("⟨U+").append(cp.toString(16).uppercase().padStart(4, '0')).append('⟩')
                    } else appendCodePoint(cp)
                    index = next
                }
            }
        }
        start = end
        end = it.next()
    }
}

@Serializable internal data class PullWatchSelection(val event: String, val url: String, val kind: String, val id: String, val version: String)

@Serializable internal data class PullWatchSource(val url: String, val event: PullWatchEvent)

@Serializable internal data class PullWatchEvent(val id: String, val remarks: List<PullWatchRemark> = emptyList())

@Serializable internal data class ThreadPullRequestLink(
    val url: String, val number: Int, val snapshot: PullRequestContext? = null, val watchUntil: String? = null,
)

@Serializable internal data class PullRequestPage(val matches: List<PullRequestContext>? = null, val linked: List<ThreadPullRequestLink>? = null,
    val sources: List<PullWatchSource> = emptyList(), val nextCursor: String? = null, val selected: PullRequestContext? = null,
    val repository: String = "", val unavailable: Boolean = false, val saved: List<String> = emptyList())
internal data class PullRequestPick(val target: JsonObject, val epoch: String, val note: Boolean, val draft: LocalText)

private val pullTrigger = Regex("""(?:^|[\s\p{Ps}])(#([\p{L}\p{N}][\p{L}\p{N}_-]*)?)$""")

@Composable internal fun PullRequestComposer(drafts: SessionDrafts, pick: PullRequestPick, field: DraftField) {
    val value = field.value
    val token = if (value.selection.collapsed) pullTrigger.find(value.text.substring(0, value.selection.end)) else null
    val typed = token?.groups?.get(1)
    val inlineQuery = token?.groups?.get(2)?.value.orEmpty()
    val scope = rememberCoroutineScope()
    var browsing by remember(pick.target, pick.epoch) { mutableStateOf(false) }
    var dismissed by remember { mutableStateOf<Pair<Int, String>?>(null) }
    var query by remember { mutableStateOf("") }
    val trigger = typed?.let { it.range.first to it.value }
    val inline = trigger != null && dismissed != trigger
    var revision by remember { mutableIntStateOf(0) }
    var writes by remember { mutableStateOf(false) }
    if (!browsing && !inline) {
        TextButton(onClick = { browsing = true; query = "" }) { Text("Pull requests") }
        return
    }
    val search = if (browsing) query else inlineQuery
    var notice by remember(pick.target, search, revision) { mutableStateOf<String?>(null) }
    var page by remember(pick.target, pick.epoch, search, revision) { mutableStateOf<PullRequestPage?>(null) }
    LaunchedEffect(pick.target, pick.epoch, search, revision) {
        delay(150)
        try { page = drafts.pullRequests(pick, search) }
        catch (failure: CancellationException) { throw failure }
        catch (failure: Exception) { notice = failure.message ?: "Could not read pull requests" }
    }
    val range = if (!browsing && typed != null) TextRange(typed.range.first, typed.range.last + 1) else value.selection
    var watch by remember(pick.target, pick.epoch) { mutableStateOf<ThreadPullRequestLink?>(null) }
    var history by remember(pick.target, pick.epoch) { mutableStateOf<Pair<PullRequestPick, TextRange>?>(null) }
    history?.let { (captured, selection) ->
        PullCommentHistory(drafts, captured, add = { comments ->
            drafts.attachPullRequests(captured, comments, selection)
            history = null
            browsing = false
        }, close = { history = null })
    }
    fun change(operation: String, url: String, until: String? = null) {
        if (writes) return
        writes = true
        scope.launch {
            try {
                drafts.pullRequests(pick, search, operation, url, reviewId(), until)
                revision++
            } catch (failure: CancellationException) { throw failure }
            catch (failure: Exception) { notice = failure.message }
            finally { writes = false }
        }
    }
    watch?.let { selected ->
        AlertDialog(onDismissRequest = { watch = null }, title = { Text("Watch pull request") },
            text = {
                Column {
                    Text(selected.url)
                    TextButton(onClick = { watch = null; change("watch", selected.url, "checks") }) { Text("Until checks finish") }
                    TextButton(onClick = { watch = null; change("watch", selected.url, "merged") }) { Text("Until merged or closed") }
                    if (selected.watchUntil != null) {
                        TextButton(onClick = { watch = null; change("unwatch", selected.url) }) { Text("Stop watching") }
                    }
                }
            }, confirmButton = {}, dismissButton = { TextButton(onClick = { watch = null }) { Text("Close") } })
    }
    Column {
        if (browsing) OutlinedTextField(query, { if (it.length <= 2048) query = it }, Modifier.fillMaxWidth(),
            singleLine = true, label = { Text("Find a pull request") })
        TextButton(onClick = { history = pick to range }) { Text("Review comments") }
        val result = page
        if (result != null) {
            if (result.unavailable) Text("Some pull requests could not be refreshed", color = Gold)
            val linked = result.linked.orEmpty().associateBy { it.url.lowercase() }
            val rows = result.matches.orEmpty().map { choice ->
                linked[choice.url.lowercase()]?.copy(snapshot = choice) ?: ThreadPullRequestLink(choice.url, choice.number, choice)
            } + result.linked.orEmpty().filter { it.snapshot == null && it.url.contains(search.removePrefix("#"), ignoreCase = true) }
            val address = search.trim()
            if (rows.isEmpty() && pullUrl.matches(address)) {
                TextButton(enabled = !writes, onClick = { change("link", address) }) { Text("Link this URL") }
            } else if (rows.isEmpty() && !result.unavailable) Text("No matching pull requests", color = Muted)
            LazyColumn(Modifier.fillMaxWidth().heightIn(max = 188.dp)) {
                items(rows, key = { it.url }) { choice ->
                    val row = choice.snapshot
                    Row {
                        if (row == null) {
                            Text("${choice.url} · details unavailable", color = Muted, modifier = Modifier.weight(1f))
                        } else {
                            TextButton(enabled = !writes, modifier = Modifier.weight(1f), onClick = {
                                try {
                                    drafts.attachPullRequests(pick, listOf(row), range)
                                    browsing = false
                                } catch (failure: Exception) { notice = failure.message }
                            }) {
                                val saved = if (row.url in result.saved) " · saved" else ""
                                Text("#${row.number} · ${row.title} · ${row.stateLabel}$saved")
                            }
                        }
                        if (choice.url.lowercase() in linked) {
                            TextButton(enabled = !writes, onClick = { change("unlink", choice.url) }) { Text("Unlink") }
                        } else {
                            TextButton(enabled = !writes, onClick = { change("link", choice.url) }) { Text("Link") }
                        }
                        if (choice.snapshot?.state !in setOf("merged", "closed") || choice.watchUntil != null) {
                            TextButton(enabled = !writes, onClick = { watch = choice }) {
                                Text(if (choice.watchUntil == null) "Watch" else "Watching")
                            }
                        }
                    }
                }
            }
        } else if (notice == null) Text("Reading pull requests…", color = Muted)
        notice?.let { Text(it, color = Gold) }
        TextButton(onClick = { dismissed = trigger; browsing = false }) { Text("Close") }
    }
}

@Composable
private fun PullCommentHistory(drafts: SessionDrafts, pick: PullRequestPick, add: (List<PullRequestContext>) -> Unit, close: () -> Unit) {
    val scope = rememberCoroutineScope()
    val clipboard = LocalContext.current.getSystemService(ClipboardManager::class.java)
    val rows = remember { mutableStateListOf<Pair<PullWatchSelection, PullWatchRemark>>() }
    val chosen = remember { mutableStateListOf<Pair<PullWatchSelection, PullRequestContext>>() }
    var next by remember { mutableStateOf<String?>(null) }
    var loaded by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf<String?>(null) }
    var detail by remember { mutableStateOf<Pair<PullWatchSelection, PullRequestContext>?>(null) }

    fun read(key: PullWatchSelection?) {
        if (busy) return
        busy = true
        notice = null
        scope.launch {
            try {
                val page = drafts.pullRequests(pick, "", history = key == null, cursor = if (key == null) next else null, selection = key)
                if (key == null) {
                    for (source in page.sources) for (remark in source.event.remarks) {
                        rows.add(PullWatchSelection(source.event.id, source.url, remark.kind, remark.id, remark.version) to remark)
                    }
                    next = page.nextCursor?.takeIf { it.isNotEmpty() }
                    loaded = true
                } else {
                    val pr = page.selected
                    val r = pr?.remark
                    if (pr == null || r == null || pr.url != key.url || r.kind != key.kind || r.id != key.id ||
                        r.version != key.version || !pr.valid()) notice = "Version unavailable · reopen comments"
                    else detail = key to pr
                }
            } catch (failure: CancellationException) { throw failure }
            catch (failure: Exception) {
                notice = when ((failure as? ReviewCallFailure)?.wireCode) {
                    "PullRemarkChanged" -> "Comment changed · reopen comments"
                    "PullRemarkUnavailable" -> "Comment unavailable · choose another"
                    "RequestTooLarge" -> "Full comment is too large to read"
                    else -> failure.message ?: "Could not read comments"
                }
            } finally { busy = false }
        }
    }

    LaunchedEffect(Unit) { read(null) }
    fun back() { if (detail != null) { detail = null; notice = null } else close() }
    val opened = detail
    // A single Text for a long review can exceed Android's layout height.
    // Page the display into lazy rows. Copy and attachment use the original body.
    val bodyRows = remember(opened) {
        buildList {
            opened?.second?.remark?.body?.let(::pullCommentDisplay)?.lineSequence()?.forEach { line ->
                val boundaries = if (line.length > 2048) BreakIterator.getCharacterInstance().apply { setText(line) } else null
                var start = 0
                while (line.length - start > 2048) {
                    var end = start + 2048
                    if (!requireNotNull(boundaries).isBoundary(end)) {
                        end = boundaries.preceding(end).takeIf { it > start } ?: boundaries.following(end)
                    }
                    add(line.substring(start, end))
                    start = end
                }
                add(line.substring(start))
            }
        }
    }
    AlertDialog(onDismissRequest = ::back,
        title = { Text(if (opened == null) "Review comments" else "Comment version") },
        text = {
            Column {
                notice?.let { Text(it, color = Gold) }
                if (busy) Text("Reading…")
                LazyColumn {
                    if (opened == null) {
                        if (loaded && rows.isEmpty()) item { Text("No recorded comments") }
                        items(rows, key = { (key, _) -> listOf(key.url, key.kind, key.id, key.version).toString() }) { (key, r) ->
                            Column {
                                Text("${r.author} · ${r.at}")
                                Text(r.url)
                                Text(r.excerpt + if (r.clipped) "…" else "")
                                if (key.version.isEmpty()) Text("Version unavailable")
                                else TextButton(enabled = !busy, onClick = {
                                    val saved = chosen.find { it.first == key }
                                    if (saved == null) read(key) else { notice = null; detail = saved }
                                }) {
                                    val position = chosen.indexOfFirst { it.first == key }
                                    Text(if (position < 0) "Read comment" else "Read selection ${position + 1}")
                                }
                            }
                        }
                        if (!busy && (next != null || !loaded)) item {
                            TextButton(onClick = { read(null) }) { Text(if (loaded) "More comments" else "Retry") }
                        }
                    } else {
                        val r = requireNotNull(opened.second.remark)
                        item { Text(pullCommentDisplay("${r.author} · ${r.at}\n${r.url}\nVersion ${r.version}")) }
                        item { TextButton(onClick = { clipboard.setPrimaryClip(ClipData.newPlainText("Comment", r.body)) }) { Text("Copy body") } }
                        items(bodyRows) { line -> Text(line) }
                    }
                }
            }
        },
        confirmButton = {
            if (opened == null) {
                TextButton(enabled = !busy && chosen.isNotEmpty(), onClick = {
                    try { add(chosen.map { it.second }) }
                    catch (failure: Exception) { notice = failure.message ?: "Could not save draft" }
                }) { Text("Add to draft (${chosen.size})") }
            } else {
                val (key, pr) = opened
                val position = chosen.indexOfFirst { it.first == key }
                TextButton(onClick = {
                    if (position >= 0) chosen.removeAt(position) else chosen.add(key to pr)
                    detail = null
                }) { Text(if (position >= 0) "Deselect" else "Select") }
            }
        },
        dismissButton = { TextButton(onClick = ::back) { Text(if (opened == null) "Close" else "Back") } })
}
