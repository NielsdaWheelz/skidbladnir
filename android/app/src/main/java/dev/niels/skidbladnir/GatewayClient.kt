package dev.niels.skidbladnir

import java.io.IOException
import java.net.Proxy
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.Required
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonClassDiscriminator
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Dispatcher
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okio.BufferedSink

private val jsonMediaType = "application/json; charset=utf-8".toMediaType()
private const val MAXIMUM_HTTP_BODY_BYTES = 64 * 1024
internal const val AGENT_CALL_TIMEOUT_MILLIS = 15_000L

internal fun String.oneShotJsonBody(): RequestBody {
    val encoded = toRequestBody(jsonMediaType)
    return object : RequestBody() {
        override fun contentType() = encoded.contentType()
        override fun contentLength() = encoded.contentLength()
        override fun writeTo(sink: BufferedSink) = encoded.writeTo(sink)
        override fun isOneShot() = true
    }
}

internal sealed interface GatewayResult<out Value> {
    data class Success<Value>(val value: Value) : GatewayResult<Value>
    data class Failure(val failure: GatewayFailure) : GatewayResult<Nothing>
}

internal enum class MutationDispatch { NotSent, Unknown, PartiallyApplied }

internal sealed interface GatewayFailure {
    /** A gateway error; [message] is the gateway's copy. [dispatch] is null where the gateway did not say. */
    data class Api(
        val code: ApiErrorCode,
        val message: String,
        val dispatch: MutationDispatch? = null,
        val httpStatus: Int? = null,
        val wireCode: String = code.name,
        val launchAttention: AgentLaunchAttention? = null,
        val actionId: String? = null,
    ) : GatewayFailure
    data object Transport : GatewayFailure
}

internal fun gatewayFailureMessage(failure: GatewayFailure): String = when (failure) {
    is GatewayFailure.Api -> failure.message
    GatewayFailure.Transport -> "Could not reach this machine over your Tailnet."
}

internal fun GatewayFailure.forStoreBoundVisit(store: String?): GatewayFailure =
    if (store != null && this is GatewayFailure.Api && httpStatus == 400 && wireCode == "InvalidRequest")
        copy(message = "Update Skid on the host to open this session from an out-of-date list.")
    else this

internal fun gatewayRefusedBeforeDispatch(failure: GatewayFailure): Boolean =
    failure is GatewayFailure.Api && failure.dispatch == MutationDispatch.NotSent

internal fun gatewayApiFailure(wireCode: String, message: String, dispatch: MutationDispatch? = null, status: Int? = null): GatewayFailure.Api {
    val code = ApiErrorCode.entries.firstOrNull { it.name == wireCode } ?: ApiErrorCode.InternalError
    return GatewayFailure.Api(code, message, dispatch, status, wireCode)
}

internal fun Response.readGatewayBody(limit: Int = MAXIMUM_HTTP_BODY_BYTES): String {
    val bytes = body?.byteStream()?.readNBytes(limit + 1) ?: ByteArray(0)
    if (bytes.size > limit) throw IOException("gateway response exceeds its byte limit")
    return bytes.decodeToString(throwOnInvalidSequence = true)
}

@Serializable private class ErrorEnvelope(
    val code: String, val message: String, val dispatch: String? = null, val actionId: String? = null,
)

/**
 * An untyped proxy status or a body that is not a gateway error envelope is a lost response.
 * A code this release does not know is still the gateway's answer: it reads as the generic
 * [ApiErrorCode.InternalError], with the gateway's own message and dispatch.
 */
internal fun decodeGatewayHttpFailure(status: Int, encoded: String, linkedFileRead: Boolean = false): GatewayFailure {
    return try {
        val envelope = productJson.decodeFromString<ErrorEnvelope>(encoded)
        if (status == 403 && !(linkedFileRead && envelope.code == "LinkedFileNotReadable")) return GatewayFailure.Transport
        val dispatch = when (envelope.dispatch) {
            null -> null
            "not_sent" -> MutationDispatch.NotSent
            "unknown" -> MutationDispatch.Unknown
            else -> return GatewayFailure.Transport
        }
        if (envelope.code.isEmpty() || (status in 502..504 && dispatch == null)) return GatewayFailure.Transport
        gatewayApiFailure(envelope.code, envelope.message, dispatch, status).copy(actionId = envelope.actionId)
    } catch (_: IllegalArgumentException) { // includes SerializationException
        GatewayFailure.Transport
    }
}

@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
internal sealed interface LaunchAuthority {
    @Serializable data object Empty
    @Serializable data class Subscriber(val account: String)

    @Serializable
    @SerialName("selectedLogin")
    data class SelectedLogin(@Required val value: Empty = Empty) : LaunchAuthority

    @Serializable
    @SerialName("exact")
    data class Exact(val value: Subscriber) : LaunchAuthority
}

@Serializable
private data class SelectedEnrollment(val profileKey: String, val enrollmentScope: String)

@Serializable
private data class LaunchProfile(@Required val kind: String = "selected", val value: SelectedEnrollment)

@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
private sealed interface LaunchDefaults {
    @Serializable data object Empty
    @Serializable data class Revision(val revision: String)

    @Serializable @SerialName("inherit")
    data class Inherit(@Required val value: Empty = Empty) : LaunchDefaults

    @Serializable @SerialName("reviewed")
    data class Reviewed(val value: Revision) : LaunchDefaults
}

@Serializable private data class AgentLaunchSelection(
    val profile: LaunchProfile,
    val defaults: LaunchDefaults,
    val runAs: LaunchAuthority,
    val model: String? = null,
    val effort: String? = null,
)

@Serializable private data class AgentLaunchOptions(
    @SerialName("interface") val mode: String,
    val cwd: String,
    val selection: AgentLaunchSelection,
    val optionalTmuxName: String? = null,
    val objective: String? = null,
    val group: String? = null,
    val forkFrom: ReviewConversation? = null,
    val restoreArchive: Boolean = false,
    val newWorktree: Boolean = false,
    val scratch: Boolean = false,
    val selectedRetained: Boolean = false,
    val worktreeRepositories: List<String>? = null,
    val additionalDirectories: List<String> = emptyList(),
    val trustAdditionalDirs: Boolean = false,
)

internal fun encodeForgeAgentOptions(draft: ForgeDraft): JsonElement? {
    val choice = draft.launch as LaunchChoice.Agent
    val enrollment = choice.enrollmentScope ?: return null
    val retained = draft.retained
    val fork = retained?.takeIf { draft.newWorktree }
    val owner = choice.mode == LaunchMode.Managed && draft.parent == null && fork == null
    val authority = if (owner) LaunchAuthority.SelectedLogin() else {
        val account = draft.expectedAccount ?: retained?.conversation?.account ?: return null
        LaunchAuthority.Exact(LaunchAuthority.Subscriber(account))
    }
    return productJson.encodeToJsonElement(AgentLaunchOptions(
        mode = if (choice.mode == LaunchMode.Managed) "skid" else "native",
        cwd = draft.cwd,
        selection = AgentLaunchSelection(
            profile = LaunchProfile(value = SelectedEnrollment(choice.profile.encoded, enrollment)),
            defaults = draft.options?.let { LaunchDefaults.Reviewed(LaunchDefaults.Revision(it.revision)) } ?: LaunchDefaults.Inherit(),
            runAs = authority,
            model = draft.options?.selection?.model,
            effort = draft.options?.selection?.effort,
        ),
        optionalTmuxName = draft.optionalTmuxName.ifEmpty { null }, objective = draft.objective.ifEmpty { null },
        group = draft.group?.text, forkFrom = fork?.conversation,
        worktreeRepositories = draft.additionalDirectories.takeIf { draft.newWorktree && it.isNotEmpty() },
        additionalDirectories = if (draft.newWorktree) emptyList() else draft.additionalDirectories,
        trustAdditionalDirs = !draft.newWorktree && draft.trustAdditionalDirs,
        restoreArchive = retained?.archived == true, selectedRetained = retained != null && fork == null,
        newWorktree = draft.newWorktree, scratch = draft.scratch,
    ))
}

internal fun encodePassageAgentOptions(fork: PassageFork, cwd: String, enrollment: String): JsonElement =
    productJson.encodeToJsonElement(AgentLaunchOptions(
        mode = "skid",
        cwd = cwd,
        selection = AgentLaunchSelection(
            profile = LaunchProfile(value = SelectedEnrollment(fork.profile, enrollment)),
            defaults = LaunchDefaults.Inherit(),
            runAs = LaunchAuthority.Exact(LaunchAuthority.Subscriber(fork.conversation.account)),
        ),
        restoreArchive = fork.restoreArchive,
    ))
@Serializable private data class WorkspaceTrustInspect(val profile: String, val cwd: String, val launchId: String, val scratch: Boolean = false)

@Serializable private data class AgentConversationsRequest(val profile: String, val cwd: String?, val query: String?, val shelf: String, val move: ConversationMove? = null, val view: String? = null, val cursor: String? = null)
@Serializable internal data class AgentLaunchReceipt(
    @kotlinx.serialization.SerialName("interface") val mode: String? = null,
    val launchId: String, val state: String, val target: BranchTarget? = null, val reason: String? = null,
    val terminal: BranchTarget? = null,
    val nativeArchiveRestored: Boolean = false,
    val open: SessionOpen? = null,
    val attention: AgentLaunchAttention? = null,
    val message: String? = null,
) {
    fun refusal(): GatewayFailure.Api? {
        if (state != "refused") return null
        val fallback = checkNotNull(reason)
        val copy = message?.takeIf(String::isNotBlank) ?: attention?.description() ?: fallback
        return GatewayFailure.Api(ApiErrorCode.InvalidRequest, copy, if (nativeArchiveRestored) MutationDispatch.PartiallyApplied else MutationDispatch.NotSent,
            wireCode = fallback, launchAttention = attention)
    }
}

@Serializable internal data class AgentLaunchAttention(
    val kind: String,
    val reason: String,
    @Serializable(with = InstantSerializer::class) val resetsAt: Instant? = null,
) {
    fun description(): String? {
        val label = when (kind) {
            "sign_in" -> "Sign-in needed"
            "usage_limit" -> "Usage limit"
            "offline" -> "Offline"
            "work_failure" -> "Work failed"
            else -> return null
        }
        val reset = resetsAt?.let {
            val dateTime = DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT)
            "resets ${dateTime.withZone(ZoneId.systemDefault()).format(it)}"
        }
        return listOfNotNull(label, reason.replace('_', ' '), reset).joinToString(" · ")
    }
}

@Serializable private data class DirectoryListingRequest(val directory: String)
@Serializable private data class WireSessionNaming(val mode: NameMode, val name: String? = null)
@Serializable private data class RenameSessionRequest(
    val identityToken: String,
    val expectedNaming: WireSessionNaming,
    val naming: WireSessionNaming,
)

private fun SessionNaming.toWire(): WireSessionNaming = when (this) {
    SessionNaming.Automatic -> WireSessionNaming(NameMode.Automatic)
    is SessionNaming.Manual -> WireSessionNaming(NameMode.Manual, name)
}

@Serializable private data class GroupRequest(val identityToken: String, val group: String)
@Serializable private data class SessionIdentityRequest(val identityToken: String)
@Serializable private data class WireDirectorySearchRequest(val terms: List<String>)
@Serializable private data class TerminalControlRequest(val identityToken: String, val paneId: String, val closeId: String? = null, val protocol: Int? = null, val keys: List<String>? = null, val root: String? = null)

internal object GatewayClient {
    /**
     * The process's one http client. Calls are asynchronous and share its dispatcher, so one host may use every
     * slot: an open terminal's websocket reader holds one for as long as it is attached. Connection retries,
     * redirects and proxies are off. Call's JSON request bodies are one-shot, including for a 503 or a 421
     * that OkHttp might otherwise follow up.
     */
    internal val http: OkHttpClient = OkHttpClient.Builder()
        .dispatcher(Dispatcher().apply { maxRequestsPerHost = maxRequests })
        .proxy(Proxy.NO_PROXY)
        .retryOnConnectionFailure(false)
        .followRedirects(false)
        .followSslRedirects(false)
        .pingInterval(15, TimeUnit.SECONDS)
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(15, TimeUnit.SECONDS)
        .writeTimeout(15, TimeUnit.SECONDS)
        .build()

    val reviewHttp = http.newBuilder().readTimeout(40, TimeUnit.SECONDS).build()

    suspend fun readPressure(credential: MachineCredential): GatewayResult<PressureResponse> =
        call(credential, "GET", listOf("v1", "pressure"), null, 200, ::decodePressureResponse)

    // A grant must explicitly declare its expiry, including a null non-expiring term.
    private val quotaJson = Json(productJson) { explicitNulls = true }
    private val profileQuotasPath = listOf("v1", "quota", "v2", "profiles")

    suspend fun readProfileQuotas(credential: MachineCredential): GatewayResult<ProfileQuotaSummary> =
        call(credential, "GET", profileQuotasPath, null, 200, { quotaJson.decodeFromString<ProfileQuotaSummary>(it) })

    suspend fun prepareProfileReset(credential: MachineCredential, key: ProfileKey): GatewayResult<ProfileQuotaDetail> =
        call(credential, "GET", profileQuotasPath + listOf(key.encoded, "prepare"), null, 200, {
            quotaJson.decodeFromString<ProfileQuotaDetail>(it).also { reply -> require(reply.view.key == key) }
        })

    suspend fun redeemQuotaReset(credential: MachineCredential, reset: QuotaConfirmation): GatewayResult<QuotaRedemption> =
        call(credential, "POST", profileQuotasPath + listOf(reset.profile.encoded, "redeem"),
            reset.body(), 200, { quotaJson.decodeFromString<QuotaRedemption>(it) })

    suspend fun listDirectory(credential: MachineCredential, directory: HomeDirectory): GatewayResult<DirectoryListing> = call(
        credential, "POST", listOf("v1", "directory-listings"),
        productJson.encodeToString(DirectoryListingRequest(directory.encoded)), 200, { productJson.decodeFromString<DirectoryListing>(it) },
    )

    suspend fun searchDirectories(credential: MachineCredential, terms: List<String>): GatewayResult<DirectorySearchResult> = call(
        credential, "POST", listOf("v1", "directory-searches"),
        productJson.encodeToString(WireDirectorySearchRequest(terms)), 200, ::decodeDirectorySearch,
    )

    suspend fun agentConversations(credential: MachineCredential, request: ForgeConversationRequest, move: ConversationMove? = null): GatewayResult<RetainedConversations> {
        if (request.worktrees) return agentWorktrees(credential, request)
        return conversationCatalog(credential, request.scope.profile.encoded, request.cwd, request.query, request.shelf, move)
    }

    suspend fun conversationCatalog(credential: MachineCredential, profile: String, cwd: String?, query: String, shelf: String, move: ConversationMove? = null, view: String? = null, cursor: String? = null): GatewayResult<RetainedConversations> {
        val result = call(
            credential, "POST", listOf("v1", "agent-conversations"),
            productJson.encodeToString(AgentConversationsRequest(profile, cwd, query.trim().ifEmpty { null }, shelf, move, view, cursor)),
            200, { it }, maximumResponseBytes = 1024 * 1024,
        )
        return when (result) {
            is GatewayResult.Failure -> result
            is GatewayResult.Success -> try {
                GatewayResult.Success(productJson.decodeFromString<RetainedConversations>(result.value))
            } catch (_: IllegalArgumentException) {
                GatewayResult.Failure(gatewayApiFailure("CatalogProtocolInvalid", "The machine returned an invalid catalog page."))
            }
        }
    }

    private suspend fun agentWorktrees(credential: MachineCredential, request: ForgeConversationRequest): GatewayResult<RetainedConversations> {
        val directory = request.cwd ?: return GatewayResult.Failure(GatewayFailure.Transport)
        val rows = mutableListOf<ForgeWorktree>()
        var source: String? = null
        var after = ""
        while (true) {
            val input = ForgeWorktreesRequest(request.scope.profile.encoded, request.scope.account, directory, after)
            val result = call(credential, "POST", listOf("v1", "agent-worktrees"), productJson.encodeToString(input), 200,
                { productJson.decodeFromString<ForgeWorktreePage>(it) }, maximumResponseBytes = 1024 * 1024)
            if (result is GatewayResult.Failure) return result
            val page = (result as GatewayResult.Success).value
            if (page.account != request.scope.account || !page.cwd.startsWith('/') || WorkingDirectoryPath.parse(page.cwd) == null ||
                source != null && source != page.cwd) {
                return GatewayResult.Failure(GatewayFailure.Transport)
            }
            source = page.cwd
            var last = after
            for (row in page.worktrees) {
                if (row.root <= last || !row.matches(request.scope)) return GatewayResult.Failure(GatewayFailure.Transport)
                last = row.root
            }
            rows += page.worktrees
            if (page.next.isEmpty()) {
                return GatewayResult.Success(RetainedConversations(emptyList(), emptyList(), worktrees = rows, worktreeSource = page.cwd))
            }
            if (page.next != last || last <= after) return GatewayResult.Failure(GatewayFailure.Transport)
            after = last
        }
    }

    suspend fun worktreeRemoval(
        credential: MachineCredential,
        id: String,
        input: ForgeWorktreeRemoval?,
    ): GatewayResult<ForgeWorktreeRemovalReceipt> = call(
        credential, if (input == null) "GET" else "PUT", listOf("v1", "agent-worktrees", "removals", id),
        input?.let { productJson.encodeToString(it) }, 200, { productJson.decodeFromString<ForgeWorktreeRemovalReceipt>(it) },
    )

    suspend fun changeConversation(credential: MachineCredential, id: String, action: SavedConversationAction): GatewayResult<SavedConversationReceipt> = call(
        credential, "PUT", listOf("v1", "agent-conversations", "actions", id),
        productJson.encodeToString(action), 200, { productJson.decodeFromString<SavedConversationReceipt>(it) },
    )

    suspend fun readTerminalContext(credential: MachineCredential, connectionId: String): GatewayResult<TerminalContext> = call(
        credential, "GET", listOf("v1", "terminal-contexts", connectionId), null,
        200, { productJson.decodeFromString<TerminalContext>(it) },
    )

    private val workspaceTrustPath = listOf("v1", "agent-workspace-trust")

    suspend fun inspectWorkspaceTrust(
        credential: MachineCredential, selection: WorkspaceTrustSelection, exactCwd: Boolean,
    ): GatewayResult<WorkspaceTrustDecision> {
        check(credential.machine.handle == selection.machine)
        val input = WorkspaceTrustInspect(selection.profile, selection.cwd, selection.launchId, selection.scratch)
        return call(credential, "POST", workspaceTrustPath, productJson.encodeToString(input), 200, { encoded ->
            val reply = productJson.parseToJsonElement(encoded).jsonObject
            require("id" !in reply)
            productJson.decodeFromJsonElement<WorkspaceTrustTarget>(reply)
                .inspected(selection, reply.word("state").orEmpty(), exactCwd, reply.word("trustedBy"))
        }, AGENT_CALL_TIMEOUT_MILLIS)
    }

    suspend fun checkWorkspaceTrust(
        credential: MachineCredential, decision: WorkspaceTrustDecision, grant: Boolean,
    ): GatewayResult<WorkspaceTrustDecision> {
        check(credential.machine.handle == decision.selection.machine && decision.phase == WorkspaceTrustPhase.AwaitingReceipt)
        val receiptId = checkNotNull(decision.receiptId)
        val path = workspaceTrustPath + receiptId
        if (grant) {
            val body = buildJsonObject {
                productJson.encodeToJsonElement(decision.target).jsonObject.forEach { (field, value) -> put(field, value) }
                put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
            }
            // Even a valid mutation reply is insufficient. Read the recorded decision on its own.
            call(credential, "PUT", path, body.toString(), 200, { Unit }, AGENT_CALL_TIMEOUT_MILLIS)
        }
        return call(credential, "GET", path, null, 200, { encoded ->
            val reply = productJson.parseToJsonElement(encoded).jsonObject
            require(reply.word("id") == receiptId && productJson.decodeFromJsonElement<WorkspaceTrustTarget>(reply) == decision.target)
            decision.afterObservation(reply.word("state").orEmpty(), reply.word("reason"), reply.word("trustedBy"))
        }, AGENT_CALL_TIMEOUT_MILLIS)
    }

    suspend fun stopTerminal(credential: MachineCredential, target: SessionTarget): GatewayResult<TerminalWriteResult> = call(
        credential, "POST", listOf("v1", "sessions", target.session.tmuxId, "terminal", "keys"),
        productJson.encodeToString(TerminalControlRequest(target.session.identityToken, target.session.activePaneId, keys = listOf("ctrl-c"), root = target.session.open.target?.root)),
        200, { productJson.decodeFromString<TerminalWriteResult>(it) }, AGENT_CALL_TIMEOUT_MILLIS,
    )

    suspend fun renameSession(
        credential: MachineCredential,
        target: SessionTarget,
        expected: SessionNaming,
        naming: SessionNaming,
    ): GatewayResult<Unit> = call(
        credential, "PATCH", listOf("v1", "sessions", target.lifetime.address),
        productJson.encodeToString(RenameSessionRequest(target.session.identityToken, expected.toWire(), naming.toWire())),
        204, {},
    )

    suspend fun setSessionGroup(credential: MachineCredential, target: SessionTarget, label: GroupLabel?): GatewayResult<Unit> = call(
        credential, "PUT", listOf("v1", "sessions", target.lifetime.address, "group"),
        productJson.encodeToString(GroupRequest(target.session.identityToken, label?.text.orEmpty())), 204, {},
    )

    internal fun terminalRequest(
        credential: MachineCredential, target: SessionTarget, pane: TerminalBinding,
        live: LifecycleLiveTarget?, size: TerminalViewport.Fitted,
    ): Request {
        require(target.visitStore == null || live != null)
        if (live != null) return authorizedRequest(credential, listOf("v2", "instances", live.address.instance, "terminal"),
            target.visitStore?.let { mapOf("storeIncarnation" to it) }.orEmpty())
            .header("Sec-WebSocket-Protocol", TERMINAL_TOUCH_PROTOCOL)
            .header(LIFECYCLE_TARGET_HEADER, live.encodeLifecycleReference())
            .header(LIFECYCLE_COLUMNS_HEADER, size.columns.toString())
            .header(LIFECYCLE_ROWS_HEADER, size.rows.toString())
            .build()
        return authorizedRequest(credential, listOf("v1", "sessions", target.session.tmuxId, "terminal"))
            .header("Skidbladnir-Session-Identity", target.session.identityToken)
            .header("Skidbladnir-Pane-Id", pane.paneId)
            .header("Sec-WebSocket-Protocol", TERMINAL_TOUCH_PROTOCOL)
            .header(pane.header, pane.value)
            .build()
    }

    /**
     * Every ordinary bearer request is bound to a pinned machine; there is no headerless variant.
     * A gateway that answers this origin with another installation's identity fails with
     * `409 MachineIdentityMismatch` before it discloses anything.
     */
    internal fun authorizedRequest(credential: MachineCredential, segments: List<String>, query: Map<String, String> = emptyMap()): Request.Builder {
        val url = checkNotNull(credential.machine.origin).encoded.toHttpUrl().newBuilder()
            .apply { segments.forEach(::addPathSegment); query.forEach { (k, v) -> addQueryParameter(k, v) } }
            .build()
        return Request.Builder()
            .url(url)
            .header("Authorization", "Bearer ${credential.bearer.encoded}")
            .header("Accept", "application/json")
            .header("Skidbladnir-Machine", credential.machine.handle.encoded)
            .header("Skidbladnir-Passage-Protocol", "1")
            .header("Skidbladnir-Orchestration-Protocol", MANAGED_SESSION_PROTOCOL)
            .header("Skidbladnir-Status-Protocol", "screen/1")
            .apply {
                if (segments.firstOrNull() == "v2") {
                    header(LIFECYCLE_HEADER, LIFECYCLE_PROTOCOL)
                    header(CURRENT_HEADER, CURRENT_PROTOCOL)
                }
            }
    }

    /**
     * One round trip, cancelled with its caller. A failed connection, a body over 64 KiB, a body that is not
     * UTF-8 and a body that does not decode are all [GatewayFailure.Transport]: the response is lost.
     */
    internal suspend fun <Value> call(
        credential: MachineCredential,
        method: String,
        segments: List<String>,
        body: String?,
        expectedStatus: Int?,
        decode: (String) -> Value,
        callTimeoutMillis: Long? = null,
        query: Map<String, String> = emptyMap(),
        client: OkHttpClient = http,
        maximumResponseBytes: Int = MAXIMUM_HTTP_BODY_BYTES,
        conflictBody: Boolean = false, // a 409 carrying the operation's own result, as the managed editor answers a stale revision
        linkedFileRead: Boolean = false,
        lifecycleTarget: LifecycleLiveTarget? = null,
        alternateResponse: Pair<Int, (String) -> Value>? = null,
    ): GatewayResult<Value> = suspendCancellableCoroutine { continuation ->
        fun lostRead(error: IOException): GatewayFailure =
            if (segments == listOf("v2", "current") && error is java.net.SocketTimeoutException)
                gatewayApiFailure("read_timeout", "session list timed out")
            else GatewayFailure.Transport
        val request = authorizedRequest(credential, segments, query)
            .apply { lifecycleTarget?.let { header(LIFECYCLE_TARGET_HEADER, it.encodeLifecycleReference()) } }
            .method(method, body?.oneShotJsonBody()).build()
        val call = client.newCall(request)
        if (callTimeoutMillis != null) call.timeout().timeout(callTimeoutMillis, TimeUnit.MILLISECONDS)
        continuation.invokeOnCancellation { call.cancel() }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                continuation.resume(GatewayResult.Failure(lostRead(e)))
            }

            override fun onResponse(call: Call, response: Response) {
                val result: GatewayResult<Value> = try {
                    response.use {
                        val ownBody = it.isSuccessful || conflictBody && it.code == 409
                        val text = it.readGatewayBody(if (ownBody) maximumResponseBytes else MAXIMUM_HTTP_BODY_BYTES)
                        if (alternateResponse != null && it.code == alternateResponse.first) {
                            GatewayResult.Success(alternateResponse.second(text))
                        } else if (it.code == expectedStatus || expectedStatus == null && it.isSuccessful) {
                            GatewayResult.Success(decode(text))
                        } else decodeGatewayHttpFailure(it.code, text, linkedFileRead).let { failure ->
                            // The managed editor returns its authoritative state alongside the 409 envelope.
                            if (conflictBody && it.code == 409 &&
                                (failure !is GatewayFailure.Api || failure.wireCode == "ReviewEditorConflict")) GatewayResult.Success(decode(text))
                            else if (segments == listOf("v2", "current") && query.isEmpty())
                                GatewayResult.Failure(currentEndpointFailure(it.code, failure))
                            else GatewayResult.Failure(failure)
                        }
                    }
                } catch (e: IOException) { // includes CharacterCodingException
                    GatewayResult.Failure(lostRead(e))
                } catch (_: LifecycleProtocolMismatch) {
                    GatewayResult.Failure(gatewayApiFailure("LifecycleProtocolMismatch", "update required"))
                } catch (_: IllegalArgumentException) { // includes SerializationException
                    GatewayResult.Failure(GatewayFailure.Transport)
                }
                continuation.resume(result)
            }
        })
    }
}
