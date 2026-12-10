package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.ui.Modifier
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.FilterChip
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp

@Composable internal fun NativeRequestCards(page: ConversationPage?, drafts: SessionDrafts, reader: ConversationReader,
    enabled: Boolean, pick: (ReviewAttachmentPick) -> Unit, act: (suspend () -> Unit) -> Unit) {
    val requests = drafts.requests
    val offers = if (reader.workCurrent && page != null && REQUESTS_CAPABILITY in page.capabilities) page.awaiting.requests else emptyList()
    val attempts = requests.attempts.associateBy { it.handle }
    val summaries = offers.associate { it.handle to it.display.summary } + attempts.mapValues { (_, attempt) -> attempt.summary }
    var open by rememberSaveable { mutableStateOf(false) }
    var selected by rememberSaveable { mutableStateOf<String?>(null) }
    val notification = reader.notificationPrompt
    LaunchedEffect(notification, offers) {
        if (notification != null && offers.any { it.handle == notification.handle }) {
            selected = notification.handle
            open = true
            reader.notificationPrompt = null
        }
    }
    val returned = drafts.returnedQuestion
    LaunchedEffect(returned, offers) {
        val pick = returned ?: return@LaunchedEffect
        val key = pick.question as? QuestionAttachment.Native ?: return@LaunchedEffect
        if (offers.any { it.handle == key.handle }) {
            selected = key.handle
            open = true
            drafts.questionShown(pick)
        }
    }
    if (reader.workCurrent && (page?.awaiting?.unshown ?: 0) > 0) Text("a request can't be shown · see the gateway log", color = Gold)
    if (requests.journalUnavailable) Text("request receipts unavailable · restart to check the saved actions", color = Gold)
    val sole = summaries.entries.singleOrNull()
    if (summaries.isNotEmpty()) TextButton(onClick = { selected = sole?.key; open = true }) {
        val attempt = sole?.key?.let(attempts::get)
        Text(attempt?.let { it.words(requests.inFlight == it.handle) } ?: sole?.value ?: "Requests (${summaries.size})",
            maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
    if (!open) return
    val handle = selected
    val attempt = attempts[handle]
    fun close() {
        open = false
        selected = null
        if (attempt?.outcome?.final == true) act { requests.dismiss(attempt) }
    }
    val offer = offers.firstOrNull { it.handle == handle }
    val available = enabled && !requests.journalUnavailable && requests.inFlight == null && reader.workCurrent
    when {
        handle != null && attempt != null -> AlertDialog(onDismissRequest = ::close,
            title = { Text(attempt.summary) }, text = { Text(attempt.words(requests.inFlight == handle)) },
            confirmButton = {
                if (!attempt.outcome.final) TextButton(enabled = enabled && requests.inFlight == null && !requests.journalUnavailable,
                    onClick = { act { requests.check(attempt) } }) { Text("Check") }
            }, dismissButton = { TextButton(onClick = ::close) { Text("Back") } })
        offer != null -> NativeRequestCard(offer, drafts, available, pick, act, ::close)
        else -> AlertDialog(onDismissRequest = ::close, title = { Text("Requests") }, text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                if (handle != null) Text(if (reader.workCurrent) "request no longer open" else "reconnect to check the request", color = Gold)
                for ((id, summary) in summaries) TextButton(onClick = { selected = id }) { Text(summary, maxLines = 1, overflow = TextOverflow.Ellipsis) }
            }
        }, confirmButton = { TextButton(onClick = ::close) { Text("Back") } })
    }
}

@Composable private fun NativeRequestCard(request: ReviewRequest, drafts: SessionDrafts, enabled: Boolean,
    pick: (ReviewAttachmentPick) -> Unit, act: (suspend () -> Unit) -> Unit, close: () -> Unit) {
    val handle = request.handle
    val options = when (val body = request.body) {
        is RequestBody.Approval -> body.options
        is RequestBody.Question -> body.exits
    }
    val fields = (request.body as? RequestBody.Question)?.fields.orEmpty()
    var details by rememberSaveable(handle) { mutableStateOf(false) }
    var choice by remember(handle) { mutableStateOf(options.firstOrNull()?.takeIf { it.kind.leads && fields.isEmpty() }) }
    var note by remember(handle) { mutableStateOf("") }
    // Native values belong to this dialog only. No rememberSaveable, journal or disk, including defaults.
    var values by remember(handle) { mutableStateOf(fields.mapNotNull { field -> field.default?.let { field.id to it } }.toMap()) }
    fun put(id: String, answer: NativeFieldAnswer?) {
        values = if (answer == null) values - id else values + (id to answer)
        choice = null
        note = ""
    }
    val answers = fields.mapNotNull { field ->
        val files = drafts.requests.files(handle, field.id)
        val input = when (val value = values[field.id]) {
            is NativeFieldAnswer.Choice -> value.copy(files = files)
            is NativeFieldAnswer.Text -> value.copy(files = files)
            null -> if (field.body is NativeField.Text && files.isNotEmpty()) NativeFieldAnswer.Text("", files) else null
            else -> value
        }
        input?.let { field.id to it }
    }.toMap()
    val chosen = choice
    val answer = when {
        chosen != null -> NativeAnswer.Option(chosen, note).takeIf { note.answerText() }
        fields.isNotEmpty() && fields.all { field -> answers[field.id]?.let(field::fits) ?: !field.required } -> NativeAnswer.Fields(answers)
        else -> null
    }
    val fullOperation = request.fullOperationLine()
    val title: (@Composable () -> Unit)? = if (fullOperation == null) ({ Text(request.display.summary) }) else null
    AlertDialog(onDismissRequest = close, title = title, text = {
        Column(Modifier.verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            if (fullOperation != null) {
                Text(request.display.summary)
                SelectionContainer { Text(fullOperation, fontFamily = FontFamily.Monospace) }
            }
            Text(request.display.context, color = Muted)
            if (fullOperation == null) for (line in request.display.preview) Text(line)
            request.openLink()?.let { url ->
                val browser = LocalUriHandler.current
                var unavailable by remember(url) { mutableStateOf(false) }
                TextButton(onClick = {
                    try { browser.openUri(url) } catch (_: IllegalArgumentException) { unavailable = true }
                }) { Text("Open link") }
                if (unavailable) SelectionContainer { Text(url) }
            }
            if (request.display.details.isNotEmpty()) {
                TextButton(onClick = { details = !details }) { Text(if (details) "Hide details" else "Details") }
                if (details) SelectionContainer { Text(request.display.details) }
            }
            for (field in fields) {
                Text(field.prompt)
                NativeFieldEditor(field.body, values[field.id], enabled) { put(field.id, it) }
                if (field.body.files) {
                    for (file in drafts.requests.files(handle, field.id)) DraftAttachmentChip(drafts, file, live = enabled, removable = enabled) {
                        drafts.requests.removeFile(handle, field.id, file)
                    }
                    TextButton(enabled = enabled && drafts.requests.attachmentPick(handle, field.id) != null,
                        onClick = { drafts.requests.attachmentPick(handle, field.id)?.let(pick) }) { Text("Attach file") }
                }
            }
            for ((index, option) in options.withIndex()) FilterChip(selected = chosen?.id == option.id, enabled = enabled,
                onClick = { choice = option; note = "" }, label = { Text("${index + 1} ${option.label}") })
            if (chosen?.note == true) NativeAnswerText(note, { note = it }, enabled, "Optional note")
        }
    }, confirmButton = {
        TextButton(enabled = enabled && answer != null, onClick = { if (answer != null) act { drafts.requests.submit(handle, answer) } }) {
            Text(if (fields.isNotEmpty() && chosen == null) "Send answers" else "Answer")
        }
    }, dismissButton = { TextButton(onClick = close) { Text("Back") } })
}

@Composable private fun NativeFieldEditor(shape: NativeField, answer: NativeFieldAnswer?, enabled: Boolean,
    change: (NativeFieldAnswer?) -> Unit) {
    when (shape) {
        is NativeField.Choice -> {
            val value = answer as? NativeFieldAnswer.Choice ?: NativeFieldAnswer.Choice(emptyList(), "", "", emptyList())
            fun update(next: NativeFieldAnswer.Choice) { change(next.takeIf { shape.multi || it.chosen.isNotEmpty() || it.other.isNotEmpty() || it.note.isNotEmpty() }) }
            for (choice in shape.choices) {
                val selected = choice.id in value.chosen
                FilterChip(selected = selected, enabled = enabled, onClick = {
                    val chosen = when { selected -> value.chosen - choice.id; shape.multi -> value.chosen + choice.id; else -> listOf(choice.id) }
                    update(value.copy(chosen = chosen, other = value.other.takeIf { shape.multi }.orEmpty()))
                }, label = { Text(choice.label) })
                if (choice.description.isNotEmpty()) Text(choice.description, color = Muted)
            }
            if (shape.other) NativeAnswerText(value.other, { update(value.copy(other = it, chosen = value.chosen.takeIf { shape.multi || it.isEmpty() }.orEmpty())) },
                enabled, "Other answer", secret = shape.secret)
            if (shape.note) NativeAnswerText(value.note, { update(value.copy(note = it)) }, enabled, "Optional note")
        }
        is NativeField.Text -> NativeAnswerText((answer as? NativeFieldAnswer.Text)?.value.orEmpty(),
            { change(NativeFieldAnswer.Text(it, emptyList())) }, enabled, "Your answer", shape.secret)
        is NativeField.Number -> NativeAnswerText((answer as? NativeFieldAnswer.Number)?.value.orEmpty(),
            { change(it.takeIf(String::isNotEmpty)?.let { text -> NativeFieldAnswer.Number(text) }) }, enabled, if (shape.integer) "Integer" else "Number")
        NativeField.BooleanField -> for ((value, label) in listOf(true to "Yes", false to "No")) {
            FilterChip(selected = (answer as? NativeFieldAnswer.BooleanValue)?.value == value, enabled = enabled,
                onClick = { change(NativeFieldAnswer.BooleanValue(value).takeUnless { it == answer }) }, label = { Text(label) })
        }
    }
}

@Composable private fun NativeAnswerText(value: String, edit: (String) -> Unit, enabled: Boolean, label: String, secret: Boolean = false) {
    OutlinedTextField(value, edit, Modifier.fillMaxWidth(), enabled = enabled, label = { Text(label) },
        visualTransformation = if (secret) PasswordVisualTransformation() else VisualTransformation.None,
        keyboardOptions = if (secret) KeyboardOptions(keyboardType = KeyboardType.Password) else KeyboardOptions.Default)
}
