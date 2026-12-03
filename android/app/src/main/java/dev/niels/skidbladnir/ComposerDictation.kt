package dev.niels.skidbladnir

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.speech.ModelDownloadListener
import android.speech.RecognitionListener
import android.speech.RecognizerIntent
import android.speech.SpeechRecognizer
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Column
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.withResumed
import androidx.lifecycle.compose.LocalLifecycleOwner

@Composable
internal fun ComposerDictation(enabled: Boolean, insert: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    TextButton(enabled = enabled, onClick = { open = true }) { Text("Dictate") }
    if (!open) return

    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val available = remember { SpeechRecognizer.isOnDeviceRecognitionAvailable(context) }
    var recognizer by remember { mutableStateOf<SpeechRecognizer?>(null) }
    var downloader by remember { mutableStateOf<SpeechRecognizer?>(null) }
    var needsModel by remember { mutableStateOf(false) }
    var permissionGranted by remember { mutableStateOf(false) }
    val speech = remember { Intent(RecognizerIntent.ACTION_RECOGNIZE_SPEECH).apply {
        putExtra(RecognizerIntent.EXTRA_LANGUAGE_MODEL, RecognizerIntent.LANGUAGE_MODEL_FREE_FORM)
        putExtra(RecognizerIntent.EXTRA_LANGUAGE, java.util.Locale.getDefault().toLanguageTag())
        putExtra(RecognizerIntent.EXTRA_PARTIAL_RESULTS, true)
    } }
    var finishing by remember { mutableStateOf(false) }
    var words by rememberSaveable { mutableStateOf("") }
    var status by remember { mutableStateOf(if (available) "Speech stays on this phone." else "On-device speech is unavailable on this phone.") }

    fun stop() {
        val active = recognizer
        recognizer = null
        active?.cancel()
        active?.destroy()
        finishing = false
    }
    fun start() {
        if (!available || !open || !enabled || recognizer != null || !lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)) return
        try {
            downloader?.destroy()
            downloader = null
            val active = SpeechRecognizer.createOnDeviceSpeechRecognizer(context)
            recognizer = active
            active.setRecognitionListener(object : RecognitionListener {
                private var partial = ""
                override fun onReadyForSpeech(params: Bundle?) { if (recognizer === active) status = "Listening on this phone…" }
                override fun onBeginningOfSpeech() {}
                override fun onRmsChanged(rmsdB: Float) {}
                override fun onBufferReceived(buffer: ByteArray?) {}
                override fun onEndOfSpeech() { if (recognizer === active) { finishing = true; status = "Transcribing on this phone…" } }
                override fun onPartialResults(partialResults: Bundle?) {
                    if (recognizer === active) partial = transcript(partialResults)
                }
                override fun onEvent(eventType: Int, params: Bundle?) {}
                override fun onResults(results: Bundle?) {
                    if (recognizer !== active) return
                    val final = transcript(results)
                    words = final.ifEmpty { partial }
                    status = when {
                        words.isEmpty() -> "No speech recognized."
                        final.isEmpty() -> "Review suggested words."
                        else -> "Review before inserting."
                    }
                    stop()
                }
                override fun onError(error: Int) {
                    if (recognizer !== active) return
                    status = when (error) {
                        SpeechRecognizer.ERROR_NO_MATCH, SpeechRecognizer.ERROR_SPEECH_TIMEOUT -> "No speech recognized."
                        SpeechRecognizer.ERROR_INSUFFICIENT_PERMISSIONS -> "Microphone permission is needed to dictate."
                        SpeechRecognizer.ERROR_LANGUAGE_NOT_SUPPORTED -> "On-device speech does not support this language."
                        SpeechRecognizer.ERROR_LANGUAGE_UNAVAILABLE -> {
                            needsModel = true
                            "Download the on-device speech model for this language."
                        }
                        else -> "On-device dictation stopped. You can try again."
                    }
                    stop()
                }
            })
            active.startListening(speech)
            status = "Starting microphone…"
        } catch (_: RuntimeException) {
            stop()
            status = "Could not start on-device speech."
        }
    }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) permissionGranted = true else status = "Microphone permission is needed to dictate."
    }
    LaunchedEffect(permissionGranted) {
        if (permissionGranted) lifecycle.withResumed {
            permissionGranted = false
            start()
        }
    }
    fun downloadModel() {
        try {
            val active = SpeechRecognizer.createOnDeviceSpeechRecognizer(context)
            downloader = active
            needsModel = false
            status = "Download requested. Try recording once the model is ready."
            if (Build.VERSION.SDK_INT >= 34) {
                fun done(message: String, retry: Boolean) {
                    if (downloader !== active) return
                    downloader = null
                    active.destroy()
                    needsModel = retry
                    status = message
                }
                active.triggerModelDownload(speech, context.mainExecutor, object : ModelDownloadListener {
                    override fun onProgress(completedPercent: Int) {
                        if (downloader === active) status = "Downloading speech model · ${completedPercent}%"
                    }
                    override fun onSuccess() = done("Speech model ready.", false)
                    override fun onScheduled() = done("Download scheduled. Try recording once the model is ready.", false)
                    override fun onError(error: Int) = done("The speech service could not confirm the download. Try again.", true)
                })
            } else {
                active.triggerModelDownload(speech)
            }
        } catch (_: RuntimeException) {
            downloader?.destroy()
            downloader = null
            needsModel = true
            status = "The speech model download could not start."
        }
    }
    DisposableEffect(lifecycle) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_STOP && recognizer != null) {
                stop()
                status = "Recording stopped when you left the app."
            }
        }
        lifecycle.addObserver(observer)
        onDispose {
            lifecycle.removeObserver(observer)
            stop()
            val active = downloader
            downloader = null
            active?.destroy()
        }
    }
    AlertDialog(
        onDismissRequest = { open = false },
        title = { Text("Dictate on this phone") },
        text = {
            Column {
                Text(status)
                if (words.isNotEmpty()) Text(words)
            }
        },
        confirmButton = {
            when {
                words.isNotEmpty() -> TextButton(enabled = enabled, onClick = { insert(words); open = false }) { Text("Insert at caret") }
                needsModel -> TextButton(enabled = enabled && downloader == null, onClick = { downloadModel() }) { Text("Download model") }
                recognizer != null -> TextButton(enabled = !finishing, onClick = {
                    finishing = true
                    status = "Transcribing on this phone…"
                    recognizer?.stopListening()
                }) { Text("Finish") }
                available -> TextButton(enabled = enabled, onClick = {
                    if (context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) start()
                    else permission.launch(Manifest.permission.RECORD_AUDIO)
                }) { Text("Start recording") }
            }
        },
        dismissButton = { TextButton(onClick = { open = false }) { Text("Cancel") } },
    )
}

private fun transcript(results: Bundle?) =
    results?.getStringArrayList(SpeechRecognizer.RESULTS_RECOGNITION)?.firstOrNull().orEmpty().trim()
