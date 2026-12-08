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
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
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
private const val AGENT_CALL_TIMEOUT_MILLIS = 15_000L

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
    ) : GatewayFailure
    data object Transport : GatewayFailure
}

internal fun gatewayFailureMessage(failure: GatewayFailure): String = when (failure) {
    is GatewayFailure.Api -> failure.message
    GatewayFailure.Transport -> "Could not reach this machine over your Tailnet."
}

internal fun GatewayFailure.missingSessionObservation(): Boolean =
    this is GatewayFailure.Api && code == ApiErrorCode.InvalidRequest &&
        (httpStatus == 400 && message == "The request is not valid." || httpStatus == 404)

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

@Serializable private class ErrorEnvelope(val code: String, val message: String, val dispatch: String? = null)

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
        gatewayApiFailure(envelope.code, envelope.message, dispatch, status)
    } catch (_: IllegalArgumentException) { // includes SerializationException
        GatewayFailure.Transport
    }
}

@Serializable private data class SessionObservationRequest(val target: BranchTarget, val generation: String? = null)

@Serializable private data class CreateTerminalRequest(
    @kotlinx.serialization.Required val kind: String = "terminal",
    val profile: String? = null,
    val expectedAccount: String? = null,
    val cwd: String,
    val optionalTmuxName: String? = null,
    val group: String? = null,
    val parent: SessionLifetime? = null,
    val admission: String? = null,
    val protocol: Int? = null,
)
@Serializable private data class AgentLaunchRequest(
    @kotlinx.serialization.Required val launchProtocol: String = AGENT_LAUNCH_PROTOCOL,
    @kotlinx.serialization.SerialName("interface") val mode: String,
    val sessionProtocol: String,
    val profile: String? = null,
    val cwd: String,
    val model: String? = null,
    val effort: String? = null,
    val defaultsRevision: String? = null,
    val optionalTmuxName: String? = null,
    val objective: String? = null,
    val group: String? = null,
    val parent: SessionLifetime? = null,
    val admission: String? = null,
    val conversation: ReviewConversation? = null,
    val forkFrom: ReviewConversation? = null,
    val expectedAccount: String? = null,
    val interactive: Boolean = false,
    val restoreArchive: Boolean = false,
    val newWorktree: Boolean = false,
    val scratch: Boolean = false,
    val selectedRetained: Boolean = false,
    val worktreeRepositories: List<String>? = null,
    val additionalDirectories: List<String> = emptyList(),
    val trustAdditionalDirs: Boolean = false,
)
internal fun encodeAgentLaunchRequest(draft: ForgeDraft, admission: String?): String {
    val choice = draft.launch as LaunchChoice.Agent
    val selected = draft.retained
    val fork = selected?.takeIf { draft.newWorktree }
    return productJson.encodeToString(AgentLaunchRequest(
        mode = choice.mode.wire, sessionProtocol = if (choice.mode == LaunchMode.Managed) MANAGED_SESSION_PROTOCOL else "",
        profile = choice.profile.encoded, cwd = draft.cwd,
        model = draft.options?.model, effort = draft.options?.effort, defaultsRevision = draft.scopedDefaults?.report?.defaultsRevision,
        optionalTmuxName = draft.optionalTmuxName.ifEmpty { null }, objective = draft.objective.ifEmpty { null },
        group = draft.group?.text, parent = draft.parent?.lifetime, admission = admission,
        conversation = selected?.conversation?.takeIf { fork == null }, forkFrom = fork?.conversation,
        expectedAccount = draft.expectedAccount ?: selected?.conversation?.account,
        interactive = choice.mode == LaunchMode.Managed && draft.parent == null,
        worktreeRepositories = draft.additionalDirectories.takeIf { draft.newWorktree && it.isNotEmpty() },
        additionalDirectories = if (draft.newWorktree) emptyList() else draft.additionalDirectories,
        trustAdditionalDirs = !draft.newWorktree && draft.trustAdditionalDirs,
        restoreArchive = selected?.archived == true, selectedRetained = selected != null && fork == null, newWorktree = draft.newWorktree, scratch = draft.scratch,
    ))
}
@Serializable private data class WorkspaceTrustInspect(val profile: String, val cwd: String, val launchId: String, val scratch: Boolean = false)

@Serializable private data class AgentConversationsRequest(val profile: String, val cwd: String?, val query: String?, val shelf: String, val move: ConversationMove? = null)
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
internal const val AGENT_LAUNCH_PROTOCOL = "agent-launch/1"

@Serializable internal data class AgentLaunchSupport(
    val gateway: String, val agentLaunch: String? = null, val managedGateway: String? = null, val managedWorker: String? = null,
    val profiles: List<ProfileChoice>? = null,
)

internal fun agentLaunchUpgrade(label: String) = "Update Skid on the execution host ($label) before starting an agent."

@Serializable private data class DirectoryListingRequest(val directory: String)
@Serializable private data class CloseTerminalRequest(val identityToken: String, val closeId: String, val protocol: Int, val managed: PeerForeground?)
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

    suspend fun listSessions(credential: MachineCredential): GatewayResult<SessionsResponse> =
        call(credential, "GET", listOf("v1", "sessions"), null, 200, ::decodeSessionsResponse)

    suspend fun observeSession(credential: MachineCredential, target: BranchTarget, generation: String?): GatewayResult<TmuxSession> =
        call(credential, "POST", listOf("v1", "session-observations"),
            productJson.encodeToString(SessionObservationRequest(target, generation)), 200,
            ::decodeCreatedSession, legacyObservation = true)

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
        val result = call(
            credential, "POST", listOf("v1", "agent-conversations"),
            productJson.encodeToString(AgentConversationsRequest(request.scope.profile.encoded, request.cwd, request.query.trim().ifEmpty { null }, request.shelf, move)),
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

    suspend fun createTerminal(credential: MachineCredential, draft: ForgeDraft, admission: String? = null): GatewayResult<TmuxSession> = call(
        credential, "POST", listOf("v1", "sessions"),
        productJson.encodeToString(CreateTerminalRequest(
            profile = (draft.launch as LaunchChoice.Terminal).profile?.encoded, expectedAccount = draft.expectedAccount,
            cwd = draft.cwd, optionalTmuxName = draft.optionalTmuxName.ifEmpty { null }, group = draft.group?.text,
            parent = draft.parent?.lifetime, admission = admission, protocol = BRANCH_PROTOCOL.takeIf { draft.parent != null },
        )),
        201, ::decodeCreatedSession,
    )

    suspend fun checkAgentLaunch(credential: MachineCredential, mode: LaunchMode): GatewayResult<AgentLaunchSupport> {
        val result = call(credential, "GET", listOf("v1", "passage-protocol"), null, 200,
            { productJson.decodeFromString<AgentLaunchSupport>(it).also { support ->
                require(support.gateway.isNotBlank())
                support.profiles?.requireValidIdentities()
            } })
        val label = credential.machine.label.text
        when (result) {
            is GatewayResult.Success -> {
                if (result.value.agentLaunch != AGENT_LAUNCH_PROTOCOL) return GatewayResult.Failure(gatewayApiFailure(
                    "AgentLaunchProtocolMismatch", agentLaunchUpgrade(label), MutationDispatch.NotSent))
                if (mode == LaunchMode.Native || (result.value.managedGateway == MANAGED_SESSION_PROTOCOL &&
                    result.value.managedWorker == MANAGED_SESSION_PROTOCOL)) return result
            }
            is GatewayResult.Failure -> when (val failure = result.failure) {
                GatewayFailure.Transport -> return GatewayResult.Failure(GatewayFailure.Api(
                    ApiErrorCode.InternalError, "Could not verify launch support on $label. Check the connection and try again.",
                    MutationDispatch.NotSent))
                is GatewayFailure.Api -> {
                    // Older gateways use this exact error for an unrecognized route.
                    if (failure.httpStatus != 400 || failure.code != ApiErrorCode.InvalidRequest ||
                        failure.message != "The request is not valid.") {
                        return GatewayResult.Failure(failure.copy(dispatch = MutationDispatch.NotSent))
                    }
                }
            }
        }
        return GatewayResult.Failure(gatewayApiFailure("ManagedSessionProtocolMismatch",
            agentLaunchUpgrade(label), MutationDispatch.NotSent))
    }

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

    suspend fun agentLaunch(
        credential: MachineCredential, id: String, draft: ForgeDraft? = null, admission: String? = null,
    ): GatewayResult<AgentLaunchReceipt> {
        val body = draft?.let { encodeAgentLaunchRequest(it, admission) }
        return call(credential, if (body == null) "GET" else "PUT", listOf("v1", "agent-sessions", id), body, 200, { encoded ->
            productJson.decodeFromString<AgentLaunchReceipt>(encoded).also { receipt ->
                require(receipt.launchId == id)
                fun BranchTarget.exact() = managed || conversationId == null && identityToken.isNotBlank() &&
                    tmuxId.matches(Regex("[$][0-9]+")) && paneId.matches(Regex("%[0-9]+"))
                when (receipt.state) {
                    "created", "reattached" -> require(receipt.target?.exact() == true &&
                        receipt.target.managed == (receipt.mode == LaunchMode.Managed.wire) && receipt.terminal == null)
                    "refused" -> require(receipt.target == null && !receipt.reason.isNullOrBlank() && receipt.terminal?.let { it.exact() && !it.managed } != false)
                    "claimed", "unknown" -> require(receipt.target?.exact() != false && receipt.terminal == null)
                    else -> throw IllegalArgumentException("invalid launch receipt")
                }
            }.let { receipt ->
                // Tmux can allocate a pane before the provider proves a managed birth.
                if (receipt.state in setOf("claimed", "unknown")) receipt.copy(target = null) else receipt
            }
        }, AGENT_CALL_TIMEOUT_MILLIS)
    }

    suspend fun createShell(credential: MachineCredential, source: SessionTarget): GatewayResult<TmuxSession> = call(
        credential, "POST", listOf("v1", "sessions", source.session.tmuxId, "shell"),
        productJson.encodeToString(SessionIdentityRequest(source.session.identityToken)), 201, ::decodeCreatedSession,
    )

    suspend fun stopTerminal(credential: MachineCredential, target: SessionTarget): GatewayResult<TerminalWriteResult> = call(
        credential, "POST", listOf("v1", "sessions", target.session.tmuxId, "terminal", "keys"),
        productJson.encodeToString(TerminalControlRequest(target.session.identityToken, target.session.activePaneId, keys = listOf("ctrl-c"), root = target.session.open.target?.root)),
        200, { productJson.decodeFromString<TerminalWriteResult>(it) }, AGENT_CALL_TIMEOUT_MILLIS,
    )

    suspend fun interruptAndCloseTerminal(credential: MachineCredential, session: SessionLifetime, pane: BranchTarget, closeId: String): GatewayResult<TerminalCloseResult> = call(
        credential, "POST", listOf("v1", "sessions", session.tmuxId, "terminal", "close"),
        productJson.encodeToString(TerminalControlRequest(session.identityToken, pane.paneId, closeId, BRANCH_PROTOCOL, root = pane.root)),
        200, { productJson.decodeFromString<TerminalCloseResult>(it) }, AGENT_CALL_TIMEOUT_MILLIS,
    )

    suspend fun closeSession(credential: MachineCredential, session: SessionLifetime, closeId: String, managed: PeerForeground?): GatewayResult<Unit> = call(
        credential, "DELETE", listOf("v1", "sessions", session.conversationId ?: session.tmuxId),
        productJson.encodeToString(CloseTerminalRequest(session.identityToken, closeId, BRANCH_PROTOCOL, managed)), 204, {},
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

    internal fun terminalRequest(credential: MachineCredential, target: SessionTarget, pane: TerminalBinding): Request =
        authorizedRequest(credential, listOf("v1", "sessions", target.session.tmuxId, "terminal"))
            .header("Skidbladnir-Session-Identity", target.session.identityToken)
            .header("Skidbladnir-Pane-Id", pane.paneId)
            .header("Sec-WebSocket-Protocol", TERMINAL_TOUCH_PROTOCOL)
            .header(pane.header, pane.value)
            .build()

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
            .header("Skidbladnir-Status-Protocol", "screen/1")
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
        legacyObservation: Boolean = false,
    ): GatewayResult<Value> = suspendCancellableCoroutine { continuation ->
        val call = client.newCall(authorizedRequest(credential, segments, query).method(method, body?.oneShotJsonBody()).build())
        if (callTimeoutMillis != null) call.timeout().timeout(callTimeoutMillis, TimeUnit.MILLISECONDS)
        continuation.invokeOnCancellation { call.cancel() }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                continuation.resume(GatewayResult.Failure(GatewayFailure.Transport))
            }

            override fun onResponse(call: Call, response: Response) {
                val result: GatewayResult<Value> = try {
                    response.use {
                        val ownBody = it.isSuccessful || conflictBody && it.code == 409
                        val text = it.readGatewayBody(if (ownBody) maximumResponseBytes else MAXIMUM_HTTP_BODY_BYTES)
                        if (it.code == expectedStatus || expectedStatus == null && it.isSuccessful) GatewayResult.Success(decode(text))
                        else if (legacyObservation && it.code == 404 && text.trim() == "404 page not found") {
                            GatewayResult.Failure(gatewayApiFailure("InvalidRequest", "session observation route unavailable", status = 404))
                        } else decodeGatewayHttpFailure(it.code, text, linkedFileRead).let { failure ->
                            // The managed editor returns its authoritative state alongside the 409 envelope.
                            if (conflictBody && it.code == 409 &&
                                (failure !is GatewayFailure.Api || failure.wireCode == "ReviewEditorConflict")) GatewayResult.Success(decode(text))
                            else GatewayResult.Failure(failure)
                        }
                    }
                } catch (_: IOException) { // includes CharacterCodingException
                    GatewayResult.Failure(GatewayFailure.Transport)
                } catch (_: IllegalArgumentException) { // includes SerializationException
                    GatewayResult.Failure(GatewayFailure.Transport)
                }
                continuation.resume(result)
            }
        })
    }
}
