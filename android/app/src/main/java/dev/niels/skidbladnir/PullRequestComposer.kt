package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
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
) {
    val stateLabel get() = if (isDraft && state == "open") "draft" else state

    fun valid(): Boolean {
        val match = pullUrl.matchEntire(url) ?: return false
        if (match.groupValues[1] in setOf(".", "..") || number <= 0 || match.groupValues[2].toIntOrNull() != number ||
            state !in setOf("open", "closed", "merged")) return false
        if (updatedAt != null && runCatching { Instant.parse(updatedAt) }.isFailure) return false
        return listOf(title, url, headBranch, baseBranch).all {
            it.isNotBlank() && it.codePointCount(0, it.length) <= 2048 && it.none(Char::isISOControl)
        }
    }

    fun prompt(): String {
        fun quoted(s: String) = "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\""
        val asOf = updatedAt?.let { " at $it" }.orEmpty()
        return "pull request #$number (forge data, $stateLabel$asOf, title ${quoted(title)}, branch ${quoted(headBranch)} targeting ${quoted(baseBranch)}, $url)"
    }
}

private val pullUrl = Regex("""https://github\.com/[A-Za-z0-9_-]+/([A-Za-z0-9._-]+)/pull/([1-9][0-9]*)""")

@Serializable internal data class PullRequestPage(val matches: List<PullRequestContext>, val linked: List<PullRequestContext>,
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
    Column {
        if (browsing) OutlinedTextField(query, { if (it.length <= 200) query = it }, Modifier.fillMaxWidth(),
            singleLine = true, label = { Text("Find a pull request") })
        val result = page
        if (result != null) {
            if (result.unavailable) Text("Some pull requests could not be refreshed", color = Gold)
            if (result.matches.isEmpty() && !result.unavailable) Text("No matching pull requests", color = Muted)
            LazyColumn(Modifier.fillMaxWidth().heightIn(max = 188.dp)) {
                items(result.matches, key = { it.url }) { row ->
                    val linked = result.linked.any { it.url.equals(row.url, ignoreCase = true) }
                    Row {
                        TextButton(enabled = !writes, modifier = Modifier.weight(1f), onClick = {
                            try {
                                val range = if (!browsing && typed != null) TextRange(typed.range.first, typed.range.last + 1) else value.selection
                                drafts.attachPullRequest(pick, row, range)
                                browsing = false
                            } catch (failure: IOException) { notice = failure.message }
                        }) {
                            val saved = if (row.url in result.saved) " · saved" else ""
                            Text("#${row.number} · ${row.title} · ${row.stateLabel}$saved")
                        }
                        TextButton(enabled = !writes, onClick = {
                            writes = true
                            scope.launch {
                                try {
                                    drafts.pullRequests(pick, search, if (linked) "unlink" else "link", row, reviewId())
                                    revision++
                                } catch (failure: IOException) { notice = failure.message } finally { writes = false }
                            }
                        }) { Text(if (linked) "Unlink" else "Link") }
                    }
                }
            }
        } else if (notice == null) Text("Reading pull requests…", color = Muted)
        notice?.let { Text(it, color = Gold) }
        TextButton(onClick = { dismissed = trigger; browsing = false }) { Text("Close") }
    }
}
