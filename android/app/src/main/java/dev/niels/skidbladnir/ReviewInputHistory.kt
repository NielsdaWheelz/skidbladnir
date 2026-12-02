package dev.niels.skidbladnir

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.key.*
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

internal const val INPUT_HISTORY_CAPABILITY = "review-input-history/1"

internal data class InputHistoryPick(val target: JsonObject, val epoch: String, val cwd: String?,
    val editor: ReviewEditor, val words: List<ReviewSegment>)

private enum class HistoryScope(val label: String, val wire: String?) {
    Everywhere("Everywhere", null), Session("This session", "session"), Project("This project", "project"),
}

@Serializable private data class InputHistory(val entries: List<InputHistoryEntry>, val more: Boolean = false)
@Serializable private data class InputHistoryEntry(val text: String, val unavailable: String? = null) {
    val recallable get() = unavailable.isNullOrEmpty() && text.isNotEmpty() && '\u0000' !in text
}

@Composable internal fun InputHistoryDialog(api: ReviewGateway, machine: MachineHandle, pick: InputHistoryPick,
    current: Boolean, ready: Boolean, onClose: () -> Unit, onRestore: suspend (String) -> Unit) {
    val claude = pick.target.objectAt("foreground")?.word("provider").equals("Claude", ignoreCase = true)
    var query by remember { mutableStateOf("") }
    var activeScope by remember { mutableStateOf(HistoryScope.Everywhere) }
    val lookupScope = activeScope
    var result by remember(query, lookupScope, current) { mutableStateOf<InputHistory?>(null) }
    var notice by remember(query, lookupScope, current) { mutableStateOf<String?>(null) }
    var saving by remember { mutableStateOf(false) }
    var retry by remember { mutableIntStateOf(0) }
    val scope = rememberCoroutineScope()
    val searchFocus = remember { FocusRequester() }
    val search = query
    val tooLong = search.encodeToByteArray().size > 4096
    LaunchedEffect(search, lookupScope, current, retry) {
        if (!current || tooLong) return@LaunchedEffect
        notice = null
        if (search.isNotEmpty()) delay(220)
        try {
            result = api.read<InputHistory>(machine, "POST", listOf("review-input-history"), buildJsonObject {
                put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
                put("target", pick.target)
                put("epoch", pick.epoch)
                put("query", search)
                lookupScope.wire?.let { put("scope", it) }
            })
        } catch (failure: ReviewCallFailure) {
            notice = failure.message
        } catch (_: IllegalArgumentException) {
            notice = "Could not read input history"
        }
    }

    val entries = result?.entries.orEmpty()
    val recallable = entries.indices.filter { entries[it].recallable }
    var selected by remember(result) { mutableIntStateOf(recallable.firstOrNull() ?: -1) }
    val list = rememberLazyListState()
    LaunchedEffect(result, selected) {
        if (selected >= 0 && list.layoutInfo.visibleItemsInfo.none { it.index == selected }) list.scrollToItem(selected)
    }
    val use = entries.getOrNull(selected)?.takeIf { current && ready && !saving && it.recallable }
    fun restore() {
        val entry = use ?: return
        if (saving || search != query || lookupScope != activeScope) return
        saving = true
        notice = null
        scope.launch {
            try { onRestore(entry.text) }
            catch (failure: ReviewCallFailure) { notice = failure.message }
            catch (_: IOException) { notice = "Could not save the shared draft" }
            catch (_: IllegalArgumentException) { notice = "Could not read the draft acknowledgement" }
            finally { saving = false }
        }
    }
    AlertDialog(onDismissRequest = { if (!saving) onClose() }, title = { Text("Input history") }, text = {
        val keyboard = LocalSoftwareKeyboardController.current
        LaunchedEffect(searchFocus) { searchFocus.requestFocus() }
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            OutlinedTextField(query, { query = it }, Modifier.fillMaxWidth().focusRequester(searchFocus).onPreviewKeyEvent { event ->
                if (event.nativeKeyEvent.flags and android.view.KeyEvent.FLAG_SOFT_KEYBOARD != 0 ||
                    event.isAltPressed || event.isMetaPressed || event.isShiftPressed) return@onPreviewKeyEvent false
                if (event.isCtrlPressed) {
                    if (!claude || event.key != Key.S) return@onPreviewKeyEvent false
                    if (current && !saving && event.type == KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount == 0) {
                        activeScope = HistoryScope.entries[(activeScope.ordinal + 1) % HistoryScope.entries.size]
                    }
                    return@onPreviewKeyEvent true
                }
                when (event.key) {
                    Key.Enter -> if (event.type == KeyEventType.KeyDown && event.nativeKeyEvent.repeatCount == 0) restore()
                    Key.DirectionUp, Key.DirectionDown -> if (event.type == KeyEventType.KeyDown && recallable.isNotEmpty()) {
                        val step = if (event.key == Key.DirectionUp) -1 else 1
                        selected = recallable[(recallable.indexOf(selected) + step).coerceIn(recallable.indices)]
                    }
                    else -> return@onPreviewKeyEvent false
                }
                true
            }, readOnly = !current || saving, singleLine = true, label = { Text("Search prior inputs") },
                isError = tooLong, keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(onSearch = { keyboard?.hide() }))
            if (claude) Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                for (option in HistoryScope.entries) {
                    FilterChip(selected = option == activeScope, enabled = current && !saving,
                        onClick = { activeScope = option }, label = { Text(option.label) })
                }
            }
            if (entries.isNotEmpty()) LazyColumn(Modifier.weight(1f, fill = false).heightIn(max = 260.dp).selectableGroup(), state = list) {
                itemsIndexed(entries) { index, entry ->
                    Row(Modifier.fillMaxWidth().selectable(index == selected, enabled = current && !saving && entry.recallable,
                        role = Role.RadioButton, onClick = { selected = index }).padding(vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        RadioButton(selected = index == selected, enabled = current && !saving && entry.recallable, onClick = null)
                        Column(Modifier.padding(start = 8.dp)) {
                            if (entry.text.isNotEmpty()) Text(entry.text, maxLines = 4, overflow = TextOverflow.Ellipsis)
                            if (!entry.recallable) Text(entry.unavailable?.takeIf { it.isNotBlank() }
                                ?.replace('_', ' ') ?: "Input unavailable", color = Muted, style = MaterialTheme.typography.labelMedium)
                        }
                    }
                }
            }
            when {
                !current -> Text("Conversation or draft changed · reopen history", color = Gold)
                tooLong -> Text("Search is limited to 4 kib", color = Gold)
                saving -> Text("Updating shared draft…")
                notice != null -> {
                    Text(notice.orEmpty(), color = Gold)
                    if (result == null) TextButton(onClick = { retry++ }) { Text("Retry search") }
                }
                result == null -> Text("Searching…")
                entries.isEmpty() -> Text(if (result?.more == true) "No results in the available history" else "No matching inputs")
            }
            if (current && result?.more == true && entries.isNotEmpty()) Text("Results limited", color = Muted)
            if (current && !ready && !saving && notice == null && recallable.isNotEmpty()) {
                Text("Current draft is still saving…", color = Muted)
            }
        }
    }, confirmButton = {
        TextButton(enabled = use != null && !saving, onClick = ::restore) { Text("Use in draft") }
    }, dismissButton = { TextButton(enabled = !saving, onClick = onClose) { Text("Cancel") } })
}
