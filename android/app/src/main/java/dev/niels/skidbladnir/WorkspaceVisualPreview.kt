package dev.niels.skidbladnir

import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.ImageDecoder
import android.graphics.drawable.Animatable
import android.graphics.drawable.BitmapDrawable
import android.graphics.drawable.Drawable
import android.graphics.pdf.PdfRenderer
import android.media.MediaPlayer
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.os.ParcelFileDescriptor
import android.util.Size
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.ImageView
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.ByteArrayInputStream
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.nio.file.StandardOpenOption
import java.security.MessageDigest
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import okhttp3.Call
import okhttp3.Callback
import okhttp3.Response
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlin.math.roundToInt

@Serializable
internal data class WorkspaceFilePreview(val kind: String, val mediaType: String, val length: Long, val revision: String, val assets: String? = null) {
    val rendered: Boolean get() = kind !in setOf("image", "audio", "video", "pdf", "html")
    val rendersSource: Boolean get() = kind == "markdown" || kind == "table"
}

internal suspend fun downloadPreview(gateway: ReviewGateway, machine: MachineHandle, request: JsonObject,
    preview: WorkspaceFilePreview, file: File, dependency: String? = null): String = suspendCancellableCoroutine { continuation ->
    val selection = if (dependency == null) request else JsonObject(request + ("fileDependency" to JsonPrimitive(dependency)))
    val req = GatewayClient.authorizedRequest(gateway.paired(machine), listOf("v1", "review-pages"))
        .header("Accept", if (preview.rendersSource) "text/html" else "*/*").post(selection.toString().oneShotJsonBody()).build()
    val call = GatewayClient.reviewHttp.newCall(req)
    continuation.invokeOnCancellation { call.cancel() }
    call.enqueue(object : Callback {
        override fun onFailure(call: Call, e: IOException) {
            if (continuation.isActive) continuation.resumeWithException(e)
        }
        override fun onResponse(call: Call, response: Response) {
            try {
                val verifiedType = response.use {
                    val digest = it.header("Skid-Preview-Digest")
                    val body = it.body ?: throw IOException("Empty file preview")
                    val size = body.contentLength()
                    val mime = it.header("Content-Type")?.substringBefore(';')
                    if (it.code != 200 || it.header("Skid-Preview-Source") != preview.revision || digest == null || mime == null ||
                        !digest.matches(Regex("[a-f0-9]{64}")) || size < 0 ||
                        dependency == null && (mime != (if (preview.rendered) "text/html" else preview.mediaType) ||
                            (if (preview.rendered) size > 64L * 1024 * 1024 || preview.assets != null && digest != preview.assets
                             else digest != preview.revision || size != preview.length))) {
                        throw IOException(when (it.code) {
                            409 -> "File changed. Reopen its current version."
                            413 -> "File exceeds the preview limit"
                            422 -> "This file could not be previewed"
                            else -> "Could not read the selected file"
                        })
                    }
                    val hash = MessageDigest.getInstance("SHA-256")
                    var count = 0L
                    Files.newOutputStream(file.toPath(), StandardOpenOption.WRITE, StandardOpenOption.TRUNCATE_EXISTING).use { output ->
                        val input = body.byteStream()
                        val buffer = ByteArray(64 * 1024)
                        while (true) {
                            val n = input.read(buffer)
                            if (n < 0) break
                            count += n
                            if (count > size) throw IOException("File changed during transfer")
                            hash.update(buffer, 0, n)
                            output.write(buffer, 0, n)
                        }
                    }
                    if (count != size || hash.digest().toHexString() != digest) throw IOException("File changed during transfer")
                    mime
                }
                if (continuation.isActive) continuation.resume(verifiedType)
            } catch (e: IOException) {
                if (continuation.isActive) continuation.resumeWithException(e)
            }
        }
    })
}

@Composable
internal fun WorkspaceVisualDialog(gateway: ReviewGateway, machine: MachineHandle, request: JsonObject,
    name: String, preview: WorkspaceFilePreview, close: () -> Unit) {
    val context = LocalContext.current
    var file by remember(request) { mutableStateOf<File?>(null) }
    var failure by remember(request) { mutableStateOf<String?>(null) }
    LaunchedEffect(request) {
        try {
            withContext(Dispatchers.IO) {
                val directory = Files.createTempDirectory(context.cacheDir.toPath(), "skid-preview-").toFile()
                val copy = File.createTempFile("working-", ".bin", directory)
                try {
                    downloadPreview(gateway, machine, request, preview, copy)
                    withContext(Dispatchers.Main) { file = copy }
                    awaitCancellation()
                } finally { directory.deleteRecursively() }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            failure = e.message ?: "Could not open preview"
        }
    }
    Dialog(onDismissRequest = close, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Column(Modifier.safeDrawingPadding()) {
                Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp),
                    verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
                    Column(Modifier.weight(1f).padding(vertical = 8.dp)) {
                        Text(name, maxLines = 2, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                            style = MaterialTheme.typography.titleMedium)
                        Text("Working copy at open", color = MaterialTheme.colorScheme.onSurfaceVariant,
                            style = MaterialTheme.typography.labelMedium)
                    }
                    TextButton(onClick = close) { Text("Close") }
                }
                val opened = file
                val issue = failure
                when {
                    issue != null -> Text(issue, Modifier.padding(16.dp))
                    opened == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
                    preview.kind == "image" -> LocalImagePreview(opened, name) { failure = it }
                    preview.kind == "pdf" -> LocalPdfPreview(opened) { failure = it }
                    preview.kind == "html" -> WorkspaceHTMLPreview(opened, name, opened.length() > 8L * 1024 * 1024) { relative, destination ->
                        downloadPreview(gateway, machine, request, preview, destination, relative)
                    }
                    preview.kind == "video" || preview.kind == "audio" ->
                        LocalMediaPreview(opened, name, video = preview.kind == "video") { failure = it }
                    else -> LocalWebPreview(opened, name)
                }
            }
        }
    }
}

@Composable
internal fun LocalImagePreview(file: File, name: String, failed: (String) -> Unit) {
    var picture by remember(file) { mutableStateOf<Pair<Drawable, Size>?>(null) }
    LaunchedEffect(file) {
        try {
            picture = withContext(Dispatchers.IO) {
                var original: Size? = null
                val bitmap = ImageDecoder.decodeDrawable(ImageDecoder.createSource(file)) { decoder, info, _ ->
                    original = info.size
                    val longest = maxOf(info.size.width, info.size.height)
                    if (longest > 3072) {
                        decoder.setTargetSize(maxOf(1, (info.size.width * 3072L / longest).toInt()),
                            maxOf(1, (info.size.height * 3072L / longest).toInt()))
                    }
                }
                bitmap to requireNotNull(original)
            }
        } catch (e: CancellationException) { throw e }
        catch (_: Exception) { failed("This device could not display the image") }
    }
    val decoded = picture
    if (decoded == null) LinearProgressIndicator(Modifier.fillMaxWidth())
    else BoxWithConstraints(Modifier.fillMaxSize().clipToBounds()) {
        val (drawable, source) = decoded
        var zoom by remember(file) { mutableFloatStateOf(1f) }
        var pan by remember(file) { mutableStateOf(Offset.Zero) }
        val width = constraints.maxWidth.toFloat()
        val height = constraints.maxHeight.toFloat()
        val fit = minOf(width / source.width, height / source.height)
        fun position(nextZoom: Float, nextPan: Offset) {
            zoom = nextZoom.coerceIn(1f, 8f)
            val x = ((source.width * fit * zoom - width) / 2).coerceAtLeast(0f)
            val y = ((source.height * fit * zoom - height) / 2).coerceAtLeast(0f)
            pan = Offset(nextPan.x.coerceIn(-x, x), nextPan.y.coerceIn(-y, y))
        }
        val transform = rememberTransformableState { delta, move, _ -> position(zoom * delta, pan + move) }
        Box(Modifier.fillMaxSize().transformable(transform).pointerInput(file, width, height) {
            detectTapGestures(onDoubleTap = { at ->
                if (zoom > 1f) position(1f, Offset.Zero)
                else position(2f, Offset(width / 2 - at.x, height / 2 - at.y))
            })
        }) {
            AndroidView(modifier = Modifier.fillMaxSize().graphicsLayer {
                scaleX = zoom; scaleY = zoom; translationX = pan.x; translationY = pan.y
            }, factory = { ctx -> ImageView(ctx).apply {
                contentDescription = name
                scaleType = ImageView.ScaleType.FIT_CENTER
                setImageDrawable(drawable)
                (drawable as? Animatable)?.start()
            } }, update = {
                // Keep normal photo fitting smooth. At large magnification, show individual source pixels.
                (it.drawable as? BitmapDrawable)?.isFilterBitmap = fit * zoom < 4f
            }, onRelease = { (drawable as? Animatable)?.stop(); it.setImageDrawable(null) })
        }
        Surface(Modifier.padding(start = 16.dp, top = 4.dp), color = MaterialTheme.colorScheme.surface.copy(alpha = .9f)) {
            Text("${source.width} × ${source.height}  ·  ${(fit * zoom * 100).roundToInt()}%",
                Modifier.padding(horizontal = 4.dp, vertical = 2.dp), style = MaterialTheme.typography.labelMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
internal fun LocalMediaPreview(file: File, name: String, video: Boolean, failed: (String) -> Unit) {
    val player = remember(file) { MediaPlayer() }
    var ready by remember(file) { mutableStateOf(false) }
    var duration by remember(file) { mutableIntStateOf(0) }
    var position by remember(file) { mutableIntStateOf(0) }
    var playing by remember(file) { mutableStateOf(false) }
    var aspect by remember(file) { mutableFloatStateOf(16f / 9f) }
    var surface by remember(file) { mutableStateOf<Surface?>(null) }
    val report by rememberUpdatedState(failed)
    DisposableEffect(player) {
        player.setOnPreparedListener {
            duration = it.duration.coerceAtLeast(0)
            if (video) it.seekTo(1)
            ready = true
        }
        player.setOnVideoSizeChangedListener { _, width, height ->
            if (width > 0 && height > 0) aspect = width.toFloat() / height
        }
        player.setOnCompletionListener { playing = false; position = duration }
        player.setOnErrorListener { _, _, _ -> ready = false; playing = false; report("This device could not play the file"); true }
        try {
            // The native decoder gets one verified local descriptor, with no URI or base path.
            file.inputStream().use { player.setDataSource(it.fd, 0, it.channel.size()) }
            player.prepareAsync()
        } catch (_: Exception) { report("This device could not play the file") }
        onDispose { player.release() }
    }
    DisposableEffect(player, surface) {
        player.setSurface(surface)
        onDispose {}
    }
    LaunchedEffect(player, playing) {
        if (playing) while (isActive) {
            position = player.currentPosition
            delay(250)
        }
    }
    Column(Modifier.fillMaxSize(), verticalArrangement = Arrangement.Center) {
        if (video) Box(Modifier.fillMaxWidth().weight(1f), contentAlignment = androidx.compose.ui.Alignment.Center) {
            AndroidView(modifier = Modifier.aspectRatio(aspect), factory = { ctx ->
                SurfaceView(ctx).apply {
                    contentDescription = name
                    holder.addCallback(object : SurfaceHolder.Callback {
                        override fun surfaceCreated(holder: SurfaceHolder) { surface = holder.surface }
                        override fun surfaceDestroyed(holder: SurfaceHolder) { surface = null }
                        override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) {}
                    })
                }
            })
        }
        Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp), verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
            TextButton(enabled = ready, onClick = {
                if (playing) { player.pause(); playing = false }
                else { if (position >= duration) player.seekTo(0); player.start(); playing = true }
            }) { Text(if (playing) "Pause" else "Play") }
            Slider(value = position.toFloat().coerceIn(0f, duration.coerceAtLeast(1).toFloat()),
                onValueChange = { position = it.toInt(); if (ready) player.seekTo(position) },
                enabled = ready && duration > 0, valueRange = 0f..duration.coerceAtLeast(1).toFloat(),
                modifier = Modifier.weight(1f).semantics { contentDescription = "Playback position" })
            val seconds = position / 1000
            val end = duration / 1000
            Text("%d:%02d / %d:%02d".format(seconds / 60, seconds % 60, end / 60, end % 60), Modifier.padding(start = 8.dp))
        }
    }
}

@Composable
internal fun LocalWebPreview(file: File, name: String, diagram: Boolean = false) {
    val home = "https://skid-preview.invalid/"
    AndroidView(modifier = Modifier.fillMaxSize(), factory = { ctx ->
        WebView(ctx).apply {
            contentDescription = name
            settings.blockNetworkLoads = true
            settings.javaScriptEnabled = false
            settings.allowFileAccess = false
            settings.allowContentAccess = false
            settings.setSupportZoom(true)
            settings.builtInZoomControls = true
            settings.displayZoomControls = false
            settings.cacheMode = android.webkit.WebSettings.LOAD_NO_CACHE
            webViewClient = object : WebViewClient() {
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
                override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse {
                    val url = request.url.toString()
                    if (diagram && url == home + "diagram.svg" && !request.isForMainFrame) {
                        return WebResourceResponse("image/svg+xml", "utf-8", 200, "OK",
                            mapOf("Cache-Control" to "no-store", "Content-Security-Policy" to "default-src 'none'; style-src 'unsafe-inline'"), file.inputStream())
                    }
                    if (url != home || !request.isForMainFrame) {
                        return WebResourceResponse("text/plain", "utf-8", 403, "Blocked", emptyMap(), ByteArrayInputStream(byteArrayOf()))
                    }
                    if (diagram) {
                        val page = """<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1"><style>img{max-width:100%}</style><img alt="Diagram" src="/diagram.svg">"""
                        return WebResourceResponse("text/html", "utf-8", 200, "OK", mapOf("Cache-Control" to "no-store",
                            "Content-Security-Policy" to "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'"), page.byteInputStream())
                    }
                    return WebResourceResponse("text/html", "utf-8", 200, "OK",
                        mapOf("Cache-Control" to "no-store", "Content-Security-Policy" to "default-src 'none'; img-src data:; font-src data:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'"), file.inputStream())
                }
            }
            loadUrl(home)
        }
    }, onRelease = { it.stopLoading(); it.destroy() })
}

@Composable
internal fun LocalPdfPreview(file: File, failed: (String) -> Unit) {
    var index by remember(file) { mutableIntStateOf(0) }
    var pages by remember(file) { mutableIntStateOf(0) }
    var image by remember(file, index) { mutableStateOf<Bitmap?>(null) }
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val pixels = with(androidx.compose.ui.platform.LocalDensity.current) { maxWidth.roundToPx().coerceIn(1, 2048) }
        LaunchedEffect(file, index, pixels) {
            try {
                val (count, bitmap) = withContext(Dispatchers.IO) {
                    PdfRenderer(ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY)).use { pdf ->
                        pdf.openPage(index).use { page ->
                            val scale = minOf(pixels.toFloat() / page.width, 3072f / page.height)
                            val b = Bitmap.createBitmap((page.width * scale).toInt().coerceAtLeast(1),
                                (page.height * scale).toInt().coerceAtLeast(1), Bitmap.Config.ARGB_8888)
                            b.eraseColor(Color.WHITE)
                            page.render(b, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                            pdf.pageCount to b
                        }
                    }
                }
                pages = count
                image = bitmap
            } catch (e: CancellationException) { throw e }
            catch (_: Exception) { failed("Could not render this PDF") }
        }
        Column(Modifier.fillMaxSize()) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly,
                verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
                TextButton(enabled = index > 0, onClick = { index-- }) { Text("Previous") }
                if (pages > 0) Text("${index + 1} of $pages")
                TextButton(enabled = index + 1 < pages, onClick = { index++ }) { Text("Next") }
            }
            image?.let { Image(it.asImageBitmap(), "Page ${index + 1}", Modifier.fillMaxSize()) }
        }
    }
}
