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
import androidx.compose.ui.layout.boundsInWindow
import androidx.compose.ui.layout.onGloballyPositioned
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
    val titleOnly = block.singlePublication?.takeIf { block.visibleText == it.label }
    var selection by remember(block, initial) { mutableStateOf(initial ?: titleOnly) }
    var source by remember(selection) { mutableStateOf(false) }
    val selected = selection
    Dialog(onDismissRequest = close, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(Modifier.fillMaxSize()) {
            Column(Modifier.safeDrawingPadding()) {
                Row(Modifier.fillMaxWidth().padding(start = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    val title = if (selected?.kind == "html") selected.label else selected?.title?.replaceFirstChar { it.uppercase() } ?: "Item details"
                    SelectionContainer(Modifier.weight(1f)) { Text(title, style = MaterialTheme.typography.titleMedium) }
                    TextButton(onClick = close) { Text("Close") }
                }
                if (titleOnly == null) Row(Modifier.horizontalScroll(rememberScrollState()).padding(horizontal = 12.dp),
                    horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    val colors = FilterChipDefaults.filterChipColors(
                        disabledSelectedContainerColor = MaterialTheme.colorScheme.secondaryContainer,
                        disabledLabelColor = MaterialTheme.colorScheme.onSecondaryContainer)
                    for (figure in listOf<ReviewFigure?>(null) + block.figures) {
                        val current = figure == selected
                        val label = when {
                            figure == null -> "Item text"
                            figure.kind == "html" -> figure.label
                            current -> figure.title.replaceFirstChar { it.uppercase() }
                            else -> "View ${figure.title}"
                        }
                        FilterChip(selected = current, enabled = !current, onClick = { selection = figure },
                            colors = colors, label = { Text(label) })
                    }
                    if (selected?.kind == "diagram") TextButton(onClick = { source = !source }) {
                        Text(if (source) "View diagram" else "View source")
                    }
                }
                if (selected == null) SelectionContainer {
                    Box(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                        Text(block.visibleText, fontFamily = NidavellirType.Data)
                    }
                } else FigureBody(block, selected, source, read)
            }
        }
    }
}

@Composable
private fun FigureBody(block: ReviewBlock, selected: ReviewFigure, source: Boolean,
    read: suspend (ReviewFigure, Boolean, OutputStream) -> Boolean) {
    val context = LocalContext.current
    var file by remember(block.detail, selected, source) { mutableStateOf<File?>(null) }
    var words by remember(block.detail, selected, source) { mutableStateOf<String?>(null) }
    var failure by remember(block.detail, selected, source) { mutableStateOf<String?>(null) }
    var superseded by remember(block.detail, selected, source) { mutableStateOf(false) }
    val readFigure by rememberUpdatedState(read)
    LaunchedEffect(block.detail, selected, source) {
        try {
            withContext(Dispatchers.IO) {
                val copy = File.createTempFile("skid-figure-", ".bin", context.cacheDir)
                try {
                    val earlier = copy.outputStream().use { readFigure(selected, source, it) }
                    val text = if (source) copy.readBytes().decodeToString(throwOnInvalidSequence = true) else null
                    withContext(Dispatchers.Main) { words = text; file = copy; superseded = earlier }
                    awaitCancellation()
                } finally { copy.delete() }
            }
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) { failure = e.message ?: "Could not open figure" }
    }
    val opened = file
    val error = failure
    if (superseded) Text("Earlier revision", Modifier.padding(horizontal = 12.dp))
    when {
        source && words != null -> SelectionContainer {
            Box(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                Text(words.orEmpty(), fontFamily = NidavellirType.Data)
            }
        }
        error != null -> Text(error, Modifier.padding(12.dp))
        opened == null -> LinearProgressIndicator(Modifier.fillMaxWidth())
        selected.kind == "html" -> WorkspaceHTMLPreview(opened, "publication.html")
        selected.kind == "diagram" -> LocalWebPreview(opened, selected.title, diagram = true)
        else -> LocalImagePreview(opened, selected.title) { failure = it }
    }
}

@Composable
internal fun FeedPublications(page: ConversationPage, reader: ConversationReader, preview: Boolean, enabled: Boolean,
    open: (ReviewItemDetail, ReviewFigure) -> Unit) {
    if (page.workId != null || page.conversation == null || page.epoch == null) return
    val live = reader.livePublication
    for (block in page.blocks.filter { it.singlePublication != null }.associateBy { it.detail }.values) {
        val figure = block.singlePublication ?: continue
        val detail = block.detail ?: continue
        key(page.conversation, page.epoch, detail, figure) {
            TextButton(onClick = { open(detail, figure) }, enabled = enabled) { Text("Open ${figure.label}") }
            if (live != null && detail == live.block.detail && figure == live.publication) {
                var visible by remember { mutableStateOf(false) }
                Box(Modifier.fillMaxWidth().height(240.dp).onGloballyPositioned {
                    visible = !it.boundsInWindow().isEmpty
                }) {
                    if (visible && preview) Column {
                        FigureBody(block, figure, false) { f, source, out ->
                            reader.readFigure(live, f, source, out, inline = true)
                        }
                    }
                }
            }
        }
    }
}
