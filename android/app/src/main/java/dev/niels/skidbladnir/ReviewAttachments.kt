package dev.niels.skidbladnir

import android.content.ContentResolver
import android.net.Uri
import android.provider.OpenableColumns
import java.io.File
import java.io.FileOutputStream
import java.nio.channels.FileChannel
import java.io.IOException
import java.io.RandomAccessFile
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
    val window: CapturedWindow? = null, val animated: Boolean = false,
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
    val source: ReviewAttachmentSource? = null, val sourceName: String? = null, val fileOnly: Boolean = false,
    val shareWith: JsonObject? = null) {
    val displayLabel: String get() = when {
        fileOnly -> "${descriptor.name} · file only"
        sourceName != null -> "$sourceName · prepared as ${descriptor.mediaType.substringAfter('/')}"
        else -> descriptor.name
    }
}
@Serializable internal sealed interface QuestionAttachment {
    @Serializable data class Native(val handle: String, val field: String) : QuestionAttachment
    @Serializable data class Message(val id: String, val ordinal: Int) : QuestionAttachment

    fun wire() = buildJsonObject {
        when (val question = this@QuestionAttachment) {
            is Native -> {
                put("kind", "request")
                put("request", buildJsonObject { put("handle", question.handle); put("field", question.field) })
            }
            is Message -> {
                put("kind", "message_question")
                put("message_question", buildJsonObject { put("id", question.id) })
            }
        }
    }
}

@Serializable internal data class ReviewAttachmentPick(val pane: PaneRef, val note: Boolean, val types: List<String>,
    val provider: String?, val target: JsonObject, val epoch: String, val question: QuestionAttachment? = null, val onPhone: Boolean = false,
    val routes: List<AttachmentRoute> = emptyList())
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

@Serializable internal data class AttachmentRoute(val types: List<String>, val limits: ReviewAttachmentLimits,
    val provider: String? = null) {
    fun problem(parts: List<ReviewAttachment>): String? {
        reviewAttachmentLimitError(provider.takeUnless { limits.operation == "question" }, parts)?.let { return it }
        if (limits.operation != "question" && provider.equals("Codex", ignoreCase = true) && parts.any { it.animated })
            return "codex flattens animated images · reattach the original as a file"
        if (parts.size > limits.maxCount) return "this route accepts up to ${limits.maxCount} attachments"
        if (parts.any { it.mediaType !in types }) return "attachment type unavailable on this route"
        val images = parts.filter { it.kind == "image" }
        if (images.any { it.length > (limits.maxImageBytes ?: 0) } ||
            images.sumOf { it.length.toLong() } > (limits.maxTotalImageBytes ?: 0)) return "images exceed this route's byte limit"
        if (parts.any { it.kind == "file" && it.length > (limits.maxFileBytes ?: 0) }) return "file exceeds this route's byte limit"
        val frame = limits.maxEncodedFrameBytes
        if (frame != null && parts.any { it.kind != "file" } && parts.filter { it.kind != "file" }.sumOf { 4 * ((it.length.toLong() + 2) / 3) } >= frame)
            return "native attachments exceed the encoded limit for this send mode"
        return null
    }
}

internal fun ConversationPage.attachmentRoute(mode: String, fresh: Boolean = false): AttachmentRoute? {
    val types = attachmentTypesFor(mode, fresh)
    val limits = attachmentLimits.firstOrNull { it.operation == attachmentOperation(mode, fresh) } ?: return null
    return AttachmentRoute(types, limits, conversation?.provider).takeIf { types.isNotEmpty() }
}

internal fun ConversationPage.attachmentProblem(mode: String, fresh: Boolean, parts: List<ReviewAttachment>): String? {
    if (parts.isEmpty()) return null
    val route = attachmentRoute(mode, fresh) ?: return "reopen the conversation to refresh attachment offers"
    return route.problem(parts)
}

// No live writer exists on the create form. Recheck these provisional first-send limits on import.
internal fun initialAttachmentRoute(provider: AgentProvider): AttachmentRoute {
    val claude = provider == AgentProvider.Claude
    return AttachmentRoute(mediaTypes.filter { it != "application/pdf" || claude },
        ReviewAttachmentLimits("send", ATTACHMENT_COUNT, IMAGE_LIMIT, IMAGES_TOTAL_LIMIT, FILE_LIMIT,
            if (claude) 16 shl 20 else null), provider.name)
}
internal val questionAttachmentRoute = AttachmentRoute(mediaTypes.filter { it != "application/pdf" },
    ReviewAttachmentLimits("question", QUESTION_FILE_COUNT, IMAGE_LIMIT, QUESTION_IMAGES_TOTAL, FILE_LIMIT))

internal fun pickerTypes(types: List<String>): Array<String> = when {
    FILE_MEDIA_TYPE in types -> arrayOf("*/*")
    types.any { it.startsWith("image/") } -> (types + "image/*").distinct().toTypedArray()
    else -> types.toTypedArray()
}

internal class AttachmentSourceFailure(cause: IOException) : IOException(cause.message, cause)

private inline fun <T> fromAttachmentSource(read: () -> T): T = try {
    read()
} catch (failure: IOException) {
    throw AttachmentSourceFailure(failure)
}

/** Keep the selected bytes private with the local draft, including after the document provider closes. */
internal suspend fun snapshotAttachment(resolver: ContentResolver, uri: Uri, path: File,
    fallbackName: String? = null): String = withContext(Dispatchers.IO) {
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
            path.parentFile!!.mkdirs()
            FileOutputStream(path).use { output ->
                val buffer = ByteArray(CONTEXT_PAGE_BYTES)
                var size = 0
                while (true) {
                    ensureActive()
                    val count = fromAttachmentSource { input.read(buffer) }
                    if (count < 0) break
                    size += count
                    if (size > FILE_LIMIT) throw ReviewCallFailure(null, "selected file exceeds 50 MiB")
                    output.write(buffer, 0, count)
                }
                if (size == 0) throw ReviewCallFailure(null, "selected file is empty")
                output.fd.sync()
            }
        }
        name
    } catch (_: SecurityException) {
        throw ReviewCallFailure(null, "selected file could not be read")
    }
}

/** Publish an ordered batch only after every selection has a complete private copy. */
internal suspend fun readAttachments(resolver: ContentResolver, uris: List<Uri>, directory: File,
    routes: List<AttachmentRoute>, prior: List<ReviewAttachment>, question: Boolean = false): List<PickedAttachment> {
    if (routes.none { prior.size.toLong() + uris.size <= it.limits.maxCount })
        throw ReviewCallFailure(null, "too many attachments for this route")
    val added = mutableListOf<PickedAttachment>()
    val paths = mutableListOf<File>()
    var complete = false
    try {
        for (uri in uris) {
            val id = reviewId()
            val path = File(directory, id)
            paths += path
            directory.mkdirs()
            val raw = File.createTempFile("selected-", ".tmp", directory)
            try {
                val name = snapshotAttachment(resolver, uri, raw)
                added += withContext(Dispatchers.IO) {
                    prepareAttachment(raw, path, id, name, routes, prior + added.map { it.descriptor }, question,
                        try { resolver.getType(uri) } catch (_: SecurityException) { null })
                }
            } finally { raw.delete() }
        }
        if (added.isNotEmpty()) FileChannel.open(directory.toPath()).use { it.force(true) }
        complete = true
        return added
    } finally {
        if (!complete) paths.forEach { it.delete() }
    }
}

internal suspend fun ReviewGateway.uploadAttachment(machine: MachineHandle, action: String, target: JsonObject,
    epoch: String, index: Int, attachment: ReviewAttachment, path: File, question: QuestionAttachment? = null) = withContext(Dispatchers.IO) {
    if (question == null && target.objectAt("foreground")?.word("provider").equals("Codex", ignoreCase = true))
        requireCodexStill(path, attachment)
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
                    question?.let { put("question", it.wire()) }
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
