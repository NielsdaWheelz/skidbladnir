package dev.niels.skidbladnir

import java.io.IOException
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.buffer
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.decodeFromString
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Response

internal suspend fun GatewayClient.readLifecycleCurrent(credential: MachineCredential): GatewayResult<SessionsResponse> {
    repeat(2) { attempt ->
        val result = collectCurrentPages(credential)
        if (result is GatewayResult.Success || attempt == 1 ||
            (result as? GatewayResult.Failure)?.failure.let { it as? GatewayFailure.Api }?.wireCode != "CurrentSnapshotExpired"
        ) return result
    }
    return GatewayResult.Failure(GatewayFailure.Transport)
}

internal fun decodeCurrentPage(raw: String, first: Boolean): LifecycleCurrentPage {
    val page = productJson.parseToJsonElement(raw).jsonObject
    val protocol = page["currentProtocol"]
    if ((first || protocol != null) && protocol != JsonPrimitive(CURRENT_PROTOCOL)) throw LifecycleProtocolMismatch()
    require(first || protocol == null)
    val common = setOf("slot", "state", "scope", "candidate", "name", "group", "workspace", "observed_at")
    val open = common + setOf("display", "parent", "statusObservedAt", "statusThread", "parentRevision", "parentUnresolved", "family", "detached")
    for (element in requireNotNull(page["rows"]).jsonArray) {
        val row = element.jsonObject
        val state = Json.decodeFromJsonElement<RecoveryState>(requireNotNull(row["state"]))
        Json.decodeFromJsonElement<RecoverySlot>(requireNotNull(row["slot"]))
        row["candidate"]?.let { Json.decodeFromJsonElement<RecoveryCandidate>(it) }
        row["scope"]?.let { Json.decodeFromJsonElement<RecoveryScope>(it) }
        require((if (state is RecoveryState.Open) open else common).containsAll(row.keys))
    }
    return productJson.decodeFromJsonElement<LifecycleCurrentPage>(page)
}

private suspend fun GatewayClient.collectCurrentPages(credential: MachineCredential): GatewayResult<SessionsResponse> {
    var first: LifecycleCurrentPage? = null
    var cursor: String? = null
    var last = ""
    val sessions = mutableListOf<TmuxSession>()
    val pending = mutableListOf<LifecycleCurrentRow>()
    val instances = mutableSetOf<String>()
    val host = credential.machine.handle
    while (true) {
        val result = call(credential, "GET", listOf("v2", "current"), null, 200,
            decode = { decodeCurrentPage(it, cursor == null) },
            query = cursor?.let { mapOf("cursor" to it) } ?: emptyMap(), maximumResponseBytes = 1 shl 20)
        val page = when (result) {
            is GatewayResult.Success -> result.value
            is GatewayResult.Failure -> return result
        }
        val initial = first ?: page.also { first = it }
        val authority = initial.authority ?: return GatewayResult.Failure(GatewayFailure.Transport)
        if (authority.host != host) return GatewayResult.Failure(
            gatewayApiFailure("MachineIdentityMismatch", "machine identity changed"),
        )
        if (cursor != null && page.authority != null || initial.version != page.version || initial.observedAt != page.observedAt) {
            return GatewayResult.Failure(GatewayFailure.Transport)
        }
        for (row in page.rows) {
            if (row.slot.sessionId <= last) return GatewayResult.Failure(GatewayFailure.Transport)
            last = row.slot.sessionId
            val live = (row.state as? RecoveryState.Open)?.value
            if (live == null) {
                pending += row
                continue
            }
            val target = live.target
            if (target.address.host != host || target.address.enrollment != authority.enrollment || !instances.add(target.address.instance)) {
                return GatewayResult.Failure(GatewayFailure.Transport)
            }
            val session = currentDisplay(target, row.name, row.group, row.workspace, row.display, row.parent, row.parentRevision, row.parentUnresolved)
                ?: return GatewayResult.Failure(GatewayFailure.Transport)
            sessions += session.copy(statusObservedAt = row.statusObservedAt, lifecycleTargets = listOf(target), recoverySlot = row.slot, recoveryReadiness = live.readiness, recoveryReason = live.reason, recoveryCandidate = row.candidate, recoveryScope = row.scope, recoverySurface = live.surface, recoveryFamily = row.family, detached = row.detached)

        }
        if (page.next == null) return GatewayResult.Success(SessionsResponse(
            MachineSummary(host, branchProtocol = 2), initial.observedAt, null, initial.profiles, sessions,
            lifecycleRevision = initial.version, lifecycleAuthority = authority, pendingRecovery = pending,
        ))
        if (page.rows.isEmpty() || page.next == cursor) {
            return GatewayResult.Failure(gatewayApiFailure("CurrentSnapshotExpired", "The session list changed. Reload this host."))
        }
        cursor = page.next
    }
}

internal fun currentDisplay(
    target: LifecycleLiveTarget, name: String, group: String? = null, workspace: String? = null, observed: TmuxSession? = null,
    parent: LifecycleLiveTarget? = null, parentRevision: String? = null, parentUnresolved: Boolean = false,
): TmuxSession? {
    val binding = target.binding
    fun withFamily(display: TmuxSession) = if (parentRevision == null && !parentUnresolved) display else display.copy(
        reportedParent = parent?.lifecycleLifetime(), parentRevision = parentRevision, parentUnresolved = parentUnresolved,
    )
    observed?.let { display ->
        val matches = when (binding) {
            is LifecycleBinding.Owned -> display.identityToken == binding.session &&
                display.rawPanes.any { it.paneId == binding.pane && it.generation == binding.generation }
            is LifecycleBinding.Imported -> display.identityToken == binding.session && display.activePaneId == binding.pane &&
                display.open.target?.root == binding.birth
            is LifecycleBinding.Managed -> display.conversationId == binding.conversation
        }
        if (!matches) return null
        if (binding is LifecycleBinding.Owned) {
            val panes = display.rawPanes.filter { it.paneId == binding.pane && it.generation == binding.generation }
            val pane = panes.singleOrNull()
            val selected = display.activePaneId == binding.pane
            return withFamily(display.copy(activePaneId = binding.pane, rawPanes = panes,
                foreground = pane?.foreground, foregroundUnknown = pane?.foregroundUnknown ?: true,
                agent = display.agent.takeIf { selected }, connection = display.connection.takeIf { selected },
                open = if (display.open.kind in setOf("choosePane", "terminal")) SessionOpen("terminal", paneId = binding.pane, generation = binding.generation) else display.open))
        }
        return withFamily(display)
    }
    val unavailable = StatusPresentation(SessionSign.Unknown, false, "checking status")
    val shell = TmuxSession(tmuxName = name, nameMode = NameMode.Automatic, character = CharacterSummary("", ""),
        group = group?.let(::groupLabelOf), cwd = workspace, status = unavailable, open = SessionOpen("unsupported"))
    return withFamily(when (binding) {
        is LifecycleBinding.Owned -> shell.copy(tmuxId = "$" + binding.session.substringAfterLast('.'), identityToken = binding.session,
            activePaneId = binding.pane, foregroundUnknown = true, open = SessionOpen("terminal", paneId = binding.pane, generation = binding.generation),
            rawPanes = listOf(RawPane(binding.pane, binding.generation, "", 0, 0, "", "", foregroundUnknown = true)))
        is LifecycleBinding.Imported -> {
            val id = "$" + binding.session.substringAfterLast('.')
            shell.copy(tmuxId = id, identityToken = binding.session, activePaneId = binding.pane, foregroundUnknown = true,
                open = SessionOpen("direct", BranchTarget(id, binding.session, binding.pane, binding.birth)))
        }
        is LifecycleBinding.Managed -> shell.copy(open = SessionOpen("managed", BranchTarget(conversationId = binding.conversation)))
    })
}

internal fun TmuxSession.matchesRecovery(conversation: ReviewConversation): Boolean {
    val c = recoveryCandidate ?: return false
    val scope = recoveryScope ?: return false
    val binding = lifecycleTargets.singleOrNull()?.binding
    return recoverySlot != null && (binding is LifecycleBinding.Owned || binding is LifecycleBinding.Imported) &&
        scope.provider == conversation.provider && scope.account == conversation.account &&
        (conversation.thread == c.thread || conversation.thread == c.nativeThread)
}

internal fun currentEndpointFailure(status: Int, failure: GatewayFailure): GatewayFailure =
    if (status == 404 || status == 400 && (failure as? GatewayFailure.Api)?.wireCode == "InvalidRequest")
        gatewayApiFailure("LifecycleProtocolMismatch", "update required")
    else failure

internal class WatchFailure(val failure: GatewayFailure) : IOException()

internal fun GatewayClient.watchLifecycleCurrent(credential: MachineCredential) =
    watchGatewayEvents(credential, listOf("v2", "current", "watch"), 45) { event, lines ->
        if (event != "event: revision") throw IOException("invalid current watch event")
        val data = lines.readUtf8LineStrict(1024)
        if (!data.startsWith("data: ") || lines.readUtf8LineStrict(1024).isNotEmpty()) throw IOException("invalid current watch data")
        productJson.decodeFromString<LifecycleCurrentRevision>(data.substring(6))
    }

internal fun <T> GatewayClient.watchGatewayEvents(
    credential: MachineCredential,
    path: List<String>,
    idleSeconds: Long,
    readEvent: (String, okio.BufferedSource) -> T,
) = callbackFlow {
    val request = authorizedRequest(credential, path).header("Accept", "text/event-stream").build()
    val watch = http.newBuilder().readTimeout(idleSeconds, TimeUnit.SECONDS).build().newCall(request)
    watch.enqueue(object : Callback {
        override fun onFailure(call: Call, e: IOException) { close(e) }

        override fun onResponse(call: Call, response: Response) {
            try {
                response.use {
                    val body = it.body ?: throw IOException("event stream has no body")
                    val content = body.contentType()
                    if (!it.isSuccessful) {
                        val failure = decodeGatewayHttpFailure(it.code, it.readGatewayBody(64 * 1024))
                        throw WatchFailure(if (path == listOf("v2", "current", "watch")) currentEndpointFailure(it.code, failure) else failure)
                    }
                    if (content?.type != "text" || content.subtype != "event-stream") {
                        throw IOException("event stream unavailable")
                    }
                    val lines = body.source()
                    while (!call.isCanceled()) {
                        val event = lines.readUtf8LineStrict(1024)
                        if (event.isEmpty() || event.startsWith(":")) continue
                        if (trySend(readEvent(event, lines)).isClosed) return
                    }
                }
            } catch (e: IOException) {
                close(e)
            } catch (e: IllegalArgumentException) {
                close(IOException("invalid event stream", e))
            }
        }
    })
    awaitClose { watch.cancel() }
}.buffer(Channel.CONFLATED)
