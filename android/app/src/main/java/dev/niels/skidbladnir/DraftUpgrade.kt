package dev.niels.skidbladnir

import java.io.File
import java.io.IOException
import java.io.OutputStream
import java.nio.channels.FileChannel
import java.nio.file.Files
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.security.DigestInputStream
import java.security.MessageDigest
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement

internal fun draftFile(directory: File, pane: PaneRef) =
    if (pane.lifetime.conversationId != null) File(directory, "conversation-${pane.lifetime.reviewHandle}.json")
    else File(directory, "passages-${pane.lifetime.reviewHandle}-${reviewDigest(pane.paneId)}.json")

internal fun draftAttachmentsDirectory(journal: File) =
    File(journal.parentFile, "${journal.nameWithoutExtension}-attachments")

internal data class DraftRecovery(val drafts: List<RecoveredDraft>, val incomplete: Boolean, val savedComposers: List<PaneRef> = emptyList())
internal data class RecoveredDraft(val file: File, val journal: DraftJournal?) {
    val name get() = file.nameWithoutExtension.removePrefix("passages-")
}

@Serializable
internal data class ManagedPredecessor(val state: String, val session: SessionLifetime, val paneId: String,
    val conversationId: String, val provider: String, val account: String)

internal fun DraftRecovery.mappedDraft(proof: ManagedPredecessor, page: ConversationPage): RecoveredDraft? {
    val live = page.conversation ?: return null
    val destination = page.session
    val archived = PaneRef(proof.session, proof.paneId)
    if (proof.state != "mapped" || proof.session.conversationId != null || proof.session.machine != destination.machine ||
        proof.conversationId != destination.conversationId || proof.conversationId != live.thread ||
        proof.provider != live.provider || proof.account != live.account) return null
    return drafts.singleOrNull { source ->
        val draft = source.journal ?: return@singleOrNull false
        val actor = draft.target ?: return@singleOrNull false
        archived.matches(actor) && source.file.name == draftFile(source.file.parentFile!!, archived).name &&
            actor.word("thread") == live.thread && actor.word("account") == live.account &&
            actor.objectAt("foreground")?.word("provider") == live.provider &&
            actor.word("profile") == page.target?.word("profile") &&
            draft.base?.id != null && draft.base.id == page.editor?.id &&
            draft.mainSend == null && draft.noteSend == null && draft.edit == null && draft.outbox.isEmpty() &&
            draft.work == null && draft.messageAnswers.isEmpty() && draft.queuedAttachments.isEmpty() && draft.messageForms.isEmpty() &&
            draft.fork == null && draft.child == null && draft.sideChat == null && draft.providerSwitch == null &&
            !requiresReferenceDrain(source.file.readText())
    }
}

private val lifetimeJournal = Regex("""passages-t-[0-9a-f]{16}\.json""")
private val paneJournal = Regex("""passages-t-[0-9a-f]{16}-[0-9a-f]{64}\.json""")
private val conversationJournal = Regex("""conversation-t-[0-9a-f]{16}\.json""")
private val paneId = Regex("""%[0-9]+""")

/** Before opening any composer, publish the pane layout and set its private completion marker. */
internal fun prepareDraftLayout(directory: File): DraftRecovery {
    val savedComposers = mutableListOf<PaneRef>()
    val archive = directory.resolve("draft-recovery")
    val marker = PrivateFile(directory.resolve("passages-pane-layout"))
    val incomplete = try {
        if (marker.read() == null) {
            val files = directory.listFiles() ?: throw IOException("could not list private drafts")
            for (source in files.filter { lifetimeJournal.matches(it.name) && it.isFile }) {
                val journal = source.readDraft()
                val target = journal?.let { draft ->
                    draft.recordedPane()?.takeIf { source.name == "passages-${it.lifetime.reviewHandle}.json" }?.let { draftFile(directory, it) }
                        ?.takeIf { draft.canPublish(source, it) }
                }
                val from = draftAttachmentsDirectory(source)
                if (target != null && journal?.canOpenOnRecordedPane() == true) {
                    moveDraft(source, target, from)
                } else {
                    Files.createDirectories(archive.toPath())
                    // An interrupted upgrade may already have moved this journal's exact bytes.
                    val assets = if (from.exists() || target == null) from else draftAttachmentsDirectory(target)
                    moveDraft(source, archive.resolve(source.name), assets)
                }
            }
            marker.write(byteArrayOf(1))
        }
        val files = directory.listFiles() ?: throw IOException("could not list private drafts")
        for (source in files.filter { paneJournal.matches(it.name) && it.isFile }) {
            // These files address retired tmux writers. Preserve exact bytes and attachments for explicit recovery.
            Files.createDirectories(archive.toPath())
            moveDraft(source, archive.resolve(source.name), draftAttachmentsDirectory(source))
        }
        for (source in files.filter { conversationJournal.matches(it.name) && it.isFile }) {
            val text = source.readText()
            if (!requiresReferenceDrain(text)) {
                if ("\"queueContext\"" in text) {
                    val draft = try { productJson.decodeFromString<DraftJournal>(text) } catch (_: IllegalArgumentException) { continue }
                    if (draft.queueContext != null) draft.recordedPane()?.takeIf { draftFile(directory, it) == source }?.let(savedComposers::add)
                }
                continue
            }
            Files.createDirectories(archive.toPath())
            val archived = archive.resolve(source.name)
            val assets = draftAttachmentsDirectory(source)
            moveDraft(source, archived, assets)
        }
        false
    } catch (_: IOException) { true }
    var unreadable = false
    val retained = archive.listFiles().orEmpty().filter { it.isFile && (lifetimeJournal.matches(it.name) || paneJournal.matches(it.name) || conversationJournal.matches(it.name)) }
        .sortedBy { it.name }.map { file ->
            val journal = try { file.readDraft() } catch (_: IOException) { unreadable = true; null }
            RecoveredDraft(file, journal)
        }
    return DraftRecovery(retained, incomplete || unreadable, savedComposers)
}

// Keep obsolete journals as original bytes. Pending effects must be checked
// under their original action ids and never reconstituted by this client.
internal fun requiresReferenceDrain(text: String): Boolean {
    val raw = try { productJson.parseToJsonElement(text) as? JsonObject } catch (_: IllegalArgumentException) { null }
    if (raw == null) return false
    fun JsonObject?.hasSelection(key: String) = when (val value = this?.get(key)) {
        null, JsonNull -> false
        is JsonArray -> value.isNotEmpty()
        else -> true
    }
    return raw.hasSelection("mainTaskReferences") || raw.hasSelection("noteTaskReferences") ||
        raw.objectAt("base")?.objectAt("recalledInput").hasSelection("taskReferences") ||
        listOf("mainSend", "noteSend").any { raw.objectAt(it)?.objectAt("request").hasSelection("taskReferences") } ||
        (raw["queuedAttachments"] as? JsonArray).orEmpty().any { (it as? JsonObject).hasSelection("taskReferences") }
}

private fun File.readDraft() = try {
    productJson.decodeFromString<DraftJournal>(readBytes().decodeToString(throwOnInvalidSequence = true))
} catch (_: IllegalArgumentException) { null }
catch (_: java.nio.charset.CharacterCodingException) { null }

private fun DraftJournal.recordedPane(): PaneRef? {
    val actor = queueContext?.target ?: target ?: return null
    val session = actor.objectAt("session") ?: return null
    val lifetime = try { productJson.decodeFromJsonElement<SessionLifetime>(session) }
        catch (_: IllegalArgumentException) { return null }
    if (lifetime.conversationId != null) return PaneRef(lifetime, "").takeIf { it.matches(actor) }
    val pane = actor.word("paneId")?.takeIf(paneId::matches) ?: return null

    return PaneRef(lifetime, pane)
}

private fun DraftJournal.canOpenOnRecordedPane(): Boolean {
    val actor = target ?: return false
    // Editor retries and confirmed child opens can write. A fork has no recorded source pane.
    // Hold those requests and old queue reservations without a typed receipt for manual disposition.
    return edit == null && child?.confirmed != true && fork == null &&
        listOfNotNull(mainSend, noteSend).none {
            it.request.objectAt("target") != actor ||
                it.request.word("mode") == "queue" && it.request.word("sessionProtocol") != MANAGED_SESSION_PROTOCOL
        } && queuedAttachments.all { it.target.sameComposerAs(actor) } &&
        work?.target?.sameComposerAs(actor) != false && messageAnswers.values.all { it.belongsTo(actor) }
}

internal val DraftJournal.savedAttachments: List<PickedAttachment>
    get() = (mainAttachments + noteAttachments + queuedAttachments.flatMap { it.files } +
        outbox.flatMap { it.files } + messageForms.values.flatMap { it.allFiles }).distinctBy { it.id }

private fun DraftJournal.canPublish(source: File, target: File): Boolean {
    if (target.exists()) return false
    val from = draftAttachmentsDirectory(source)
    val to = draftAttachmentsDirectory(target)
    if (from.exists() && to.exists()) return false
    val local = savedAttachments.filter { it.source == null }
    if (to.exists() && local.isEmpty()) return false
    return local.all { attachment ->
        val file = (if (to.exists()) to else from).resolve(attachment.id)
        if (!file.isFile || file.length() != attachment.descriptor.length.toLong()) return@all false
        if (!to.exists()) return@all true
        // A previous startup may have stopped after the attachment rename, before publishing its journal.
        file.draftAttachmentDigest() == attachment.descriptor.sha256
    }
}

internal fun File.draftAttachmentDigest(): String {
    val digest = MessageDigest.getInstance("SHA-256")
    DigestInputStream(inputStream(), digest).use { it.transferTo(OutputStream.nullOutputStream()) }
    return digest.digest().joinToString("") { "%02x".format(it) }
}

private fun moveDraft(source: File, target: File, sourceDir: File) {
    val targetDir = draftAttachmentsDirectory(target)
    if (target.exists() || sourceDir.exists() && targetDir.exists()) throw IOException("draft destination already exists")
    // Contents precede the journal. If interrupted between renames, the next startup can see the files there.
    FileChannel.open(source.parentFile!!.toPath()).use { parent ->
        parent.force(true)
        FileChannel.open(target.parentFile!!.toPath()).use { destination ->
            if (sourceDir.exists()) {
                Files.move(sourceDir.toPath(), targetDir.toPath(), ATOMIC_MOVE)
                destination.force(true)
                parent.force(true)
            }
            Files.move(source.toPath(), target.toPath(), ATOMIC_MOVE)
            destination.force(true)
            parent.force(true)
        }
    }
}
