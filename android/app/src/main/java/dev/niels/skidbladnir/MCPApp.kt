package dev.niels.skidbladnir

import android.util.Base64
import android.webkit.WebView
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.launch
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.File
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*

@Serializable internal data class ReviewMCPApp(val id: String, val thread: String, val title: String) {
    fun valid() = runCatching { UUID.fromString(thread).toString() == thread }.getOrDefault(false) &&
        id.matches(Regex("[0-9a-f]{64}"))
}

private val appGatewayMethods = setOf("open", "tools/info", "tools/call", "resources/read",
    "app/authorize", "ui/message", "ui/update-model-context")
private val appLocalMethods = setOf("client/save-file", "client/open-file", "client/copy-text")

internal class MCPAppCall(val offer: ReviewMCPApp, val machine: MachineHandle, private val gateway: ReviewGateway,
    val local: suspend (String, JsonObject, suspend () -> Boolean) -> JsonObject) {
    private var snapshot: JsonObject? = null

    suspend fun request(method: String, params: JsonObject): JsonObject {
        require(method == "document" || method in appGatewayMethods)
        if (method == "open") snapshot?.let { return it }
        return gateway.read(machine, "POST", listOf("app-conversations", offer.thread, "mcp-apps", offer.id),
            buildJsonObject { put("method", method); put("params", params) })
    }

    suspend fun load(file: File) {
        require(offer.valid())
        val manifest = request("open", JsonObject(emptyMap()))
        val size = manifest["size"]?.jsonPrimitive?.intOrNull ?: error("Missing app document size")
        require(size in 1..(5 * 1024 * 1024) && manifest.word("title") == offer.title &&
            manifest["arguments"] is JsonObject && manifest["toolResult"] is JsonObject)
        val digest = java.security.MessageDigest.getInstance("SHA-256")
        file.outputStream().use { output ->
            var offset = 0
            while (offset < size) {
                val chunk = request("document", buildJsonObject { put("offset", offset) })
                val bytes = Base64.decode(requireNotNull(chunk.word("data")), Base64.DEFAULT)
                require(bytes.size in 1..minOf(48 * 1024, size - offset)) { "Incomplete app document" }
                output.write(bytes)
                digest.update(bytes)
                offset += bytes.size
            }
        }
        require(digest.digest().joinToString("") { "%02x".format(it) } == manifest.word("sha256")) { "App document changed" }
        snapshot = JsonObject(manifest + ("scope" to buildJsonObject {
            put("machine", machine.encoded); put("thread", offer.thread); put("appId", offer.id)
        }))
    }
}

internal fun WebView.installAppBridge(origin: String, app: MCPAppCall, scope: CoroutineScope): Boolean {
    if (!WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER)) return false
    var pendingCheck: Pair<String, CompletableDeferred<Boolean>>? = null
    suspend fun maySave(view: WebView): Boolean {
        val nonce = UUID.randomUUID().toString()
        val result = CompletableDeferred<Boolean>()
        pendingCheck = nonce to result
        return try {
            view.evaluateJavascript("""
                (async () => {
                  let allowed = false;
                  try { allowed = typeof window.skidAppMaySave === 'function' && await window.skidAppMaySave() === true } catch {}
                  window.skidMcp.postMessage(JSON.stringify({saveCheck:"$nonce", allowed}));
                })()
            """.trimIndent(), null)
            withTimeoutOrNull(15_000) { result.await() } ?: false
        } finally { if (pendingCheck?.first == nonce) pendingCheck = null }
    }
    WebViewCompat.addWebMessageListener(this, "skidMcp", setOf(origin)) { view, message, sender, main, reply ->
        if (main && sender.toString().trimEnd('/') == origin && android.net.Uri.parse(view.url.orEmpty()).path == "/") {
            val request = runCatching { productJson.parseToJsonElement(message.data ?: "").jsonObject }.getOrNull()
            val check = pendingCheck
            if (check != null && request?.word("saveCheck") == check.first) {
                check.second.complete(request["allowed"] == JsonPrimitive(true))
                return@addWebMessageListener
            }
            val id = request?.get("id")?.jsonPrimitive?.longOrNull
            val method = request?.word("method")
            val params = request?.get("params") as? JsonObject
            if (id != null && (method in appGatewayMethods || method in appLocalMethods) && params != null) scope.launch {
                val result = try {
                    val command = requireNotNull(method)
                    val value = if (command in appLocalMethods) app.local(command, params) { maySave(view) }
                        else app.request(command, params)
                    buildJsonObject { put("id", id); put("result", value) }
                } catch (e: CancellationException) { throw e }
                catch (e: Exception) { buildJsonObject { put("id", id); put("error", "App request unavailable") } }
                reply.postMessage(result.toString())
            }
        }
    }
    return true
}

@Composable
internal fun MCPAppButton(offer: ReviewMCPApp, machine: MachineHandle, gateway: ReviewGateway) = key(machine, offer) {
    var showing by remember { mutableStateOf(false) }
    if (offer.valid()) TextButton(onClick = { showing = true }) { Text("Open app · ${offer.title}") }
    if (showing) {
        val local = rememberAppFileActions()
        val call = remember(local) { MCPAppCall(offer, machine, gateway, local) }
        val cache = LocalContext.current.cacheDir
        var file by remember { mutableStateOf<File?>(null) }
        var problem by remember { mutableStateOf<String?>(null) }
        LaunchedEffect(call) {
            val copy = File.createTempFile("mcp-app-", ".html", cache)
            try {
                withContext(Dispatchers.IO) { call.load(copy) }
                file = copy
                kotlinx.coroutines.awaitCancellation()
            } catch (e: CancellationException) { throw e }
            catch (e: Exception) { problem = "${machine.encoded} · ${offer.title} · ${(e as? ReviewCallFailure)?.message ?: "Could not open app document"}" }
            finally { copy.delete() }
        }
        Dialog(onDismissRequest = { showing = false }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
            Surface {
                Column(Modifier.fillMaxSize()) {
                    Row {
                        TextButton(onClick = { showing = false }) { Text("Close") }
                        Text(offer.title)
                    }
                    val copy = file
                    if (copy == null) Text(problem ?: "Opening app…")
                    else WorkspaceHTMLPreview(copy, "app.html", app = call)
                }
            }
        }
    }
}
