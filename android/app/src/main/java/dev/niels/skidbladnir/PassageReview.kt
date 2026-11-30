package dev.niels.skidbladnir

import android.content.Context
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.text.TextRange
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.serialization.json.*

internal data class ReviewOpening(val home: SessionLifetime, val source: SessionTarget?,
    val action: PassageAction? = null, val capture: ScreenCapture? = null, val retained: PassageMark? = null) {
    var captureConsumed = false
}

internal enum class ReviewView { Reading, Note, Fold, Draft, Ask }

internal class PassageReview(context: Context, val opening: ReviewOpening, val api: ReviewGateway, val claimNavigation: () -> Unit) {
    fun selectView(destination: ReviewView) {
        if (view != destination) claimNavigation()
        view = destination
    }
    val home = opening.home
    val base = listOf("reviews", home.reviewHandle)
    private val file = ReviewDraftFile(context, home)
    var book by mutableStateOf(ReviewNotebook(home))
        private set
    var capture = opening.capture
        private set
    var readable by mutableStateOf(false)
        private set
    var view by mutableStateOf(ReviewView.Reading)
    var source by mutableStateOf(opening.source)
        private set
    var destination by mutableStateOf(opening.source)
    var pages by mutableStateOf(emptyList<ReviewPage>())
        private set
    val continuation get() = pages.lastOrNull()?.nextCursor
    var readingRange by mutableStateOf(TextRange.Zero)
    var passage by mutableStateOf<PassageMark?>(null)
        private set
    val keptPassage get() = passage?.takeIf { it.revision > 0 }
    var note by mutableStateOf("")
    var conflict by mutableStateOf<PassageMark?>(null)
    private var pageSource: PageSource = PageSource.Terminal
    var files by mutableStateOf(emptyList<PageSource.Diff>())
        private set
    var marks by mutableStateOf(emptyList<MarkEntry>())
        private set
    var asides by mutableStateOf(emptyList<AsideRef>())
    var deliveries by mutableStateOf(emptyList<DeliveryRow>())
        private set
    var controls by mutableStateOf<ReviewControls?>(null)
    var message by mutableStateOf<String?>(null)
    var busy by mutableStateOf(false)
    var chipOffset: Int? = null
    var returnToDraft by mutableStateOf(false)
    var asideResponse by mutableStateOf<JsonObject?>(null)
    var answerAction: String? = null
    var answer by mutableStateOf("")

    suspend fun report(failurePrefix: String = "", action: suspend () -> Unit) {
        val failure = try { action(); return } catch (e: CancellationException) { throw e }
        catch (e: ReviewCallFailure) { e.message.orEmpty() }
        catch (e: IOException) { "private review unavailable · ${e.localizedMessage}" }
        catch (_: IllegalArgumentException) { "could not read review data" }
        message = failurePrefix + failure
    }

    fun load() {
        book = file.read()
        readable = true
        book.editingMark?.let { open(it, book.editingNote ?: it.note); view = ReviewView.Note }
        if (opening.source == null && book.editingMark == null) view = ReviewView.Fold
    }

    fun save(next: ReviewNotebook) {
        if (!readable) throw IOException("private draft unavailable")
        val updated = if (next.questionRevision == book.questionRevision) next else next.copy(questionAction = "", submittedCaret = null)
        file.save(updated)
        book = updated
    }

    fun continueReading() { passage = null }

    private fun startPassage(snapshot: ReviewSnapshot) {
        passage = PassageMark(reviewId(), 0, 0, snapshot, "")
        note = ""
    }

    fun open(mark: PassageMark, draft: String = mark.note) {
        passage = if (mark.revision > 0) mark else PassageMark(mark.id, 0, 0, mark.snapshot, "")
        note = draft
        conflict = null
    }

    suspend fun selectSource(next: SessionTarget) {
        source = next
        pages = emptyList()
        files = emptyList()
        readingRange = TextRange.Zero
        continueReading()
        readPage(PageSource.Terminal)
    }

    suspend fun nextPage(cursor: String) = readPage(pageSource, cursor = cursor, append = true)

    suspend fun readPage(selected: PageSource, cursor: String? = null, append: Boolean = false): ReviewPage {
        val owner = source ?: throw ReviewCallFailure(null, "choose a live source")
        if (append && cursor == null && pages.lastOrNull()?.moreInCapture == true) {
            throw ReviewCallFailure(null, "next page to finish this capture")
        }
        val released = if (selected == PageSource.PhoneScreen) requireNotNull(capture) else null
        if (released != null && released.endByte - released.startByte > REVIEW_PAYLOAD_BYTES)
            throw ReviewCallFailure(413, "selection exceeds 32 kib")
        fun request(screen: ScreenCapture?) = buildJsonObject {
            put("target", owner.reviewPane()); put("kind", selected.kind)
            if (selected is PageSource.Diff) {
                put("worktree", selected.worktree); put("file", productJson.encodeToJsonElement(selected.file))
            }
            cursor?.let { put("cursor", it) }
            if (append && cursor == null) pages.lastOrNull()?.let { put("appendTo", it.id) }
            if (screen != null) {
                // A continuation addresses the source's frozen bytes by cursor.
                put("screenText", if (cursor == null) screen.window else "")
                put("clippedBefore", screen.clippedBefore)
                put("clippedAfter", screen.clippedAfter)
            }
        }
        var body = request(released)
        var submitted = released
        if (released != null && body.toString().encodeToByteArray().size > REVIEW_REQUEST_BYTES) {
            submitted = ScreenCapture(released.selected, 0, released.endByte - released.startByte,
                released.clippedBefore || released.startByte > 0,
                released.clippedAfter || released.endByte < released.window.encodeToByteArray().size)
            body = request(submitted)
        }
        val page = api.read<ReviewPage>(owner.machineHandle, "POST", listOf("review-pages"), body)
        if (submitted != null && cursor == null) capture = submitted
        val index = pages.indexOfFirst { it.id == page.id }
        val previous = pages.getOrNull(index)
        val newReading = !append || page.omittedBefore || pages.any { it.session != page.session }
        pages = if (newReading) listOf(if (page.omittedBefore) page.copy(clippedBefore = true) else page)
        else if (previous == null) pages + page
        else {
            val blocks = previous.blocks.toMutableList()
            for (block in page.blocks) {
                val last = blocks.lastOrNull()
                if (last?.id == block.id && last.startByte + last.visibleText.encodeToByteArray().size == block.startByte) {
                    blocks[blocks.lastIndex] = last.copy(visibleText = last.visibleText + block.visibleText)
                } else blocks += block
            }
            pages.toMutableList().apply { set(index, previous.copy(blocks = blocks, clippedAfter = page.clippedAfter, nextCursor = page.nextCursor, moreInCapture = page.moreInCapture)) }
        }
        if (newReading) readingRange = TextRange.Zero
        if (selected is PageSource.Diff && cursor == null) files = emptyList()
        pageSource = selected
        continueReading()
        view = ReviewView.Reading
        return page
    }

    suspend fun checkout() {
        val owner = source ?: return
        val body = owner.reviewPane().filterKeys { it != "tmuxId" }
        val report = api.read<JsonObject>(owner.machineHandle, "POST", listOf("sessions", owner.session.tmuxId, "checkout"), JsonObject(body))
        val folder = report.getValue("folder").jsonPrimitive.content
        files = report["repository"]?.jsonObject?.get("files")?.jsonArray.orEmpty().map {
            PageSource.Diff(folder, productJson.decodeFromJsonElement<ReviewFile>(it))
        }
        if (files.isEmpty()) message = "no changed files"
    }

    private val reading by derivedStateOf { ReviewReading(pages) }
    val text get() = reading.text
    fun selectedRanges() = reading.ranges(readingRange.start, readingRange.end)

    suspend fun findNext(query: String): TextRange? {
        if (query.isEmpty()) return null
        var from = readingRange.max
        var found = text.indexOf(query, from)
        while (found < 0) {
            val next = continuation
            if (next == null || pages.lastOrNull()?.moreInCapture != true) break
            from = maxOf(from, text.length - query.length + 1)
            val fetched = nextPage(next)
            if (fetched.omittedBefore) {
                message = "search reached omitted output"
                return null
            }
            found = text.indexOf(query, from)
        }
        if (found < 0) found = text.indexOf(query)
        if (found < 0) {
            message = "no match in this capture"
            return null
        }
        readingRange = TextRange(found, found + query.length)
        return readingRange
    }

    suspend fun choose(action: PassageAction, ranges: List<ReviewRange>? = null) {
        val owner = source ?: return
        val parts = ranges ?: selectedRanges()
        if (parts.isEmpty()) throw ReviewCallFailure(null, "select words on the frozen page")
        val kept = api.read<ReviewSnapshot>(owner.machineHandle, "POST", listOf("review-pages", parts.first().pageId, "excerpt"),
            buildJsonObject { put("parts", productJson.encodeToJsonElement(parts)) })
        startPassage(kept)
        conflict = null
        when (action) {
            PassageAction.Quote -> {
                val mark = keep()
                save(book.copy(draft = book.draft.insert(listOf(mark))))
                view = ReviewView.Draft
            }
            PassageAction.Note -> view = ReviewView.Note
            PassageAction.Ask -> { keep(); view = ReviewView.Ask }
        }
    }

    suspend fun reopenAside(ref: AsideRef) {
        checkAsideSwitch(ref)
        val path = base + listOf("asides", ref.asideId, "turns", ref.actionId)
        val turn = api.read<JsonObject>(home.machine, "GET", path)
        require(turn.word("asideId") == ref.asideId && turn.word("actionId") == ref.actionId)
        val launch = turn.getValue("launch").jsonObject
        val snap = productJson.decodeFromJsonElement<ReviewSnapshot>(turn.objectAt("sourceSnapshot") ?: launch.getValue("snapshot"))
        val version = productJson.decodeFromJsonElement<MarkVersion>(turn.getValue("mark"))
        val current = marks.find { it.mark.id == version.id }?.mark
        val kept = current?.takeIf { it.revision == version.revision }
            ?: book.aside?.mark?.takeIf { it.id == version.id && it.revision == version.revision }?.copy(snapshot = snap)
            ?: PassageMark(version.id, current?.number ?: 0, version.revision, snap, "")
        val original = book.aside?.takeIf { it.id == ref.asideId && it.action == ref.actionId && !it.sharedTurn }
        val local = original ?: LocalAside(ref.asideId, ref.actionId, kept, buildJsonObject { put("question", turn.getValue("question")) },
            MachineHandle(launch.getValue("setup").jsonObject.getValue("machine").jsonPrimitive.content),
            homeReserved = true, payloadDigest = turn.word("payloadDigest"))
        if (original == null) save(book.copy(aside = local))
        open(kept)
        asideResponse = turn
        answer = ""
        answerAction = null
        view = ReviewView.Ask
    }

    suspend fun quoteAnswer(aside: LocalAside, selection: TextRange) {
        require(answerAction == aside.action)
        val child = requireNotNull(asideResponse?.objectAt("child"))
        val session = SessionLifetime(aside.execution, child.getValue("tmuxId").jsonPrimitive.content, child.getValue("identityToken").jsonPrimitive.content)
        val page = ReviewPage(aside.action, session, "aside [${aside.mark.number}]", clippedBefore = false, clippedAfter = false,
            blocks = listOf(ReviewBlock(aside.action, buildJsonObject {
                put("kind", "aside"); put("asideId", aside.id); put("exchangeId", aside.action)
            }, answer)))
        val span = if (selection.collapsed) TextRange(0, answer.length) else selection
        val part = ReviewReading(listOf(page)).ranges(span.start, span.end).single()
        if (part.endByte - part.startByte > REVIEW_PAYLOAD_BYTES) throw ReviewCallFailure(413, "select up to 32 kib of the answer")
        val window = answer.encodeToByteArray().decodeToString(part.startByte, part.endByte, true)
        startPassage(ReviewSnapshot(session, tabLabel = page.tabLabel, parts = listOf(KeptPart(page.id, aside.action, part.startByte,
            part.endByte, page.blocks.single().source, part.startByte, window, part.startByte > 0, span.max < answer.length))))
        val mark = keep()
        save(book.copy(draft = book.draft.insert(listOf(mark))))
        view = ReviewView.Draft
    }

    suspend fun keep(): PassageMark {
        val selected = passage ?: throw ReviewCallFailure(null, "select a passage")
        if (selected.revision > 0 && selected.note == note) return selected
        val version = selected.version
        val path = base + listOf("marks", selected.id)
        val submittedNote = note
        fun edit(snap: ReviewSnapshot) = buildJsonObject {
            put("session", productJson.encodeToJsonElement(home)); put("expectedRevision", selected.revision)
            if (selected.revision == 0) put("snapshot", productJson.encodeToJsonElement(snap))
            put("note", submittedNote)
        }
        val full = edit(selected.snapshot)
        val request = if (selected.revision == 0 && full.toString().encodeToByteArray().size > REVIEW_REQUEST_BYTES)
            edit(selected.snapshot.selectionOnly()) else full
        val saved = try {
            api.read<PassageMark>(home.machine, "PUT", path, request)
        } catch (error: ReviewCallFailure) {
            if (error.status == 409) {
                val latest = api.read<PassageMark>(home.machine, "GET", path)
                if (passage?.version == version) conflict = latest
            }
            throw error
        }
        marks = (marks.filter { it.mark.id != saved.id } + MarkEntry(saved, "pending")).sortedBy { it.mark.number }
        val ownsNotebook = book.editingMark?.version == version
        val stillOpen = passage?.version == version
        // Reopening the old host revision can show its original note while another draft owns the notebook.
        val newerLocal = note.takeIf { stillOpen && it != submittedNote && (ownsNotebook || it != selected.note) }
        if (stillOpen) open(saved, newerLocal ?: saved.note)
        if (ownsNotebook || book.editingMark == null && newerLocal != null) {
            val newer = newerLocal ?: book.editingNote?.takeIf { it != submittedNote }
            save(book.copy(editingMark = saved.takeIf { newer != null }, editingNote = newer))
        }
        return saved
    }

    suspend fun refreshCollection() {
        var next: String? = null
        val previous = marks
        val entries = mutableListOf<MarkEntry>()
        val actions = mutableListOf<DeliveryRow>()
        val sideTurns = mutableListOf<AsideRef>()
        do {
            val start = minOf(entries.size, previous.size)
            val offered = previous.subList(start, minOf(start + 16, previous.size)).associate { (mark) ->
                mark.version to mark
            }
            val query = buildMap {
                next?.let { put("cursor", it) }
                if (offered.isNotEmpty()) put("known", offered.keys.joinToString(",") { "${it.id}.${it.revision}" })
            }
            val detail = try { api.read<ReviewDetail>(home.machine, "GET", base, query = query) }
            catch (e: ReviewCallFailure) {
                if (!e.missing || next != null) throw e
                break
            }
            detail.marks.orEmpty().mapTo(entries) { it.resolve(offered) }
            actions += detail.deliveries.orEmpty()
            sideTurns += detail.asides.orEmpty()
            next = detail.next
        } while (!next.isNullOrEmpty())
        marks = entries
        asides = sideTurns
        deliveries = actions
    }

    suspend fun inspect(chosen: SessionTarget?) {
        controls = null
        destination = chosen
        if (chosen == null) return
        val result = api.read<JsonObject>(chosen.machineHandle, "POST", listOf("sessions", chosen.session.tmuxId, "terminal", "inspect"),
            buildJsonObject {
                put("identityToken", chosen.session.identityToken); put("paneId", chosen.session.activePaneId); put("review", true)
            })
        controls = result["review"]?.let { productJson.decodeFromJsonElement<ReviewControls>(it) }
    }

    // Save the exact reservation and revision before the first HTTP request.
    suspend fun send(mode: String, selected: List<PassageMark>?) {
        val dest = destination ?: throw ReviewCallFailure(null, "choose a destination")
        val bound = controls?.takeIf { mode in it.availableModes.orEmpty() } ?: throw ReviewCallFailure(null, "inspect this destination")
        val draft = book.draft
        if (selected == null && book.deliveries.any { it.draftRevision == draft.revision && it.receipt?.state != "refused" &&
                it.receipt?.state != "inserted" }) throw ReviewCallFailure(null, "inspect the earlier action for this draft revision")
        val literal = selected?.joinToString("\n\n") { it.renderText() } ?:
            draft.literal()
        checkReviewPayload(literal)
        val body = buildJsonObject {
            put("session", productJson.encodeToJsonElement(home)); put("target", bound.target); put("mode", mode)
            if (mode != "insert") bound.currentRoot?.let { put("observedRoot", it) }
            if (mode == "insert") bound.editorRevision?.let { put("editorRevision", it) }
            if (selected != null) put("marks", productJson.encodeToJsonElement(selected.map { it.version }))
            else put("literal", buildJsonObject {
                put("revision", draft.revision); put("payload", literal)
            })
        }
        val action = PhoneDelivery(reviewId(), body, reviewDigest(body.toString()), dest.machineHandle, dest.session.tmuxName,
            draft.revision.takeIf { selected == null }, payloadDigest = reviewDigest(literal))
        if (body.toString().encodeToByteArray().size > REVIEW_REQUEST_BYTES) throw ReviewCallFailure(413, "draft exceeds 64 kib")
        save(book.copy(deliveries = book.deliveries + action))
        relay(action.id, resume = true)
    }

    suspend fun relay(id: String, resume: Boolean, discard: Boolean = false) {
        val local = book.deliveries.find { it.id == id }
        val path = base + listOf("deliveries", id)
        val frozen = try { api.read<ReviewDelivery>(home.machine, "GET", path) } catch (e: ReviewCallFailure) {
            if (!e.missing || (!resume && !discard) || local == null || local.inputDigest != null || local.receipt != null) throw e
            if (reviewDigest(local.request.toString()) != local.requestDigest) throw IOException("frozen draft changed")
            api.reserve(home.machine, path, local.reservation()) {
                save(book.copy(deliveries = book.deliveries.filterNot { it.id == id }))
            }
        }
        if (local != null) {
            val confirmed = local.confirm(frozen)
            if (confirmed !== local) save(book.copy(deliveries = book.deliveries.map { if (it.id == id) confirmed else it }))
        }
        val target = frozen.input.getValue("target").jsonObject.getValue("session").jsonObject
        val machine = MachineHandle(target.getValue("machine").jsonPrimitive.content)
        val known = frozen.receipt ?: local?.receipt
        val witnessed = known?.let { productJson.encodeToJsonElement(it).jsonObject }
        val ownsPayload = local == null || local.payloadDigest == reviewDigest(frozen.input.getValue("payload").jsonPrimitive.content)
        val observed = api.reconcileInput(machine, id, frozen.input, witnessed, resume, discard) {
            if (!ownsPayload) {
                throw ReviewCallFailure(null, "frozen payload differs from the private send · discard this action")
            }
        }
            ?: throw ReviewCallFailure(404, "destination has no record · resume this action")
        val result = if (frozen.receipt != null && observed == witnessed) frozen.receipt
        else api.read<ReviewReceipt>(home.machine, "PUT", base + listOf("receipts", id), observed)
        if (local != null) {
            var draft = book.draft
            if (result.state in setOf("accepted", "steered") && local.draftRevision == draft.revision && !local.discarded && ownsPayload) {
                draft = ReviewDraft(revision = draft.revision + 1)
            }
            save(book.copy(draft = draft, deliveries = book.deliveries.map { if (it.id == id) it.copy(receipt = result,
                discarded = it.discarded || discard && result.state in setOf("unknown", "refused")) else it }))
        }
        val status = result.label(local?.name ?: machine.encoded) +
            if (!ownsPayload && result.state in setOf("accepted", "steered")) " · saved draft differs"
            else if (local?.draftRevision != null && local.draftRevision != book.draft.revision && book.draft.segments.isNotEmpty() &&
                result.state in setOf("accepted","steered")) " · earlier revision sent" else ""
        message = status
        if (deliveries.none { it.id == id && it.receipt == result }) {
            report("$status · could not refresh passages · ") { refreshCollection() }
        }
    }
}
