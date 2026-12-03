package dev.niels.skidbladnir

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
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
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
        val excerpt = source.excerpt + if (source.clipped) "…" else ""
        return "$base\nselected ${source.kind} by ${source.author} at ${source.at} (${source.url}) ${quoted(excerpt)}"
    }
}

private val pullUrl = Regex("""https://github\.com/[A-Za-z0-9_-]+/([A-Za-z0-9._-]+)/pull/([1-9][0-9]*)""")

@Serializable internal data class PullWatchRemark(
    val id: String, val kind: String, val author: String, val at: String, val url: String,
    val excerpt: String, val path: String = "", val reviewState: String = "", val clipped: Boolean = false,
) {
    fun validFor(address: String) = id.isNotEmpty() && author.isNotEmpty() &&
        kind in setOf("issue-comment", "review", "review-comment") && runCatching { Instant.parse(at) }.isSuccess &&
        (url == address || url.startsWith("$address#") || url.startsWith("$address/")) &&
        listOf(id, author, url, path, excerpt, reviewState).all { it.codePointCount(0, it.length) <= 2048 && it.none(Char::isISOControl) } &&
        excerpt.codePointCount(0, excerpt.length) <= 200
}

@Serializable internal data class PullWatchEvent(val id: String, val at: String, val kinds: List<String>, val remarks: List<PullWatchRemark> = emptyList())

@Serializable internal data class ThreadPullRequestLink(
    val url: String, val number: Int, val snapshot: PullRequestContext? = null, val watchUntil: String? = null,
    val lastEvent: PullWatchEvent? = null, val checksPending: Boolean? = null,
)

@Serializable internal data class PullRequestPage(val matches: List<PullRequestContext>, val linked: List<ThreadPullRequestLink>,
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
        catch (failure: IOException) { notice = failure.message }
        catch (failure: IllegalArgumentException) { notice = "Could not read pull requests" }
    }
    fun attach(row: PullRequestContext) {
        try {
            val range = if (!browsing && typed != null) TextRange(typed.range.first, typed.range.last + 1) else value.selection
            drafts.attachPullRequest(pick, row, range)
            browsing = false
        } catch (failure: IOException) { notice = failure.message }
    }
    var watch by remember(pick.target, pick.epoch) { mutableStateOf<ThreadPullRequestLink?>(null) }
    var evidence by remember(pick.target, pick.epoch) { mutableStateOf<ThreadPullRequestLink?>(null) }
    evidence?.let { selected ->
        AlertDialog(onDismissRequest = { evidence = null }, title = { Text("Review activity") },
            text = {
                LazyColumn {
                    items(selected.lastEvent?.remarks.orEmpty(), key = { it.id }) { r ->
                        Column {
                            Text("${r.author} · ${r.at}")
                            Text(r.excerpt + if (r.clipped) "…" else "")
                            if (selected.snapshot != null && r.validFor(selected.url)) {
                                TextButton(onClick = { evidence = null; attach(selected.snapshot.copy(remark = r)) }) { Text("Attach excerpt") }
                            }
                        }
                    }
                }
            }, confirmButton = { TextButton(onClick = { evidence = null }) { Text("Close") } })
    }
    fun change(operation: String, url: String, until: String? = null) {
        if (writes) return
        writes = true
        scope.launch {
            try {
                drafts.pullRequests(pick, search, operation, url, reviewId(), until)
                revision++
            } catch (failure: IOException) { notice = failure.message }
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
        val result = page
        if (result != null) {
            if (result.unavailable) Text("Some pull requests could not be refreshed", color = Gold)
            val linked = result.linked.associateBy { it.url.lowercase() }
            val rows = result.matches.map { choice ->
                linked[choice.url.lowercase()]?.copy(snapshot = choice) ?: ThreadPullRequestLink(choice.url, choice.number, choice)
            } + result.linked.filter { it.snapshot == null && it.url.contains(search.removePrefix("#"), ignoreCase = true) }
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
                                attach(row)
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
                    if (!choice.lastEvent?.remarks.isNullOrEmpty()) {
                        TextButton(onClick = { evidence = choice }) { Text("Review activity") }
                    }
                }
            }
        } else if (notice == null) Text("Reading pull requests…", color = Muted)
        notice?.let { Text(it, color = Gold) }
        TextButton(onClick = { dismissed = trigger; browsing = false }) { Text("Close") }
    }
}
