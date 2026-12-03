package dev.niels.skidbladnir

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import java.io.File
import java.io.OutputStream
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.withContext

internal val ReviewBlock.singlePublication get() = figures.singleOrNull()?.takeIf { it.kind == "html" && it.ordinal == 0 }

internal fun ReviewBlock.figureDetailLabel(): String {
    if (figures.isEmpty()) return "Item details"
    singlePublication?.let { return it.label }
    val kind = figures.map { it.kind }.distinct().singleOrNull() ?: "figure"
    return "Item details · ${figures.size} " + kind + if (figures.size > 1) "s" else ""
}

private val ReviewFigure.title get(): String {
    val name = "$kind ${ordinal + 1}"
    return if (label.isEmpty() || label.equals(name, ignoreCase = true)) name else "$name · $label"
}

@Composable
internal fun FigureDetails(block: ReviewBlock, read: suspend (ReviewFigure, Boolean, OutputStream) -> Boolean,
    initial: ReviewFigure? = null, close: () -> Unit) {
    var selection by remember(block, initial) { mutableStateOf(initial) }
    var source by remember(selection) { mutableStateOf(false) }
    val showSource = source
    val selected = selection
    val context = LocalContext.current
    var file by remember(block, selected, source) { mutableStateOf<File?>(null) }
    var words by remember(block, selected, source) { mutableStateOf<String?>(null) }
    var failure by remember(block, selected, source) { mutableStateOf<String?>(null) }
    var superseded by remember(block, selected, showSource) { mutableStateOf(false) }
    val readFigure by rememberUpdatedState(read)
    LaunchedEffect(block, selected, source) {
        if (selected == null) return@LaunchedEffect
        try {
            withContext(Dispatchers.IO) {
                val copy = File.createTempFile("skid-figure-", ".bin", context.cacheDir)
                try {
                    val earlier = copy.outputStream().use { readFigure(selected, showSource, it) }
                    val text = if (showSource) copy.readBytes().decodeToString(throwOnInvalidSequence = true) else null
                    withContext(Dispatchers.Main) { words = text; file = copy; superseded = earlier }
                    awaitCancellation()
                } finally { copy.delete() }
            }
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) { failure = e.message ?: "Could not open figure" }
    }
    Dialog(onDismissRequest = close, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            Column(Modifier.safeDrawingPadding()) {
                Row(Modifier.fillMaxWidth().padding(start = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(if (selected?.kind == "html") selected.label else selected?.title?.replaceFirstChar { it.uppercase() } ?: "Item details", Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                    TextButton(onClick = close) { Text("Close") }
                }
                if (superseded) Text("Earlier revision", Modifier.padding(horizontal = 12.dp))
                Row(Modifier.horizontalScroll(rememberScrollState())) {
                    if (selected != null) TextButton(onClick = { selection = null }) { Text("Item text") }
                    block.figures.forEach { f ->
                        TextButton(onClick = { selection = f; source = false }) { Text(if (f.kind == "html") f.label else "View ${f.title}") }
                    }
                    if (selected?.kind == "diagram") TextButton(onClick = { source = !source }) {
                        Text(if (source) "View diagram" else "View source")
                    }
                }
                val opened = file
                val error = failure
                when {
                    selected == null || source && words != null -> SelectionContainer {
                        Box(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                            Text(if (selected == null) block.visibleText else words.orEmpty(), fontFamily = NidavellirType.Data)
                        }
                    }
                    error != null -> Text(error, Modifier.padding(12.dp))
                    opened == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
                    selected.kind == "html" -> WorkspaceHTMLPreview(opened, "publication.html")
                    selected.kind == "diagram" -> LocalWebPreview(opened, selected.title, diagram = true)
                    else -> LocalImagePreview(opened, selected.title) { failure = it }
                }
            }
        }
    }
}
