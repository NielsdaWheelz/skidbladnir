package dev.niels.skidbladnir

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.DocumentsContract
import androidx.compose.foundation.selection.toggleable
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.io.OutputStream
import java.text.BreakIterator
import java.util.zip.ZipFile
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Request
import okhttp3.Response

private val transcriptHttp by lazy { GatewayClient.reviewHttp.newBuilder().readTimeout(java.time.Duration.ZERO).build() }
private const val CLIPBOARD_BYTES = 256 * 1024
private const val FEEDBACK_ARCHIVE_BYTES = 202L * 1024 * 1024
private const val SEARCH_MATCHES = 100
private const val SEARCH_QUERY_BYTES = 1024
private const val SEEK_STEPS = 16

internal data class TranscriptScope(val pane: PaneRef, val conversation: ReviewConversation, val work: String?, val epoch: String) {
    fun request(build: JsonObjectBuilder.() -> Unit) = buildJsonObject {
        put("target", pane.wire())
        put("conversation", productJson.encodeToJsonElement(conversation))
        put("epoch", epoch)
        work?.let { put("workId", it) }
        build()
    }
}

internal data class LocalTranscript(val file: File, val partial: Boolean, val feedback: Boolean = false)

private suspend fun ReviewGateway.exportTranscript(scope: TranscriptScope, output: OutputStream,
    lastResponse: Boolean = false): Boolean {
    val machine = paired(scope.pane.lifetime.machine)
    val payload = scope.request { if (lastResponse) put("mode", "last-response") }
    val request = GatewayClient.authorizedRequest(machine, listOf("v1", "review-transcript"))
        .header("Accept", "text/plain, application/json")
        .post(payload.toString().oneShotJsonBody())
        .build()
    return readReviewStream(request, "Transcript transfer interrupted") {
        val body = it.body ?: throw ReviewCallFailure(null, "Invalid transcript response")
        val type = body.contentType()
        val length = body.contentLength()
        val partial = it.header("Skid-Transcript-Partial")
        if (type?.type != "text" || type.subtype != "plain" || type.charset() != Charsets.UTF_8 ||
            length < 0 || partial != "true" && partial != "false") {
            throw ReviewCallFailure(null, "Invalid transcript response")
        }
        if (lastResponse && length > CLIPBOARD_BYTES) {
            throw ReviewCallFailure(null, "Response too large for clipboard · export transcript")
        }
        if (body.byteStream().copyTo(output) != length) {
            throw ReviewCallFailure(null, "Transcript transfer interrupted")
        }
        partial == "true"
    }
}

private suspend fun <T> readReviewStream(request: Request, interrupted: String, receive: (Response) -> T): T =
    suspendCancellableCoroutine { continuation ->
        val call = transcriptHttp.newCall(request)
        continuation.invokeOnCancellation { call.cancel() }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                continuation.resumeWith(Result.failure(ReviewCallFailure(null, interrupted)))
            }

            override fun onResponse(call: Call, response: Response) {
                continuation.resumeWith(runCatching {
                    response.use {
                        try {
                            if (it.code != 200) throw decodeGatewayHttpFailure(it.code, it.readGatewayBody()).reviewCallFailure()
                            receive(it)
                        } catch (_: IOException) {
                            throw ReviewCallFailure(null, interrupted)
                        }
                    }
                })
            }
        })
    }

internal fun ConversationPage?.transcriptScope(pane: PaneRef): TranscriptScope? {
    if (this == null || workInspection != null || session != pane.lifetime || epoch.isNullOrEmpty()) return null
    val pin = conversation ?: return null
    if (pin.provider.isEmpty() || pin.account.isEmpty() || pin.thread.isEmpty()) return null
    return TranscriptScope(pane, pin, workId, epoch)
}

private data class TranscriptMatches(val anchors: List<ReviewAnchor>, val omission: String)

private suspend fun ReviewGateway.transcriptPage(scope: TranscriptScope, build: JsonObjectBuilder.() -> Unit): ConversationPage {
    val page = read<ConversationPage>(scope.pane.lifetime.machine, "POST", listOf("review-pages"), scope.request {
        put("kind", "conversation")
        build()
    })
    if (page.transcriptScope(scope.pane) != scope || page.unchanged || page.baseRevision != null ||
        page.retainBlocks != null || scope.work != null && page.blocks.any { it.workId != scope.work }) {
        throw ReviewCallFailure(409, "Transcript scope changed")
    }
    return page
}

private suspend fun ReviewGateway.searchTranscript(scope: TranscriptScope, query: String): TranscriptMatches =
    withContext(Dispatchers.Default) {
        val search = TranscriptSearch(query)
        var cursor: String? = null
        // Detect repeated cursors without keeping a set proportional to history.
        var checkpoint: String? = null
        var span = 0L
        var stride = 1L
        var omission = ""
        while (true) {
            val page = try {
                withTimeoutOrNull(20_000) {
                    transcriptPage(scope) {
                        val older = cursor
                        if (older == null) put("latest", true) else put("cursor", older)
                    }
                }
            } catch (failure: ReviewCallFailure) {
                if (cursor == null || failure.wireCode != "ReviewWindowExpired" &&
                    failure.wireCode != "ReviewPositionUnavailable") throw failure
                omission = "older history unavailable"
                break
            }
            if (page == null) {
                if (cursor == null) throw ReviewCallFailure(null, "Transcript search timed out")
                omission = "older history timed out"
                break
            }
            for (block in page.blocks.asReversed()) {
                ensureActive()
                search.add(block)
            }
            search.partial = search.partial || page.omittedBefore || page.gaps.isNotEmpty()
            if (page.omittedBefore) search.breakInterval()
            val older = page.olderCursor?.takeIf(String::isNotEmpty) ?: break
            if (older == cursor || older == checkpoint) {
                omission = "older cursor repeated"
                break
            }
            if (++span == stride) {
                checkpoint = older
                span = 0
                stride *= 2
            }
            cursor = older
        }
        search.breakInterval()
        if (omission.isEmpty() && search.partial) omission = "some text unavailable"
        if (search.truncated) {
            if (omission.isNotEmpty()) omission += " · "
            omission += "showing newest $SEARCH_MATCHES matches"
        }
        TranscriptMatches(search.matches.asReversed(), omission)
    }

private class TranscriptSearch(private val query: String) {
    private val breaker = BreakIterator.getCharacterInstance()
    private var later: ReviewBlock? = null
    private var prefix = ""
    val matches = mutableListOf<ReviewAnchor>() // newest first
    var partial = false
    var truncated = false
        private set

    fun breakInterval() {
        partial = partial || (later?.startByte ?: 0) != 0
        later = null
        prefix = ""
    }

    // Keep only the start of the later interval to search across a chunk seam.
    fun add(block: ReviewBlock) {
        if (!block.sealed || block.source.word("kind") != "item" || block.source.word("cutoff").isNullOrEmpty()) {
            breakInterval()
            partial = partial || block.visibleText.isNotEmpty()
            return
        }
        if (block.visibleText.isEmpty()) return
        val next = later
        val continues = next != null && next.source == block.source && next.workId == block.workId &&
            block.startByte + block.visibleText.encodeToByteArray().size == next.startByte
        if (!continues) {
            breakInterval()
            partial = partial || block.moreInItem
        }

        val text = block.visibleText + prefix
        var found = text.indexOf(query)
        if (found in block.visibleText.indices) {
            breaker.setText(text)
            val limit = SEARCH_MATCHES - matches.size
            val anchors = ArrayDeque<ReviewAnchor>()
            var previousLeft = -1
            var previousRight = -1
            var left = breaker.first()
            var right = breaker.next()
            var prefixAt = 0
            var prefixBytes = block.startByte
            while (found in block.visibleText.indices) {
                while (right <= found) {
                    left = right
                    right = breaker.next()
                }
                val start = left
                while (right < found + query.length) {
                    left = right
                    right = breaker.next()
                }
                found = text.indexOf(query, found + 1)
                if (start == previousLeft && right == previousRight) continue
                previousLeft = start
                previousRight = right
                val excerpt = text.substring(start, right)
                val length = excerpt.encodeToByteArray().size
                if (length > REVIEW_PAYLOAD_BYTES) {
                    partial = true
                    continue
                }
                if (anchors.size == limit) {
                    truncated = true
                    if (limit == 0) break
                    anchors.removeFirst()
                }
                prefixBytes += text.substring(prefixAt, start).encodeToByteArray().size
                prefixAt = start
                anchors.addLast(ReviewAnchor(block.source, prefixBytes, prefixBytes + length, text = excerpt))
            }
            matches.addAll(anchors.asReversed())
        }

        later = block.copy(visibleText = "")
        prefix = ""
        if (block.startByte > 0 && query.length > 1) {
            breaker.setText(text)
            val wanted = minOf(query.length - 1, text.length)
            val end = if (breaker.isBoundary(wanted)) wanted else breaker.following(wanted)
            val carry = text.substring(0, end)
            if (carry.encodeToByteArray().size <= REVIEW_PAYLOAD_BYTES) prefix = carry else partial = true
        }
        // BreakIterator retains the string supplied to setText.
        breaker.setText("")
    }
}

private suspend fun ReviewGateway.transcriptSeek(scope: TranscriptScope, original: ReviewSeek): ConversationPage {
    var seek = original
    try {
        repeat(SEEK_STEPS) {
            val page = transcriptPage(scope) { put("seek", productJson.encodeToJsonElement(seek)) }
            if (page.seekState == "found") {
                seek = original
                return page
            }
            if (page.seekState != "finding" || page.continuation.isNullOrEmpty()) {
                seek = original
                throw ReviewCallFailure(410, "Transcript match unavailable")
            }
            seek = original.copy(continuation = page.continuation)
        }
        throw ReviewCallFailure(410, "Transcript match unavailable")
    } finally {
        seek.continuation?.let { token ->
            withContext(NonCancellable) {
                withTimeoutOrNull(500) {
                    try {
                        transcriptPage(scope) {
                            val cancel = ReviewSeek(emptyList(), continuation = token, cancel = true)
                            put("seek", productJson.encodeToJsonElement(cancel))
                        }
                    } catch (_: ReviewCallFailure) { Unit }
                }
            }
        }
    }
}

private suspend fun ReviewGateway.openTranscriptMatch(scope: TranscriptScope, anchor: ReviewAnchor): ConversationPage =
    withTimeoutOrNull(15_000) {
        val sealed = transcriptSeek(scope, ReviewSeek(listOf(anchor), seal = true)).citation
        val part = sealed?.parts?.singleOrNull()
        if (sealed == null || sealed.route != scope.pane.lifetime || sealed.workId != scope.work || sealed.text != anchor.text ||
            part == null || part.copy(prefixDigest = null, text = anchor.text) != anchor ||
            part.prefixDigest?.matches(Regex("[0-9a-f]{64}")) != true) {
            throw ReviewCallFailure(410, "Transcript match unavailable")
        }
        transcriptSeek(scope, ReviewSeek(listOf(part)))
    } ?: throw ReviewCallFailure(410, "Transcript match unavailable")

private fun ConversationReader.feedbackTarget(pin: TranscriptScope, includeLogs: Boolean = false): JsonObject? =
    latest?.takeIf {
        workCurrent && pin.work == null && pin.conversation.provider == "Codex" &&
            it.transcriptScope(pane) == pin && "review-feedback/1" in it.capabilities &&
            (!includeLogs || "review-feedback-logs/1" in it.capabilities)
    }?.target

@Composable internal fun TranscriptControls(reader: ConversationReader, api: ReviewGateway, selected: String?,
    onTranscriptPick: (ConversationReader, LocalTranscript) -> Boolean,
    reveal: (TranscriptScope, ConversationPage, ReviewAnchor) -> Unit) {
    val pin = reader.window.transcriptScope(reader.pane) ?: return
    val ambient = LocalContext.current
    val scope = rememberCoroutineScope()
    var menu by remember(pin) { mutableStateOf(false) }
    var find by remember(pin) { mutableStateOf(false) }
    var feedback by remember(pin) { mutableStateOf(false) }
    var includeLogs by remember(pin) { mutableStateOf(false) }
    var report by remember(pin) { mutableStateOf("") }
    var query by remember(pin) { mutableStateOf("") }
    var operation by remember(pin) { mutableStateOf<Job?>(null) }
    DisposableEffect(pin) {
        onDispose { operation?.cancel() }
    }
    val busy = operation != null
    var results by remember(pin) { mutableStateOf<TranscriptMatches?>(null) }
    var index by remember(pin) { mutableIntStateOf(-1) }

    fun run(block: suspend () -> Unit) {
        if (busy) return
        val job = scope.launch(start = CoroutineStart.LAZY) {
            try { block() }
            catch (failure: ReviewCallFailure) { reader.notice = failure.message }
            catch (_: IOException) { reader.notice = "Transcript transfer interrupted" }
            catch (_: SecurityException) { reader.notice = "Could not access the chosen local file" }
            catch (_: IllegalArgumentException) { reader.notice = "Could not read the transcript" }
            finally { operation = null }
        }
        operation = job
        job.start()
    }
    fun copy(words: String, partial: Boolean = false) {
        if (words.isEmpty()) {
            reader.notice = "No retained response"
        } else if (words.encodeToByteArray().size > CLIPBOARD_BYTES) {
            reader.notice = "Response too large for clipboard · export transcript"
        } else {
            ambient.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("Transcript", words))
            reader.notice = "Copied transcript text" + if (partial) " · some text unavailable" else ""
        }
    }

    suspend fun open(matches: TranscriptMatches, position: Int) {
        index = position
        val anchor = matches.anchors[position]
        try {
            val page = api.openTranscriptMatch(pin, anchor)
            reveal(pin, page, anchor)
            reader.notice = "Match ${position + 1} of ${matches.anchors.size}" +
                if (matches.omission.isNotEmpty()) " · ${matches.omission}" else ""
        } catch (failure: ReviewCallFailure) {
            reader.notice = "Transcript match unavailable · earlier or later to continue"
        }
    }

    Box {
        TextButton(onClick = {
            val active = operation
            if (active == null) menu = true else {
                active.cancel()
                reader.notice = "Transcript operation canceled"
            }
        }) { Text(if (busy) "Cancel transcript" else "Transcript") }
        DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
            DropdownMenuItem(text = { Text("Copy last response") }, onClick = {
                menu = false
                run {
                    val bytes = ByteArrayOutputStream()
                    val partial = api.exportTranscript(pin, bytes, lastResponse = true)
                    if (reader.window.transcriptScope(reader.pane) == pin) {
                        copy(bytes.toByteArray().decodeToString(throwOnInvalidSequence = true), partial)
                    }
                }
            })
            DropdownMenuItem(text = { Text("Copy selected text") }, enabled = !selected.isNullOrEmpty(), onClick = {
                menu = false
                copy(selected.orEmpty())
            })
            DropdownMenuItem(text = { Text("Find in transcript") }, onClick = { menu = false; find = true })
            DropdownMenuItem(text = { Text("Export transcript") }, onClick = {
                menu = false
                run {
                    val file = File.createTempFile("transcript-", ".txt", ambient.cacheDir)
                    var picked = false
                    try {
                        val partial = file.outputStream().use { api.exportTranscript(pin, it) }
                        if (reader.window.transcriptScope(reader.pane) == pin) {
                            picked = onTranscriptPick(reader, LocalTranscript(file, partial))
                        }
                    } finally {
                        if (!picked) file.delete()
                    }
                }
            })
            if (reader.feedbackTarget(pin) != null) {
                DropdownMenuItem(text = { Text("Save native Codex feedback") }, onClick = {
                    menu = false
                    includeLogs = false
                    report = ""
                    feedback = true
                })
            }
        }
    }
    if (feedback) AlertDialog(onDismissRequest = { feedback = false }, title = { Text("Save native Codex feedback") },
        text = {
            Column {
                Text("The zip contains the Codex report and manifest.")
                OutlinedTextField(report, { if (it.encodeToByteArray().size <= 4096) report = it },
                    label = { Text("Report (optional)") })
                if (reader.feedbackTarget(pin, includeLogs = true) != null) {
                    Row(Modifier.toggleable(includeLogs, role = Role.Checkbox,
                        onValueChange = { includeLogs = it }), verticalAlignment = Alignment.CenterVertically) {
                        Checkbox(includeLogs, onCheckedChange = null)
                        Text("Include provider logs")
                    }
                    Text("Logs may include prompts, tool output and related context.")
                } else {
                    Text("Provider logs unavailable for this session.")
                }
            }
        },
        confirmButton = { TextButton(onClick = {
            val consent = includeLogs
            val target = reader.feedbackTarget(pin, consent)
            if (target == null || reader.window.transcriptScope(reader.pane) != pin) {
                feedback = false
                reader.notice = "Native feedback unavailable for this session"
                return@TextButton
            }
            val writtenReport = report
            report = ""
            feedback = false
            run {
                val file = File.createTempFile("feedback-", ".zip", ambient.cacheDir)
                var picked = false
                try {
                    withContext(Dispatchers.IO) {
                        api.saveNativeFeedback(file, pin, target, writtenReport, consent)
                    }
                    if (reader.window.transcriptScope(reader.pane) == pin && reader.latest?.target == target) {
                        picked = onTranscriptPick(reader, LocalTranscript(file, partial = false, feedback = true))
                    } else {
                        reader.notice = "Feedback conversation changed"
                    }
                } finally {
                    if (!picked) file.delete()
                }
            }
        }) { Text("Choose file") } },
        dismissButton = { TextButton(onClick = { feedback = false }) { Text("Cancel") } })
    if (find) AlertDialog(onDismissRequest = { find = false }, title = { Text("Find in transcript") },
        text = { OutlinedTextField(query, { if (it.encodeToByteArray().size <= SEARCH_QUERY_BYTES) query = it },
            singleLine = true, label = { Text("Exact text") }) },
        confirmButton = { TextButton(enabled = query.isNotEmpty(), onClick = {
            find = false
            val wanted = query
            run {
                results = null
                index = -1
                reader.notice = "Searching retained text…"
                val matches = api.searchTranscript(pin, wanted)
                if (reader.window.transcriptScope(reader.pane) == pin) {
                    results = matches
                    if (matches.anchors.isNotEmpty()) open(matches, matches.anchors.lastIndex)
                    else reader.notice = "No matches in retained text" +
                        if (matches.omission.isNotEmpty()) " · ${matches.omission}" else ""
                }
            }
        }) { Text("Find") } },
        dismissButton = { TextButton(onClick = { find = false }) { Text("Cancel") } })
    results?.takeIf { index in it.anchors.indices }?.let { matches ->
        Row {
            TextButton(enabled = !busy && index > 0, onClick = { run { open(matches, index - 1) } }) { Text("Earlier match") }
            TextButton(enabled = !busy && index < matches.anchors.lastIndex, onClick = { run { open(matches, index + 1) } }) { Text("Later match") }
        }
    }
}

private suspend fun ReviewGateway.saveNativeFeedback(file: File, pin: TranscriptScope, target: JsonObject,
    report: String, includeLogs: Boolean) {
    val payload = buildJsonObject {
        put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
        put("target", target)
        put("epoch", pin.epoch)
        put("report", report)
        put("includeLogs", includeLogs)
    }
    val request = GatewayClient.authorizedRequest(paired(pin.pane.lifetime.machine), listOf("v1", "review-feedback"))
        .header("Accept", "application/zip, application/json")
        .post(payload.toString().oneShotJsonBody())
        .build()
    file.outputStream().use { output ->
        readReviewStream(request, "Feedback archive transfer interrupted") {
            val body = it.body ?: throw ReviewCallFailure(null, "Invalid feedback archive response")
            val type = body.contentType()
            val length = body.contentLength()
            if (type?.type != "application" || type.subtype != "zip" || length !in 1..FEEDBACK_ARCHIVE_BYTES) {
                throw ReviewCallFailure(null, "Invalid feedback archive response")
            }
            if (body.byteStream().copyTo(output) != length) {
                throw ReviewCallFailure(null, "Feedback archive transfer interrupted")
            }
        }
    }
    try {
        ZipFile(file).use {
            if (it.getEntry("report.json") == null || it.getEntry("manifest.json") == null) {
                throw ReviewCallFailure(null, "Invalid feedback archive")
            }
        }
    } catch (_: IOException) {
        throw ReviewCallFailure(null, "Invalid feedback archive")
    }
}

// The system picker backgrounds the activity and detaches the conversation. Keep
// the result and its exact return pane with the app, above the dashboard/terminal switch.
@Composable internal fun rememberTranscriptPicker(controller: SkidbladnirController): (ConversationReader, LocalTranscript) -> Boolean {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var pending by remember { mutableStateOf<Pair<ConversationReader, LocalTranscript>?>(null) }
    DisposableEffect(Unit) {
        onDispose { pending?.second?.file?.delete() }
    }
    val receive: (Uri?) -> Unit = receive@{ uri ->
        val (reader, transcript) = pending ?: return@receive
        pending = null
        controller.returnFromTranscriptPicker(reader.pane)
        if (uri == null) transcript.file.delete() else scope.launch(start = CoroutineStart.UNDISPATCHED) {
            reader.notice = try {
                withContext(Dispatchers.IO) {
                    val resolver = context.contentResolver
                    try {
                        val output = resolver.openOutputStream(uri, "wt") ?: throw IOException()
                        output.use {
                            transcript.file.inputStream().use { input ->
                                val buffer = ByteArray(DEFAULT_BUFFER_SIZE)
                                while (true) {
                                    ensureActive()
                                    val n = input.read(buffer)
                                    if (n < 0) break
                                    output.write(buffer, 0, n)
                                }
                            }
                        }
                    } catch (failure: Exception) {
                        if (transcript.feedback) runCatching { DocumentsContract.deleteDocument(resolver, uri) }
                        throw failure
                    }
                }
                val saved = if (transcript.feedback) "Feedback saved" else "Transcript saved"
                saved + if (transcript.partial) " · some text unavailable" else ""
            } catch (_: IOException) {
                if (transcript.feedback) "Could not save feedback" else "Could not save transcript"
            } catch (_: SecurityException) {
                "Could not access the chosen local file"
            } finally {
                transcript.file.delete()
            }
        }
    }
    val saveText = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("text/plain"), receive)
    val saveFeedback = rememberLauncherForActivityResult(
        object : ActivityResultContracts.CreateDocument("application/zip") {
            override fun createIntent(context: Context, input: String): Intent =
                super.createIntent(context, input).putExtra(Intent.EXTRA_LOCAL_ONLY, true)
        }, receive)
    return { reader, transcript ->
        if (pending != null) false else {
            reader.restoreTranscriptFocus = reader.composerFocused
            pending = reader to transcript
            try {
                if (transcript.feedback) saveFeedback.launch("skid-feedback.zip")
                else saveText.launch("skid-transcript.txt")
                true
            } catch (failure: RuntimeException) {
                pending = null
                reader.restoreTranscriptFocus = false
                throw failure
            }
        }
    }
}
