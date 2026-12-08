package dev.niels.skidbladnir

import android.annotation.SuppressLint
import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color
import android.os.Handler
import android.os.Looper
import android.util.TypedValue
import android.view.HapticFeedbackConstants
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.ViewConfiguration
import android.view.ViewGroup
import android.view.WindowInsets
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.widget.Toast
import androidx.webkit.WebMessageCompat
import androidx.webkit.WebMessagePortCompat
import androidx.webkit.WebResourceErrorCompat
import androidx.webkit.WebViewAssetLoader
import androidx.webkit.WebViewClientCompat
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import androidx.core.net.toUri
import androidx.core.view.OneShotPreDrawListener
import androidx.core.view.doOnPreDraw
import org.json.JSONException
import org.json.JSONObject

private const val LOCAL_ASSET_HOST = "appassets.androidplatform.net"
private const val TERMINAL_URL = "https://$LOCAL_ASSET_HOST/assets/terminal/index.html"
private const val MAXIMUM_PAGE_OUTPUT_BYTES = 1024 * 1024
private const val TERMINAL_PAGE_READY_TIMEOUT_MILLIS = 10_000L

internal interface TerminalPage {
    fun write(bytes: ByteArray)
    fun sendAccessory(accessory: TerminalAccessory)
    fun resetInputState()
    fun setTextSize(nominalSp: Int)
}

internal data class TerminalModifiers(
    val control: Boolean = false,
    val alt: Boolean = false,
    val shift: Boolean = false,
)

@Suppress("DEPRECATION") // The deprecated file-URL switches remain explicitly disabled as defense in depth.
@SuppressLint(
    "RequiresFeature",
    "SetJavaScriptEnabled", // justify-override: JavaScript is required only for the packaged asset-only xterm runtime.
    "ViewConstructor", // Code-only construction requires the terminal listener.
)
// Main-thread only: every entry (view and WebViewClient callbacks, the port
// callback registered on the main looper, TerminalConnection's posted writes,
// controller calls) runs on the UI thread, so its state needs no lock.
internal class LockedTerminalWebView(
    context: Context,
    nominalTextSizeSp: Int,
    private val prepared: Boolean,
    private val onPreparationFailed: () -> Unit,
) : WebView(context), TerminalPage {
    private val assetLoader = WebViewAssetLoader.Builder()
        .setDomain(LOCAL_ASSET_HOST)
        .addPathHandler("/assets/", WebViewAssetLoader.AssetsPathHandler(context))
        .build()
    private val main = Handler(Looper.getMainLooper())
    private val selectionToolbar = TerminalSelectionToolbar(this)
    private var pagePort: WebMessagePortCompat? = null
    private val binding = TerminalPageBinding<TerminalAttachment>()
    private var onAttachSelection: ((ScreenCapture) -> Unit)? = null
    private var onModifiersChanged: ((TerminalModifiers) -> Unit)? = null
    private var adoptionListener: OneShotPreDrawListener? = null
    private var unavailable = false
    private var disposed = false
    private var orientation = resources.configuration.orientation
    private var textSizeSp = nominalTextSizeSp
    // Output posted to the page that xterm has not yet written. Frames still
    // queued on a busy main looper count only once write runs.
    private var unappliedOutputBytes = 0
    private var waitingForFirstDraw = false
    private var firstVisualStateReady = false
    private val pageReadinessDeadline = Runnable(::markUnavailable)
    private var activeTouchEvent: MotionEvent? = null
    private val live: Boolean get() = binding.ready && !unavailable

    init {
        requireWebMessagePort()
        super.setEnabled(false)
        setBackgroundColor(Color.rgb(12, 13, 15))
        isFocusable = false
        importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS
        isHorizontalScrollBarEnabled = false
        isVerticalScrollBarEnabled = false
        overScrollMode = OVER_SCROLL_NEVER
        layoutParams = ViewGroup.LayoutParams(
            ViewGroup.LayoutParams.MATCH_PARENT,
            ViewGroup.LayoutParams.MATCH_PARENT,
        )
        settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = false
            databaseEnabled = false
            allowFileAccess = false
            allowContentAccess = false
            allowFileAccessFromFileURLs = false
            allowUniversalAccessFromFileURLs = false
            blockNetworkLoads = true
            blockNetworkImage = true
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            setSupportMultipleWindows(false)
            javaScriptCanOpenWindowsAutomatically = false
            builtInZoomControls = false
            displayZoomControls = false
            setSupportZoom(false)
            useWideViewPort = false
            loadWithOverviewMode = false
            textZoom = 100
            mediaPlaybackRequiresUserGesture = true
        }
        webViewClient = localAssetClient()
        main.postDelayed(pageReadinessDeadline, TERMINAL_PAGE_READY_TIMEOUT_MILLIS)
        loadUrl(TERMINAL_URL)
    }

    fun bind(
        attempt: TerminalAttachment,
        onAttachSelection: ((ScreenCapture) -> Unit)?,
        onModifiersChanged: (TerminalModifiers) -> Unit,
    ): Boolean {
        if (prepared && binding.owner == null && !unavailable && !disposed) {
            if (adoptionListener == null) {
                // Selection can change keyboard insets. Compare the prepared fit only after layout.
                adoptionListener = doOnPreDraw {
                    adoptionListener = null
                    attach(attempt, onAttachSelection, onModifiersChanged)
                }
                invalidate()
            }
            return false
        }
        return attach(attempt, onAttachSelection, onModifiersChanged)
    }

    private fun attach(
        attempt: TerminalAttachment,
        onAttachSelection: ((ScreenCapture) -> Unit)?,
        onModifiersChanged: (TerminalModifiers) -> Unit,
    ): Boolean {
        if (!binding.bind(attempt)) {
            if (binding.owner === attempt) return !unavailable && !disposed
            attempt.pageFailed()
            return false
        }
        if (unavailable || disposed) {
            attempt.pageFailed()
            return false
        }
        this.onAttachSelection = onAttachSelection
        this.onModifiersChanged = onModifiersChanged
        isFocusableInTouchMode = true
        importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_AUTO
        resetInputState()
        attempt.resize(binding.viewport)
        if (binding.ready) attempt.ready(this)
        return !unavailable
    }

    override fun scrollTo(x: Int, y: Int) {
        super.scrollTo(0, 0)
    }

    override fun scrollBy(x: Int, y: Int) {
        super.scrollTo(0, 0)
    }

    // Each frame goes to the page at once; the page acknowledges it when xterm
    // has written it, and more than the budget unwritten fails the page.
    override fun write(bytes: ByteArray) {
        if (!live) return
        if (unappliedOutputBytes + bytes.size > MAXIMUM_PAGE_OUTPUT_BYTES) {
            markUnavailable()
            return
        }
        unappliedOutputBytes += bytes.size
        postToPage(WebMessageCompat(bytes))
    }

    override fun sendAccessory(accessory: TerminalAccessory) {
        postCommand(JSONObject().put("kind", "Accessory").put("key", accessory.name))
    }

    override fun resetInputState() {
        selectionToolbar.hide()
        postCommand(JSONObject().put("kind", "ResetInputState"))
    }

    override fun setTextSize(nominalSp: Int) {
        if (textSizeSp == nominalSp) return
        textSizeSp = nominalSp
        postCommand(JSONObject().put("kind", "FontSize").put("fontSizeCssPx", fontSizeCssPx()))
        invalidatePreparedViewport()
    }

    // Android text scaling is applied exactly once, here; the page keeps
    // textZoom at 100 and zoom disabled, so CSS px map 1:1 onto dp.
    private fun fontSizeCssPx(): Double {
        val metrics = resources.displayMetrics
        return TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_SP, textSizeSp.toFloat(), metrics)
            .toDouble() / metrics.density
    }

    override fun setEnabled(enabled: Boolean) {
        if (!enabled && isEnabled) {
            cancelActiveTouch()
            resetInputState()
        }
        if (enabled != isEnabled) postCommand(JSONObject().put("kind", "InputEnabled").put("enabled", enabled))
        super.setEnabled(enabled)
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean = isEnabled && super.dispatchKeyEvent(event)

    override fun onDraw(canvas: Canvas) {
        super.onDraw(canvas)
        if (firstVisualStateReady) {
            firstVisualStateReady = false
            post { if (live) binding.owner?.present(this) }
        }
    }

    override fun onTouchEvent(event: MotionEvent): Boolean {
        if (!isEnabled) return false
        val handled = super.onTouchEvent(event)
        when (event.actionMasked) {
            MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> clearActiveTouch()
            MotionEvent.ACTION_DOWN -> if (handled) retainActiveTouch(event)
            MotionEvent.ACTION_MOVE,
            MotionEvent.ACTION_POINTER_DOWN,
            MotionEvent.ACTION_POINTER_UP,
            -> if (activeTouchEvent != null) retainActiveTouch(event)
        }
        return handled
    }

    override fun onWindowFocusChanged(hasWindowFocus: Boolean) {
        super.onWindowFocusChanged(hasWindowFocus)
        if (!hasWindowFocus) resetInputState()
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        if (newConfig.orientation == orientation) return
        orientation = newConfig.orientation
        resetInputState()
    }

    override fun onSizeChanged(width: Int, height: Int, oldWidth: Int, oldHeight: Int) {
        super.onSizeChanged(width, height, oldWidth, oldHeight)
        invalidatePreparedViewport()
        selectionToolbar.contentRectChanged()
    }

    override fun onDetachedFromWindow() {
        markUnavailable()
        super.onDetachedFromWindow()
    }

    fun dispose() {
        if (disposed) return
        disposed = true
        if (!unavailable) binding.owner?.release(this) // A failed page has already requested a verdict.
        cancelActiveTouch()
        closePage()
        stopLoading()
        clearHistory()
        (parent as? ViewGroup)?.removeView(this)
        removeAllViews()
        destroy()
    }

    private fun retainActiveTouch(event: MotionEvent) {
        activeTouchEvent?.recycle()
        activeTouchEvent = MotionEvent.obtain(event)
    }

    private fun clearActiveTouch() {
        activeTouchEvent?.recycle()
        activeTouchEvent = null
    }

    private fun cancelActiveTouch() {
        val active = activeTouchEvent ?: return
        activeTouchEvent = null
        val cancellation = MotionEvent.obtain(active)
        active.recycle()
        cancellation.action = MotionEvent.ACTION_CANCEL
        try {
            super.onTouchEvent(cancellation)
        } finally {
            cancellation.recycle()
        }
    }

    @SuppressLint("MissingOnRenderProcessGone") // The detector does not recognize the WebViewClientCompat override directly below.
    private fun localAssetClient(): WebViewClientCompat = object : WebViewClientCompat() {
        override fun shouldInterceptRequest(
            view: WebView,
            request: WebResourceRequest,
        ): WebResourceResponse? {
            val uri = request.url
            if (uri.scheme != "https" || uri.host != LOCAL_ASSET_HOST) return blockedResponse()
            return assetLoader.shouldInterceptRequest(uri) ?: blockedResponse()
        }

        override fun shouldOverrideUrlLoading(
            view: WebView,
            request: WebResourceRequest,
        ): Boolean = request.isForMainFrame && request.url.toString() != TERMINAL_URL

        override fun onPageFinished(view: WebView, url: String) {
            super.onPageFinished(view, url)
            if (url == TERMINAL_URL) attachPagePort(view)
        }

        override fun onPageStarted(view: WebView, url: String, favicon: Bitmap?) {
            super.onPageStarted(view, url, favicon)
            if (binding.ready) markUnavailable()
        }

        override fun onReceivedError(
            view: WebView,
            request: WebResourceRequest,
            error: WebResourceErrorCompat,
        ) {
            super.onReceivedError(view, request, error)
            if (request.isTerminalAsset()) markUnavailable()
        }

        override fun onReceivedHttpError(
            view: WebView,
            request: WebResourceRequest,
            errorResponse: WebResourceResponse,
        ) {
            super.onReceivedHttpError(view, request, errorResponse)
            if (request.isTerminalAsset()) markUnavailable()
        }

        override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
            markUnavailable()
            post(::dispose)
            return true
        }
    }

    // The packaged page port (docs/architecture.md, page port, lists every
    // message). Commands and output go out through postToPage; page messages
    // are decoded here.
    private fun attachPagePort(view: WebView) {
        if (unavailable || pagePort != null) return
        val ports = WebViewCompat.createWebMessageChannel(view)
        val nativePort = ports[0]
        nativePort.setWebMessageCallback(
            main,
            object : WebMessagePortCompat.WebMessageCallbackCompat() {
                // Same-APK messages, read only for what native uses. A missing or mistyped field, an
                // unknown kind or phase, or a message native cannot parse (left to throw, it would
                // crash the app) ends the page.
                override fun onMessage(
                    port: WebMessagePortCompat,
                    message: WebMessageCompat?,
                ) {
                    if (unavailable) return
                    if (message?.type == WebMessageCompat.TYPE_ARRAY_BUFFER) {
                        binding.inputOwner(isEnabled)?.send(message.arrayBuffer ?: return markUnavailable())
                        return
                    }
                    val data = message?.takeIf { it.type == WebMessageCompat.TYPE_STRING }?.data
                        ?: return markUnavailable()
                    val decoded = try {
                        JSONObject(data)
                    } catch (_: JSONException) {
                        return markUnavailable()
                    }
                    val kind = decoded.optString("kind")
                    if (!binding.acceptsEvent(kind)) return
                    when (kind) {
                        "Ready" -> {
                            binding.markReady()
                            main.removeCallbacks(pageReadinessDeadline)
                            if (binding.viewportRevision != 0) reportViewport()
                            binding.owner?.ready(this@LockedTerminalWebView)
                        }
                        "Resize" -> {
                            val columns = decoded.opt("columns") as? Int ?: return markUnavailable()
                            val rows = decoded.opt("rows") as? Int ?: return markUnavailable()
                            val revision = decoded.opt("revision") as? Int ?: return markUnavailable()
                            resize(TerminalViewport.Fitted(columns, rows), revision)
                        }
                        "ViewportTooSmall" -> {
                            val revision = decoded.opt("revision") as? Int ?: return markUnavailable()
                            resize(TerminalViewport.TooSmall, revision)
                        }
                        "OutputApplied" -> {
                            val bytes = decoded.opt("bytes") as? Int ?: return markUnavailable()
                            if (bytes <= 0 || bytes > unappliedOutputBytes) return markUnavailable()
                            unappliedOutputBytes -= bytes
                            if (!waitingForFirstDraw) {
                                waitingForFirstDraw = true
                                postVisualStateCallback(1, object : VisualStateCallback() {
                                    override fun onComplete(requestId: Long) {
                                        if (live) {
                                            firstVisualStateReady = true
                                            invalidate()
                                        }
                                    }
                                })
                            }
                        }
                        "ModifierState" -> onModifiersChanged?.invoke(
                            TerminalModifiers(
                                control = decoded.opt("control") as? Boolean ?: return markUnavailable(),
                                alt = decoded.opt("alt") as? Boolean ?: return markUnavailable(),
                                shift = decoded.opt("shift") as? Boolean ?: return markUnavailable(),
                            ),
                        )
                        "ImeRequested" -> requestTerminalIme()
                        "SelectionStarted" -> performHapticFeedback(HapticFeedbackConstants.LONG_PRESS)
                        "SelectionAvailable" -> {
                            val releaseId = decoded.opt("releaseId") as? Number ?: return markUnavailable()
                            val anchorX = (decoded.opt("anchorX") as? Number)?.toDouble() ?: return markUnavailable()
                            val anchorY = (decoded.opt("anchorY") as? Number)?.toDouble() ?: return markUnavailable()
                            val capture = try {
                                productJson.decodeFromString<ScreenCapture>(decoded.getJSONObject("capture").toString())
                            } catch (_: IllegalArgumentException) {
                                return markUnavailable()
                            } catch (_: JSONException) {
                                return markUnavailable()
                            }
                            val clearRelease = {
                                postCommand(JSONObject().put("kind", "ClearSelection").put("releaseId", releaseId))
                            }
                            if (isEnabled && hasWindowFocus()) selectionToolbar.show(capture, anchorX, anchorY,
                                onAttachSelection?.let { attach -> { attach(capture) } }, clearRelease)
                            else clearRelease()
                        }
                        "SelectionCleared" -> selectionToolbar.hide()
                        "SelectionTooLarge" ->
                            Toast.makeText(context, R.string.terminal_selection_too_large, Toast.LENGTH_SHORT).show()
                        else -> markUnavailable() // PageFailure and anything unknown
                    }
                }
            },
        )
        pagePort = nativePort
        WebViewCompat.postWebMessage(
            view,
            WebMessageCompat(
                JSONObject()
                    .put("longPressMilliseconds", ViewConfiguration.getLongPressTimeout())
                    .put("fontSizeCssPx", fontSizeCssPx())
                    .toString(),
                arrayOf(ports[1]),
            ),
            "https://$LOCAL_ASSET_HOST".toUri(),
        )
    }

    private fun blockedResponse(): WebResourceResponse =
        WebResourceResponse(
            "text/plain",
            "UTF-8",
            403,
            "Forbidden",
            mapOf("Cache-Control" to "no-store"),
            "".byteInputStream(),
        )

    private fun requireWebMessagePort() {
        val required = listOf(
            WebViewFeature.CREATE_WEB_MESSAGE_CHANNEL,
            WebViewFeature.POST_WEB_MESSAGE,
            WebViewFeature.WEB_MESSAGE_PORT_POST_MESSAGE,
            WebViewFeature.WEB_MESSAGE_PORT_SET_MESSAGE_CALLBACK,
            WebViewFeature.WEB_MESSAGE_PORT_CLOSE,
            WebViewFeature.WEB_MESSAGE_ARRAY_BUFFER,
        )
        check(required.all(WebViewFeature::isFeatureSupported)) // justify-service-invariant-check: the bearer-free native terminal boundary cannot be implemented without every message-port operation.
    }

    private fun postCommand(command: JSONObject) {
        postToPage(WebMessageCompat(command.toString()))
    }

    private fun postToPage(message: WebMessageCompat) {
        if (!live) return
        val port = checkNotNull(pagePort) // every path that clears the port sets `unavailable` first
        try {
            port.postMessage(message)
        } catch (_: IllegalStateException) {
            markUnavailable()
        }
    }

    // The IME rises for a page tap only while the terminal can take input.
    private fun requestTerminalIme() {
        if (live && isEnabled && hasWindowFocus() && isShown && requestFocus()) {
            windowInsetsController?.show(WindowInsets.Type.ime())
        }
    }

    private fun invalidatePreparedViewport() {
        if (!prepared || binding.owner != null) return
        binding.invalidateViewport()
        reportViewport()
    }

    private fun reportViewport() {
        postCommand(JSONObject().put("kind", "ReportViewport").put("revision", binding.viewportRevision))
    }

    private fun resize(viewport: TerminalViewport, revision: Int) {
        if (binding.resize(viewport, revision)) binding.owner?.resize(viewport)
    }

    private fun markUnavailable() {
        if (unavailable) return
        closePage()
        val attempt = binding.owner
        if (attempt == null) onPreparationFailed() else attempt.pageFailed()
    }

    // Ends the page for good; idempotent.
    private fun closePage() {
        unavailable = true
        adoptionListener?.removeListener()
        adoptionListener = null
        main.removeCallbacks(pageReadinessDeadline)
        selectionToolbar.hide()
        pagePort?.close()
        pagePort = null
    }

    private fun WebResourceRequest.isTerminalAsset(): Boolean =
        url.scheme == "https" && url.host == LOCAL_ASSET_HOST && url.path?.startsWith("/assets/terminal/") == true
}
