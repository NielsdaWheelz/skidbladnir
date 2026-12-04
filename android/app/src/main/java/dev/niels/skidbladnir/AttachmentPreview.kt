package dev.niels.skidbladnir

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.File
import java.io.IOException
import java.io.OutputStream
import java.io.RandomAccessFile
import java.net.URLConnection
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.nio.CharBuffer
import java.security.DigestOutputStream
import java.security.MessageDigest
import java.util.Base64
import java.util.zip.ZipFile
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

internal const val ATTACHMENT_PREVIEW_PREFIX = "skid-attachment-preview-"

// A host page is a read of one retained slot. Never stage, upload or look up a filename here.
@Serializable private data class AttachmentChunk(val offset: Int, val data: String)
@Serializable private data class AttachmentPage(val session: SessionLifetime, val target: JsonObject, val epoch: String, val attachmentPreview: AttachmentChunk)

internal suspend fun ReviewGateway.readRetainedAttachment(pane: PaneRef, target: JsonObject, epoch: String,
    source: ReviewAttachmentSource, part: ReviewAttachment, output: OutputStream) {
    var offset = 0
    while (offset < part.length) {
        currentCoroutineContext().ensureActive()
        val page = try {
            read<AttachmentPage>(pane.lifetime.machine, "POST", listOf("review-pages"), buildJsonObject {
                put("kind", "attachment-preview")
                put("target", pane.wire())
                put("epoch", epoch)
                put("attachmentPreview", buildJsonObject {
                    put("target", target)
                    put("source", productJson.encodeToJsonElement(source))
                    put("attachment", productJson.encodeToJsonElement(part))
                    put("offset", offset)
                })
            })
        } catch (e: ReviewCallFailure) {
            if (e.transport) throw IOException("Reconnect to preview", e)
            throw e
        }
        val count = minOf(CONTEXT_PAGE_BYTES, part.length - offset)
        val chunk = page.attachmentPreview
        if (page.session != pane.lifetime || page.target != target || page.epoch != epoch ||
            chunk.offset != offset || chunk.data.length != 4 * ((count + 2) / 3))
            throw IOException("Invalid attachment preview page")
        val bytes = Base64.getDecoder().decode(chunk.data)
        if (bytes.size != count) throw IOException("Invalid attachment preview length")
        output.write(bytes)
        offset += count
    }
}

internal suspend fun readPrivateAttachment(file: File, part: ReviewAttachment, output: OutputStream) {
    if (!file.isFile) throw IOException("The staged attachment is unavailable")
    if (file.length() != part.length.toLong()) throw IOException("The attachment has changed")
    file.inputStream().use { input ->
        val buffer = ByteArray(CONTEXT_PAGE_BYTES)
        var remaining = part.length
        while (remaining > 0) {
            currentCoroutineContext().ensureActive()
            val n = input.read(buffer, 0, minOf(buffer.size, remaining))
            if (n < 0) throw IOException("The attachment has changed")
            output.write(buffer, 0, n)
            remaining -= n
        }
        if (input.read() != -1) throw IOException("The attachment has changed")
    }
}

private data class AttachmentContent(val kind: String, val text: String = "", val notice: String = "")

// ZipFile indexes the central directory when opened, even if the UI asks for just one entry.
private fun archiveContent(file: File): AttachmentContent {
    val tail = RandomAccessFile(file, "r").use { input ->
        val size = minOf(input.length(), 22L + 65535).toInt()
        input.seek(input.length() - size)
        ByteArray(size).also(input::readFully)
    }
    val header = ByteBuffer.wrap(tail).order(ByteOrder.LITTLE_ENDIAN)
    val end = (tail.size - 22 downTo 0).firstOrNull { i ->
        header.getInt(i) == 0x06054b50 && (header.getShort(i + 20).toInt() and 0xffff) == tail.size - i - 22
    } ?: return AttachmentContent("text", "Unsupported or invalid zip archive")
    val entries = header.getShort(end + 10).toInt() and 0xffff
    if (end >= 20 && header.getInt(end - 20) == 0x07064b50 || entries > 4096 || header.getInt(end + 12) !in 0..(2 shl 20))
        return AttachmentContent("text", "Archive directory exceeds the preview limit")
    return ZipFile(file).use { zip ->
        val names = zip.entries().asSequence().take(128).joinToString("\n") { entry ->
            entry.name.take(256).map { if (it.isISOControl()) '�' else it }.joinToString("") +
                (if (entry.name.length > 256) "…" else "")
        }
        val notice = when (val count = zip.size()) {
            1 -> "1 entry"
            in 0..128 -> "$count entries"
            else -> "Showing 128 of $count entries"
        }
        AttachmentContent("text", names.ifEmpty { "Empty archive" }, notice)
    }
}

private fun attachmentContent(file: File, part: ReviewAttachment): AttachmentContent {
    val ext = part.name.substringAfterLast('.', "").lowercase()
    val bytes = file.inputStream().use { it.readNBytes(CONTEXT_PAGE_BYTES) }
    fun starts(signature: String, offset: Int = 0) = bytes.size >= offset + signature.length &&
        signature.indices.all { (bytes[it + offset].toInt() and 255) == signature[it].code }
    val mediaType = if (part.mediaType == FILE_MEDIA_TYPE)
        URLConnection.guessContentTypeFromStream(bytes.inputStream()) else part.mediaType
    // A file-only selection can have any name. A playlist renamed as media remains inert text.
    val mediaContainer = starts("ftyp", 4) || starts("RIFF") || starts("OggS") || starts("fLaC") ||
        starts("FORM") || starts("ID3") || starts("\u001a\u0045\u00df\u00a3") ||
        (bytes.size >= 2 && bytes[0] == 0xff.toByte() && (bytes[1].toInt() and 0xe0) == 0xe0)
    val kind = when {
        starts("PK\u0003\u0004") || starts("PK\u0005\u0006") -> "zip"
        starts("%PDF-") || mediaType == "application/pdf" -> "pdf"
        mediaType == "text/html" -> "html"
        mediaType == "image/svg+xml" -> "svg"
        mediaType?.startsWith("image/") == true -> "image"
        ext in setOf("zip", "jar") -> "zip"
        ext == "pdf" -> "pdf"
        ext in setOf("htm", "html") -> "html"
        ext == "svg" -> "svg"
        ext in setOf("avif", "bmp", "gif", "heic", "heif", "ico", "jpeg", "jpg", "png", "webp") -> "image"
        mediaContainer && ext in setOf("mp3", "wav", "ogg", "m4a", "aac", "flac", "opus", "aif", "aiff", "weba") -> "audio"
        mediaContainer && ext in setOf("mp4", "m4v", "webm", "mov", "ogv", "mkv", "avi") -> "video"
        else -> "text"
    }
    if (kind == "zip") return archiveContent(file)
    val largeMarkup = kind in setOf("html", "svg") && part.length > 1024 * 1024
    if (kind != "text" && !largeMarkup) return AttachmentContent(kind)
    val truncated = part.length > bytes.size
    val chars = CharBuffer.allocate(bytes.size)
    val decoded = Charsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(bytes), chars, !truncated)
    val text = chars.flip().toString().removePrefix("\uFEFF")
    if (decoded.isError || text.any { it.isISOControl() && it !in "\n\r\t" })
        return AttachmentContent("text", "Unsupported attachment format")
    return AttachmentContent("text", text, if (truncated) "Showing the first ${bytes.size / 1024} KiB" else "")
}

@Composable
internal fun DraftAttachmentChip(drafts: SessionDrafts, part: PickedAttachment, live: Boolean, removable: Boolean, remove: () -> Unit) {
    val binding = drafts.page?.takeIf { part.source != null && live && it.activity != "offline" }
    key(drafts, part, binding?.target, binding?.epoch) {
        AttachmentPreviewChip(part.displayLabel, part.descriptor, part.source != null, remove.takeIf { removable }) {
            drafts.readAttachmentPreview(part, binding, it)
        }
    }
}

@Composable
internal fun AttachmentPreviewChip(label: String, part: ReviewAttachment, host: Boolean,
    remove: (() -> Unit)?, read: suspend (OutputStream) -> Unit) {
    var open by remember(part) { mutableStateOf(false) }
    Row(verticalAlignment = Alignment.CenterVertically) {
        InputChip(selected = open, label = { Text(label, maxLines = 2, overflow = TextOverflow.Ellipsis) },
            onClick = { open = true }, modifier = Modifier.widthIn(max = 240.dp).onPreviewKeyEvent { event ->
                if (event.key != Key.X || event.isCtrlPressed || event.isAltPressed || event.isMetaPressed || remove == null) false
                else { if (event.type == KeyEventType.KeyUp) remove(); true }
            })
        if (remove != null) IconButton(onClick = remove,
            modifier = Modifier.semantics { contentDescription = "Remove ${part.name}" }) { Text("×") }
    }
    if (open) AttachmentPreviewDialog(part, host, read) { open = false }
}

@Composable
private fun AttachmentPreviewDialog(part: ReviewAttachment, host: Boolean, read: suspend (OutputStream) -> Unit, close: () -> Unit) {
    val context = LocalContext.current
    var file by remember { mutableStateOf<File?>(null) }
    var content by remember { mutableStateOf<AttachmentContent?>(null) }
    var failure by remember { mutableStateOf<String?>(null) }
    LaunchedEffect(part) {
        try {
            withContext(Dispatchers.IO) {
                if (part.length !in 1..FILE_LIMIT) throw IOException("Attachment exceeds the preview limit")
                val copy = File.createTempFile(ATTACHMENT_PREVIEW_PREFIX, ".bin", context.cacheDir)
                try {
                    val digest = MessageDigest.getInstance("SHA-256")
                    DigestOutputStream(copy.outputStream(), digest).use { read(it) }
                    if (copy.length() != part.length.toLong() || digest.digest().joinToString("") { "%02x".format(it) } != part.sha256)
                        throw IOException("The attachment has changed")
                    val display = attachmentContent(copy, part)
                    withContext(Dispatchers.Main) { file = copy; content = display }
                    awaitCancellation()
                } finally { copy.delete() }
            }
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) { failure = e.message ?: "Could not preview the attachment" }
    }
    Dialog(onDismissRequest = close, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize().passageKeys(null, null, close, null)) {
            Column(Modifier.safeDrawingPadding()) {
                Row(Modifier.fillMaxWidth().padding(start = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(part.name, maxLines = 2, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.titleMedium)
                        Text(if (host) "Retained on host" else "Staged on this device", style = MaterialTheme.typography.labelMedium)
                    }
                    TextButton(onClick = close) { Text("Back") }
                }
                val opened = file
                val view = content
                when {
                    failure != null -> Text(failure.orEmpty(), Modifier.padding(12.dp))
                    opened == null || view == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
                    view.kind == "image" -> LocalImagePreview(opened, part.name) { failure = it }
                    view.kind == "pdf" -> LocalPdfPreview(opened) { failure = it }
                    view.kind == "audio" || view.kind == "video" -> LocalMediaPreview(opened, part.name, video = view.kind == "video") { failure = it }
                    view.kind == "html" || view.kind == "svg" -> LocalWebPreview(opened, part.name, diagram = view.kind == "svg")
                    else -> Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                        if (view.notice.isNotEmpty()) Text(view.notice, color = Muted)
                        SelectionContainer { Text(view.text, fontFamily = NidavellirType.Data) }
                    }
                }
            }
        }
    }
}
