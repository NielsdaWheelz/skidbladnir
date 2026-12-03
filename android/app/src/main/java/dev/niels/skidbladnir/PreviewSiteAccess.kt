package dev.niels.skidbladnir

import android.security.NetworkSecurityPolicy
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import org.json.JSONArray
import org.json.JSONObject

/** Decisions made in the trusted shell of one open working file. WebView reads them on resource threads. */
internal class PreviewSiteAccess(private val origin: String) {
    private val allowed = linkedSetOf<String>()
    private val blocked = linkedSetOf<String>()
    private var closed = false

    @Synchronized fun close() {
        closed = true
        allowed.clear()
        blocked.clear()
    }

    @Synchronized fun sources(): List<String> = allowed.toList()

    @Synchronized fun accepts(url: String): Boolean = canonicalSite(url) in allowed

    @Synchronized fun handle(request: WebResourceRequest): WebResourceResponse? {
        fun header(name: String) = request.requestHeaders.entries.find { it.key.equals(name, ignoreCase = true) }?.value
        fun response(status: Int, message: String? = null): WebResourceResponse {
            val data = JSONObject().put("allowed", JSONArray(allowed)).put("blocked", JSONArray(blocked))
            if (message != null) data.put("message", message)
            return WebResourceResponse("application/json", "utf-8", status, if (status == 200) "OK" else "Forbidden",
                mapOf("Cache-Control" to "no-store", "X-Content-Type-Options" to "nosniff"), data.toString().byteInputStream())
        }
        if (closed || request.isForMainFrame || header("X-Skid-Preview") != "sites") return null
        val caller = header("Origin")
        if (request.method == "GET" && (caller == null || caller == origin)) return response(200)
        if (request.method != "POST" || caller != origin) return null
        val site = header("X-Skid-Preview-Site") ?: return null
        if (site == origin || site != canonicalSite(site)) return null
        when (header("X-Skid-Preview-Decision")) {
            "allow" -> {
                if (site in blocked) return response(403, "This site is blocked for this preview.")
                val url = site.toHttpUrlOrNull() ?: return null
                if (!url.isHttps && !NetworkSecurityPolicy.getInstance().isCleartextTrafficPermitted(url.host)) {
                    blocked += site
                    return response(403, "Android blocks unencrypted HTTP connections. Use HTTPS for this site.")
                }
                allowed += site
            }
            "block" -> if (site !in allowed) blocked += site
            else -> return null
        }
        return response(200)
    }

    private fun canonicalSite(raw: String): String? {
        val url = raw.toHttpUrlOrNull() ?: return null
        if (url.username.isNotEmpty() || url.password.isNotEmpty()) return null
        // Origin strings also become CSP source expressions. Accept literal hosts only.
        if (':' !in url.host && url.host.any { it !in 'a'..'z' && it !in '0'..'9' && it !in ".-_" }) return null
        return url.resolve("/")?.toString()?.removeSuffix("/")
    }
}
