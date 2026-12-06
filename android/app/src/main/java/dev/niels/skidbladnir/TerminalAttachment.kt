package dev.niels.skidbladnir

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.Deferred

internal sealed interface TerminalUiStatus {
    data object Preparing : TerminalUiStatus
    data object Connecting : TerminalUiStatus
    data class Connected(val attachedClients: Int) : TerminalUiStatus
    data class ReconnectRequired(val message: String = "Reconnect required.") : TerminalUiStatus
}

/** The effective viewport, tracked independently of the connection. */
internal sealed interface TerminalViewport {
    data object Pending : TerminalViewport
    data class Fitted(val columns: Int, val rows: Int) : TerminalViewport
    data object TooSmall : TerminalViewport
}

internal fun terminalActionAdmissible(machineCanMutate: Boolean, connection: TerminalUiStatus): Boolean =
    machineCanMutate && when (connection) {
        is TerminalUiStatus.Connected, is TerminalUiStatus.ReconnectRequired -> true
        TerminalUiStatus.Preparing, TerminalUiStatus.Connecting -> false
    }

/** User ingress (touch, focus, typing, accessories) needs both an attachment and a fitted grid. */
internal fun terminalInputAdmissible(connection: TerminalUiStatus, viewport: TerminalViewport): Boolean =
    connection is TerminalUiStatus.Connected && viewport is TerminalViewport.Fitted

/** One foreground attempt. The page and socket call their owner directly, including after its retirement. */
internal class TerminalAttachment(
    private val credential: MachineCredential,
    target: SessionTarget,
    val rawPane: RawPane?,
    private val notifications: NotificationOwner,
    private val accessFailure: (GatewayFailure) -> Boolean,
) : TerminalConnectionObserver {
    private val binding = rawPane?.let { TerminalBinding(it.paneId, "Skidbladnir-Pane-Generation", it.generation) }
        ?: target.session.takeIf { it.direct }?.let { TerminalBinding(it.activePaneId, "Skidbladnir-Pane-Process", requireNotNull(it.open.target?.root)) }
    var target by mutableStateOf(target)
        private set
    var status by mutableStateOf<TerminalUiStatus>(TerminalUiStatus.Preparing)
        private set
    var viewport by mutableStateOf<TerminalViewport>(TerminalViewport.Pending)
        private set
    private var detached = false
    private var page: TerminalPage? = null
    private var connection: TerminalConnection? = null
    private var unpresentedVisit: Deferred<NotificationRow?>? = null
    val presented: Boolean get() = connection != null && unpresentedVisit == null
    val rawPaneAvailable: Boolean get() = rawPane?.let { pane ->
        target.session.permitsPane(pane)
    } ?: (binding != null && target.session.activePaneId == binding.paneId &&
        target.session.open.target?.root?.let { it == binding.value } != false)
    val rawInputAllowed: Boolean get() = !detached && rawPaneAvailable

    fun observe(session: TmuxSession) {
        target = target.copy(session = session)
        if (binding != null && !rawPaneAvailable) reconnectRequired("Selected pane is no longer available.")
    }

    fun ready(source: TerminalPage) {
        if (detached || page != null) return
        page = source
        status = TerminalUiStatus.Connecting
        connectIfReady()
    }

    fun resize(next: TerminalViewport) {
        if (detached) return
        viewport = next
        if (next is TerminalViewport.Fitted) {
            val socket = connection
            if (socket == null) connectIfReady() else socket.resize(next.columns, next.rows)
        }
    }

    private fun connectIfReady() {
        val pane = binding?.takeIf { !detached && rawPaneAvailable } ?: return
        val ready = page ?: return
        val fit = viewport as? TerminalViewport.Fitted ?: return
        val life = target.lifetime
        unpresentedVisit = notifications.beginVisit(NotificationKey(life.machine.encoded, life.tmuxId, life.identityToken, pane.paneId))
        connection = TerminalConnection(GatewayClient, credential, target, pane, fit, ready, this).also { it.start() }
    }

    override fun onConnected(attachedClients: Int) {
        if (!detached) status = TerminalUiStatus.Connected(attachedClients)
    }

    override fun onFailure(failure: GatewayFailure) {
        if (!detached && !accessFailure(failure)) reconnectRequired((failure as? GatewayFailure.Api)?.message)
    }

    fun owns(source: TerminalPage): Boolean = page === source

    fun present(source: TerminalPage) {
        val visit = unpresentedVisit ?: return
        if (!owns(source)) return
        unpresentedVisit = null
        notifications.presented(visit)
    }

    fun send(bytes: ByteArray) {
        if (rawInputAllowed && status is TerminalUiStatus.Connected) connection?.send(bytes)
    }

    fun sendAccessory(accessory: TerminalAccessory) {
        if (rawInputAllowed && terminalInputAdmissible(status, viewport)) page?.sendAccessory(accessory)
    }

    fun resetInputState() = page?.resetInputState()
    fun setTextSize(sp: Int) = page?.setTextSize(sp)

    fun release(source: TerminalPage) {
        if (owns(source)) detach()
    }

    fun pageFailed() {
        if (detached) return
        status = TerminalUiStatus.ReconnectRequired()
        connection?.terminalUnavailable() ?: detach()
    }

    fun reconnectRequired(message: String? = null) {
        detach()
        status = message?.let(TerminalUiStatus::ReconnectRequired) ?: TerminalUiStatus.ReconnectRequired()
    }

    fun detach() {
        detached = true
        unpresentedVisit?.cancel()
        unpresentedVisit = null
        page?.resetInputState()
        page = null
        connection?.detach()
        connection = null
    }
}
