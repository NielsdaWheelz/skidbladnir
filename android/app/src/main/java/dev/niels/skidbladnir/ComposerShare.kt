package dev.niels.skidbladnir

import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Process
import java.io.File
import java.io.IOException
import java.nio.channels.FileChannel
import java.nio.file.Files
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString

@Serializable internal data class SharedSource(val id: String, val name: String, val mime: String)

@Serializable internal data class ComposerShare(
    val id: String,
    val text: String,
    val attachments: List<PickedAttachment>,
    val warnings: List<String>,
    val forge: ComposerShareForge? = null,
    val receivedAt: Long = 0,
    val sources: List<SharedSource> = emptyList(),
) {
    val fileLabels get() = attachments.map { it.displayLabel } + sources.map { it.name }
}

internal class ComposerShares(context: Context) {
    private val app = context.applicationContext
    private val root = File(app.noBackupFilesDir, "composer-shares")

    private companion object {
        val ingestion = Mutex()
        val records = Any()
        var initialized: File? = null
    }

    // A process may have stopped while receiving files or retiring an inbox directory.
    private fun openInbox(): Unit = synchronized(records) {
        if (initialized != root) {
            Files.createDirectories(root.toPath())
            FileChannel.open(root.parentFile!!.toPath()).use { it.force(true) }
            for (dir in root.listFiles() ?: throw IOException("could not list shared drafts")) {
                if (dir.name.startsWith(".")) discard(dir)
            }
            initialized = root
        }
    }

    private fun directory(id: String): File {
        require(UUID.fromString(id).toString() == id)
        return File(root, id)
    }

    private fun record(dir: File) = PrivateFile(File(dir, "share.json"))

    private fun read(dir: File) = record(dir).read()?.let { productJson.decodeFromString<ComposerShare>(it.decodeToString()) }

    private fun write(dir: File, share: ComposerShare) = record(dir).write(productJson.encodeToString(share).encodeToByteArray())

    private fun discard(dir: File) {
        if (dir.exists() && !dir.deleteRecursively()) throw IOException("could not remove shared files")
    }

    fun pending(): List<ComposerShare> = synchronized(records) {
        openInbox()
        val dirs = root.listFiles() ?: throw IOException("could not list shared drafts")
        dirs.filter { !it.name.startsWith(".") }.map {
            read(it) ?: throw IOException("missing shared draft")
        }.sortedWith(compareByDescending<ComposerShare> { it.receivedAt }.thenBy { it.id })
    }

    fun file(share: ComposerShare, part: PickedAttachment): File {
        require(part in share.attachments)
        return File(directory(share.id), part.id)
    }

    fun file(share: ComposerShare, source: SharedSource): File {
        require(source in share.sources)
        return File(directory(share.id), source.id)
    }

    suspend fun pickInitial(uris: List<Uri>, provider: AgentProvider): ComposerShare {
        val id = reviewId()
        return create(id) { stage ->
            val parts = readAttachments(app.contentResolver, uris, stage, listOf(initialAttachmentRoute(provider)), emptyList())
            ComposerShare(id, "", parts, emptyList(), receivedAt = System.currentTimeMillis())
        }
    }

    // An external sender cannot select an account or destination for its bytes.
    suspend fun receive(intent: Intent, id: String): ComposerShare {
        require(intent.action == Intent.ACTION_SEND || intent.action == Intent.ACTION_SEND_MULTIPLE)
        return create(id) { stage -> copyPayload(intent, id, stage) }
    }

    private suspend fun create(id: String, payload: suspend (File) -> ComposerShare): ComposerShare = withContext(Dispatchers.IO) {
        ingestion.withLock {
            openInbox()
            val destination = directory(id)
            synchronized(records) { read(destination) }?.let { return@withLock it }
            val stage = File(root, ".receiving-$id")
            discard(stage)
            try {
                val share = payload(stage)
                write(stage, share)
                synchronized(records) {
                    Files.move(stage.toPath(), destination.toPath(), ATOMIC_MOVE)
                    FileChannel.open(root.toPath()).use { it.force(true) }
                }
                share
            } finally {
                discard(stage)
            }
        }
    }

    fun removeAttachment(share: ComposerShare, part: PickedAttachment) = synchronized(records) {
        val dir = directory(share.id)
        if (read(dir) != share || share.forge != null || part !in share.attachments)
            throw ReviewCallFailure(null, "Shared draft changed")
        write(dir, share.copy(attachments = share.attachments - part))
        file(share, part).delete()
    }

    fun pinForge(share: ComposerShare, launch: ComposerShareForge): Boolean = synchronized(records) {
        val dir = directory(share.id)
        val current = read(dir) ?: return@synchronized false
        if (current.forge != null) return@synchronized current.forge == launch
        write(dir, current.copy(forge = launch))
        true
    }

    fun releaseForge(shareId: String, launchId: String): Boolean = synchronized(records) {
        val dir = directory(shareId)
        val current = read(dir) ?: return@synchronized false
        if (current.forge?.launchId != launchId) return@synchronized false
        write(dir, current.copy(forge = null))
        true
    }

    // Called after observing the historical receipt and its exact live page.
    fun scopeForge(share: ComposerShare, operation: LifecycleOperationKey): ComposerShare = synchronized(records) {
        val dir = directory(share.id)
        val pin = share.forge
        if (pin == null || pin.observationKey() != operation || read(dir) != share)
            throw ReviewCallFailure(null, "Shared draft changed · check launch again")
        val scoped = share.copy(forge = pin.copy(launchId = operation.toString()))
        write(dir, scoped)
        scoped
    }

    fun remove(share: ComposerShare): Unit = synchronized(records) {
        val dir = directory(share.id)
        val trash = File(root, ".removed-${share.id}")
        val current = read(dir)
        if (current != null) {
            if (current.forge != share.forge) throw ReviewCallFailure(null, "shared draft destination changed")
            Files.move(dir.toPath(), trash.toPath(), ATOMIC_MOVE)
        }
        if (trash.exists()) {
            FileChannel.open(root.toPath()).use { it.force(true) }
            discard(trash)
        }
    }

    private suspend fun copyPayload(intent: Intent, id: String, stage: File): ComposerShare {
        val text = linkedSetOf<String>()
        val streams = linkedSetOf<Uri>()
        val grantUris = mutableSetOf<Uri>()
        val warnings = linkedSetOf<String>()

        fun addText(value: CharSequence?) {
            value?.toString()?.trim()?.takeIf { it.isNotEmpty() }?.let(text::add)
        }
        fun addUri(uri: Uri?) {
            when (uri?.scheme) {
                null -> if (uri != null) warnings.add("a shared item did not have a content uri")
                "http", "https" -> addText(uri.toString())
                ContentResolver.SCHEME_CONTENT -> streams.add(uri)
                else -> warnings.add("a shared item did not have a readable content uri")
            }
        }

        fun readIntentPart(read: () -> Unit) {
            try {
                read()
            } catch (_: RuntimeException) {
                warnings.add("a shared item could not be decoded")
            }
        }

        readIntentPart {
            @Suppress("DEPRECATION")
            when (val extra = intent.extras?.get(Intent.EXTRA_TEXT)) {
                is CharSequence -> addText(extra)
                is List<*> -> extra.forEach { if (it is CharSequence) addText(it) else warnings.add("invalid shared text") }
                null -> Unit
                else -> warnings.add("invalid shared text")
            }
        }
        readIntentPart {
            if (intent.hasExtra(Intent.EXTRA_STREAM)) {
                val items = if (intent.action == Intent.ACTION_SEND_MULTIPLE)
                    intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM, Uri::class.java)
                else intent.getParcelableExtra(Intent.EXTRA_STREAM, Uri::class.java)?.let(::listOf)
                if (items == null) warnings.add("invalid shared stream") else items.forEach(::addUri)
            }
        }
        fun addGrantUri(uri: Uri?) {
            if (uri != null) grantUris.add(uri)
            addUri(uri)
        }
        readIntentPart {
            addGrantUri(intent.data)
            intent.clipData?.let { clip ->
                for (i in 0 until clip.itemCount) {
                    val item = clip.getItemAt(i)
                    addText(item.text)
                    addGrantUri(item.uri)
                }
            }
        }

        val message = buildString {
            for (item in text) {
                val separator = if (isEmpty()) "" else "\n\n"
                if (length + separator.length + item.length > PROMPT_CHARS) {
                    warnings.add("some shared text exceeds the message limit")
                } else {
                    append(separator).append(item)
                }
            }
        }
        val files = mutableListOf<SharedSource>()
        for ((index, uri) in streams.withIndex()) {
            if (files.size >= ATTACHMENT_COUNT) {
                warnings.add("only the first $ATTACHMENT_COUNT supported files were attached")
                break
            }
            val partId = reviewId()
            val path = File(stage, partId)
            val part = try {
                if (uri !in grantUris || !hasGrant(intent, uri)) throw ReviewCallFailure(null, "no shareable read grant")
                val mime = (app.contentResolver.getType(uri) ?: intent.type).orEmpty().lowercase()
                val family = mime.substringBefore('/').takeIf { it in listOf("image", "audio", "video") } ?: "file"
                val extension = mime.substringAfter('/', "").takeIf { it.matches(Regex("[a-z0-9.+-]{1,32}")) } ?: "bin"
                val fallback = uri.lastPathSegment?.substringAfterLast('/')?.takeIf { it.isNotBlank() }
                    ?: "shared-$family-${index + 1}.$extension"
                SharedSource(partId, snapshotAttachment(app.contentResolver, uri, path, fallback), mime)
            } catch (failure: ReviewCallFailure) {
                warnings.add("item ${index + 1}: ${failure.message}")
                null
            } catch (_: AttachmentSourceFailure) {
                warnings.add("item ${index + 1}: could not read shared file")
                null
            } catch (_: SecurityException) {
                warnings.add("item ${index + 1}: shared file is unavailable")
                null
            } catch (failure: RuntimeException) {
                if (failure is CancellationException) throw failure
                warnings.add("item ${index + 1}: invalid shared file")
                null
            }
            if (part == null) discard(path) else files.add(part)
        }
        if (message.isEmpty() && files.isEmpty()) {
            throw ReviewCallFailure(null, warnings.firstOrNull() ?: "nothing usable was shared")
        }
        return ComposerShare(id, message, emptyList(), warnings.toList(), receivedAt = System.currentTimeMillis(), sources = files)
    }

    private fun hasGrant(intent: Intent, uri: Uri): Boolean {
        val flag = Intent.FLAG_GRANT_READ_URI_PERMISSION
        if ((intent.flags and flag) == 0) return false
        val authority = uri.authority?.substringAfterLast('@') ?: return false
        // A URI grant does not make our own private provider a legitimate external source.
        val provider = app.packageManager.resolveContentProvider(authority, 0)
        if (provider?.applicationInfo?.uid == Process.myUid()) return false
        return app.checkUriPermission(uri, Process.myPid(), Process.myUid(), flag) == PackageManager.PERMISSION_GRANTED
    }
}
