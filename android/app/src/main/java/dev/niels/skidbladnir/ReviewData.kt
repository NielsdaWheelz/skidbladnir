package dev.niels.skidbladnir

import java.security.MessageDigest
import java.text.BreakIterator
import java.util.UUID
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.put

// Wire for docs/terminal-passages.md. Each type mirrors internal/api/review*.go. Sources and targets
// stay JSON objects: the host compares them field for field, so the phone echoes them byte-faithfully.

internal const val REVIEW_REQUEST_BYTES = 64 * 1024
internal const val REVIEW_PAYLOAD_BYTES = 32 * 1024
internal const val REVIEW_RESPONSE_BYTES = 1024 * 1024
internal const val CONTEXT_PAGE_BYTES = 32 * 1024
internal const val PROMPT_CHARS = 120_000
private const val PROMPT_REQUEST_BYTES = 3 * 6 * PROMPT_CHARS + REVIEW_REQUEST_BYTES
private const val PROMPT_RESPONSE_BYTES = 5 * 6 * PROMPT_CHARS + REVIEW_REQUEST_BYTES
private const val DELIVERY_RESPONSE_BYTES = 3 * PROMPT_REQUEST_BYTES + REVIEW_REQUEST_BYTES
private const val QUESTION_ANSWER_BYTES = 6 * (REVIEW_PAYLOAD_BYTES + QUESTION_FILE_COUNT * (255 + 255 + 128)) +
    12 * QUESTION_FILE_COUNT * (255 + 1000) + REVIEW_REQUEST_BYTES
internal const val PROMPT_LIMIT_NOTICE = "Message limit is 120,000 characters after expanding quotes"

internal fun Char.isPromptSpace(): Boolean = this == '\uFEFF' || this in '\t'..'\r' || Character.isSpaceChar(this)

internal fun promptProblem(text: String): String? = when {
    '\u0000' in text -> "Remove the null character from the message"
    text.trim(Char::isPromptSpace).length > PROMPT_CHARS -> PROMPT_LIMIT_NOTICE
    else -> null
}

internal fun promptEditProblem(text: String, previous: () -> String): String? {
    val problem = promptProblem(text)
    if (problem == PROMPT_LIMIT_NOTICE && text.trim(Char::isPromptSpace).length < previous().trim(Char::isPromptSpace).length) return null
    return problem
}

internal fun reviewId(): String = UUID.randomUUID().toString()
internal fun sha256(bytes: ByteArray): String = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
internal fun reviewDigest(value: String): String = sha256(value.encodeToByteArray())

internal val SessionLifetime.reviewHandle: String
    get() = "t-" + reviewDigest(productJson.encodeToString(if (conversationId == null)
        listOf("skid-terminal-handle", machine.encoded, tmuxId, identityToken) else listOf("skid-conversation-handle", machine.encoded, conversationId))).take(16)

/** One pane of one session lifetime: the address every passage read and write names. */
@Serializable internal data class PaneRef(val lifetime: SessionLifetime, val paneId: String) {
    fun wire() = buildJsonObject {
        if (lifetime.conversationId != null) put("conversationId", lifetime.conversationId)
        else {
            put("tmuxId", lifetime.tmuxId)
            put("identityToken", lifetime.identityToken)
            put("paneId", paneId)
        }
    }

    fun matches(actor: JsonObject?): Boolean {
        val session = actor?.objectAt("session") ?: return false
        val ref = runCatching { productJson.decodeFromJsonElement<SessionLifetime>(session) }.getOrNull()
        return ref == lifetime && actor.word("paneId").orEmpty() == paneId
    }
}

internal val SessionTarget.pane get() = PaneRef(lifetime, session.activePaneId)

@Serializable internal data class ReviewConversation(val provider: String, val account: String, val thread: String)
@Serializable internal data class ReviewAnchor(val source: JsonObject, val startByte: Int, val endByte: Int,
    val prefixDigest: String? = null, val text: String? = null)
@Serializable internal data class ReviewCitation(val id: String, val text: String, val parts: List<ReviewAnchor>,
    val route: SessionLifetime, val workId: String? = null)
@Serializable internal data class ReviewSeek(val parts: List<ReviewAnchor>, val seal: Boolean = false,
    val continuation: String? = null, val cancel: Boolean = false)
@Serializable internal data class ReviewQuestionField(val ordinal: Int, val question: String,
    val choices: List<String> = emptyList(), val allowsAttachments: Boolean = false)
@Serializable internal data class ReviewQuestionAnswer(val ordinal: Int, val values: List<String>,
    val attachments: List<ReviewAttachment> = emptyList())
@Serializable internal enum class MessageQuestionState {
    @SerialName("sent") Sent, @SerialName("superseded") Superseded, @SerialName("removed") Removed,
    @SerialName("claimed") Claimed, @SerialName("queued") Queued, @SerialName("dismissed") Dismissed,
    @SerialName("refused") Refused, @SerialName("unknown") Unknown,
}

internal fun messageQuestionOutcome(state: MessageQuestionState, sentConfirmed: Boolean): String? = when (state) {
    MessageQuestionState.Sent -> if (sentConfirmed) "Answer sent" else null
    MessageQuestionState.Queued -> "Answer queued"
    MessageQuestionState.Superseded -> "answer edited before sending"
    MessageQuestionState.Removed -> "answer removed from queue"
    MessageQuestionState.Dismissed -> "Dismissed without answering"
    MessageQuestionState.Refused -> "Answer not sent"
    MessageQuestionState.Claimed, MessageQuestionState.Unknown -> null
}

@Serializable internal data class ReviewMessageQuestion(
    val id: String, val workId: String, val message: String, val fields: List<ReviewQuestionField>,
    val allowsAttachments: Boolean = false, val status: MessageQuestionState? = null, val answers: List<ReviewQuestionAnswer> = emptyList(),
    val answerRoot: String? = null, val reason: String? = null,
) {
    fun validOpen() = requestUuid.matches(id) && workId.isNotEmpty() && workId.encodeToByteArray().size <= 256 &&
        '\u0000' !in workId && message.isNotEmpty() && fields.isNotEmpty() &&
        fields.withIndex().all { (index, field) -> field.ordinal == index && field.question.isNotEmpty() && field.choices.none(String::isEmpty) } &&
        status == null && answers.isEmpty() && answerRoot.isNullOrEmpty() && reason.isNullOrEmpty()
}
@Serializable internal data class ReviewSegment(val text: String? = null, val citation: ReviewCitation? = null,
    val pullRequest: PullRequestContext? = null, val reviewComment: ReviewComment? = null)
@Serializable internal data class ReviewCodeLine(val side: String, val line: Int)
/** Where a native item holds one file's patch, in bytes of the original block. A plain side has no patch markers. */
@Serializable internal data class ReviewCodeFile(val startByte: Int = 0, val endByte: Int = 0, val path: String = "",
    val oldPath: String = "", val plainSide: String = "")

private val codeQuoteId = Regex("[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}")
private val codeRevision = Regex("[0-9a-f]{64}")
internal const val CODE_NOTE_CHARS = 16_000

/** Go's unicode.IsSpace, which decides whether the host calls a note blank. */
private fun Char.isGoSpace() = this in '\t'..'\r' || this == ' ' || this == '\u0085' || this == ' ' || this == ' ' ||
    this in ' '..' ' || this == ' ' || this == ' ' || this == ' ' || this == ' ' || this == '　'

/** Why the host would refuse this note on selected lines, or null. Mirrors Go's validCodeNote. */
internal fun codeNoteProblem(note: String): String? = when {
    note.all { it.isGoSpace() } -> "Write a note to add these lines"
    '\u0000' in note -> "Remove the null character from the note"
    note.length > CODE_NOTE_CHARS -> "Note limit is 16,000 characters"
    else -> null
}

/**
 * Lines the host verified at [revision] when they were added. The excerpt and note never follow later edits.
 * [source] stays the host's object: it is echoed whole, and its `code` member reopens the reader that showed the lines.
 * Mirrors internal/api/review_comment.go; [label] and [prompt] match its Label and Prompt byte for byte.
 */
@Serializable internal data class ReviewComment(val id: String, val workspace: String = "", val repository: String = "",
    val source: JsonObject, val revision: String, val path: String, val oldPath: String? = null,
    val start: ReviewCodeLine, val end: ReviewCodeLine, val excerpt: String, val comment: String = "") {
    fun valid(): Boolean {
        fun relative(p: String) = p.split('/').none { it.isEmpty() || it == "." || it == ".." } && p.none(Char::isISOControl)
        if (!codeQuoteId.matches(id) || !codeRevision.matches(revision) || !workspace.startsWith('/') ||
            repository.isNotEmpty() && !repository.startsWith('/') || !relative(path) || !oldPath.isNullOrEmpty() && !relative(oldPath) ||
            start.line <= 0 || end.line <= 0 || codeNoteProblem(comment) != null || '\u0000' in excerpt || excerpt.length > 32_000) return false
        val sides = setOf(start.side, end.side)
        return when (source.word("kind")) {
            "working-file" -> sides == setOf("file") && end.line >= start.line
            "diff", "checkout" -> sides.all { it == "old" || it == "new" } && (sides.size == 2 || end.line >= start.line)
            "item" -> sides.all { it == "old" || it == "new" } && (sides.size == 2 || end.line >= start.line) &&
                listOf("thread", "turn", "item").none { source.word(it).isNullOrEmpty() }
            else -> false
        }
    }

    private fun label(path: String): String {
        if (start.side != end.side) return "$path · ${start.side} ${start.line} → ${end.side} ${end.line}"
        val side = if (start.side == "file") "" else "${start.side} "
        return if (start.line == end.line) "$path · ${side}line ${start.line}" else "$path · ${side}lines ${start.line}–${end.line}"
    }

    /** `src/parser.py · old lines 18–20`; a working file names no side, and old lines name the old path. */
    fun label() = label(if (start.side == "old" && !oldPath.isNullOrEmpty()) oldPath else path)

    /** [label] with only the file's name, for a phone-width chip. */
    fun chip() = label((if (start.side == "old" && !oldPath.isNullOrEmpty()) oldPath else path).substringAfterLast('/'))

    /** The words the agent receives, and the bytes the host's receipt reserves for this segment. */
    fun prompt() = buildString {
        append(label()).append("\nworkspace ").append(workspace)
        if (repository.isNotEmpty()) append("\nrepository ").append(repository)
        append("\nsource ").append(source.word("kind").orEmpty())
        for (key in listOf("scope", "baseOid", "turn", "item")) source.word(key)?.takeIf(String::isNotEmpty)?.let { append(' ').append(it) }
        append("\nrevision ").append(revision)
        if (!oldPath.isNullOrEmpty() && oldPath != path) append('\n').append(oldPath).append(" → ").append(path)
        val count = excerpt.count { it == '\n' } + 1
        append("\nexcerpt · ").append(count).append(if (count == 1) " line" else " lines")
        append('\n').append(excerpt).append("\ncomment\n").append(comment).append('\n')
    }
}
@Serializable internal data class ReviewRecalledInput(val actionId: String,
    val threadReferences: List<ReviewThreadReference> = emptyList(), val freshContext: Boolean = false)
@Serializable internal data class ReviewRestoredFiles(val edit: String, val source: String, val files: List<ReviewAttachment>, val removed: List<Int> = emptyList())
@Serializable internal data class ReviewPromptEdit(val attachmentCount: Int = 0, val restoreFiles: Boolean = false)
@Serializable internal data class ReviewEditor(val id: String, val revision: Long, val segments: List<ReviewSegment>,
    val pending: String? = null, val pendingClaimed: Boolean = false, val unknownAction: String? = null,
    val restoredFiles: List<ReviewRestoredFiles> = emptyList(), val recalledInput: ReviewRecalledInput? = null, val threadReferences: List<ReviewThreadReference> = emptyList())
@Serializable internal data class ReviewEditorUpload(val upload: String, val files: List<ReviewAttachment>)
@Serializable internal data class ReviewEditorEdit(val target: JsonObject, val epoch: String, val editor: String,
    val expectedRevision: Long, val start: Int, val end: Int, val caret: Int, val segments: List<ReviewSegment>,
    val requireIdle: Boolean = false, val threadReferences: List<ReviewThreadReference> = emptyList(),
    val attach: ReviewEditorUpload? = null, val removeAttachment: ReviewAttachmentSource? = null)
@Serializable internal data class ReviewEditorResult(val state: String, val editor: ReviewEditor, val caret: Int, val appliedRevision: Long? = null)
@Serializable internal data class ReviewBindingItem(val turn: String, val item: String)
/** A sent message's accepted user item and the numbered citations it carried, the same on every device. */
@Serializable internal data class ReviewBinding(val turn: String, val item: String, val actionId: String,
    val citations: List<ReviewCitation>, val markers: List<Int>)
@Serializable internal data class ReviewBindingAside(val home: SessionLifetime, val asideId: String, val receipt: ReviewReceipt)
@Serializable internal data class ReviewBindingResponse(val bindings: List<ReviewBinding>,
    val asides: List<ReviewBindingAside> = emptyList(), val conflicts: List<ReviewBindingItem> = emptyList())
@Serializable internal data class ReviewModels(val profile: String, val account: String, val models: List<String>)
@Serializable private data class PassageSupport(val gateway: String, val worker: String? = null,
    val managedGateway: String? = null, val managedWorker: String? = null)
@Serializable internal data class ReviewItemDetail(val sourceThreadId: String, val sourceItemId: String, val revision: String)

internal data class ReviewPlanExport(val filename: String, val markdown: String)
@Serializable internal data class ReviewPlanExportPage(val filename: String, val length: Int, val sha256: String,
    val offset: Int, val data: String)

@Serializable internal data class ReviewTemplate(val label: String, val text: String)
@Serializable internal data class ReviewFigure(val kind: String, val ordinal: Int, val label: String)
@Serializable internal data class ReviewFigurePage(val kind: String, val ordinal: Int, val status: String,
    val mimeType: String = "", val length: Int = 0, val sha256: String = "", val offset: Int = 0,
    val data: String = "", val reason: String = "", val superseded: Boolean = false)
@Serializable internal enum class ReviewRole {
    @SerialName("prompt") Prompt, @SerialName("reply") Reply, @SerialName("step") Step,
}

@Serializable internal enum class ReviewStepState {
    @SerialName("running") Running, @SerialName("done") Done, @SerialName("failed") Failed,
    @SerialName("declined") Declined, @SerialName("stopped") Stopped, @SerialName("unknown") Unknown,
}

@Serializable internal enum class ReviewTimeSource {
    @SerialName("provider") Provider, @SerialName("observed") Observed,
}

@Serializable internal data class ReviewActor(val kind: String, val name: String = "", val device: String = "")
@Serializable internal data class ReviewAt(val value: String, val source: ReviewTimeSource)
@Serializable internal data class ReviewDuration(val millis: Long, val source: ReviewTimeSource)
@Serializable internal data class ReviewCount(val value: Int, val unit: String)
@Serializable internal data class ReviewPlanProgress(val current: Int, val total: Int)
@Serializable internal data class ReviewByteRange(val startByte: Int, val endByte: Int)
@Serializable internal data class ReviewStep(val id: String, val verb: String = "", @SerialName("object") val objectLabel: String = "",
    val state: ReviewStepState? = null, val actor: ReviewActor? = null, val at: ReviewAt? = null,
    val took: ReviewDuration? = null, val count: ReviewCount? = null, val plan: ReviewPlanProgress? = null,
    val exit: Int? = null, val added: Int? = null, val removed: Int? = null, val paths: List<String> = emptyList(),
    val body: ReviewByteRange? = null, val input: ReviewByteRange? = null, val output: ReviewByteRange? = null,
    val diff: ReviewByteRange? = null, val child: String? = null, val request: String? = null,
    val directory: String? = null, val sandbox: String? = null, val raw: ReviewItemDetail? = null)
@Serializable internal data class ReviewBlock(val id: String, val source: JsonObject, val visibleText: String,
    val role: ReviewRole? = null, val step: ReviewStep? = null, val unplaced: Boolean = false,
    val startByte: Int = 0, val codeIndex: Int = 0, val codeFiles: List<ReviewCodeFile> = emptyList(),
    val sealed: Boolean = false, val workId: String? = null, val moreInItem: Boolean = false,
    val figures: List<ReviewFigure> = emptyList(), val figure: ReviewFigurePage? = null,
    val shellCommands: List<ReviewShellCommand> = emptyList(), val linkedFiles: List<LinkedFileLink> = emptyList(),
    val linkedFileNotice: String = "",
    val messageQuestion: ReviewMessageQuestion? = null,
    val templates: List<ReviewTemplate> = emptyList(), val mcpApp: ReviewMCPApp? = null,
    val editFromHere: ReviewPromptEdit? = null, val detail: ReviewItemDetail? = null, val editFiles: List<String> = emptyList(), val planExport: ReviewPlanExportPage? = null)
@Serializable internal data class ReviewCommand(val name: String, val description: String? = null, val argumentHint: String? = null)

/** A managed conversation window: `POST /v1/review-pages` with exactly one of latest, cursor, seek or detail. */
@Serializable internal data class QueuedMessage(val text: String, val digest: String,
    val richEdit: Boolean = false, val attachments: List<ReviewAttachment> = emptyList(),
    val threadReferences: List<ReviewThreadReference> = emptyList(), val model: String = "", val models: List<String> = emptyList())

@Serializable internal data class WorkflowIssueLink(val scope: String, val displayKey: String, val title: String, val url: String)

@Serializable internal data class ResumeCompaction(val item: String, val turn: String, val usedTokens: Long, val updatedAt: String)

@Serializable internal data class WorktreeHandoffOrigin(
    val id: String, val from: JsonObject, val epoch: String, val editorId: String,
)

@Serializable internal data class ConversationPage(
    val session: SessionLifetime,
    val workId: String? = null,
    val workInspection: ReviewWorkInspection? = null,
    val queuedMessage: QueuedMessage? = null,
    val tabLabel: String = "",
    val workspaceCwd: String? = null,
    val worktreeHandoff: WorktreeHandoffOrigin? = null,
    val target: JsonObject? = null,
    val conversation: ReviewConversation? = null,
    val olderCursor: String? = null,
    val newerCursor: String? = null,
    val epoch: String? = null,
    val revision: String? = null,
    val baseRevision: String? = null,
    val retainBlocks: Int? = null,
    val gaps: List<String> = emptyList(),
    val reset: Boolean = false,
    val unchanged: Boolean = false,
    val currentRoot: String? = null,
    val model: String? = null,
    val activity: String? = null,
    val lifecycle: ConversationVisibility? = null,
    val resumeCompaction: ResumeCompaction? = null,
    val issues: List<WorkflowIssueLink> = emptyList(),
    val modes: List<String> = emptyList(),
    val unavailableModes: Map<String, String> = emptyMap(),
    val editorRevision: Long = 0,
    val editor: ReviewEditor? = null,
    val awaiting: AwaitingRequests = AwaitingRequests(),
    val seekState: String? = null,
    val continuation: String? = null,
    val citation: ReviewCitation? = null,
    val capabilities: List<String> = emptyList(),
    val environmentId: String? = null,
    val attachmentTypes: Map<String, List<String>> = emptyMap(),
    val attachmentLimits: List<ReviewAttachmentLimits> = emptyList(),
    val recalledNotes: List<String> = emptyList(),
    val omittedBefore: Boolean = false,
    val blocks: List<ReviewBlock> = emptyList(),
    val work: List<ReviewWork> = emptyList(),
    val availableActions: List<ReviewAvailableAction> = emptyList(),
    val commands: List<ReviewCommand> = emptyList(),
    val readRevision: String? = null,
    val usageLimits: ProfileQuota? = null,
)

@Serializable internal data class ReviewControls(val target: JsonObject, val activity: String,
    val currentRoot: String? = null, val editorRevision: Long? = null, val availableModes: List<String>? = null,
    val unavailableModes: Map<String, String> = emptyMap(), val commands: List<ReviewCommand> = emptyList(),
    val awaiting: AwaitingRequests = AwaitingRequests())

internal fun String.modeUnavailableLabel() = when (this) {
    "send_unverified" -> "sending is unverified for this build"
    "steer_unverified" -> "steering is unverified for this build"
    "queue_unverified" -> "queueing is unverified for this build"
    "previous_queue_unconfirmed" -> "previous queue outcome is unknown"
    "session_unavailable" -> "session is unavailable"
    "claude_goal_pause_unavailable" -> "claude goals cannot pause or resume · use /goal clear"
    "goal_control_unavailable" -> "this session has no available goal control for that request"
    "compaction_instructions_unsupported" -> "codex accepts /compact without instructions"
    "compaction_history_unavailable" -> "conversation history unavailable · reconnect to compact"
    "queue_command_changed" -> "recall this message to change it into a different command"
    "queue_quote_changed" -> "keep each code quote exactly as queued · recall this message to remove or replace one"
    "start_a_conversation_before_compacting" -> "send a message before compacting"
    "compaction_unavailable" -> "this agent cannot compact this conversation"
    "compaction_in_progress" -> "compacting · queue a message for the next turn"
    "wait_for_current_turn" -> "wait for the current turn"
    "dialog" -> "agent needs an answer"
    "busy" -> "agent is busy"
    else -> this
}
@Serializable internal data class ReviewReceipt(val actionId: String, val target: JsonObject, val digest: String,
    val state: String, val epoch: String? = null, val actualRoot: String? = null, val reason: String? = null,
    val acceptedItem: String? = null, val nativeId: String? = null, val savedForkRoot: String? = null) {
    val settlesMessage: Boolean get() = state in setOf(
        "applied", "accepted", "steered", "queued", "refused", "failed", "interrupted", "invalid", "conflict",
    )
    val queueRecalled: Boolean get() = state == "interrupted" && reason == "queue_recalled"

    fun label(destination: String): String {
        if (queueRecalled) return "recalled"
        if (state == "interrupted" && reason == "queue_removed") return "removed from queue"
        val outcome = when (state) {
            "accepted" -> if (reason == "next_turn") "sent as next turn" else "accepted by $destination"
            "steered" -> if (reason == "next_turn") "sent as next turn" else "steered turn ${actualRoot.orEmpty()}"
            "queued" -> "queued for next turn"
            "inserted" -> "inserted as text"
            "unknown" -> if (reason == "previous_goal_cleared_new_goal_unconfirmed") {
                "previous goal cleared · new goal unconfirmed · inspect $destination"
            } else "delivery unknown · inspect $destination"
            "refused" -> "refused by $destination"
            "claimed" -> "delivery claimed · awaiting outcome"
            "applied" -> reason ?: "applied by $destination"
            "failed" -> "delivery failed"
            "interrupted" -> "delivery interrupted"
            "invalid" -> "invalid request"
            "conflict" -> "delivery conflict"
            else -> "awaiting receipt from $destination"
        }
        return if (state in setOf("refused", "failed", "interrupted", "invalid", "conflict") && !reason.isNullOrBlank()) {
            "$outcome · ${reason.modeUnavailableLabel()}"
        } else outcome
    }
}
@Serializable internal data class ReviewDelivery(val id: String, val digest: String, val input: JsonObject,
    val receipt: ReviewReceipt? = null, val editedQueue: QueuedMessage? = null, val recalledNote: List<ReviewSegment>? = null, val refusedNote: List<ReviewSegment>? = null)

internal fun JsonObject.word(key: String): String? = (this[key] as? JsonPrimitive)?.content
internal fun JsonObject.objectAt(name: String) = this[name] as? JsonObject

internal class ReviewCallFailure(
    val status: Int?, message: String, val wireCode: String? = null, val notSent: Boolean = false, val transport: Boolean = false,
) : Exception(message) {
    val missing: Boolean get() = status == 404 && wireCode == "ReviewNotFound"
}

// Each hop resolves its own paired machine. Read errors and ambiguous writes remain
// distinguishable from an authenticated "no such action" at the destination.
internal class ReviewGateway(private val credential: (MachineHandle) -> MachineCredential?, directory: java.io.File, app: kotlinx.coroutines.CoroutineScope) {
    val triage = ConversationTriage(this, directory, app)
    internal fun paired(machine: MachineHandle): MachineCredential =
        credential(machine)?.takeIf { it.machine.origin != null } ?: throw ReviewCallFailure(null, "machine unavailable", notSent = true)

    suspend inline fun <reified T> read(machine: MachineHandle, method: String, path: List<String>,
        body: JsonObject? = null, query: Map<String, String> = emptyMap(), conflictBody: Boolean = false, lifecycle: Boolean = false): T =
        productJson.decodeFromString<T>(request(machine, method, path, body, query, conflictBody, lifecycle))

    suspend fun request(machine: MachineHandle, method: String, path: List<String>, body: JsonObject? = null,
        query: Map<String, String> = emptyMap(), conflictBody: Boolean = false, lifecycle: Boolean = false): String {
        val encoded = body?.toString()
        val editor = path.size in 5..6 && path.first() == "sessions" && path[2] == "managed" && path[3] == "editor"
        val delivery = path.size == 4 && path.first() == "reviews" && path[2] == "deliveries"
        val queueEdit = path.size == 2 && path.first() == "review-input" && body?.objectAt("action")?.word("operation") == "queue.edit"
        val nativeRequest = path.size == 4 && path[2] == "managed" && (path.last() == "request-answer" || path.last() == "request-observe")
        val requestLimit = when {
            nativeRequest && path.last() == "request-answer" ||
                path.size == 6 && path[2] == "managed" && path[3] == "message-questions" && path.last() == "answer" -> QUESTION_ANSWER_BYTES
            editor || delivery || queueEdit -> PROMPT_REQUEST_BYTES
            else -> REVIEW_REQUEST_BYTES
        }
        if (encoded != null && encoded.encodeToByteArray().size > requestLimit) {
            throw ReviewCallFailure(413, "Request exceeds the ${requestLimit / 1024} KiB transport limit", "RequestTooLarge", notSent = true)
        }
        val responseLimit = when {
            nativeRequest -> REQUEST_RECEIPT_LIMIT
            delivery -> DELIVERY_RESPONSE_BYTES
            path == listOf("review-pages") && body?.word("kind") == "attachment-preview" -> 2 * CONTEXT_PAGE_BYTES
            path == listOf("review-pull-requests") && body?.containsKey("selection") == true -> PROMPT_RESPONSE_BYTES
            editor || path == listOf("review-pages") || path == listOf("review-input-history") -> PROMPT_RESPONSE_BYTES
            else -> REVIEW_RESPONSE_BYTES
        }
        return when (val result = GatewayClient.call(paired(machine), method, listOf(if (lifecycle) "v2" else "v1") + path, encoded, null, { it },
            query = query, client = GatewayClient.reviewHttp, maximumResponseBytes = responseLimit,
            conflictBody = conflictBody, linkedFileRead = method == "POST" && body?.objectAt("linkedFile") != null &&
                (path == listOf("review-pages") || path == listOf("app-history")))) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> throw result.failure.reviewCallFailure()
        }
    }

    suspend fun hostAdvertisement(machine: MachineHandle): HostAdvertisement =
        when (val result = GatewayClient.readHostAdvertisement(paired(machine))) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> throw result.failure.reviewCallFailure()
        }

    suspend fun readLifecyclePage(target: LifecycleLiveTarget, body: JsonObject, storeIncarnation: String? = null): ConversationPage {
        val encoded = body.toString()
        if (encoded.encodeToByteArray().size > REVIEW_REQUEST_BYTES) {
            throw ReviewCallFailure(413, "request exceeds the review transport limit", "RequestTooLarge", notSent = true)
        }
        val path = listOf("v2", "instances", target.address.instance, "review-pages")
        return when (val result = GatewayClient.call(paired(target.address.host), "POST", path, encoded, 200,
            { productJson.decodeFromString<ConversationPage>(it) }, client = GatewayClient.reviewHttp,
            query = storeIncarnation?.let { mapOf("storeIncarnation" to it) }.orEmpty(),
            maximumResponseBytes = PROMPT_RESPONSE_BYTES, linkedFileRead = body.objectAt("linkedFile") != null, lifecycleTarget = target)) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> throw result.failure.forStoreBoundVisit(storeIncarnation).reviewCallFailure()
        }
    }

    suspend fun requirePassages(machine: MachineHandle, worker: Boolean = false) {
        val support = try {
            read<PassageSupport>(machine, "GET", listOf("passage-protocol"))
        } catch (failure: ReviewCallFailure) {
            if (failure.status !in setOf(404, 405)) throw failure
            throw ReviewCallFailure(409, "update this machine's gateway", "PassageProtocolMismatch")
        }
        if (support.gateway != "1") throw ReviewCallFailure(409, "update this machine's gateway", "PassageProtocolMismatch")
        if (worker && support.worker != "1") throw ReviewCallFailure(409, "update the managed worker on this machine", "PassageWorkerMismatch")
    }

    suspend fun requireManagedSession(machine: MachineHandle) {
        val support = read<PassageSupport>(machine, "GET", listOf("passage-protocol"))
        if (support.managedGateway != MANAGED_SESSION_PROTOCOL || support.managedWorker != MANAGED_SESSION_PROTOCOL) {
            throw ReviewCallFailure(409, "Update this machine's gateway and managed worker", "ManagedSessionProtocolMismatch")
        }
    }

    suspend fun models(machine: MachineHandle, profile: String, account: String): List<String> {
        val result = read<ReviewModels>(machine, "GET", listOf("review-models", profile), query = mapOf("account" to account))
        if (result.profile != profile || result.account != account) throw ReviewCallFailure(null, "model catalogue changed")
        return result.models
    }
}

internal fun GatewayFailure.reviewCallFailure(): ReviewCallFailure =
    ReviewCallFailure((this as? GatewayFailure.Api)?.httpStatus, gatewayFailureMessage(this),
        (this as? GatewayFailure.Api)?.wireCode, gatewayRefusedBeforeDispatch(this), this == GatewayFailure.Transport)

internal fun checkReviewPayload(text: String) {
    if (text.encodeToByteArray().size > REVIEW_PAYLOAD_BYTES) throw ReviewCallFailure(413, "expanded input exceeds 32 kib")
}

/** Grapheme boundaries. java.text follows the platform icu on android and extended clusters on the jvm. */
internal fun graphemes(text: String): List<String> {
    val it = BreakIterator.getCharacterInstance().apply { setText(text) }
    val out = mutableListOf<String>()
    var start = it.first()
    var end = it.next()
    while (end != BreakIterator.DONE) { out += text.substring(start, end); start = end; end = it.next() }
    return out
}

internal fun snapToGrapheme(text: String, offset: Int, forward: Boolean): Int {
    val it = BreakIterator.getCharacterInstance().apply { setText(text) }
    val at = offset.coerceIn(0, text.length)
    return if (it.isBoundary(at)) at else if (forward) it.following(at) else it.preceding(at)
}
