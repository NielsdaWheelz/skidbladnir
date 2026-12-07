package dev.niels.skidbladnir

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.delay
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal const val THREAD_REFERENCE_CAPABILITY = "review-thread-references/1"
internal const val THREAD_REFERENCE_LIMIT = 64
private val contextUuid = Regex("[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}")
private val threadLabelSpacing = Regex("""[\[\]\\\s]+""")
private val threadLink = Regex("""\[[^\[\]\r\n]{0,512}]\(skid-context://v1/thread/([a-zA-Z0-9_-]{1,128})\)""")
private fun String.validThreadTitle() = isNotBlank() && codePointCount(0, length) <= 512 && !hasDisplayUnsafeCodePoint()

internal fun threadReferenceLinks(text: String) = threadLink.findAll(text).toList()

internal fun List<ReviewThreadReference>.usedIn(text: String): List<ReviewThreadReference> {
    if (isEmpty()) return this
    val ids = threadReferenceLinks(text).map { it.groupValues[1] }.toSet()
    return filter { it.contextId in ids }
}

internal fun validThreadReferences(refs: List<ReviewThreadReference>, text: String): Boolean {
    val ids = refs.map { it.contextId }.toSet()
    val links = threadReferenceLinks(text).map { it.groupValues[1] }.toSet()
    return refs.size <= THREAD_REFERENCE_LIMIT && refs.size == ids.size && links == ids &&
        refs.all { it.valid }
}

@Serializable internal data class ReviewThreadReference(
    val contextId: String, val environmentId: String, val threadId: String, val title: String,
) {
    val label get() = title.replace(threadLabelSpacing, " ").trim()
        .take(200).trimEnd { it.isHighSurrogate() }.ifEmpty { "thread" }
    val token get() = "[$label](skid-context://v1/thread/$contextId)"
    val scope get() = environmentId to threadId
    val valid get() = contextUuid.matches(contextId) && environmentId.isNotBlank() && threadId.isNotBlank() &&
        title.validThreadTitle()
}

@Serializable internal data class DraftThreadReferences(
    val target: JsonObject, val epoch: String, val items: List<ReviewThreadReference>,
    val recalledFrom: String?, val environmentId: String?,
)
@Serializable internal data class ThreadReferenceOption(val environmentId: String, val threadId: String, val title: String) {
    val scope get() = environmentId to threadId
    val key get() = "${environmentId.length}:$environmentId$threadId"
}
@Serializable private data class ThreadReferenceResults(val threads: List<ThreadReferenceOption>? = null)

internal data class ThreadReferencePick(
    val target: JsonObject, val epoch: String, val note: Boolean, val environmentId: String,
    val selected: List<ReviewThreadReference>, val recalledFrom: String?, val draft: LocalText,
) {
    private fun eligible(row: ThreadReferenceOption): Boolean =
        row.environmentId.isNotBlank() && row.threadId.isNotBlank() && row.title.validThreadTitle() &&
            row.scope != (environmentId to target.word("thread"))

    fun accepts(row: ThreadReferenceOption) = eligible(row) && selected.none { it.scope == row.scope }

    private suspend fun rows(api: ReviewGateway, machine: MachineHandle,
        request: JsonObjectBuilder.() -> Unit): List<ThreadReferenceOption> {
        val page = api.read<ThreadReferenceResults>(machine, "POST", listOf("review-thread-references"), buildJsonObject {
            put("target", target)
            put("epoch", epoch)
            request()
        })
        return page.threads.orEmpty().filter(::eligible).distinctBy { it.scope }
    }

    suspend fun search(api: ReviewGateway, machine: MachineHandle, query: String) =
        rows(api, machine) { put("query", query) }.filter(::accepts)

    suspend fun resolve(api: ReviewGateway, machine: MachineHandle, environment: String,
        threads: List<String>) = rows(api, machine) {
        put("reference", buildJsonObject {
            put("environmentId", environment)
            put("threadIds", JsonArray(threads.map(::JsonPrimitive)))
        })
    }.filter { it.environmentId == environment && it.threadId in threads }
}

@Composable internal fun ThreadReferenceDialog(api: ReviewGateway, machine: MachineHandle, pick: ThreadReferencePick,
    current: Boolean, onClose: () -> Unit, onSelect: (ThreadReferenceOption) -> Unit) {
    val clipboard = androidx.compose.ui.platform.LocalContext.current.getSystemService(android.content.ClipboardManager::class.java)
    var query by remember { mutableStateOf("") }
    val search = query.trim()
    val tooLong = search.codePointCount(0, search.length) > 200
    val invalid = tooLong || search.hasDisplayUnsafeCodePoint()
    var result by remember(search, current) { mutableStateOf<List<ThreadReferenceOption>?>(null) }
    var notice by remember(search, current) { mutableStateOf<String?>(null) }
    LaunchedEffect(search, current) {
        if (!current || invalid) return@LaunchedEffect
        if (search.isNotEmpty()) delay(220)
        try { result = pick.search(api, machine, search) }
        catch (failure: ReviewCallFailure) { notice = failure.message }
        catch (_: IllegalArgumentException) { notice = "Could not read conversations" }
    }
    AlertDialog(onDismissRequest = onClose, title = { Text("Reference thread") }, text = {
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            TextButton(enabled = current, onClick = {
                val link = copiedThreadUrl(pick.environmentId, requireNotNull(pick.target.word("thread")))
                clipboard.setPrimaryClip(android.content.ClipData.newPlainText("Thread", link))
            }) { Text("Copy this thread link") }
            OutlinedTextField(query, { query = it }, Modifier.fillMaxWidth(), enabled = current,
                label = { Text("Search thread titles") }, singleLine = true, isError = invalid)
            when {
                !current -> Text("Conversation changed · reopen the picker", color = Gold)
                invalid -> Text("Use up to 200 characters without control characters", color = Gold)
                notice != null -> Text(notice.orEmpty(), color = Gold)
                result == null -> Text("Reading conversations…")
                result.orEmpty().isEmpty() -> Text("No matching threads", color = Muted)
            }
            LazyColumn(Modifier.heightIn(max = 256.dp)) {
                items(result.orEmpty(), key = { it.key }) { row ->
                    TextButton(enabled = current, onClick = {
                        try { onSelect(row) }
                        catch (failure: ReviewCallFailure) { notice = failure.message }
                        catch (_: IOException) { notice = "Could not save the thread reference" }
                    }) {
                        Column(Modifier.fillMaxWidth()) {
                            Text(row.title.ifBlank { "Thread" }, maxLines = 2, overflow = TextOverflow.Ellipsis)
                            if (!row.environmentId.hasDisplayUnsafeCodePoint()) Text(row.environmentId, color = Muted, maxLines = 1,
                                overflow = TextOverflow.StartEllipsis, style = MaterialTheme.typography.labelSmall)
                        }
                    }
                }
            }
        }
    }, confirmButton = {}, dismissButton = { TextButton(onClick = onClose) { Text("Cancel") } })
}
