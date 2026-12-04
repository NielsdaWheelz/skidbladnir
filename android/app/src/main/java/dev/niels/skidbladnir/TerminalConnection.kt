package dev.niels.skidbladnir

import android.os.Handler
import android.os.Looper
import java.io.IOException
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.serialization.Serializable
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encodeToString
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString

// The gateway reads at most this much per client frame (terminal.MaximumFrameBytes).
private const val MAXIMUM_TERMINAL_FRAME_BYTES = 64 * 1024
private const val MAXIMUM_TERMINAL_QUEUE_BYTES = 1024 * 1024L

// A gateway text frame as the phone reads it (rules.md trust boundaries): its kind, Hello's and
// Presence's attached-client count and an Error's code and message. Everything else is ignored.
@Serializable private class TerminalFrame(
    val kind: String,
    val attachedClients: Int? = null,
    val error: TerminalFrameError? = null,
)
@Serializable private class TerminalFrameError(val code: String, val message: String)
@Serializable private data class TerminalResize(val kind: String, val columns: Int, val rows: Int)

private fun resizeFrame(columns: Int, rows: Int): String =
    productJson.encodeToString(TerminalResize("Resize", columns, rows))

// Hello and Presence both report the attached-client count; the phone reads nothing else from Hello.
internal interface TerminalConnectionObserver {
    fun onConnected(attachedClients: Int)
    fun onFailure(failure: GatewayFailure)
}

internal class TerminalConnection(
    private val client: GatewayClient,
    private val credential: MachineCredential,
    private val target: SessionTarget,
    private val pane: RawPane,
    initialViewport: TerminalViewport.Fitted,
    private val page: TerminalPage,
    private val observer: TerminalConnectionObserver,
) : WebSocketListener() {
    private val stopped = AtomicBoolean(false)
    private val monitor = Any()
    private val main = Handler(Looper.getMainLooper())
    private var socket: WebSocket? = null
    private var opened = false

    // The gateway creates no PTY until a valid Resize arrives, so the measured
    // grid waits here for open and is the first client frame; a grid change
    // before open replaces it.
    private var openingResize = resizeFrame(initialViewport.columns, initialViewport.rows)

    fun start() {
        // Holding the monitor keeps a fast fail() from running before `socket` is set.
        synchronized(monitor) {
            socket = client.http.newWebSocket(client.terminalRequest(credential, target, pane), this)
        }
    }

    override fun onOpen(webSocket: WebSocket, response: Response) {
        synchronized(monitor) {
            if (stopped.get()) {
                webSocket.cancel()
                return
            }
            if (response.headers.values("Skidbladnir-Pane-Id") != listOf(pane.paneId) ||
                response.headers.values("Skidbladnir-Pane-Generation") != listOf(pane.generation)
            ) {
                fail(gatewayApiFailure("TerminalTargetChanged", "The host did not confirm the selected pane."))
                return
            }
            opened = true
            if (!webSocket.send(openingResize)) fail()
        }
    }

    // Undecodable text, an unknown kind or a missing field the phone reads loses the connection.
    override fun onMessage(webSocket: WebSocket, text: String) {
        val frame = try {
            productJson.decodeFromString<TerminalFrame>(text)
        } catch (_: IllegalArgumentException) { // includes SerializationException
            return fail()
        }
        when (frame.kind) {
            "Hello", "Presence" -> {
                val attachedClients = frame.attachedClients ?: return fail()
                main.post { if (!stopped.get()) observer.onConnected(attachedClients) }
            }
            "Error" -> {
                val error = frame.error ?: return fail()
                fail(gatewayApiFailure(error.code, error.message))
            }
            else -> fail()
        }
    }

    override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
        // Unbounded until main runs it: the budget in LockedTerminalWebView.write
        // counts a frame only then.
        val payload = bytes.toByteArray()
        main.post { if (!stopped.get()) page.write(payload) }
    }

    override fun onClosing(webSocket: WebSocket, code: Int, reason: String) = fail()

    override fun onClosed(webSocket: WebSocket, code: Int, reason: String) = fail()

    // A refused upgrade carries the gateway's http error envelope; any other failure loses the connection.
    override fun onFailure(webSocket: WebSocket, throwable: Throwable, response: Response?) {
        val refusal = try {
            response?.use { decodeGatewayHttpFailure(it.code, it.readGatewayBody()) }
        } catch (_: IOException) { null }
        fail(refusal ?: GatewayFailure.Transport)
    }

    // After open each Resize goes out at once; OkHttp's queue keeps it ahead of
    // later input.
    fun resize(columns: Int, rows: Int) {
        val encoded = resizeFrame(columns, rows)
        synchronized(monitor) {
            if (stopped.get()) return
            if (!opened) {
                openingResize = encoded
            } else if (!checkNotNull(socket).send(encoded)) {
                fail()
            }
        }
    }

    fun send(bytes: ByteArray) {
        synchronized(monitor) {
            val activeSocket = socket
            if (stopped.get() || activeSocket == null) return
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
