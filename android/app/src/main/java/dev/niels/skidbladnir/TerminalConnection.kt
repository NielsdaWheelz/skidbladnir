package dev.niels.skidbladnir

import android.os.Handler
import android.os.Looper
import java.io.IOException
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString

// The gateway reads at most this much per client frame (terminal.MaximumFrameBytes).
private const val MAXIMUM_TERMINAL_FRAME_BYTES = 64 * 1024
private const val MAXIMUM_TERMINAL_QUEUE_BYTES = 1024 * 1024L

internal const val TERMINAL_TOUCH_PROTOCOL = "skid.terminal.touch.v1"

private val terminalJson = Json(productJson) { classDiscriminator = "kind" }

@Serializable private sealed interface TerminalFrame {
    @Serializable @SerialName("Hello") data class Hello(val attachedClients: Int) : TerminalFrame
    @Serializable @SerialName("Presence") data class Presence(val attachedClients: Int) : TerminalFrame
    @Serializable @SerialName("Error") data class Failure(val error: TerminalFrameError) : TerminalFrame
    @Serializable @SerialName("ResizeRejected") data class ResizeRejected(val columns: Int, val rows: Int) : TerminalFrame
}

@Serializable private class TerminalFrameError(val code: String, val message: String)
@Serializable private data class TerminalResize(val kind: String, val columns: Int, val rows: Int)

private fun resizeFrame(columns: Int, rows: Int): String =
    productJson.encodeToString(TerminalResize("Resize", columns, rows))

// Hello and Presence both report the attached-client count; the phone reads nothing else from Hello.
internal interface TerminalConnectionObserver {
    fun onConnected(attachedClients: Int)
    fun onResizeRejected(columns: Int, rows: Int)
    fun onFailure(failure: GatewayFailure)
}

internal class TerminalConnection(
    private val client: GatewayClient,
    private val credential: MachineCredential,
    private val target: SessionTarget,
    private val pane: TerminalBinding,
    private val live: LifecycleLiveTarget?,
    private val initialViewport: TerminalViewport.Fitted,
    private val page: TerminalPage,
    private val observer: TerminalConnectionObserver,
) : WebSocketListener() {
    private val stopped = AtomicBoolean(false)
    private val monitor = Any()
    private val main = Handler(Looper.getMainLooper())
    private enum class Phase { Dialing, Attaching, Live }
    private var socket: WebSocket? = null
    private var phase = Phase.Dialing

    private var openingViewport = initialViewport

    fun start() {
        // Holding the monitor keeps a fast fail() from running before `socket` is set.
        synchronized(monitor) {
            socket = client.http.newWebSocket(client.terminalRequest(credential, target, pane, live, initialViewport), this)
        }
    }

    override fun onOpen(webSocket: WebSocket, response: Response) {
        synchronized(monitor) {
            if (stopped.get()) {
                webSocket.cancel()
                return
            }
            val confirmed = if (live == null) response.headers.values("Skidbladnir-Pane-Id") == listOf(pane.paneId) &&
                response.headers.values(pane.header) == listOf(pane.value) && response.headers.values(pane.otherHeader).isEmpty()
            else response.headers.values(LIFECYCLE_TARGET_HEADER) == listOf(live.encodeLifecycleReference())
            if (response.headers.values("Sec-WebSocket-Protocol") != listOf(TERMINAL_TOUCH_PROTOCOL) || !confirmed) {
                fail(gatewayApiFailure("TerminalTargetChanged", "The host did not confirm the selected pane."))
                return
            }
            phase = Phase.Attaching
            if (live == null || openingViewport != initialViewport) {
                if (!webSocket.send(resizeFrame(openingViewport.columns, openingViewport.rows))) fail()
            }
        }
    }

    // Undecodable text, an unknown kind or a missing field the phone reads loses the connection.
    override fun onMessage(webSocket: WebSocket, text: String) {
        val frame = try {
            terminalJson.decodeFromString<TerminalFrame>(text)
        } catch (_: IllegalArgumentException) { // includes SerializationException
            return fail()
        }
        synchronized(monitor) {
            if (stopped.get()) return
            when (frame) {
                is TerminalFrame.Hello -> {
                    if (phase != Phase.Attaching || frame.attachedClients < 0) return fail()
                    phase = Phase.Live
                    main.post { if (!stopped.get()) observer.onConnected(frame.attachedClients) }
                }
                is TerminalFrame.Presence -> {
                    if (phase != Phase.Live || frame.attachedClients < 0) return fail()
                    main.post { if (!stopped.get()) observer.onConnected(frame.attachedClients) }
                }
                is TerminalFrame.Failure -> fail(gatewayApiFailure(frame.error.code, frame.error.message))
                is TerminalFrame.ResizeRejected -> {
                    if (phase != Phase.Live) return fail()
                    main.post { if (!stopped.get()) observer.onResizeRejected(frame.columns, frame.rows) }
                }
            }
        }
    }

    override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
        synchronized(monitor) {
            if (stopped.get()) return
            if (phase != Phase.Live) return fail()
            val payload = bytes.toByteArray()
            main.post { if (!stopped.get()) page.write(payload) }
        }
    }

    override fun onClosing(webSocket: WebSocket, code: Int, reason: String) = fail()

    override fun onClosed(webSocket: WebSocket, code: Int, reason: String) = fail()

    // A refused upgrade carries the gateway's http error envelope; any other failure loses the connection.
    override fun onFailure(webSocket: WebSocket, throwable: Throwable, response: Response?) {
        val refusal = try {
            response?.use { decodeGatewayHttpFailure(it.code, it.readGatewayBody()) }
        } catch (_: IOException) { null }
        fail((refusal ?: GatewayFailure.Transport).forStoreBoundVisit(target.visitStore))
    }

    // After open each Resize goes out at once; OkHttp's queue keeps it ahead of
    // later input.
    fun resize(columns: Int, rows: Int) {
        val encoded = resizeFrame(columns, rows)
        synchronized(monitor) {
            if (stopped.get()) return
            if (phase == Phase.Dialing) {
                openingViewport = TerminalViewport.Fitted(columns, rows)
            } else if (!checkNotNull(socket).send(encoded)) {
                fail()
            }
        }
    }

    fun send(bytes: ByteArray) {
        synchronized(monitor) {
            val activeSocket = socket
            if (stopped.get() || activeSocket == null || phase != Phase.Live) return
            if (bytes.size + activeSocket.queueSize() > MAXIMUM_TERMINAL_QUEUE_BYTES) {
                fail()
                return
            }
            var offset = 0
            while (offset < bytes.size) {
                val byteCount = minOf(MAXIMUM_TERMINAL_FRAME_BYTES, bytes.size - offset)
                if (!activeSocket.send(bytes.toByteString(offset, byteCount))) {
                    fail()
                    return
                }
                offset += byteCount
            }
        }
    }

    fun detach() {
        if (!stopped.compareAndSet(false, true)) return
        synchronized(monitor) {
            socket?.send("""{"kind":"Detach"}""")
            socket?.close(1000, "Detach")
            socket = null
        }
    }

    fun terminalUnavailable() = fail()

    private fun fail(failure: GatewayFailure = GatewayFailure.Transport) {
        if (!stopped.compareAndSet(false, true)) return
        synchronized(monitor) {
            socket?.cancel()
            socket = null
        }
        main.post { observer.onFailure(failure) }
    }
}
