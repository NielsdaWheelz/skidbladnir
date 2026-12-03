package dev.niels.skidbladnir

import android.content.ContentResolver
import android.net.Uri
import android.provider.OpenableColumns
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.io.RandomAccessFile
import java.nio.channels.FileChannel
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

private const val IMAGE_LIMIT = 10 shl 20
private const val IMAGES_TOTAL_LIMIT = 80 shl 20
private const val CLAUDE_LIMIT = 32 shl 20
internal const val FILE_LIMIT = 50 shl 20
internal const val FILE_MEDIA_TYPE = "application/octet-stream"
internal const val ATTACHMENT_COUNT = 100
internal const val QUESTION_FILE_COUNT = ATTACHMENT_COUNT
internal const val QUESTION_IMAGES_TOTAL = IMAGES_TOTAL_LIMIT

@Serializable internal data class CapturedWindow(val appName: String? = null, val windowTitle: String? = null)
@Serializable internal data class ReviewAttachment(
    val kind: String, val mediaType: String, val name: String, val length: Int, val sha256: String,
    val window: CapturedWindow? = null,
)
@Serializable internal data class ReviewAttachmentLimits(val operation: String, val maxCount: Int,
    val maxImageBytes: Int? = null, val maxTotalImageBytes: Int? = null,
    val maxFileBytes: Int? = null, val maxEncodedFrameBytes: Int? = null)

/** Path-backed files count as selections but add no base64 bytes to a provider frame. */
internal fun reviewAttachmentLimitError(provider: String?, parts: List<ReviewAttachment>): String? {
    if (parts.size > ATTACHMENT_COUNT) return "up to 100 attachments per message"
    var images = 0L
    var media = 0L
    for (part in parts) {
        when (part.kind) {
            "image" -> {
                if (part.length > IMAGE_LIMIT) return "each native image must be 10 MiB or smaller"
                images += part.length
                media += part.length
            }
            "document" -> media += part.length
            "file" -> if (part.length > FILE_LIMIT) return "each supplied file must be 50 MiB or smaller"
        }
    }
    if (images > IMAGES_TOTAL_LIMIT) return "native images must total 80 MiB or less"
    if (provider.equals("Claude", ignoreCase = true) && media > CLAUDE_LIMIT) return "native images and PDFs exceed the 32 MiB Claude staging limit"
    return null
}

@Serializable internal data class ReviewAttachmentSource(val action: String, val index: Int, val edit: String? = null, val queue: Boolean = false)
@Serializable internal data class PickedAttachment(val id: String, val descriptor: ReviewAttachment,
    val source: ReviewAttachmentSource? = null)
@Serializable internal data class ReviewAttachmentPick(val pane: PaneRef, val note: Boolean, val types: List<String>,
    val provider: String?, val target: JsonObject, val epoch: String, val question: ReviewInteraction? = null, val onPhone: Boolean = false)
@Serializable private data class AttachmentProgress(val nextOffset: Int, val sealed: Boolean)

private val mediaTypes = setOf("image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", FILE_MEDIA_TYPE)

internal fun ConversationPage.offersDelivery(mode: String, fresh: Boolean) =
    (if (fresh && mode == "direct" && !currentRoot.isNullOrEmpty()) "queue" else mode) in modes

private fun ConversationPage.attachmentOperation(mode: String, fresh: Boolean) = when {
    mode == "queue" || fresh -> "queue"
    !currentRoot.isNullOrEmpty() -> "steer"
    else -> "send"
}

internal fun ConversationPage.attachmentTypesFor(mode: String, fresh: Boolean = false): List<String> {
    if (MANAGED_SESSION_PROTOCOL !in capabilities || !offersDelivery(mode, fresh)) return emptyList()
    return attachmentTypes[attachmentOperation(mode, fresh)].orEmpty().filter { it in mediaTypes }
}

internal fun ConversationPage.attachmentProblem(mode: String, fresh: Boolean, parts: List<ReviewAttachment>): String? {
    if (parts.isEmpty()) return null
    reviewAttachmentLimitError(conversation?.provider, parts)?.let { return it }
    val types = attachmentTypesFor(mode, fresh)
    if (parts.any { it.mediaType !in types }) return "attachments unavailable in this send mode"
    val native = parts.filter { it.kind != "file" }
    if (native.isEmpty()) return null
    val limits = attachmentLimits.firstOrNull { it.operation == attachmentOperation(mode, fresh) }
        ?: return "reopen the conversation to refresh native attachment limits"
    val limit = limits.maxEncodedFrameBytes
    if (limit != null && native.sumOf { 4 * ((it.length.toLong() + 2) / 3) } >= limit)
        return "native attachments exceed the ${limit shr 20} MiB encoded limit for this send mode"
    return null
}

private fun attachmentType(header: ByteArray): String? {
    fun starts(text: String, offset: Int = 0) = text.encodeToByteArray().let { signature ->
        header.size >= offset + signature.size && signature.indices.all { header[offset + it] == signature[it] }
    }
    val png = byteArrayOf(0x89.toByte(), 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a)
    return when {
        header.size >= png.size && png.indices.all { header[it] == png[it] } -> "image/png"
        header.size >= 3 && header[0] == 0xff.toByte() && header[1] == 0xd8.toByte() && header[2] == 0xff.toByte() -> "image/jpeg"
        header.size >= 4 && header[0] == 0.toByte() && header[1] == 0.toByte() &&
            header[2] in listOf(1.toByte(), 2.toByte()) && header[3] == 0.toByte() -> "image/x-icon"
        starts("BM") -> "image/bmp"
        starts("GIF87a") || starts("GIF89a") -> "image/gif"
        starts("RIFF") && starts("WEBPVP8", 8) -> "image/webp"
        starts("%PDF-") -> "application/pdf"
        else -> null
    }
}

internal class AttachmentSourceFailure(cause: IOException) : IOException(cause.message, cause)

private inline fun <T> fromAttachmentSource(read: () -> T): T = try {
    read()
} catch (failure: IOException) {
    throw AttachmentSourceFailure(failure)
}

/** Keep the selected bytes private with the local draft, including after the document provider closes. */
internal suspend fun readAttachment(resolver: ContentResolver, uri: Uri, path: File, id: String,
    allowed: List<String>, question: Boolean = false, fallbackName: String? = null): PickedAttachment = withContext(Dispatchers.IO) {
    try {
        val displayName = try {
            resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { cursor ->
                val column = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (column >= 0 && cursor.moveToFirst()) cursor.getString(column) else null
            }
        } catch (failure: RuntimeException) {
            if (fallbackName == null || failure is SecurityException) throw failure
            null
        }
        val name = displayName?.takeUnless { fallbackName != null && it.isBlank() } ?: fallbackName
            ?: throw ReviewCallFailure(null, "selected file has no name")
        if (name.isEmpty() || name in setOf(".", "..") || name.encodeToByteArray().size > 255 ||
            name.any { it.isISOControl() || it == '/' || it == '\\' }) throw ReviewCallFailure(null, "invalid attachment name")
        val selected = fromAttachmentSource { resolver.openInputStream(uri) } ?: throw ReviewCallFailure(null, "could not open selected file")
        selected.use { input ->
            val header = fromAttachmentSource { input.readNBytes(16) }
            val detected = attachmentType(header)
            val preferredType = when {
                question -> detected ?: FILE_MEDIA_TYPE
                detected != null && detected in allowed -> detected
                FILE_MEDIA_TYPE in allowed -> FILE_MEDIA_TYPE
                else -> throw ReviewCallFailure(null, "selected file type is unavailable")
            }
            if (header.isEmpty()) throw ReviewCallFailure(null, "selected file is empty")
            val preferredLimit = when {
                preferredType.startsWith("image/") -> IMAGE_LIMIT
                question || preferredType == FILE_MEDIA_TYPE -> FILE_LIMIT
                else -> CLAUDE_LIMIT
            }
            val limit = if (!question && FILE_MEDIA_TYPE in allowed) maxOf(preferredLimit, FILE_LIMIT) else preferredLimit
            val digest = MessageDigest.getInstance("SHA-256")
            var size = header.size
            path.parentFile!!.mkdirs()
            FileOutputStream(path).use { output ->
                output.write(header)
                digest.update(header)
                val buffer = ByteArray(CONTEXT_PAGE_BYTES)
                while (true) {
                    ensureActive()
                    val count = fromAttachmentSource { input.read(buffer) }
                    if (count < 0) break
                    size += count
                    if (size > limit) throw ReviewCallFailure(null, "selected file is too large")
                    output.write(buffer, 0, count)
                    digest.update(buffer, 0, count)
                }
                output.fd.sync()
            }
            FileChannel.open(path.parentFile!!.toPath()).use { it.force(true) }
            val mediaType = if (size <= preferredLimit) preferredType else FILE_MEDIA_TYPE
            val kind = when {
                mediaType.startsWith("image/") -> "image"
                question || mediaType == FILE_MEDIA_TYPE -> "file"
                else -> "document"
            }
            PickedAttachment(id, ReviewAttachment(kind, mediaType, name, size,
                digest.digest().joinToString("") { "%02x".format(it) }))
        }
    } catch (_: SecurityException) {
        throw ReviewCallFailure(null, "selected file could not be read")
    }
}

internal suspend fun ReviewGateway.uploadAttachment(machine: MachineHandle, action: String, target: JsonObject,
    epoch: String, index: Int, attachment: ReviewAttachment, path: File, interactionId: String? = null) = withContext(Dispatchers.IO) {
    RandomAccessFile(path, "r").use { file ->
        if (file.length() != attachment.length.toLong()) throw ReviewCallFailure(422, "attachment changed · select it again", notSent = true)
        val wire = productJson.encodeToJsonElement(attachment)
        var offset = 0
        while (offset < attachment.length) {
            ensureActive()
            val page = ByteArray(minOf(CONTEXT_PAGE_BYTES, attachment.length - offset))
            file.readFully(page)
            val result = read<AttachmentProgress>(machine, "PUT", listOf("review-input", action, "attachments", "$index"),
                buildJsonObject {
                    put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
                    put("target", target)
                    put("epoch", epoch)
                    put("attachment", wire)
                    interactionId?.let { put("interactionId", it) }
                    put("page", Base64.getEncoder().encodeToString(page))
                }, query = mapOf("offset" to "$offset"))
            val next = offset + page.size
            if (result.nextOffset !in next..attachment.length || result.sealed != (result.nextOffset == attachment.length) ||
                !result.sealed && result.nextOffset % CONTEXT_PAGE_BYTES != 0) {
                throw ReviewCallFailure(null, "attachment upload acknowledgement is invalid")
            }
            offset = result.nextOffset
            file.seek(offset.toLong())
        }
    }
}

internal suspend fun ReviewGateway.stageRecalledAttachment(machine: MachineHandle, action: String, target: JsonObject,
    epoch: String, index: Int, part: ReviewAttachment, source: ReviewAttachmentSource) {
    val result = read<AttachmentProgress>(machine, "PUT", listOf("review-input", action, "attachments", "$index"),
        buildJsonObject {
            put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
            put("target", target)
            put("epoch", epoch)
            put("attachment", productJson.encodeToJsonElement(part))
            put("source", productJson.encodeToJsonElement(source))
        })
    if (!result.sealed || result.nextOffset != part.length) throw ReviewCallFailure(null, "recalled attachment was not sealed")
}
