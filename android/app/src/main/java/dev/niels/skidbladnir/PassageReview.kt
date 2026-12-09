package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull

private const val CHANGED_PANE_NOTICE = "The requested conversation is no longer at this pane"

/**
 * The displayed text of one conversation window. Offsets are utf-16 in [text]; each block's bytes are
 * the utf-8 of its unwrapped item from [ReviewBlock.startByte]. Conversion happens only here, at the layout edge.
 */
internal class Reading(val blocks: List<ReviewBlock>) {
    data class Window(val block: ReviewBlock, val start: Int) {
        val end get() = start + block.visibleText.length
    }
    val windows = mutableListOf<Window>()
    private val annotations = mutableListOf<IntRange>()
    val text = buildString {
        var previous: ReviewBlock? = null
        for (block in blocks) {
            val continued = previous?.let { block.continues(it) } == true
            if (previous != null && !continued) append("\n\n")
            if (!continued) {
                val start = length
                if (block.unplaced) append("unplaced · order unknown\n")
                if (block.role == ReviewRole.Step) {
                    block.step?.verb?.takeIf(String::isNotBlank)?.let { append(it).append('\n') }
                }
                if (start < length) annotations += start until length
            }
            windows += Window(block, length)
            append(block.visibleText)
            val question = block.messageQuestion
            if (question?.isMessageQuestion == true && !block.moreInItem) {
                val start = length
                append('\n').append(when (question.status) {
                    null -> "Optional question · pending"
                    "claimed" -> "Answer claimed · awaiting delivery"
                    else -> messageQuestionOutcome(question.status, !question.answerRoot.isNullOrBlank()) ?: "Answer outcome unknown"
                })
                if (question.status == "refused") question.answerUnavailableReason?.takeIf { it.isNotBlank() }?.let { append(" · ").append(it) }
                for ((index, field) in question.fields.withIndex()) {
                    val answer = question.answers.firstOrNull { it.ordinal == field.ordinal } ?: continue
                    append("\n").append(index + 1).append(". ")
                    append((answer.values + answer.attachments.map { it.name }).joinToString(" · "))
                }
                annotations += start until length
            }
            previous = block
        }
    }

    private fun ReviewBlock.continues(previous: ReviewBlock): Boolean {
        if (startByte <= 0 || startByte != previous.startByte + previous.visibleText.encodeToByteArray().size) return false
        if (source.word("kind") == "pane-output") {
            return source == previous.source && id == previous.id && workId == previous.workId
        }
        return listOf("kind", "provider", "account", "thread", "nativeThread", "projection", "turn", "item", "itemKind")
            .all { source[it] == previous.source[it] }
    }

    // A tap anywhere in a split item sees the links from its visible fragments.
    fun fileOffers(selected: ReviewBlock): ReviewBlock? {
        val at = blocks.indexOfFirst { it === selected }
        if (at < 0) return null
        var first = at
        var last = at
        while (first > 0 && blocks[first].continues(blocks[first-1]) && blocks[first].source["originThread"] == blocks[first-1].source["originThread"]) first--
        while (last < blocks.lastIndex && blocks[last+1].continues(blocks[last]) && blocks[last+1].source["originThread"] == blocks[last].source["originThread"]) last++
        val fragments = blocks.subList(first, last + 1)
        val detail = fragments.mapNotNull { it.detail }.distinct().singleOrNull() ?: return null
        val links = fragments.flatMap { it.linkedFiles }.distinctBy { it.index }
        val notice = fragments.firstOrNull { it.linkedFileNotice.isNotEmpty() }?.linkedFileNotice.orEmpty()
        if (links.isEmpty() && notice.isEmpty()) return null
        return selected.copy(detail = detail, linkedFiles = links, linkedFileNotice = notice)
    }

    fun detail(start: Int, end: Int): ReviewItemDetail? = windows.singleOrNull {
        start >= it.start && start < it.end && end <= it.end
    }?.block?.detail

    /** The anchors a utf-16 selection covers, snapped outward to grapheme boundaries; null if any part is unfinished. */
    fun anchors(start: Int, end: Int): List<ReviewAnchor>? {
        // Dispositions and answers are UI annotations. Their characters have no native source offsets.
        if (annotations.any { minOf(start, end) <= it.last && maxOf(start, end) > it.first }) return null
        return windows.mapNotNull { w ->
            val words = w.block.visibleText
            val from = (minOf(start, end) - w.start).coerceIn(0, words.length)
            val to = (maxOf(start, end) - w.start).coerceIn(0, words.length)
            if (from == to) return@mapNotNull null
            if (!w.block.sealed || w.block.source.word("kind") != "item" || (w.block.source.word("displayOnly") == "true" || w.block.source.word("exportOnly") == "true")) return null
            val first = snapToGrapheme(words, from, forward = false)
            val last = snapToGrapheme(words, to, forward = true)
            val excerpt = words.substring(first, last)
            val startByte = w.block.startByte + words.substring(0, first).encodeToByteArray().size
            ReviewAnchor(w.block.source, startByte, startByte + excerpt.encodeToByteArray().size, text = excerpt)
        }
    }

    /**
     * Sent messages' citation numbers `[n]` at the host's exact marker offsets, each mapped to its bound
     * citation. A marker is a utf-8 offset into the item's payload; one whose label is absent here stays plain.
     */
    fun markers(bindings: Map<ReviewBindingItem, ReviewBinding>): List<Pair<IntRange, ReviewCitation>> = windows.flatMap { w ->
        val binding = bindings[w.block.item() ?: return@flatMap emptyList()] ?: return@flatMap emptyList()
        if (binding.markers.size != binding.citations.size) return@flatMap emptyList()
        val bytes = w.block.visibleText.encodeToByteArray()
        binding.markers.zip(binding.citations).mapIndexedNotNull { index, (marker, citation) ->
            val label = "[${index + 1}]".encodeToByteArray()
            val from = marker - w.block.startByte
            if (from < 0 || from + label.size > bytes.size || !bytes.copyOfRange(from, from + label.size).contentEquals(label)) return@mapIndexedNotNull null
            val at = w.start + bytes.decodeToString(0, from).length
            (at until at + label.size) to citation
        }
    }

    /** The utf-16 ranges of exactly these parts, or null when any part is absent from this window. */
    fun locate(parts: List<ReviewAnchor>): List<IntRange>? = parts.map { part ->
        windows.firstNotNullOfOrNull { w ->
            val bytes = w.block.visibleText.encodeToByteArray()
            val from = part.startByte - w.block.startByte
            val to = part.endByte - w.block.startByte
            if (w.block.source != part.source || from < 0 || to > bytes.size) null
            else w.start + bytes.decodeToString(0, from).length until w.start + bytes.decodeToString(0, to).length
        } ?: return null
    }.takeIf { it.isNotEmpty() }
}

internal fun ReviewBlock.item(): ReviewBindingItem? {
    val turn = source.word("turn") ?: return null
    val item = source.word("item") ?: return null
    return ReviewBindingItem(turn, item).takeIf { sealed && source.word("kind") == "item" && role == ReviewRole.Prompt }
}

/** Where a jump came from: the window, follow setting and whatever caller state the screen hands in. */
internal data class Reveal(val window: ConversationPage?, val follow: Boolean, val caller: Any?)

/**
 * One viewer's reading of one managed conversation, with its local shelf of sealed citations.
 * The controller keeps one per session lifetime until the process ends, so the shelf survives child visits.
 */
internal class ConversationReader(private val api: ReviewGateway, val pane: PaneRef, private val visitStore: String? = null) {
    data class ItemDetail(val conversation: ReviewConversation, val epoch: String, val block: ReviewBlock, val publication: ReviewFigure?)
    private var expanded by mutableStateOf<ItemDetail?>(null)
    val itemDetail get() = expanded?.takeIf { latest?.conversation == it.conversation && latest?.epoch == it.epoch }

    // History windows and publications from earlier turns open on demand.
    val livePublication: ItemDetail? get() {
        val page = window ?: return null
        if (page !== latest || page.workId != null) return null
        val turn = page.blocks.lastOrNull()?.source?.word("turn") ?: return null
        val block = page.blocks.lastOrNull { it.source.word("turn") == turn && it.detail != null && it.singlePublication != null } ?: return null
        return ItemDetail(page.conversation ?: return null, page.epoch ?: return null, block, block.singlePublication)
    }

    private val pollLock = Mutex()
    private var lifecycleTarget: LifecycleLiveTarget? = null

    fun bindLifecycleTarget(target: LifecycleLiveTarget?) {
        if (target != lifecycleTarget) {
            lifecycleTarget = target
            refreshWindow = true
            workCurrent = false
        }
    }
    private var refreshWindow = false
    var notificationPrompt by mutableStateOf<ReviewInteraction?>(null)
    var messageQuestionOpen = false
    var workCurrent by mutableStateOf(false)
        private set
    var latest by mutableStateOf<ConversationPage?>(null)
        private set
    private var displayedWindow by mutableStateOf<ConversationPage?>(null)
    var window: ConversationPage?
        get() = displayedWindow
        private set(page) {
            if (displayedWindow?.conversation != page?.conversation || displayedWindow?.epoch != page?.epoch) bindings = emptyMap()
            displayedWindow = page
        }
    var follow by mutableStateOf(true)
        private set
    var highlight by mutableStateOf<List<ReviewAnchor>?>(null)
        private set
    var reveal by mutableStateOf<Reveal?>(null)
        private set
    var shelf by mutableStateOf(emptyList<ReviewCitation>())
        private set
    var row by mutableStateOf<Int?>(null)
    var notice by mutableStateOf<String?>(null)
    var bindings by mutableStateOf(emptyMap<ReviewBindingItem, ReviewBinding>())
        private set
    var scrollPosition = 0
    var composer = Composer.Main
    var visibilityOpen = false
    var composerFocused = false
    var restoreTranscriptFocus = false
    val reading get() = Reading(window?.blocks.orEmpty())

    private fun request(scope: ReviewConversation? = latest?.conversation, workId: String? = null, epoch: String? = null,
        build: kotlinx.serialization.json.JsonObjectBuilder.() -> Unit) = buildJsonObject {
        put("target", pane.wire()); put("kind", "conversation")
        scope?.let { put("conversation", productJson.encodeToJsonElement(it)) }
        workId?.let { put("workId", it) }
        epoch?.let { put("epoch", it) }
        build()
    }

    private suspend fun read(body: JsonObject): ConversationPage = try {
        val target = lifecycleTarget
        check(visitStore == null || target != null)
        val page = if (target == null) api.read<ConversationPage>(pane.lifetime.machine, "POST", listOf("review-pages"), body)
            else api.readLifecyclePage(target, body, visitStore)
        if (lifecycleTarget != target || target?.binding is LifecycleBinding.Managed &&
            (page.epoch != target.binding.epoch || page.session != pane.lifetime ||
                page.conversation?.thread != target.binding.conversation || page.conversation.account != target.binding.account)
        ) {
            throw ReviewCallFailure(409, "conversation identity changed", "ReviewWindowExpired")
        }
        val work = body.word("workId")
        val epoch = body.word("epoch")
        val wanted = body.objectAt("conversation")
        val inspection = page.workInspection
        if (page.workId != work || inspection != null && (work == null || body.word("latest") != "true" ||
            !inspection.matches(work) || page.blocks.isNotEmpty() || page.citation != null ||
            page.olderCursor != null || page.newerCursor != null) || work != null && (page.session != pane.lifetime ||
            page.conversation == null || !page.conversation.provider.equals(wanted?.word("provider"), ignoreCase = true) ||
            page.conversation.account != wanted?.word("account") || page.conversation.thread != wanted?.word("thread") ||
            epoch != null && page.epoch != epoch || page.blocks.any { it.workId != work })) {
            throw ReviewCallFailure(409, "work output identity changed", "ReviewWorkScopeUnavailable")
        }
        page
    } catch (e: ReviewCallFailure) {
        notice = when (e.wireCode) {
            "ReviewPositionUnavailable" -> "original position unavailable"
            "PassageProtocolMismatch", "PassageWorkerMismatch", "ManagedViewIncompatible", "ReviewWindowExpired",
            "ReviewSourceBusy", "ReviewWorkScopeUnavailable" -> e.message
            else -> "source offline"
        }
        throw e
    }

    fun park() { workCurrent = false }

    suspend fun noticeRequest(provider: AgentProvider?, decision: NotificationDecision): ReviewInteraction? {
        val scope = provider?.let { ReviewConversation(it.name, decision.account, decision.thread) }
        if (scope == null && lifecycleTarget == null) return null
        poll(expected = scope, fullPage = true)
        val page = latest ?: return null
        if (!workCurrent || page.epoch != decision.epoch || page.target?.word("account") != decision.account ||
            page.target.word("thread") != decision.thread || MANAGED_SESSION_PROTOCOL !in page.capabilities) return null
        return page.interactions().singleOrNull { it.id == decision.id && it.requestId.orEmpty() == decision.requestId.orEmpty() }
    }

    suspend fun poll(expected: ReviewConversation? = if (pane.lifetime.conversationId == null) latest?.conversation else null,
        fullPage: Boolean = false) = pollLock.withLock {
        val prior = latest
        val since = prior?.revision?.takeUnless { fullPage || refreshWindow }
        val delta = !since.isNullOrEmpty() && MANAGED_SESSION_PROTOCOL in prior?.capabilities.orEmpty()
        val page = try {
            read(request(expected) {
                put("latest", true)
                since?.let { put("since", it) }
                if (delta) put("delta", true)
            })
        } catch (failure: ReviewCallFailure) {
            workCurrent = false
            throw failure
        } catch (failure: IllegalArgumentException) {
            workCurrent = false
            throw failure
        }
        workCurrent = page.session == pane.lifetime && pane.matches(page.target) && !page.epoch.isNullOrEmpty()
        val thread = pane.lifetime.conversationId
        if (thread != null) {
            val target = page.target
            val visit = page.conversation
            val writer = target?.objectAt("foreground")
            workCurrent = workCurrent && MANAGED_SESSION_PROTOCOL in page.capabilities && page.environmentId == pane.lifetime.machine.encoded &&
                visit?.thread == thread && target?.word("thread") == thread && !target.word("profile").isNullOrBlank() &&
                visit.account.isNotBlank() && target.word("account") == visit.account && writer?.word("provider") == visit.provider &&
                writer.word("pid")?.toLongOrNull()?.let { it > 0 } == true && writer.word("startIdentity")?.matches(Regex("[0-9]{1,20}")) == true
        }
        val retainedPane = thread == null && page.session == pane.lifetime && page.target == null && page.activity == "offline"
        if (!(workCurrent || retainedPane) || expected != null && page.conversation != expected) {
            workCurrent = false
            throw ReviewCallFailure(null, CHANGED_PANE_NOTICE)
        }
        if (notice == "source offline" || notice == "Conversation window changed · refreshing" || notice == CHANGED_PANE_NOTICE) {
            notice = null
        }
        val same = (workCurrent || retainedPane) && prior != null && !since.isNullOrEmpty() &&
            prior.target == page.target && prior.epoch == page.epoch && prior.conversation == page.conversation
        val retain = page.retainBlocks
        val next = if (page.unchanged || retain != null || page.baseRevision != null) {
            when {
                same && page.unchanged && page.revision == since && retain == null && page.baseRevision == null -> {
                    if (prior!!.recalledNotes != page.recalledNotes || prior.workspaceCwd != page.workspaceCwd ||
                        prior.capabilities != page.capabilities || prior.environmentId != page.environmentId ||
                        prior.worktreeHandoff != page.worktreeHandoff || prior.readRevision != page.readRevision ||
                        prior.lifecycle?.completedRevision != page.lifecycle?.completedRevision || prior.lifecycle?.read != page.lifecycle?.read) {
                        latest = prior.copy(recalledNotes = page.recalledNotes, workspaceCwd = page.workspaceCwd,
                            capabilities = page.capabilities, environmentId = page.environmentId, worktreeHandoff = page.worktreeHandoff,
                            readRevision = page.readRevision, lifecycle = page.lifecycle)
                        if (follow && reveal == null) window = latest
                    }
                    return@withLock
                }
                same && !page.unchanged && delta && page.baseRevision == since &&
                    retain != null && retain in 0..prior!!.blocks.size ->
                    page.copy(blocks = prior.blocks.take(retain) + page.blocks)
                else -> {
                    refreshWindow = true
                    workCurrent = false
                    notice = "Conversation window changed · refreshing"
                    return@withLock
                }
            }
        } else page
        refreshWindow = false
        latest = next
        if (follow && reveal == null) window = next
    }

    /** Resolve sent messages in view to their citations; an unbound send stays plain until observed. */
    suspend fun bind() {
        val displayed = window ?: return
        if (displayed.workId != null) return
        val conversation = displayed.conversation ?: return
        val wanted = displayed.blocks.mapNotNull { it.item() }.filter { it !in bindings }.distinct().take(16)
        if (wanted.isEmpty()) return
        suspend fun fetch(machine: MachineHandle, actions: List<String> = emptyList()) =
            api.read<ReviewBindingResponse>(machine, "POST", listOf("review-bindings"), buildJsonObject {
                put("provider", conversation.provider); put("account", conversation.account); put("thread", conversation.thread)
                put("items", productJson.encodeToJsonElement(wanted))
                if (actions.isNotEmpty()) put("actions", productJson.encodeToJsonElement(actions))
            })
        val observed = fetch(pane.lifetime.machine)
        val responses = mutableListOf(observed)
        for ((host, asides) in observed.asides.groupBy { it.home.machine }) {
            for (aside in asides) {
                val action = aside.receipt.actionId
                api.request(host, "PUT", listOf("reviews", aside.home.reviewHandle, "asides", aside.asideId, "turns", action, "receipt"),
                    buildJsonObject {
                        put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
                        put("receipt", productJson.encodeToJsonElement(aside.receipt))
                    })
            }
            responses += fetch(host, asides.map { it.receipt.actionId }.distinct())
        }
        val conflicts = responses.flatMap { it.conflicts }.toSet()
        val verified = responses.flatMap { it.bindings }.groupBy { ReviewBindingItem(it.turn, it.item) }
            .mapNotNull { (key, values) -> values.distinct().singleOrNull()?.takeIf { key !in conflicts }?.let { key to it } }
        if (window?.conversation == conversation && window?.epoch == displayed.epoch) bindings = (bindings - conflicts) + verified
    }

    /** Reading away from the live end stops following; returning to it resumes. */
    fun keepFollowing(on: Boolean) {
        if (reveal != null || on == follow || on && window !== latest && window?.newerCursor != null) return
        follow = on
        if (on) window = latest
    }

    suspend fun readPlanExport(selected: ReviewItemDetail, page: ConversationPage): ReviewPlanExport {
        val conversation = page.conversation ?: throw ReviewCallFailure(409, "Conversation changed")
        val epoch = page.epoch ?: throw ReviewCallFailure(409, "Conversation changed")
        fun current() = workCurrent && latest?.conversation == conversation &&
            latest?.epoch == epoch && page.session == pane.lifetime
        val contents = java.io.ByteArrayOutputStream()
        var first: ReviewPlanExportPage? = null
        while (current()) {
            val offset = contents.size()
            val reply = read(request(conversation, epoch = epoch) {
                put("detail", productJson.encodeToJsonElement(selected))
                put("planOffset", offset)
            })
            val block = reply.blocks.singleOrNull()
            val chunk = block?.planExport
            if (!current() || reply.session != pane.lifetime || reply.conversation != conversation ||
                reply.epoch != epoch || block?.detail != selected || !block.isProposedPlan() || chunk == null ||
                chunk.offset != offset || chunk.length <= offset ||
                !Regex("[a-z0-9]+(-[a-z0-9]+)*[.]md").matches(chunk.filename)) {
                throw ReviewCallFailure(409, "Selected plan changed")
            }
            val previous = first
            if (previous == null) first = chunk
            else if (chunk.filename != previous.filename || chunk.length != previous.length || chunk.sha256 != previous.sha256) {
                throw ReviewCallFailure(409, "Selected plan changed")
            }
            val data = try { java.util.Base64.getDecoder().decode(chunk.data) }
            catch (_: IllegalArgumentException) { throw ReviewCallFailure(409, "Invalid plan data") }
            if (data.size != minOf(CONTEXT_PAGE_BYTES, chunk.length - offset)) {
                throw ReviewCallFailure(409, "Incomplete plan")
            }
            contents.write(data)
            if (contents.size() == chunk.length) {
                val bytes = contents.toByteArray()
                if (sha256(bytes) != chunk.sha256) throw ReviewCallFailure(409, "Selected plan bytes changed")
                val markdown = try { bytes.decodeToString(throwOnInvalidSequence = true) }
                catch (_: java.nio.charset.CharacterCodingException) { throw ReviewCallFailure(409, "Invalid plan text") }
                return ReviewPlanExport(chunk.filename, markdown)
            }
        }
        throw ReviewCallFailure(409, "Conversation changed")
    }

    suspend fun openItemDetail(selected: ReviewItemDetail, page: ConversationPage, publication: ReviewFigure? = null) {
        val conversation = page.conversation ?: return
        val epoch = page.epoch ?: return
        if (!workCurrent || latest?.conversation != conversation || latest?.epoch != epoch || page.session != pane.lifetime) return
        val result = read(request(conversation, epoch = epoch) {
            put("detail", productJson.encodeToJsonElement(selected))
        })
        val block = result.blocks.singleOrNull()
        if (result.session != pane.lifetime || result.conversation != conversation || result.epoch != epoch ||
            block == null || block.detail != selected || publication != null && block.singlePublication != publication ||
            latest?.conversation != conversation || latest?.epoch != epoch) {
            throw ReviewCallFailure(409, "Selected item changed")
        }
        expanded = ItemDetail(conversation, epoch, block, publication)
    }

    suspend fun readFigure(selected: ItemDetail, figure: ReviewFigure, source: Boolean, output: java.io.OutputStream, inline: Boolean = false): Boolean {
        val detail = selected.block.detail ?: throw ReviewCallFailure(409, "Selected item changed")
        if (figure.kind == "html" && (figure.ordinal != 0 || source)) throw ReviewCallFailure(409, "Invalid published document")
        val digest = java.security.MessageDigest.getInstance("SHA-256")
        var first: ReviewFigurePage? = null
        var at = 0
        fun current() = workCurrent && figure in selected.block.figures &&
            (if (inline) livePublication == selected else itemDetail === selected)
        while (current()) {
            val reply = read(request(selected.conversation, epoch = selected.epoch) {
                put("detail", productJson.encodeToJsonElement(detail))
                put("figure", buildJsonObject {
                    put("kind", figure.kind); put("ordinal", figure.ordinal); put("offset", at)
                    if (source) put("view", "source")
                })
            })
            val block = reply.blocks.singleOrNull()
            val chunk = block?.figure
            if (!current() || reply.session != pane.lifetime || reply.conversation != selected.conversation ||
                reply.epoch != selected.epoch || block?.detail != detail || inline && block.singlePublication != figure || chunk == null ||
                chunk.kind != figure.kind || chunk.ordinal != figure.ordinal || chunk.offset != at) {
                throw ReviewCallFailure(409, "Selected figure changed")
            }
            if (chunk.status != "rendered") throw ReviewCallFailure(null, "${figure.kind} ${chunk.status} · ${chunk.reason}")
            val allowed = when {
                figure.kind == "html" -> chunk.mimeType == "text/html"
                figure.kind == "diagram" && source -> chunk.mimeType == "text/plain; charset=utf-8"
                figure.kind == "diagram" -> chunk.mimeType == "image/svg+xml"
                figure.kind == "image" && !source -> chunk.mimeType in setOf("image/png", "image/jpeg", "image/gif", "image/webp")
                else -> false
            }
            val limit = when (figure.kind) {
                "html" -> 25
                "image" -> 10
                else -> 64
            } * 1024 * 1024
            val previous = first
            if (!allowed || chunk.length !in at..limit || chunk.length == at && !(source && at == 0) || !chunk.sha256.matches(Regex("[a-f0-9]{64}")) ||
                previous != null && (chunk.length != previous.length || chunk.sha256 != previous.sha256 || chunk.mimeType != previous.mimeType)) {
                throw ReviewCallFailure(409, "Invalid figure representation")
            }
            if (previous == null) first = chunk
            val data = try { java.util.Base64.getDecoder().decode(chunk.data) }
                catch (_: IllegalArgumentException) { throw ReviewCallFailure(409, "Invalid figure bytes") }
            if (data.size != minOf(CONTEXT_PAGE_BYTES, chunk.length - at)) throw ReviewCallFailure(409, "Incomplete figure")
            output.write(data)
            digest.update(data)
            at += data.size
            if (at == chunk.length) {
                if (digest.digest().toHexString() != chunk.sha256) throw ReviewCallFailure(409, "Selected figure bytes changed")
                return chunk.superseded
            }
        }
        throw ReviewCallFailure(409, "Conversation changed")
    }

    fun closeItemDetail() {
        expanded = null
    }

    suspend fun older() = window?.olderCursor?.let { page(it) }
    suspend fun newer() {
        val current = window
        val cursor = current?.newerCursor
        if (cursor == null && current?.workId != null) {
            val page = read(request(current.conversation, current.workId, current.epoch) { put("latest", true) })
            if (window === current) {
                if (latest?.conversation != current.conversation || latest?.epoch != current.epoch) {
                    throw ReviewCallFailure(409, "Work changed · select it again")
                }
                window = page
            }
            return
        }
        if (cursor == null) { follow = reveal == null; if (follow) window = latest; return }
        page(cursor)
    }

    private suspend fun page(cursor: String) {
        val current = window ?: return
        follow = false
        val page = read(request(current.conversation, current.workId, current.epoch.takeIf { current.workId != null }) { put("cursor", cursor) })
        if (window === current) window = page
    }

    suspend fun queuedMessage(workId: String, selected: ConversationPage): QueuedMessage {
        val conversation = selected.conversation ?: throw ReviewCallFailure(409, "Conversation changed")
        val epoch = selected.epoch ?: throw ReviewCallFailure(409, "Queue changed")
        return read(request(conversation, workId, epoch) { put("latest", true) }).queuedMessage
            ?: throw ReviewCallFailure(409, "Queued message changed")
    }

    suspend fun openWorkOutput(workId: String, selected: ConversationPage, caller: Any?) {
        val conversation = selected.conversation ?: throw ReviewCallFailure(409, "Conversation identity unavailable")
        val epoch = selected.epoch?.takeIf(String::isNotBlank)
            ?: throw ReviewCallFailure(409, "Work changed · select it again")
        fun stillSelected() = latest?.let { page ->
            page.conversation == conversation && page.epoch == epoch && page.work.count { it.id == workId } == 1
        } == true
        if (!stillSelected()) throw ReviewCallFailure(409, "Work changed · select it again")
        val page = read(request(conversation, workId, epoch) { put("latest", true) })
        if (!stillSelected()) throw ReviewCallFailure(409, "Work changed · select it again")
        if (reveal == null) reveal = Reveal(window, follow, caller)
        window = page
        follow = false
        highlight = null
        notice = null
    }

    // A seek returns within a second; "finding" hands back a continuation for the next bounded step.
    private suspend fun seek(seek: ReviewSeek, conversation: ReviewConversation?, workId: String?,
        epoch: String? = null): ConversationPage {
        var step = seek
        try {
            while (true) {
                val page = read(request(conversation, workId, epoch) { put("seek", productJson.encodeToJsonElement(step)) })
                if (page.seekState != "finding") return page
                notice = "finding original…"
                step = step.copy(continuation = page.continuation ?: throw ReviewCallFailure(null, "original position unavailable"))
            }
        } catch (cancelled: CancellationException) {
            step.continuation?.let { token ->
                withContext(NonCancellable) {
                    withTimeoutOrNull(500) {
                        try {
                            read(request(conversation, workId, epoch) {
                                put("seek", productJson.encodeToJsonElement(ReviewSeek(emptyList(), continuation = token, cancel = true)))
                            })
                        } catch (_: ReviewCallFailure) { Unit }
                    }
                }
            }
            throw cancelled
        }
    }

    /** Seal a touch or drag selection from finished replies into a shelf row. The clipboard is untouched. */
    suspend fun save(start: Int, end: Int, replace: String? = null): ReviewCitation? {
        val current = window ?: return null
        val parts = reading.anchors(start, end)
        if (parts == null) { notice = "wait for the reply to finish"; return null }
        if (parts.isEmpty()) return null
        if (parts.sumOf { it.endByte - it.startByte } + parts.size - 1 > REVIEW_PAYLOAD_BYTES) {
            notice = "select a shorter passage"
            return null
        }
        notice = "saving passage…"
        val citation = seek(ReviewSeek(parts, seal = true), current.conversation, current.workId,
            current.epoch.takeIf { current.workId != null }).citation
        if (citation == null) { notice = "original position unavailable"; return null }
        if (citation.workId != current.workId) throw ReviewCallFailure(409, "Passage scope changed")
        val index = shelf.indexOfFirst { it.id == replace }
        if (index >= 0) {
            shelf = shelf.mapIndexed { i, old -> if (i == index) citation else old }
            row = index
        } else {
            shelf = shelf + citation
            row = shelf.lastIndex
        }
        notice = null
        return citation
    }

    fun remove(index: Int) {
        shelf = shelf.filterIndexed { i, _ -> i != index }
        row = row?.let { if (shelf.isEmpty()) null else minOf(it, shelf.lastIndex) }
    }

    /** Light up the exact original on this viewer only. [caller] comes back from [back]. */
    suspend fun jump(citation: ReviewCitation, caller: Any?) {
        val source = citation.parts.firstOrNull()?.source ?: throw ReviewCallFailure(410, "original position unavailable", "ReviewPositionUnavailable")
        val scope = ReviewConversation(source.word("provider") ?: "", source.word("account") ?: "", source.word("thread") ?: "")
        notice = "finding original…"
        val epoch = latest?.epoch.takeIf { citation.workId != null && latest?.conversation == scope }
        val page = seek(ReviewSeek(citation.parts), scope, citation.workId, epoch)
        if (Reading(page.blocks).locate(citation.parts) == null) throw ReviewCallFailure(410, "original position unavailable", "ReviewPositionUnavailable")
        if (reveal == null) reveal = Reveal(window, follow, caller)
        window = page
        follow = false
        highlight = citation.parts
        notice = null
    }

    fun revealTranscript(scope: TranscriptScope, page: ConversationPage, part: ReviewAnchor, caller: Any?) {
        val found = Reading(page.blocks)
        val range = found.locate(listOf(part))?.singleOrNull()
        if (window.transcriptScope(pane) != scope || range == null ||
            found.text.substring(range.first, range.last + 1) != part.text) {
            throw ReviewCallFailure(410, "Transcript match unavailable")
        }
        if (reveal == null) reveal = Reveal(window, follow, caller)
        window = page
        follow = false
        highlight = listOf(part)
        notice = null
    }

    fun back(): Any? {
        val returning = reveal ?: return null
        reveal = null
        highlight = null
        follow = returning.follow
        window = if (returning.follow) latest else returning.window
        return returning.caller
    }
}
