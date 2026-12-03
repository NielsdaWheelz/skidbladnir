package dev.niels.skidbladnir

import android.app.Activity
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Intent
import android.graphics.BitmapFactory
import android.os.PersistableBundle
import java.util.Base64
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private const val MAX_FILE = 25 * 1024 * 1024
private const val MAX_TEXT_PREVIEW = 64 * 1024
private fun JsonObject.string(key: String) = (get(key) as? kotlinx.serialization.json.JsonPrimitive)?.takeIf { it.isString }?.content

private val done = JsonObject(emptyMap())
private val declined = buildJsonObject { put("isError", true) }

private data class AppFile(val name: String, val type: String, val bytes: ByteArray, val maySave: suspend () -> Boolean,
    val result: CompletableDeferred<JsonObject> = CompletableDeferred())

/** The sandbox cannot name a system path. The user chooses a local destination for one reviewed file. */
@Composable
internal fun rememberAppFileActions(): suspend (String, JsonObject, suspend () -> Boolean) -> JsonObject {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var saving by remember { mutableStateOf<AppFile?>(null) }
    var preview by remember { mutableStateOf<AppFile?>(null) }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { answer ->
        val file = saving ?: return@rememberLauncherForActivityResult
        val uri = answer.data?.data
        scope.launch {
            try {
                if (answer.resultCode != Activity.RESULT_OK || uri == null || !file.maySave()) {
                    file.result.complete(declined)
                } else {
                    require(uri.scheme == "content" && uri.authority in setOf(
                        "com.android.externalstorage.documents", "com.android.providers.downloads.documents")) { "Choose local device storage" }
                    withContext(Dispatchers.IO) {
                        requireNotNull(context.contentResolver.openOutputStream(uri, "wt")).use { it.write(file.bytes) }
                    }
                    file.result.complete(done)
                }
            } catch (e: Exception) { file.result.completeExceptionally(e) }
            finally { saving = null }
        }
    }
    DisposableEffect(Unit) {
        onDispose { saving?.result?.cancel(); preview?.result?.cancel() }
    }
    preview?.let { file ->
        var readable by remember(file) { mutableStateOf(true) }
        fun close() { preview = null; file.result.complete(if (readable) done else declined) }
        AlertDialog(onDismissRequest = ::close, title = { Text(file.name) },
            confirmButton = { TextButton(onClick = ::close) { Text("Close") } },
            text = {
                if (file.type in setOf("image/png", "image/jpeg")) {
                    val image = remember(file) {
                        val opts = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                        BitmapFactory.decodeByteArray(file.bytes, 0, file.bytes.size, opts)
                        if (opts.outMimeType !in setOf("image/png", "image/jpeg") || opts.outWidth <= 0 || opts.outHeight <= 0) null
                        else {
                            var sample = 1
                            while (maxOf(opts.outWidth, opts.outHeight) / sample > 2048) sample *= 2
                            opts.inJustDecodeBounds = false
                            opts.inSampleSize = sample
                            BitmapFactory.decodeByteArray(file.bytes, 0, file.bytes.size, opts)?.asImageBitmap()
                        }
                    }
                    if (image == null) {
                        SideEffect { readable = false }
                        Text("Image unavailable")
                    } else Image(image, file.name)
                } else {
                    val text = remember(file) {
                        val body = file.bytes.decodeToString(0, minOf(file.bytes.size, MAX_TEXT_PREVIEW))
                        if (file.bytes.size > MAX_TEXT_PREVIEW) "Showing the first 64 KiB\n\n$body" else body
                    }
                    SelectionContainer { Text(text, Modifier.heightIn(max = 380.dp).verticalScroll(rememberScrollState())) }
                }
            })
    }
    return remember(picker) {
        { method, params, maySave ->
            check(saving == null && preview == null) { "Finish the current local action" }
            if (method == "client/copy-text") {
                require(params.keys == setOf("text"))
                val text = requireNotNull(params.string("text"))
                require(text.encodeToByteArray().size <= 256 * 1024)
                val clip = ClipData.newPlainText("Conversation app", text)
                clip.description.extras = PersistableBundle().apply { putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true) }
                context.getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
                done
            } else {
                require(method == "client/save-file" || method == "client/open-file")
                require(params.keys == setOf("name", "mimeType", "data"))
                val name = requireNotNull(params.string("name"))
                require(name.isNotBlank() && name.length <= 200 && name != "." && name != ".." &&
                    name.none { it.isISOControl() || it in "/\\:*?\"<>|" })
                val encoded = requireNotNull(params.string("data"))
                require(encoded.length <= ((MAX_FILE + 2) / 3) * 4)
                val bytes = withContext(Dispatchers.Default) { Base64.getDecoder().decode(encoded) }
                require(bytes.size <= MAX_FILE)
                // Another decoded request may already own the picker when this coroutine resumes.
                check(saving == null && preview == null) { "Finish the current local action" }
                val type = requireNotNull(params.string("mimeType")).substringBefore(';').trim().lowercase()
                val file = AppFile(name, type, bytes, maySave)
                if (method == "client/open-file") {
                    require(type.startsWith("text/") || type in setOf("application/json", "image/png", "image/jpeg"))
                    preview = file
                } else {
                    saving = file
                    try {
                        picker.launch(Intent(Intent.ACTION_CREATE_DOCUMENT).apply {
                            addCategory(Intent.CATEGORY_OPENABLE)
                            this.type = type.ifBlank { "application/octet-stream" }
                            putExtra(Intent.EXTRA_TITLE, name)
                            putExtra(Intent.EXTRA_LOCAL_ONLY, true)
                        })
                    } catch (e: Exception) { saving = null; throw e }
                }
                file.result.await()
            }
        }
    }
}
