package dev.niels.skidbladnir

import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import java.io.File
import java.util.Base64
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.*
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.Rule
import org.junit.rules.TemporaryFolder

// Temporary red journey for docs/terminal-passages.md (android). Delete after the physical
// journeys pass on final code; the spec's scenario table permits recreation.
class PassageJourneyTest {
    @Rule @JvmField val temporary = TemporaryFolder()
    private val machine = MachineHandle("m1")
    private val pane = PaneRef(SessionLifetime(machine, "\$1", "tok"), "%1")
    private val epoch = "11111111-1111-4111-8111-111111111111"

    private fun source(item: String) = buildJsonObject {
        put("kind", "item"); put("provider", "Codex"); put("account", "acct"); put("thread", "th1")
        put("projection", 1); put("turn", "t1"); put("item", item); put("itemKind", "agentMessage"); put("cutoff", "c-$item")
    }

    private inner class FakeGateway : ReviewTransport {
        val calls = mutableListOf<Pair<String, JsonObject?>>()
        var editor = ReviewEditor("22222222-2222-4222-8222-222222222222", 3, listOf(ReviewSegment(text = "leftright")))
        val edits = mutableMapOf<String, Pair<JsonObject, String>>()
        var loseNextEditResponse = false
        var duringEdit: (() -> Unit)? = null
        var activeEpoch = epoch
        var pid = 100
        var deliveryState = "accepted"
        val reservations = mutableMapOf<String, JsonObject>()
        var sealSteps = 0
        val blocks = listOf(
            ReviewBlock("b1", JsonObject(source("u1") + ("itemKind" to JsonPrimitive("userMessage"))), "see\n[1]\n> earlier", sealed = true),
            ReviewBlock("b2", source("a1"), "same words. same words.", sealed = true),
            ReviewBlock("b3", source("a2"), "streaming", sealed = false),
        )

        fun page(extra: JsonObjectBuilder.() -> Unit = {}) = buildJsonObject {
            put("tabLabel", "backups")
            put("session", productJson.encodeToJsonElement(pane.lifetime))
            put("target", buildJsonObject {
                put("session", productJson.encodeToJsonElement(pane.lifetime)); put("paneId", "%1"); put("thread", "th1")
                put("profile", "work"); put("account", "acct")
                put("foreground", buildJsonObject { put("provider", "Codex"); put("pid", pid) })
            })
            put("conversation", buildJsonObject { put("provider", "Codex"); put("account", "acct"); put("thread", "th1") })
            put("epoch", activeEpoch); put("revision", "r1"); put("activity", "idle")
            put("modes", buildJsonArray { add("direct"); add("queue") })
            put("editorRevision", editor.revision); put("editor", productJson.encodeToJsonElement(editor))
            put("capabilities", buildJsonArray { add("quote"); add("jump") })
            put("clippedBefore", false); put("clippedAfter", false)
            put("blocks", productJson.encodeToJsonElement(blocks))
            extra()
        }

        override suspend fun call(machine: MachineHandle, method: String, path: List<String>, body: String?,
            query: Map<String, String>, conflictBody: Boolean): String {
            val json = body?.let { productJson.parseToJsonElement(it).jsonObject }
            calls += "$method ${path.joinToString("/")}" to json
            return when {
                path == listOf("review-pages") -> pages(json!!)
                path == listOf("review-bindings") -> buildJsonObject {
                    assertEquals("th1", json!!.word("thread"))
                    put("bindings", buildJsonArray {
                        add(buildJsonObject {
                            put("turn", "t1"); put("item", "u1"); put("actionId", "a"); put("citations", buildJsonArray {
                                add(buildJsonObject { put("id", "c"); put("text", "earlier"); put("parts", buildJsonArray {}); put("route", productJson.encodeToJsonElement(pane.lifetime)) })
                            })
                            put("markers", buildJsonArray { add(4) })
                        })
                    })
                }.toString()
                path.size == 5 && path[2] == "managed" && path[3] == "editor" -> edit(path[4], json!!)
                path.size == 4 && path[0] == "reviews" && path[2] == "deliveries" -> {
                    val id = path[3]
                    if (method == "PUT") reservations[id] = requireNotNull(json)
                    deliver(id, reservations[id] ?: throw ReviewCallFailure(404, "no reservation", "ReviewNotFound"))
                }
                else -> error("unexpected $method $path")
            }
        }

        private fun pages(json: JsonObject): String {
            val seek = json["seek"] as? JsonObject
            if (seek == null) {
                assertEquals(true, json["latest"]?.jsonPrimitive?.boolean)
                return page { if (json.word("since") == "r1") put("unchanged", true) }.toString()
            }
            assertEquals("th1", json.getValue("conversation").jsonObject.word("thread"))
            if (seek.word("continuation") == null) return page { put("seekState", "finding"); put("continuation", "k1") }.toString()
            val parts = seek.getValue("parts").jsonArray
            if (seek["seal"]?.jsonPrimitive?.boolean == true) {
                sealSteps++
                val sealed = JsonArray(parts.map { JsonObject(it.jsonObject + ("prefixDigest" to JsonPrimitive("ab".repeat(32)))) })
                return page {
                    put("seekState", "found")
                    put("citation", buildJsonObject {
                        put("id", "33333333-3333-4333-8333-333333333333"); put("text", "same words.")
                        put("parts", sealed); put("route", productJson.encodeToJsonElement(pane.lifetime))
                    })
                }.toString()
            }
            return page { put("seekState", "found"); put("blocks", productJson.encodeToJsonElement(blocks.take(2))); put("olderCursor", "o1") }.toString()
        }

        private fun units(segments: List<ReviewSegment>): List<Any> =
            segments.flatMap { s -> s.text?.map { it.toString() } ?: listOf(s.citation!!) }

        private fun join(units: List<Any>): List<ReviewSegment> = buildList {
            for (u in units) {
                val last = lastOrNull()?.text
                if (u is String && last != null) set(lastIndex, ReviewSegment(text = last + u))
                else add(if (u is String) ReviewSegment(text = u) else ReviewSegment(citation = u as ReviewCitation))
            }
        }

        fun remoteEdit(units: List<Any>) { editor = editor.copy(revision = editor.revision + 1, segments = join(units)); }
        fun text() = units(editor.segments).joinToString("") { it as? String ?: "￼" }

        private fun edit(id: String, json: JsonObject): String {
            edits[id]?.let { (prior, result) ->
                assertEquals("same id preserves the native edit body", prior - "target", json - "target")
                val retained = productJson.decodeFromString<ReviewEditorResult>(result)
                return productJson.encodeToString(retained.copy(editor = editor))
            }
            val request = productJson.decodeFromJsonElement<ReviewEditorEdit>(json)
            val result = if (request.epoch != activeEpoch || request.expectedRevision != editor.revision) {
                ReviewEditorResult("conflict", editor, request.caret)
            } else {
                val current = units(editor.segments)
                remoteEdit(current.subList(0, request.start) + units(request.segments) + current.subList(request.end, current.size))
                ReviewEditorResult("applied", editor, request.caret, editor.revision)
            }
            val encoded = productJson.encodeToString(result)
            edits[id] = json to encoded
            duringEdit?.also { duringEdit = null; it() }
            if (loseNextEditResponse) { loseNextEditResponse = false; throw ReviewCallFailure(null, "response lost") }
            return encoded
        }

        private fun deliver(id: String, json: JsonObject): String = buildJsonObject {
            put("id", id); put("digest", "d"); put("input", JsonObject(emptyMap()))
            put("receipt", buildJsonObject { put("actionId", id); put("target", json.getValue("target")); put("digest", "d"); put("state", deliveryState) })
        }.toString()
    }

    private fun journal(): File = temporary.newFolder().resolve("drafts.json")

    @Test fun savesTheSecondRepeatedPhraseAndJumpsBackExactly() = runBlocking {
        val fake = FakeGateway()
        val reader = ConversationReader(ReviewGateway(fake), pane)
        reader.poll()
        val text = reader.reading.text
        val second = text.lastIndexOf("same words.")
        val citation = reader.save(second, second + "same words.".length)!!
        val seal = fake.calls.last().second!!.getValue("seek").jsonObject.getValue("parts").jsonArray.single().jsonObject
        assertEquals(12, seal.getValue("startByte").jsonPrimitive.int)
        assertEquals(23, seal.getValue("endByte").jsonPrimitive.int)
        assertEquals("same words.", seal.word("text"))
        assertEquals(listOf(citation), reader.shelf)
        assertEquals(0, reader.row)

        val before = fake.calls.size
        val streaming = text.indexOf("streaming")
        assertTrue(streaming > 0)
        assertNull(reader.save(streaming, streaming + 4))
        assertEquals("wait for the reply to finish", reader.notice)
        assertEquals(before, fake.calls.size)

        reader.poll()
        assertTrue(reader.follow)
        val latest = reader.window
        reader.jump(citation, "caller caret 7")
        assertEquals(citation.parts, reader.highlight)
        assertEquals(false, reader.follow)
        assertEquals("o1", reader.window?.olderCursor)
        assertEquals("caller caret 7", reader.back())
        assertEquals(latest, reader.window)
        assertTrue(reader.follow)
        assertNull(reader.highlight)
    }

    @Test fun aSentMessagesCitationNumberIsBoundAcrossDevices() = runBlocking {
        val reader = ConversationReader(ReviewGateway(FakeGateway()), pane)
        reader.poll()
        reader.bind()
        val (range, citation) = reader.reading.markers(reader.bindings).single()
        assertEquals("[1]", reader.reading.text.substring(range.first, range.last + 1))
        assertEquals("c", citation.id)
    }

    private suspend fun savedCitation(fake: FakeGateway): ReviewCitation {
        val reader = ConversationReader(ReviewGateway(fake), pane)
        reader.poll()
        val text = reader.reading.text
        return reader.save(text.lastIndexOf("same words."), text.lastIndexOf("same words.") + 11)!!
    }

    @Test fun quotesAtTheMainCaretAndSendsTheAcceptedRevision() = runBlocking {
        val fake = FakeGateway()
        val citation = savedCitation(fake)
        val drafts = SessionDrafts(ReviewGateway(fake), pane, journal())
        drafts.observe(ConversationReader(ReviewGateway(fake), pane).apply { poll() }.latest!!)
        drafts.editMain(TextFieldValue("leftright", TextRange(4)))
        drafts.quoteMain(citation)
        assertEquals("left￼right", drafts.main.value.text)
        assertEquals(TextRange(5), drafts.main.value.selection)
        drafts.flush()
        val edit = fake.calls.last { it.first.contains("editor") }.second!!
        assertEquals(3, edit.getValue("expectedRevision").jsonPrimitive.int)
        assertEquals(4, edit.getValue("start").jsonPrimitive.int)
        assertEquals(4, edit.getValue("end").jsonPrimitive.int)
        assertEquals(5, edit.getValue("caret").jsonPrimitive.int)
        assertEquals("left￼right", fake.text())

        val receipt = drafts.sendMain("direct")
        assertEquals("accepted", receipt.state)
        val delivery = fake.calls.last().second!!
        assertEquals("main", delivery.word("scope"))
        assertEquals("direct", delivery.word("mode"))
        assertEquals(epoch, delivery.word("epoch"))
        assertEquals(4, delivery.getValue("editorRevision").jsonPrimitive.int)
        assertNull(delivery["segments"])
    }

    @Test fun aConflictKeepsTheLostWordsVisibleAndReappliesThemOnce() = runBlocking {
        val fake = FakeGateway()
        val drafts = SessionDrafts(ReviewGateway(fake), pane, journal())
        drafts.observe(ConversationReader(ReviewGateway(fake), pane).apply { poll() }.latest!!)
        fake.remoteEdit(listOf("l", "e", "f", "t", "!", "r", "i", "g", "h", "t"))
        drafts.editMain(TextFieldValue("leftright extra", TextRange(15)))
        drafts.flush()
        assertEquals("left!right", drafts.main.value.text)
        assertEquals(listOf(" extra"), drafts.lost.map { lost -> lost.segments.joinToString("") { it.text.orEmpty() } })
        assertEquals(3L, drafts.lost.single().baseRevision)
        drafts.reapply(0)
        drafts.flush()
        assertEquals("left!right extra", fake.text())
        assertTrue(drafts.lost.isEmpty())
    }

    @Test fun compositionAndAnUncertainEditSurviveProcessDeathExactlyOnce() = runBlocking {
        val fake = FakeGateway()
        val file = journal()
        val first = SessionDrafts(ReviewGateway(fake), pane, file)
        first.observe(ConversationReader(ReviewGateway(fake), pane).apply { poll() }.latest!!)
        first.editMain(TextFieldValue("leftright wor", TextRange(13), composition = TextRange(10, 13)))
        first.flush()
        assertTrue("gboard keeps an active composition", fake.calls.none { it.first.contains("editor") })

        val revived = SessionDrafts(ReviewGateway(fake), pane, file)
        assertEquals("leftright wor", revived.main.value.text)
        revived.editMain(TextFieldValue("leftright words", TextRange(15)))
        fake.loseNextEditResponse = true
        runCatching { revived.flush() }.exceptionOrNull()?.let { if (it.message != "response lost") throw it }
        val editId = fake.edits.keys.single()

        val again = SessionDrafts(ReviewGateway(fake), pane, file)
        assertEquals("leftright words", again.main.value.text)
        again.flush()
        assertEquals(setOf(editId), fake.edits.keys)
        assertEquals("leftright words", fake.text())
        assertEquals("leftright words", again.main.value.text)
    }

    @Test fun aNoteLeavesTheMainDraftIntact() = runBlocking {
        val fake = FakeGateway()
        val citation = savedCitation(fake)
        val drafts = SessionDrafts(ReviewGateway(fake), pane, journal())
        drafts.observe(ConversationReader(ReviewGateway(fake), pane).apply { poll() }.latest!!)
        drafts.quoteNote(citation)
        drafts.editNote(TextFieldValue("￼ why?", TextRange(6)))
        assertEquals("accepted", drafts.sendNote("queue").state)
        val delivery = fake.calls.last().second!!
        assertEquals("note", delivery.word("scope"))
        assertEquals(2, delivery.getValue("segments").jsonArray.size)
        assertNull(delivery["editorRevision"])
        assertEquals("leftright", fake.text())
        assertEquals("", drafts.note.value.text)
    }

    @Test fun sendDoesNotSpendAChangedRootAfterAnEditAcknowledgement() = runBlocking {
        val fake = FakeGateway()
        val drafts = SessionDrafts(ReviewGateway(fake), pane, journal())
        val page = ConversationReader(ReviewGateway(fake), pane).apply { poll() }.latest!!.copy(currentRoot = "root-a")
        drafts.observe(page)
        drafts.editMain(TextFieldValue("draft to root a", TextRange(15)))
        fake.duringEdit = { drafts.observe(page.copy(currentRoot = "root-b")) }
        assertEquals("draft or turn changed · press send again", runCatching { drafts.sendMain("direct") }.exceptionOrNull()?.message)
        assertTrue(fake.reservations.isEmpty())
    }

    @Test fun checkingAClaimedSendReadsTheSameReceiptInsteadOfDispatching() = runBlocking {
        val fake = FakeGateway()
        fake.deliveryState = "claimed"
        val file = journal()
        val drafts = SessionDrafts(ReviewGateway(fake), pane, file)
        drafts.observe(ConversationReader(ReviewGateway(fake), pane).apply { poll() }.latest!!)
        assertEquals("claimed", drafts.sendMain("direct").state)
        assertTrue(drafts.mainPending)
        val afterDeath = SessionDrafts(ReviewGateway(fake), pane, file)
        assertEquals("claimed", afterDeath.sendMain("direct").state)
        assertEquals(listOf("PUT", "GET"), fake.calls.filter { it.first.contains("/deliveries/") }.map { it.first.substringBefore(" ") })
        assertEquals(1, fake.reservations.size)
    }

    @Test fun aDurableEditReplySurvivesNewActorAndOnlyUnacceptedWordsAreOfferedBack() = runBlocking {
        val fake = FakeGateway()
        val file = journal()
        val api = ReviewGateway(fake)
        val original = SessionDrafts(api, pane, file)
        original.observe(ConversationReader(api, pane).apply { poll() }.latest!!)
        original.editMain(TextFieldValue("leftright saved", TextRange(15)))
        fake.loseNextEditResponse = true
        assertEquals("response lost", runCatching { original.flush() }.exceptionOrNull()?.message)
        assertEquals("leftright saved", fake.text())
        original.editMain(TextFieldValue("leftright saved future", TextRange(22)))
        fake.remoteEdit((fake.text() + " remote").map { it.toString() })
        fake.activeEpoch = reviewId()
        fake.pid++
        val revived = SessionDrafts(api, pane, file)
        revived.observe(ConversationReader(api, pane).apply { poll() }.latest!!)
        revived.flush()
        assertEquals("leftright saved remote", revived.main.value.text)
        assertEquals(" future", revived.lost.single().segments.single().text)
        val retried = fake.calls.last { it.first.contains("/editor/") }.second!!
        assertEquals(epoch, retried.word("epoch"))
        assertEquals(fake.pid, retried.objectAt("target")!!.objectAt("foreground")!!["pid"]!!.jsonPrimitive.int)
        assertEquals(1, fake.edits.size)
    }

    @Test fun childPreflightPreparesAllCandidatesAndPagesExactUtf8() = runBlocking {
        val text = "x".repeat(CONTEXT_PAGE_BYTES - 1) + "界"
        val raw = text.encodeToByteArray()
        var manifest: JsonObject? = null
        var preflight = 0
        val archive = ReviewTransport { _, method, path, body, query, _ ->
            when (path[0]) {
                "passage-protocol" -> { assertEquals("GET", method); preflight++; """{"gateway":"1","worker":"1"}""" }
                "review-context" -> if (method == "PUT") {
                    val prepared = productJson.parseToJsonElement(body!!).jsonObject
                    assertEquals(1, preflight)
                    val range = prepared.objectAt("range")!!
                    assertNull(range["through"])
                    assertEquals(listOf("later", "earlier"), range["candidates"]!!.jsonArray.map { it.jsonObject.word("item") })
                    buildJsonObject {
                        put("actionId", path[1]); put("source", prepared.getValue("source"))
                        put("range", range); put("destination", prepared.getValue("destination"))
                        put("length", raw.size); put("sha256", sha256(raw))
                        put("citationSha256", "a".repeat(64))
                    }.also { manifest = it }.toString()
                } else {
                    val offset = query.getValue("offset").toInt()
                    buildJsonObject {
                        put("manifest", manifest!!)
                        put("offset", offset)
                        put("page", Base64.getEncoder().encodeToString(raw.copyOfRange(offset, minOf(offset + CONTEXT_PAGE_BYTES, raw.size))))
                        if (offset == 0) put("citationManifest", buildJsonObject { put("citations", JsonArray(emptyList())); put("markers", JsonArray(emptyList())) })
                    }.toString()
                }
                else -> error("unexpected $method $path")
            }
        }
        fun citation(item: String) = ReviewCitation(reviewId(), item,
            listOf(ReviewAnchor(source(item), 0, item.length, "b".repeat(64))), pane.lifetime)
        var saved: ChildDraft? = null
        val child = ChildQuestion(ReviewGateway(archive), pane, null, citation("later")) { saved = it }
        child.question.insert(listOf(ReviewSegment(citation = citation("earlier")), ReviewSegment(text = " why?")))
        child.setup = ChildSetup(machine, "work", "Codex", "acct", "model", "/tmp/example")
        child.includeChat = true
        child.prepare(JsonObject(emptyMap()))
        assertEquals(text, child.preview?.text)
        child.showPage(CONTEXT_PAGE_BYTES)
        assertEquals("", child.preview?.text)
        val revived = ChildQuestion(ReviewGateway(archive), pane, saved, null) { saved = it }
        assertTrue(revived.hasPreparation)
        assertEquals(child.question.value.text, revived.question.value.text)
    }

    @Test fun nextTurnReceiptKeepsItsOwnDeliveryLabel() {
        val receipt = ReviewReceipt(reviewId(), JsonObject(emptyMap()), "digest", "steered", reason = "next_turn")
        assertEquals("sent as next turn · citation link pending", receiptLabel(receipt, "agent"))
        assertEquals("sent as next turn", receiptLabel(receipt.copy(acceptedItem = "next-user-item"), "agent"))
    }

    @Test fun reopenedChildChecksExecutionAndKeepsTheQuestionAfterCapacityRefusal() = runBlocking {
        val aside = reviewId()
        val action = reviewId()
        val input = buildJsonObject { put("scope", "child") }
        val claimed = buildJsonObject { put("state", "unknown") }
        val accepted = buildJsonObject { put("state", "accepted"); put("actualRoot", action); put("acceptedItem", action) }
        fun turn(receipt: JsonObject) = buildJsonObject {
            put("asideId", aside); put("actionId", action); put("input", input); put("receipt", receipt)
            put("launch", buildJsonObject { put("setup", buildJsonObject { put("machine", machine.encoded) }) })
            put("launchReceipt", buildJsonObject { put("state", "created") })
        }.toString()
        val requests = mutableListOf<Pair<String, String>>()
        val transport = ReviewTransport { _, method, path, body, _, _ ->
            requests += method to path.first()
            when {
                method == "GET" && path.first() == "reviews" -> turn(claimed)
                method == "GET" && path == listOf("review-input", action) -> accepted.toString()
                method == "PUT" && path.last() == "receipt" -> {
                    assertEquals(accepted.toString(), body)
                    turn(accepted)
                }
                method == "GET" && path.last() == "result" ->
                    """{"job_id":"$action","state":"failed","actualRoot":"$action","reason":"capacity_refused"}"""
                else -> error("unexpected $method $path")
            }
        }
        val question = LocalText(listOf(ReviewSegment(text = "what changed?")), 13)
        var saved: ChildDraft? = null
        val child = ChildQuestion(ReviewGateway(transport), pane, ChildDraft(question, aside, action, confirmed = true), null) { saved = it }
        child.checkResult { null }
        assertEquals(listOf("GET" to "reviews", "GET" to "review-input", "PUT" to "reviews", "GET" to "review-input"), requests)
        assertEquals(question, saved?.question)
        assertEquals(false, saved?.confirmed)
        assertTrue(saved?.aside != aside && saved?.action != action)
    }

    @Test fun reopenedChildCanReviseARefusedInputWithoutReplayingIt() = runBlocking {
        val aside = reviewId()
        val action = reviewId()
        val setup = ChildSetup(machine, "work", "Codex", "acct", "model", "/tmp/example")
        val input = buildJsonObject { put("scope", "child") }
        val refused = buildJsonObject { put("state", "refused"); put("reason", "target_changed") }
        fun turn(receipt: JsonObject? = null) = buildJsonObject {
            put("asideId", aside); put("actionId", action); put("input", input)
            receipt?.let { put("receipt", it) }
            put("launch", buildJsonObject { put("setup", setup.wire(pane.lifetime)) })
            put("launchReceipt", buildJsonObject {
                put("state", "created")
                put("child", buildJsonObject { put("tmuxId", "\$2"); put("identityToken", "child-token"); put("paneId", "%2") })
            })
        }.toString()
        val requests = mutableListOf<Pair<String, String>>()
        val transport = ReviewTransport { _, method, path, body, _, _ ->
            requests += method to path.first()
            when {
                method == "GET" && path.first() == "reviews" -> turn()
                method == "GET" && path == listOf("review-input", action) -> refused.toString()
                method == "PUT" && path.last() == "receipt" -> {
                    assertEquals(refused.toString(), body)
                    turn(refused)
                }
                else -> error("unexpected $method $path")
            }
        }
        val question = LocalText(listOf(ReviewSegment(text = "what changed?")), 13)
        var saved: ChildDraft? = null
        val child = ChildQuestion(ReviewGateway(transport), pane, ChildDraft(question, aside, action, setup, confirmed = true), null) { saved = it }
        child.checkResult { null }
        assertEquals(listOf("GET" to "reviews", "GET" to "review-input", "PUT" to "reviews"), requests)
        assertEquals(question, saved?.question)
        assertEquals(false, saved?.confirmed)
        assertEquals(aside, saved?.aside)
        assertTrue(saved?.action != action)
    }
}
