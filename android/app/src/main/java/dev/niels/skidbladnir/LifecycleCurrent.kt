package dev.niels.skidbladnir

import java.io.IOException
import java.time.Instant
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.buffer
import kotlinx.coroutines.flow.callbackFlow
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

private suspend fun GatewayClient.collectCurrentPages(credential: MachineCredential): GatewayResult<SessionsResponse> {
    var first: LifecycleCurrentPage? = null
    var cursor: String? = null
    var last = ""
    val sessions = linkedMapOf<SessionLifetime, TmuxSession>()
    val host = credential.machine.handle
    while (true) {
        val result = call(credential, "GET", listOf("v2", "current"), null, 200,
            decode = { productJson.decodeFromString<LifecycleCurrentPage>(it) },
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
            val address = row.target.address
            if (address.host != host || address.enrollment != authority.enrollment || address.instance <= last) {
                return GatewayResult.Failure(GatewayFailure.Transport)
            }
            val session = currentDisplay(row) ?: return GatewayResult.Failure(GatewayFailure.Transport)
            last = address.instance
            val key = session.lifetime(host)
            val existing = sessions[key]
            sessions[key] = if (existing == null) {
                session.copy(lifecycleTargets = listOf(row.target))
            } else {
                val targets = existing.lifecycleTargets + row.target
                if (existing.parent != session.parent || existing.parentRevision != session.parentRevision ||
                    existing.parentUnresolved || session.parentUnresolved
                ) existing.copy(lifecycleTargets = targets, reportedParent = null, parentRevision = null, parentUnresolved = true)
                else existing.copy(lifecycleTargets = targets)
            }
        }
        if (page.next == null) return GatewayResult.Success(SessionsResponse(
            MachineSummary(host, branchProtocol = 2), initial.observedAt, null, initial.profiles, sessions.values.toList(),
            lifecycleRevision = initial.version, lifecycleAuthority = authority,
        ))
        if (page.rows.isEmpty() || page.next == cursor || Instant.now().isAfter(page.expiresAt)) {
            return GatewayResult.Failure(gatewayApiFailure("CurrentSnapshotExpired", "The session list changed. Reload this host."))
        }
        cursor = page.next
    }
}

internal fun currentDisplay(row: LifecycleCurrentRow): TmuxSession? {
    val binding = row.target.binding
    fun withFamily(display: TmuxSession) = if (row.parentRevision == null && !row.parentUnresolved) display else display.copy(
        reportedParent = row.parent?.lifecycleLifetime(), parentRevision = row.parentRevision, parentUnresolved = row.parentUnresolved,
    )
    row.display?.let { display ->
        val matches = when (binding) {
            is LifecycleBinding.Owned -> display.identityToken == binding.session &&
                display.rawPanes.any { it.paneId == binding.pane && it.generation == binding.generation }
            is LifecycleBinding.Imported -> display.identityToken == binding.session && display.activePaneId == binding.pane &&
                display.open.target?.root == binding.birth
            is LifecycleBinding.Managed -> display.conversationId == binding.conversation
        }
        return display.takeIf { matches }?.let(::withFamily)
    }
    val unavailable = StatusPresentation(SessionSign.Unknown, false, "checking status")
    val shell = TmuxSession(tmuxName = row.name, nameMode = NameMode.Automatic, character = CharacterSummary("", ""),
        group = row.group?.let(::groupLabelOf), cwd = row.workspace, status = unavailable, open = SessionOpen("unsupported"))
    return withFamily(when (binding) {
        is LifecycleBinding.Owned -> shell.copy(tmuxId = "$" + binding.session.substringAfterLast('.'), identityToken = binding.session,
            activePaneId = binding.pane, open = SessionOpen("terminal", paneId = binding.pane, generation = binding.generation),
            rawPanes = listOf(RawPane(binding.pane, binding.generation, "", 0, 0, "", "")))
        is LifecycleBinding.Imported -> {
            val id = "$" + binding.session.substringAfterLast('.')
            shell.copy(tmuxId = id, identityToken = binding.session, activePaneId = binding.pane,
                open = SessionOpen("direct", BranchTarget(id, binding.session, binding.pane, binding.birth)))
        }
        is LifecycleBinding.Managed -> shell.copy(open = SessionOpen("managed", BranchTarget(conversationId = binding.conversation)))
    })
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
