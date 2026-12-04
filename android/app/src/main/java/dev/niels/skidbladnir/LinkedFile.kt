package dev.niels.skidbladnir

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.File
import java.io.OutputStream
import java.io.RandomAccessFile
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

private val fileDigest = Regex("[a-f0-9]{64}")

@Serializable internal data class LinkedFileLink(val index: Int, val label: String, val itemRevision: String)

@Serializable internal data class LinkedFilePage(
    val machine: String, val displayPath: String, val openTarget: String,
    val kind: String = "", val mimeType: String = "", val length: Long = 0,
    val fileRevision: String = "", val sha256: String = "", val data: String = "", val cursor: String = "",
)

internal data class LinkedFileSource(val machine: MachineHandle, val endpoint: String, val item: JsonObject, val link: LinkedFileLink) {
    fun request(pin: LinkedFilePage? = null, revision: String = "", cursor: String = "") = buildJsonObject {
        item.forEach { (key, value) -> put(key, value) }
        put("linkedFile", buildJsonObject {
            put("itemRevision", link.itemRevision)
            put("linkIndex", link.index)
            pin?.let { put("openTarget", it.openTarget) }
            if (cursor.isNotEmpty()) { put("fileRevision", revision); put("cursor", cursor) }
        })
    }

    suspend fun select(api: ReviewGateway): LinkedFilePage {
        val p = api.read<LinkedFilePage>(machine, "POST", listOf(endpoint), request())
        require(p.machine == machine.encoded && p.displayPath.startsWith("/") && !p.displayPath.hasDisplayUnsafeCodePoint() &&
            fileDigest.matches(p.openTarget) && p.length == 0L && p.sha256.isEmpty() && p.kind.isEmpty() && p.data.isEmpty() && p.cursor.isEmpty() && p.fileRevision.isEmpty()) { "Invalid file selection" }
        return p
    }

    suspend fun read(api: ReviewGateway, pin: LinkedFilePage, output: OutputStream): LinkedFilePage {
        val hash = MessageDigest.getInstance("SHA-256")
        var count = 0L
        var first: LinkedFilePage? = null
        var cursor = ""
        do {
            val p = api.read<LinkedFilePage>(machine, "POST", listOf(endpoint), request(pin, first?.fileRevision.orEmpty(), cursor))
            val meta = p.copy(data = "", cursor = "")
            require(p.machine == machine.encoded && p.openTarget == pin.openTarget && p.displayPath == pin.displayPath &&
                fileDigest.matches(p.fileRevision) && fileDigest.matches(p.sha256) &&
                p.length >= 0 && (p.kind != "rendered" || p.length <= (64L shl 20)) &&
                (p.kind != "text" || p.length <= (256L shl 20)) && (first == null || first == meta)) { "File changed · select it again" }
            first = meta
            val bytes = Base64.getDecoder().decode(p.data)
            count += bytes.size
            require(bytes.size <= 32 * 1024 && count <= p.length && (p.cursor.isEmpty() == (count == p.length)) &&
                (p.cursor.isEmpty() || bytes.isNotEmpty() && p.cursor != cursor)) { "Incomplete linked file" }
            hash.update(bytes)
            output.write(bytes)
            cursor = p.cursor
        } while (cursor.isNotEmpty())
        val result = requireNotNull(first)
        require(hash.digest().joinToString("") { "%02x".format(it) } == result.sha256) { "File changed · select it again" }
        return result
    }
}

@Composable
internal fun LinkedFileButtons(api: ReviewGateway, machine: MachineHandle, host: String, endpoint: String,
    item: JsonObject, links: List<LinkedFileLink>, notice: String = "") = key(machine, endpoint, item, links) {
    var choosing by remember { mutableStateOf(false) }
    var selected by remember { mutableStateOf<LinkedFileLink?>(null) }
    if (notice.isNotEmpty()) Text(notice, style = MaterialTheme.typography.bodySmall)
    if (links.isNotEmpty()) {
        TextButton(onClick = { if (links.size == 1) selected = links.first() else choosing = true }) {
            Text(links.singleOrNull()?.let { "Inspect file · ${it.label}" } ?: "Linked files (${links.size})")
        }
    }
    if (choosing) AlertDialog(onDismissRequest = { choosing = false }, title = { Text("Linked files") }, text = {
        LazyColumn { items(links, key = { it.index }) { link ->
            TextButton(onClick = { choosing = false; selected = link }) { Text("${link.index + 1} · ${link.label}") }
        } }
    }, confirmButton = { TextButton(onClick = { choosing = false }) { Text("Back") } })
    selected?.let { link ->
        LinkedFileDialog(api, LinkedFileSource(machine, endpoint, item, link), host) { selected = null }
    }
}

@Composable
private fun LinkedFileDialog(api: ReviewGateway, source: LinkedFileSource, host: String, close: () -> Unit) {
    val context = LocalContext.current
    var pin by remember { mutableStateOf<LinkedFilePage?>(null) }
    var confirmed by remember { mutableStateOf(false) }
    var opened by remember { mutableStateOf<Pair<LinkedFilePage, File>?>(null) }
    var problem by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(source, confirmed) {
        try {
            if (!confirmed) pin = source.select(api)
            else withContext(Dispatchers.IO) {
                val file = File.createTempFile("linked-file-", ".bin", context.cacheDir)
                try {
                    val page = file.outputStream().use { source.read(api, requireNotNull(pin), it) }
                    withContext(Dispatchers.Main) { opened = page to file }
                    awaitCancellation()
                } finally { file.delete() }
            }
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) {
            problem = when ((e as? ReviewCallFailure)?.wireCode) {
                "LinkedFileChanged", "ReviewStale" -> "File or message changed · select it again"
                "LinkedFileUnavailable", "AppHistoryUnavailable" -> "File or source message unavailable"
                else -> e.message ?: "Could not open file"
            }
        }
    }
    if (!confirmed) {
        AlertDialog(onDismissRequest = close, title = { Text("Inspect linked file") }, text = {
            SelectionContainer { Column(Modifier.verticalScroll(rememberScrollState())) {
                Text(host)
                Text(problem ?: pin?.displayPath ?: "Locating file…")
            } }
        }, confirmButton = {
            if (pin != null && problem == null) TextButton(onClick = { confirmed = true }) { Text("Open file") }
        }, dismissButton = { TextButton(onClick = close) { Text("Back") } })
        return
    }
    Dialog(onDismissRequest = close, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) { Column(Modifier.safeDrawingPadding().padding(12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(pin?.displayPath?.substringAfterLast('/').orEmpty(), Modifier.weight(1f))
                TextButton(onClick = close) { Text("Close") }
            }
            val item = opened
            val name = source.link.label
            when {
                problem != null -> Text(problem.orEmpty())
                item == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
                item.first.kind == "text" -> LinkedFileText(item.second, item.first.length)
                item.first.kind == "rendered" -> LocalWebPreview(item.second, name)
                item.first.kind == "image" -> LocalImagePreview(item.second, name) { problem = it }
                item.first.kind == "pdf" -> LocalPdfPreview(item.second) { problem = it }
                item.first.kind in setOf("video", "audio") -> LocalMediaPreview(item.second, name, item.first.kind == "video") { problem = it }
                else -> Text("Unsupported file preview")
            }
        } }
    }
}

@Composable
private fun LinkedFileText(file: File, size: Long) {
    val block = 32 * 1024
    val last = ((size - 1).coerceAtLeast(0) / block).toInt()
    var part by remember(file) { mutableIntStateOf(0) }
    var text by remember(file, part) { mutableStateOf<String?>(null) }
    LaunchedEffect(file, part) {
        text = try { withContext(Dispatchers.IO) {
            val start = part.toLong() * block
            val bytes = ByteArray(minOf(size - start, block + 3L).toInt())
            RandomAccessFile(file, "r").use { it.seek(start); it.readFully(bytes) }
            var first = 0
            var end = minOf(block, bytes.size)
            while (first < bytes.size && bytes[first].toInt() and 0xc0 == 0x80) first++
            while (end < bytes.size && bytes[end].toInt() and 0xc0 == 0x80) end++
            bytes.decodeToString(first, end, throwOnInvalidSequence = true)
        } } catch (e: CancellationException) { throw e }
        catch (_: Exception) { "Could not read text source" }
    }
    if (last > 0) Row(verticalAlignment = Alignment.CenterVertically) {
        TextButton(enabled = part > 0, onClick = { part-- }) { Text("Previous") }
        Text("${part + 1} / ${last + 1}")
        TextButton(enabled = part < last, onClick = { part++ }) { Text("Next") }
    }
    key(part) { SelectionContainer { Column(Modifier.verticalScroll(rememberScrollState())) {
        Text(text?.ifEmpty { "Empty file" } ?: "Reading…", fontFamily = NidavellirType.Data)
    } } }
}
