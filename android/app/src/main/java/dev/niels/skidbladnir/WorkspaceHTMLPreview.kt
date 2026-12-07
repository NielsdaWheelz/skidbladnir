package dev.niels.skidbladnir

import android.annotation.SuppressLint
import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import android.webkit.CookieManager
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import java.io.ByteArrayInputStream
import java.io.DataInputStream
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.SequenceInputStream
import java.nio.ByteBuffer
import java.nio.CharBuffer
import java.nio.charset.CodingErrorAction
import java.util.Collections
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking

private data class HTMLResource(val file: File, val mediaType: String)

@SuppressLint("SetJavaScriptEnabled") // Only the sandboxed working document runs authored scripts.
@Composable
internal fun WorkspaceHTMLPreview(file: File, name: String, partialSource: Boolean = false, app: MCPAppCall? = null,
    readDependency: (suspend (relative: String, destination: File) -> String)? = null): Unit = key(file, name, app, readDependency != null) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val origin = remember { "https://${UUID.randomUUID()}.skid-preview.invalid" }
    val sites = remember { if (app == null && readDependency != null) PreviewSiteAccess(origin) else null }
    val cached = remember { ConcurrentHashMap<String, Deferred<HTMLResource?>>() }
    var outside by remember { mutableStateOf<Uri?>(null) }
    var rendererStopped by remember { mutableStateOf(false) }
    var openFailed by remember { mutableStateOf(false) }
    fun openBrowser(link: Uri) {
        try { context.startActivity(Intent(Intent.ACTION_VIEW, link)) }
        catch (_: ActivityNotFoundException) { openFailed = true }
    }
    if (rendererStopped) {
        Text("The preview stopped. Close and reopen it to try again.")
    } else AndroidView(modifier = Modifier.fillMaxSize(), factory = { ctx ->
        fun asset(name: String) = ctx.assets.open(name).bufferedReader().use { it.readText() }
        val template = asset("working-file.html")
        val shell = when {
            app != null -> template.replace("<!-- app-host -->", "<script>" + asset("mcp-app-local.js") + "\n" + asset("mcp-app-host.js") + "</script>")
            sites != null -> template.replace("<!-- site-access -->", asset("working-site-host.html"))
            else -> template
        }.encodeToByteArray()
        val connectionCheck = if (sites != null) asset("working-connection-check.html").encodeToByteArray() else null
        val sitePrelude = if (sites != null) ctx.assets.open("working-file-sites.html").use { it.readBytes() } else null
        val appDocument = if (app == null) null else {
            val html = file.readText()
            val prefix = Regex("""(?is)^(?:\uFEFF?\s*<!doctype[^>]*>\s*)?(?:<meta http-equiv="Content-Security-Policy" content="[^"]*">)?""").find(html)!!.value
            (prefix + asset("mcp-app-bootstrap.html") + html.substring(prefix.length)).encodeToByteArray()
        }
        val linkActions = ctx.assets.open("working-file-links.html").use { it.readBytes() }
        val policy = if (app != null) asset("mcp-app-policy.txt").trim() else ctx.assets.open("working-file-policy.txt").bufferedReader().use { it.readText() }.trim().replace("{origin}", origin)
        WebView(ctx).apply {
            contentDescription = app?.offer?.title ?: name
            if (app != null && !installAppBridge(origin, app, scope)) {
                loadData("App bridge unavailable on this WebView", "text/plain", "utf-8")
                return@apply
            }
            if (sites != null) {
                CookieManager.getInstance().setAcceptThirdPartyCookies(this, false)
                // The trusted shell handles external links. Leave additional browsing windows unopened.
                settings.setSupportMultipleWindows(true)
            }
            settings.javaScriptEnabled = true
            settings.allowFileAccess = false
            settings.allowContentAccess = false
            settings.setGeolocationEnabled(false)
            settings.cacheMode = WebSettings.LOAD_NO_CACHE
            settings.setSupportZoom(true)
            settings.builtInZoomControls = true
            settings.displayZoomControls = false
            webViewClient = object : WebViewClient() {
                private fun local(url: Uri) = url.scheme == "https" && url.encodedAuthority == origin.removePrefix("https://")

                override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                    sites?.close()
                    rendererStopped = true
                    return true
                }

                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                    if (local(request.url) || request.url.toString() == "about:blank") return false
                    if (app == null && request.hasGesture() && request.url.scheme in setOf("http", "https")) {
                        if (request.isForMainFrame) openBrowser(request.url) else outside = request.url
                    }
                    return true
                }

                override fun shouldInterceptRequest(view: WebView, resource: WebResourceRequest): WebResourceResponse? {
                    fun missing() = WebResourceResponse("text/plain", "utf-8", 404, "Not found",
                        mapOf("Cache-Control" to "no-store"), ByteArrayInputStream(byteArrayOf()))
                    if (!local(resource.url)) {
                        if (!resource.isForMainFrame && sites?.accepts(resource.url.toString()) == true) return null
                        return missing()
                    }
                    val path = resource.url.path ?: return missing()
                    if (path == "/site" && sites != null) return sites.handle(resource) ?: missing()
                    if (resource.method !in setOf("GET", "HEAD")) return missing()
                    val headers = mutableMapOf("Cache-Control" to "no-store", "Referrer-Policy" to "no-referrer",
                        "X-Content-Type-Options" to "nosniff", "X-DNS-Prefetch-Control" to "off", "Content-Security-Policy" to "default-src 'none'; sandbox",
                        "Permissions-Policy" to "camera=(), microphone=(), geolocation=(), display-capture=(), clipboard-read=()")
                    if (connectionCheck != null && !resource.isForMainFrame && resource.method == "GET") {
                        if (path == "/connection-check") {
                            headers["Content-Security-Policy"] = "default-src 'none'; script-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'self'"
                            headers["Connection-Allowlist"] = "(\"$origin/connection-check/ok\"); report-to=skid-preview-check"
                            return WebResourceResponse("text/html", "utf-8", 200, "OK", headers, connectionCheck.inputStream())
                        }
                        if (path == "/connection-check/ok" || path == "/connection-check/blocked")
                            return WebResourceResponse("text/plain", "utf-8", 204, "No Content", headers, null)
                    }
                    if (app != null) headers["Permissions-Policy"] = headers.getValue("Permissions-Policy") + ", clipboard-write=()"
                    if (path == "/" && resource.isForMainFrame) {
                        headers["Content-Security-Policy"] = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-src 'self'; base-uri 'none'"
                        if (sites != null) headers["Content-Security-Policy"] += "; connect-src 'self'"
                        return WebResourceResponse("text/html", "utf-8", 200, "OK", headers, shell.inputStream())
                    }
                    if (path == "/source" && partialSource) {
                        val bytes = ByteArray(1024 * 1024)
                        try { DataInputStream(file.inputStream()).use { it.readFully(bytes) } }
                        catch (_: IOException) { return missing() }
                        // Decode a prefix without including an incomplete final UTF-8 character.
                        val text = CharBuffer.allocate(bytes.size)
                        Charsets.UTF_8.newDecoder().onMalformedInput(CodingErrorAction.REPLACE).decode(ByteBuffer.wrap(bytes), text, false)
                        text.flip()
                        return WebResourceResponse("text/plain", "utf-8", 200, "OK", headers,
                            if (resource.method == "HEAD") null else text.toString().byteInputStream())
                    }
                    val item = when {
                        path == "/source" -> HTMLResource(file, "text/plain")
                        path == "/files/$name" -> HTMLResource(file, "text/html")
                        path.startsWith("/files/") -> {
                            val fetch = readDependency ?: return missing()
                            val relative = path.removePrefix("/files/")
                            if (relative.length > 4096 || relative.contains('\\') || relative.split('/').any { it.isEmpty() || it.startsWith('.') }) return missing()
                            // WebView calls this on a resource thread. Give it only bytes verified by the paired gateway.
                            val read = cached.computeIfAbsent(relative) {
                                scope.async(Dispatchers.IO) {
                                    try {
                                        val output = File.createTempFile("resource-", ".bin", file.parentFile)
                                        try {
                                            HTMLResource(output, fetch(relative, output))
                                        } catch (e: Exception) {
                                            output.delete()
                                            throw e
                                        }
                                    } catch (e: CancellationException) { throw e }
                                    catch (_: Exception) { null }
                                }
                            }
                            val downloaded = try { runBlocking { read.await() } }
                            catch (_: CancellationException) { return missing() }
                            if (downloaded == null) { cached.remove(relative, read); return missing() }
                            downloaded
                        }
                        else -> return missing()
                    }
                    val permitted = if (path.startsWith("/files/")) sites?.sources() else null
                    if (permitted != null) {
                        val addresses = permitted.joinToString("") { " \"$it\"" }
                        headers["Connection-Allowlist"] = "(response-origin$addresses)"
                    }
                    if (item.mediaType == "text/html")
                        headers["Content-Security-Policy"] = policy.replace("{sites}", permitted.orEmpty().joinToString(" "))
                    if (item.mediaType == "image/svg+xml") headers["Content-Security-Policy"] = "default-src 'none'; style-src 'unsafe-inline'; sandbox"
                    if (resource.requestHeaders.entries.any { it.key.equals("Origin", true) && it.value == "null" })
                        headers["Access-Control-Allow-Origin"] = "null"
                    return try {
                        val stream = when {
                            resource.method == "HEAD" -> null
                            item.mediaType == "text/html" && appDocument != null -> appDocument.inputStream()
                            item.mediaType == "text/html" && sitePrelude != null -> workingDocument(item.file, sitePrelude, linkActions)
                            item.mediaType == "text/html" -> SequenceInputStream(item.file.inputStream(), linkActions.inputStream())
                            else -> item.file.inputStream()
                        }
                        WebResourceResponse(item.mediaType, if (item.mediaType.startsWith("text/")) "utf-8" else null,
                            200, "OK", headers, stream)
                    } catch (_: IOException) { missing() }
                }
            }
            val suffix = (if (partialSource) "&partialSource" else "") + (if (sites != null) "&siteAccess" else "")
            loadUrl("$origin/?file=${Uri.encode(name)}&nativeLinks$suffix")
        }
    }, onRelease = { sites?.close(); if (!rendererStopped) it.stopLoading(); it.destroy() })
    outside?.let { link ->
        AlertDialog(onDismissRequest = { outside = null }, title = { Text("Open link in your browser?") },
            text = { Text(link.toString()) }, confirmButton = {
                TextButton(onClick = {
                    outside = null
                    openBrowser(link)
                }) { Text("Open link") }
            }, dismissButton = { TextButton(onClick = { outside = null }) { Text("Cancel") } })
    }
    if (openFailed) AlertDialog(onDismissRequest = { openFailed = false }, text = { Text("No browser is available to open this link.") },
        confirmButton = { TextButton(onClick = { openFailed = false }) { Text("Close") } })
}

private val workingProlog = Regex("""(?is)^(?:\xEF\xBB\xBF)?(?:[ \t\n\f\r]++|<!--.*?-->|<!doctype\b[^>]*>)*""")

private fun workingDocument(file: File, prelude: ByteArray, links: ByteArray): InputStream {
    val source = file.inputStream()
    try {
        // Keep the original document mode. Install the viewer's observers before authored policy and scripts.
        // A long introductory comment may require more than the initial buffer.
        var lookahead = 8192
        while (true) {
            val first = source.readNBytes(lookahead)
            // The HTML delimiters are ASCII. Each decoded character must index exactly one source byte.
            val matcher = workingProlog.toPattern().matcher(first.toString(Charsets.ISO_8859_1))
            check(matcher.lookingAt())
            if (first.size < lookahead || !matcher.hitEnd()) {
                val prefix = matcher.end()
                return SequenceInputStream(Collections.enumeration(listOf(
                    first.inputStream(0, prefix), prelude.inputStream(), links.inputStream(),
                    first.inputStream(prefix, first.size - prefix), source
                )))
            }
            source.channel.position(0)
            lookahead *= 2
        }
    } catch (failure: Exception) {
        source.close()
        throw failure
    }
}
