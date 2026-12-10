package dev.niels.skidbladnir

import java.util.logging.Logger
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.descriptors.SerialDescriptor
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonDecoder
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

internal const val REQUESTS_CAPABILITY = "requests/1"
private const val REQUEST_LIMIT = 256 * 1024
internal const val REQUEST_RECEIPT_LIMIT = 16 * 1024
private const val LINE_LIMIT = 1024
private const val CHOICE_LABEL_LIMIT = 4 * 1024
internal val requestUuid = Regex("[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}")
private val requestId = Regex("[a-zA-Z0-9_.-]{1,64}")
private val requestNumber = Regex("-?(0|[1-9][0-9]*)(\\.[0-9]+)?([eE][+-]?[0-9]+)?")
internal val requestJson = Json

private fun displayControl(c: Int) = when (Character.getType(c)) {
    Character.CONTROL.toInt(), Character.FORMAT.toInt(), Character.LINE_SEPARATOR.toInt(),
    Character.PARAGRAPH_SEPARATOR.toInt(), Character.SURROGATE.toInt() -> true
    else -> false
}

private fun String.displayText(limit: Int, multiline: Boolean = false): Boolean =
    encodeToByteArray().size <= limit && codePoints().allMatch { c ->
        multiline && (c == '\t'.code || c == '\n'.code) || !displayControl(c)
    }

private fun String.displayName() = isNotEmpty() && displayText(256)
private fun String.workId() = isNotEmpty() && encodeToByteArray().size <= 256 && '\u0000' !in this
internal fun String.answerText() = '\u0000' !in this && encodeToByteArray().size <= REVIEW_PAYLOAD_BYTES
internal fun String.numberAnswer(integer: Boolean) = length <= 64 && requestNumber.matches(this) &&
    (!integer || none { it in ".eE" })

@Serializable internal data class Requester(val work: String, val label: String) {
    fun valid() = (work.isEmpty() || work.workId() && work.displayText(256)) && label.displayName()
}

@Serializable internal data class RequestDisplay(val summary: String, val context: String,
    val preview: List<String> = emptyList(), val details: String) {
    fun valid() = summary.isNotEmpty() && summary.displayText(LINE_LIMIT) && context.displayText(LINE_LIMIT) &&
        preview.size <= 3 && preview.all { it.isNotEmpty() && it.displayText(LINE_LIMIT) } && details.displayText(REQUEST_LIMIT, true)
}

@Serializable internal enum class RequestOptionKind(val leads: Boolean = false) {
    @SerialName("allow_once") AllowOnce(true), @SerialName("allow_always") AllowAlways,
    @SerialName("reject_once") RejectOnce(true), @SerialName("reject_always") RejectAlways,
    @SerialName("stop") Stop(true), @SerialName("other") Other,
}

@Serializable internal data class RequestOption(val id: String, val kind: RequestOptionKind, val label: String, val note: Boolean) {
    fun valid() = requestId.matches(id) && label.isNotEmpty() && label.displayText(CHOICE_LABEL_LIMIT)
}

private fun List<RequestOption>.validOptions() = all(RequestOption::valid) && map { it.id }.toSet().size == size

internal sealed interface RequestBody {
    @Serializable data class Approval(val operation: JsonObject, val options: List<RequestOption>) : RequestBody {
        fun valid() = options.isNotEmpty() && options.validOptions() && (options.first().kind.leads || options.none { it.kind.leads })
    }
    @Serializable data class Question(val fields: List<NativeQuestionField>, val exits: List<RequestOption> = emptyList()) : RequestBody {
        fun valid() = fields.isNotEmpty() && fields.map { it.id }.toSet().size == fields.size &&
            exits.validOptions() && exits.none { it.kind == RequestOptionKind.AllowOnce || it.kind == RequestOptionKind.AllowAlways }
    }
}

@Serializable(with = ReviewRequestCodec::class)
internal data class ReviewRequest(val handle: String, val requester: Requester, val display: RequestDisplay, val body: RequestBody)

internal fun ReviewRequest.openLink(): String? {
    val op = (body as? RequestBody.Approval)?.operation ?: return null
    if (op.word("kind") != "url") return null
    val url = (op.objectAt("url")?.get("url") as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return null
    val scheme = url.substringBefore("://")
    val authority = url.substringAfter("://", "").takeWhile { it !in "/?#" }
    return url.takeIf { (scheme.equals("http", ignoreCase = true) || scheme.equals("https", ignoreCase = true)) &&
        authority.isNotBlank() && it.displayText(REQUEST_LIMIT) }
}

/** Native command and input text belongs in the scrollable card, not a compact summary. */
internal fun ReviewRequest.fullOperationLine(): String? {
    val op = (body as? RequestBody.Approval)?.operation ?: return null
    val kind = op.word("kind") ?: return null
    val key = when (kind) {
        "command", "stdin" -> "text"
        "network" -> "command"
        else -> return null
    }
    val text = (op.objectAt(kind)?.get(key) as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return null
    if (text.isEmpty()) return null
    val line = buildString {
        if (kind == "command") append("run ")
        text.codePoints().forEachOrdered { c ->
            if (displayControl(c) && c != '\n'.code) append("\\u{").append(c.toString(16)).append('}')
            else appendCodePoint(c)
        }
    }
    return line.takeUnless { it == display.summary }
}

@Serializable private data class RequestDocument(val handle: String, val requester: Requester, val display: RequestDisplay,
    val kind: String, val approval: RequestBody.Approval? = null, val question: RequestBody.Question? = null)

internal object ReviewRequestCodec : KSerializer<ReviewRequest> {
    override val descriptor = RequestDocument.serializer().descriptor
    override fun deserialize(decoder: Decoder): ReviewRequest {
        val raw = (decoder as JsonDecoder).decodeJsonElement()
        val compact = raw.toString()
        val separators = compact.count { it == '\u2028' || it == '\u2029' }
        // Go's canonical JSON spells these three-byte separators as six-byte escapes.
        require(compact.encodeToByteArray().size + 3 * separators <= REQUEST_LIMIT)
        val doc = requestJson.decodeFromJsonElement<RequestDocument>(raw)
        require(requestUuid.matches(doc.handle) && doc.requester.valid() && doc.display.valid())
        val body = when (doc.kind) {
            "approval" -> requireNotNull(doc.approval).also { require(doc.question == null && it.valid()) }
            "question" -> requireNotNull(doc.question).also { require(doc.approval == null && it.valid()) }
            else -> throw IllegalArgumentException("unknown request kind")
        }
        return ReviewRequest(doc.handle, doc.requester, doc.display, body)
    }
    override fun serialize(encoder: Encoder, value: ReviewRequest) {
        val doc = when (val body = value.body) {
            is RequestBody.Approval -> RequestDocument(value.handle, value.requester, value.display, "approval", approval = body)
            is RequestBody.Question -> RequestDocument(value.handle, value.requester, value.display, "question", question = body)
        }
        encoder.encodeSerializableValue(RequestDocument.serializer(), doc)
    }
}

@Serializable internal data class NativeChoice(val id: String, val label: String, val description: String = "") {
    fun valid() = requestId.matches(id) && label.isNotEmpty() && label.displayText(CHOICE_LABEL_LIMIT) && description.displayText(REQUEST_LIMIT, true)
}

internal sealed interface NativeField {
    val files: Boolean get() = false
    @Serializable data class Choice(val choices: List<NativeChoice>, val multi: Boolean, val other: Boolean,
        val secret: Boolean, val note: Boolean, val attachments: Boolean) : NativeField {
        override val files get() = attachments
        fun valid() = choices.isNotEmpty() && (!secret || other) && choices.all(NativeChoice::valid) &&
            choices.map { it.id }.toSet().size == choices.size
    }
    @Serializable data class Text(val secret: Boolean, val attachments: Boolean) : NativeField {
        override val files get() = attachments
    }
    @Serializable data class Number(val integer: Boolean) : NativeField
    @Serializable data object BooleanField : NativeField
}

@Serializable(with = NativeFieldCodec::class)
internal data class NativeQuestionField(val id: String, val prompt: String, val required: Boolean, val body: NativeField,
    val default: NativeFieldAnswer? = null) {
    fun fits(answer: NativeFieldAnswer): Boolean = when (val shape = body) {
        is NativeField.Choice -> answer is NativeFieldAnswer.Choice &&
            answer.chosen.distinct().size == answer.chosen.size && answer.chosen.all { id -> shape.choices.any { it.id == id } } &&
            (shape.multi || answer.chosen.size + (if (answer.other.isNotEmpty()) 1 else 0) == 1) &&
            (shape.other || answer.other.isEmpty()) && (shape.note || answer.note.isEmpty()) &&
            answer.other.answerText() && answer.note.answerText() && (shape.attachments || answer.files.isEmpty())
        is NativeField.Text -> answer is NativeFieldAnswer.Text && answer.value.answerText() &&
            (shape.attachments || answer.files.isEmpty())
        is NativeField.Number -> answer is NativeFieldAnswer.Number && answer.value.numberAnswer(shape.integer)
        NativeField.BooleanField -> answer is NativeFieldAnswer.BooleanValue
    }
}

@Serializable private data class FieldDocument(val id: String, val prompt: String, val required: Boolean, val kind: String,
    val choice: NativeField.Choice? = null, val text: NativeField.Text? = null, val number: NativeField.Number? = null,
    val boolean: NativeField.BooleanField? = null, val default: JsonObject? = null)

internal object NativeFieldCodec : KSerializer<NativeQuestionField> {
    override val descriptor = FieldDocument.serializer().descriptor
    override fun deserialize(decoder: Decoder): NativeQuestionField {
        val doc = requestJson.decodeFromJsonElement<FieldDocument>((decoder as JsonDecoder).decodeJsonElement())
        require(requestId.matches(doc.id) && doc.prompt.isNotEmpty() && doc.prompt.displayText(REQUEST_LIMIT, true))
        require(listOfNotNull(doc.choice, doc.text, doc.number, doc.boolean).size == 1)
        val body = requireNotNull(when (doc.kind) {
            "choice" -> doc.choice?.takeIf(NativeField.Choice::valid)
            "text" -> doc.text
            "number" -> doc.number
            "boolean" -> doc.boolean
            else -> null
        })
        val field = NativeQuestionField(doc.id, doc.prompt, doc.required, body)
        val default = doc.default?.let {
            require(it.keys == setOf("kind", doc.kind) && it.word("kind") == doc.kind)
            val payload = requireNotNull(it.objectAt(doc.kind))
            fun text(key: String) = (payload[key] as? JsonPrimitive)?.takeIf { value -> value.isString }?.content
            val answer = when (body) {
                is NativeField.Choice -> {
                    require(payload.keys.all { key -> key == "chosen" || key == "other" })
                    val chosen = payload["chosen"]?.let { value -> requestJson.decodeFromJsonElement<List<String>>(value) }.orEmpty()
                    require(chosen == chosen.sorted())
                    NativeFieldAnswer.Choice(chosen, if ("other" in payload) requireNotNull(text("other")) else "", "", emptyList())
                }
                is NativeField.Text -> {
                    require(payload.keys == setOf("value"))
                    NativeFieldAnswer.Text(requireNotNull(text("value")), emptyList())
                }
                is NativeField.Number -> {
                    require(payload.keys == setOf("value"))
                    NativeFieldAnswer.Number(requireNotNull(text("value")))
                }
                NativeField.BooleanField -> {
                    require(payload.keys == setOf("value"))
                    NativeFieldAnswer.BooleanValue(requireNotNull((payload["value"] as? JsonPrimitive)?.takeUnless { value -> value.isString }?.booleanOrNull))
                }
            }
            require(field.fits(answer))
            answer
        }
        return field.copy(default = default)
    }
    override fun serialize(encoder: Encoder, value: NativeQuestionField) {
        val (id, prompt, required, body) = value
        val doc = when (body) {
            is NativeField.Choice -> FieldDocument(id, prompt, required, "choice", choice = body)
            is NativeField.Text -> FieldDocument(id, prompt, required, "text", text = body)
            is NativeField.Number -> FieldDocument(id, prompt, required, "number", number = body)
            NativeField.BooleanField -> FieldDocument(id, prompt, required, "boolean", boolean = NativeField.BooleanField)
        }
        encoder.encodeSerializableValue(FieldDocument.serializer(), doc.copy(default = value.default?.wire()))
    }
}

@Serializable(with = AwaitingCodec::class) internal data class AwaitingRequests(
    val requests: List<ReviewRequest> = emptyList(), val messageQuestions: List<ReviewMessageQuestion> = emptyList(), val unshown: Long = 0,
)

@Serializable private data class AwaitingDocument(val requests: List<JsonElement> = emptyList(),
    val messageQuestions: List<JsonElement> = emptyList(), val unshown: Long = 0)

internal object AwaitingCodec : KSerializer<AwaitingRequests> {
    override val descriptor: SerialDescriptor = AwaitingDocument.serializer().descriptor
    private val log = Logger.getLogger("skid.awaiting")
    override fun deserialize(decoder: Decoder): AwaitingRequests {
        val raw = (decoder as JsonDecoder).decodeJsonElement()
        if (raw == JsonNull) return AwaitingRequests()
        val doc = requestJson.decodeFromJsonElement<AwaitingDocument>(raw)
        require(doc.unshown >= 0)
        val handles = mutableSetOf<String>()
        val ids = mutableSetOf<String>()
        var dropped = doc.unshown
        val requests = doc.requests.mapNotNull { entry ->
            runCatching { requestJson.decodeFromJsonElement<ReviewRequest>(entry).takeIf { handles.add(it.handle) } }.getOrNull()
                ?: null.also { log.warning("invalid or repeated native request in awaiting"); if (dropped < Long.MAX_VALUE) dropped++ }
        }
        val questions = doc.messageQuestions.mapNotNull { entry ->
            runCatching { requestJson.decodeFromJsonElement<ReviewMessageQuestion>(entry)
                .takeIf { it.validOpen() && ids.add(it.id) } }.getOrNull()
                ?: null.also { log.warning("invalid or repeated message question in awaiting"); if (dropped < Long.MAX_VALUE) dropped++ }
        }
        return AwaitingRequests(requests, questions, dropped)
    }
    override fun serialize(encoder: Encoder, value: AwaitingRequests) {
        encoder.encodeSerializableValue(AwaitingDocument.serializer(), AwaitingDocument(
            value.requests.map { requestJson.encodeToJsonElement(it) },
            value.messageQuestions.map { requestJson.encodeToJsonElement(it) }, value.unshown))
    }
}

internal sealed interface NativeAnswer {
    data class Option(val choice: RequestOption, val note: String = "") : NativeAnswer
    data class Fields(val values: Map<String, NativeFieldAnswer>) : NativeAnswer

    fun wire(handle: String, action: String) = buildJsonObject {
        put("handle", handle); put("action", action)
        when (val answer = this@NativeAnswer) {
            is Option -> {
                put("kind", "option")
                put("option", buildJsonObject { put("id", answer.choice.id); if (answer.note.isNotEmpty()) put("note", answer.note) })
            }
            is Fields -> {
                put("kind", "fields")
                put("fields", JsonObject(answer.values.toSortedMap().mapValues { (_, value) -> value.wire() }))
            }
        }
    }
}

internal sealed interface NativeFieldAnswer {
    val files: List<PickedAttachment> get() = emptyList()
    val textBytes: Int get() = 0
    data class Choice(val chosen: List<String>, val other: String, val note: String,
        override val files: List<PickedAttachment>) : NativeFieldAnswer {
        override val textBytes get() = other.encodeToByteArray().size + note.encodeToByteArray().size
    }
    data class Text(val value: String, override val files: List<PickedAttachment>) : NativeFieldAnswer {
        override val textBytes get() = value.encodeToByteArray().size
    }
    @Serializable data class Number(val value: String) : NativeFieldAnswer
    @Serializable data class BooleanValue(val value: Boolean) : NativeFieldAnswer

    fun wire(): JsonObject {
        val kind = when (this) { is Choice -> "choice"; is Text -> "text"; is Number -> "number"; is BooleanValue -> "boolean" }
        val answer = this
        val payload = buildJsonObject {
            when (answer) {
                is Choice -> {
                    if (answer.chosen.isNotEmpty()) put("chosen", requestJson.encodeToJsonElement(answer.chosen.sorted()))
                    if (answer.other.isNotEmpty()) put("other", answer.other)
                    if (answer.note.isNotEmpty()) put("note", answer.note)
                }
                is Text -> put("value", answer.value)
                is Number -> put("value", answer.value)
                is BooleanValue -> put("value", answer.value)
            }
            if (answer.files.isNotEmpty()) put("attachments", requestJson.encodeToJsonElement(answer.files.map { it.descriptor }))
        }
        return buildJsonObject { put("kind", kind); put(kind, payload) }
    }
}

@Serializable internal enum class RequestReceiptState(val terminal: Boolean = true) {
    @SerialName("recorded") Recorded(false), @SerialName("writing") Writing(false), @SerialName("responded") Responded,
    @SerialName("closed") Closed, @SerialName("unknown") Unknown, @SerialName("refused") Refused, @SerialName("void") Void,
}
@Serializable internal enum class RequestReceiptReason {
    @SerialName("settled") Settled, @SerialName("withdrawn") Withdrawn, @SerialName("ended") Ended, @SerialName("invalid") Invalid,
}
@Serializable internal data class WinningOption(val id: String, val kind: RequestOptionKind, val label: String)
@Serializable internal data class RequestWinner(val action: String, val actor: ReviewActor, val option: WinningOption? = null)
@Serializable internal data class NativeReceipt(val action: String, val handle: String, val state: RequestReceiptState,
    val reason: RequestReceiptReason? = null, val field: String? = null, val winner: RequestWinner? = null, val actor: ReviewActor) {
    fun valid(): Boolean {
        fun ReviewActor.validActor() = when (kind to device) {
            "owner" to "phone" -> name.isEmpty()
            "owner" to "desktop", "author" to "computer" -> name.displayName()
            "harness" to "" -> name == "skid standing grant"
            else -> false
        }
        if (!requestUuid.matches(action) || !requestUuid.matches(handle) || !actor.validActor() ||
            field != null && (reason != RequestReceiptReason.Invalid || !requestId.matches(field))) return false
        return when (state) {
            RequestReceiptState.Closed -> winner == null && (reason == RequestReceiptReason.Withdrawn || reason == RequestReceiptReason.Ended)
            RequestReceiptState.Refused -> when (reason) {
                RequestReceiptReason.Settled -> winner != null && winner.action != action && requestUuid.matches(winner.action) &&
                    winner.actor.validActor() && winner.option?.let { requestId.matches(it.id) && it.label.isNotEmpty() && it.label.displayText(CHOICE_LABEL_LIMIT) } != false
                RequestReceiptReason.Withdrawn, RequestReceiptReason.Ended, RequestReceiptReason.Invalid -> winner == null
                null -> false
            }
            else -> reason == null && winner == null
        }
    }

    fun words(provider: String, selected: String?): String = when (state) {
        RequestReceiptState.Recorded, RequestReceiptState.Writing -> "still sending"
        RequestReceiptState.Responded -> if (selected.isNullOrEmpty()) "sent" else "sent · $selected"
        RequestReceiptState.Unknown -> "unknown · the write was cut off · it may have reached $provider"
        RequestReceiptState.Void -> "not sent · it never arrived"
        RequestReceiptState.Closed, RequestReceiptState.Refused -> when (requireNotNull(reason)) {
            RequestReceiptReason.Settled -> requireNotNull(winner).let {
                val where = when {
                    it.actor.kind == "harness" -> "by the skid standing grant"
                    it.actor.kind != "owner" -> "by ${it.actor.name}"
                    it.actor.device == "phone" -> "on android"
                    else -> "on ${it.actor.name}"
                }
                "already answered $where" + (it.option?.let { option -> " · ${option.label}" } ?: "")
            }
            RequestReceiptReason.Withdrawn -> "request withdrawn · check the current options"
            RequestReceiptReason.Ended -> "not sent · $provider no longer has this request"
            RequestReceiptReason.Invalid -> if (field == null) "not sent · the answer doesn't fit the request"
                else "not sent · field $field doesn't fit the request"
        }
    }
}

internal fun deviceRequestOrigin() = buildJsonObject { put("kind", "device"); put("device", buildJsonObject {}) }
