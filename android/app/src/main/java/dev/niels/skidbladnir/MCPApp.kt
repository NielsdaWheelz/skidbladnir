package dev.niels.skidbladnir

import android.util.Base64
import android.webkit.WebView
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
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

internal class MCPAppCall(val offer: ReviewMCPApp, val machine: MachineHandle, private val gateway: ReviewGateway) {
    private var snapshot: JsonObject? = null

    suspend fun request(method: String, params: JsonObject): JsonObject {
        require(method in setOf("open", "document", "tools/info", "tools/call", "resources/read"))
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
        snapshot = manifest
    }
}

internal fun WebView.installAppBridge(origin: String, app: MCPAppCall, scope: CoroutineScope): Boolean {
    if (!WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER)) return false
    WebViewCompat.addWebMessageListener(this, "skidMcp", setOf(origin)) { _, message, sender, main, reply ->
        if (main && sender.toString().trimEnd('/') == origin) {
            val request = runCatching { productJson.parseToJsonElement(message.data ?: "").jsonObject }.getOrNull()
            val id = request?.get("id")?.jsonPrimitive?.longOrNull
            val method = request?.word("method")
            val params = request?.get("params") as? JsonObject
            if (id != null && method in setOf("open", "resources/read", "tools/info", "tools/call") && params != null) scope.launch {
                val result = try {
                    val value = app.request(requireNotNull(method), params)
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
        val call = remember { MCPAppCall(offer, machine, gateway) }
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
