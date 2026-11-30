package dev.niels.skidbladnir

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import kotlinx.serialization.json.*

@Composable internal fun AsidePanel(w: PassageReview, machines: List<MachineState>, live: List<SessionTarget>,
    controller: SkidbladnirController, act: ReviewAction) {
    val mark = w.keptPassage ?: return
    val a = w.book.aside?.takeIf { it.mark.id == mark.id && it.mark.revision == mark.revision }
    val turn = w.asideResponse?.takeIf { it.word("actionId") == a?.action }
    val childRef = turn?.objectAt("child")
    val child = live.find { it.machineHandle == a?.execution && it.session.tmuxId == childRef?.word("tmuxId") &&
        it.session.identityToken == childRef.word("identityToken") && it.session.activePaneId == childRef.word("paneId") }
    val scopeInfo = mark.snapshot.parts.map { it.source }
    val history = mark.snapshot.history
    val through = scopeInfo.lastOrNull()?.takeIf {
        history != null &&
        scopeInfo.all { s -> s.word("kind") == "item" && s.word("thread") == it.word("thread") && !s.word("cutoff").isNullOrEmpty() }
    }
    var historical by remember(mark.id) { mutableStateOf(through != null) }
    var parent by remember(mark.id) { mutableStateOf(live.find { it.lifetime == w.home }) }
    var machine by remember(mark.id, historical) { mutableStateOf(if (historical) mark.snapshot.session.machine else parent?.machineHandle ?: w.home.machine) }
    val choices = machines.find { it.machine.handle == machine }?.inventory?.lastSnapshot()?.profiles.orEmpty().filter { it.managed }
    val origin = live.find { it.lifetime == mark.snapshot.session }
    var profile by remember(machine, historical, mark.id) { mutableStateOf(if (historical) history?.profile.orEmpty() else origin?.session?.agent?.profile?.encoded.orEmpty()) }
    var cwd by remember(machine, historical, mark.id) {
        mutableStateOf((if (historical) history?.cwd else if (machine == origin?.machineHandle) origin.session.cwd else parent?.takeIf { it.machineHandle == machine }?.session?.cwd).orEmpty())
    }
    val receipt = turn?.objectAt("receipt")
    val disposition = receipt?.word("state")
    val boundChild = turn?.objectAt("launchReceipt")?.objectAt("ready") != null
    val follow = a?.takeIf { disposition in setOf("accepted", "steered", "queued") || disposition in setOf("unknown", "refused") && boundChild }
    val root = receipt?.word("actualRoot")
    var childControls by remember(a?.action) { mutableStateOf<ReviewControls?>(null) }
    LaunchedEffect(child, turn?.get("revision")) {
        if (child != null) w.report {
            val body = JsonObject(child.reviewPane().filterKeys { it != "tmuxId" } + ("review" to JsonPrimitive(true)))
            val response = w.api.read<JsonObject>(child.machineHandle, "POST", listOf("sessions", child.session.tmuxId, "terminal", "inspect"), body)
            childControls = response.objectAt("review")?.let { productJson.decodeFromJsonElement(it) }
        }
    }
    Column(Modifier.fillMaxWidth().background(DeepSurface, NidavellirShapes.Card).padding(12.dp)) {
        Text("aside [${mark.number}]", color = Gold, fontFamily = NidavellirType.Data)
        if (a == null) {
            if (through != null) Row {
                TextButton(onClick = { historical = true }) { Text("Through turn ${through.word("turn")}") }
                TextButton(onClick = { historical = false }) { Text("Excerpt only") }
            }
            if (!historical) ReviewBar {
                machines.forEach { m ->
                    key(m.machine.handle) {
                        FilterChip(selected = m.machine.handle == machine, onClick = { machine = m.machine.handle },
                            label = { Text(m.machine.label.text) })
                    }
                }
            }
            PickSession("Supervisor", parent, machines, live, !w.busy) { parent = it }
            if (!historical) ReviewBar {
                choices.forEach { p ->
                    key(machine, p.key) {
                        FilterChip(selected = p.key.encoded == profile, onClick = { profile = p.key.encoded }, label = { Text(p.label) })
                    }
                }
            }
            if (!historical) OutlinedTextField(cwd, { cwd = it }, label = { Text("Working directory") }, singleLine = true)
        }
        val saved = turn?.objectAt("launch")?.objectAt("setup") ?: a?.request?.objectAt("setup")
        val selectedScope = saved?.word("scope") ?: if (historical) "through" else "excerpt"
        Text("${saved?.word("profile") ?: profile} · " + (if (selectedScope == "through") "through turn ${through?.word("turn")}" else "excerpt only") +
            " · can act in ${saved?.word("cwd") ?: cwd}", color = Bone)
        if (selectedScope == "through") Text("${history?.account.orEmpty()} · includes the completed turn and any summarized history", color = Muted)
        if (a != null) Text(turn?.word("question") ?: a.request.word("question").orEmpty(), color = Bone)
        if (a != null && w.answer.isNotEmpty() && w.answerAction == a.action) {
            var range by remember(a.action) { mutableStateOf(TextRange.Zero) }
            BasicTextField(TextFieldValue(w.answer, range), { range = it.selection }, readOnly = true, textStyle = MaterialTheme.typography.bodyMedium.copy(color = Bone))
            TextButton(onClick = { act { w.quoteAnswer(a, range) } }) { Text("Quote answer") }
        }
        var field by remember(mark.id) { mutableStateOf(TextFieldValue(w.book.question, w.book.questionCaret.range)) }
        LaunchedEffect(w.book.question, w.book.questionCaret) {
            if (field.text != w.book.question || field.selection != w.book.questionCaret.range)
                field = TextFieldValue(w.book.question, w.book.questionCaret.range)
        }
        val ready = !w.busy && w.book.questionAction.isEmpty() && field.text.isNotBlank() && (a == null && parent != null && profile.isNotEmpty() && cwd.isNotBlank() || follow != null)
        val submit: (String) -> Unit = { mode -> act {
            if (ready) w.ask(mark, machine, profile, cwd, parent?.lifetime ?: w.home, selectedScope, mode, follow, childControls?.currentRoot)
        } }
        val focus = LocalFocusManager.current
        val modes = childControls?.availableModes.orEmpty()
        fun editQuestion(value: TextFieldValue) {
            field = value
            val caret = QuestionCaret(value.selection.start, value.selection.end)
            val textChanged = value.text != w.book.question
            if (textChanged || caret != w.book.questionCaret) w.editLocal {
                w.save(w.book.copy(question = value.text, questionCaret = caret,
                    questionRevision = if (textChanged) w.book.questionRevision + 1 else w.book.questionRevision))
            }
        }
        OutlinedTextField(field, ::editQuestion,
            label = { Text(if (a == null) "Ask about this passage" else "Follow up") }, modifier = Modifier.fillMaxWidth().reviewKeys(field, focus,
                { submit("direct") }.takeIf { ready && (a == null || "direct" in modes) }, { submit("queue") }.takeIf { ready && "queue" in modes }))
        ReviewBar {
            TextButton(enabled = ready && (a == null || "direct" in modes), onClick = { submit("direct") }) {
                Text(if (follow == null) "Ask" else if (childControls?.currentRoot != null) "Steer aside" else "Follow up")
            }
            TextButton(onClick = { editQuestion(field.newline()) }) { Text("Newline") }
            if ("queue" in modes) TextButton(enabled = ready, onClick = { submit("queue") }) { Text("Queue") }
            if (a != null && disposition == null && turn?.objectAt("launchReceipt")?.word("state") !in setOf("refused", "unknown"))
                TextButton(enabled = !w.busy, onClick = { act { w.advanceAside(a, resume = true) } }) { Text("Resume same question") }
            if (child != null) TextButton(onClick = { controller.inspectAside(child, mark) }) {
                Text(if (childControls?.activity == "approval" || child.session.terminalStatus.interaction == TerminalInteraction.Permission) "Needs approval · open aside" else "Open aside terminal")
            }
            if (a != null && root != null && turn.objectAt("result") == null)
                TextButton(onClick = { act { w.stopAside(a, root) } }) { Text("Stop this turn") }
        }
        val status = receipt ?: turn?.objectAt("launchReceipt")
        status?.let { Text(it.word("reason") ?: it.word("state").orEmpty(), color = Muted) }
    }
}
