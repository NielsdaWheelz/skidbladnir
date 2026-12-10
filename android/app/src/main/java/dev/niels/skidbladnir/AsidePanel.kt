package dev.niels.skidbladnir

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextDirection
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

/** The private question form. Prepared bytes can be read page by page before opening the child. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable internal fun AsidePanel(q: ChildQuestion, parent: SessionTarget, controller: SkidbladnirController, onDismiss: () -> Unit) {
    val reader = controller.reader(parent)
    val page = reader.latest
    val origin = page?.target
    val profiles = controller.childProfiles()
    val ownProfile = origin?.word("profile")
    val ownAccount = origin?.word("account")
    val ownProvider = origin?.objectAt("foreground")?.word("provider")
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    fun act(block: suspend () -> Unit) {
        if (busy) return
        busy = true
        scope.launch {
            try { block() } catch (e: CancellationException) { throw e }
            catch (e: ReviewCallFailure) { q.status = e.message }
            catch (_: IOException) { q.status = "private question could not be saved" }
            catch (_: IllegalArgumentException) { q.status = "invalid context response" }
            finally { busy = false }
        }
    }
    fun draftChanged() {
        try {
            q.invalidate()?.let { id -> scope.launch { q.cancelPreparation(id) } }
        } catch (_: IOException) {
            q.status = "private question could not be saved"
        }
    }
    fun choose(option: ChildProfileChoice?, model: String, cwd: String) {
        val provider = option?.profile?.provider?.name ?: ownProvider
        val profile = option?.profile?.key?.encoded ?: ownProfile
        val machine = option?.machine ?: parent.machineHandle
        val account = if (machine == parent.machineHandle && profile == ownProfile) ownAccount else option?.profile?.accountScope
        q.setup = if (provider == null || profile == null || account == null) null
            else ChildSetup(machine, profile, provider, account, model, cwd)
        draftChanged()
    }
    LaunchedEffect(origin) {
        if (q.setup == null && origin != null) {
            choose(profiles.find { it.machine == parent.machineHandle && it.profile.key.encoded == ownProfile }, page.model.orEmpty(),
                page.workspaceCwd ?: parent.session.cwd.orEmpty())
        }
    }
    LaunchedEffect(q) {
        if (q.confirmed) act { q.checkResult(controller::awaitSession) }
    }
    val setup = q.setup
    val trust = q.selectedWorkspaceTrust
    val editable = !busy && !q.confirmed && trust?.phase != WorkspaceTrustPhase.AwaitingReceipt
    var models by remember(setup?.machine, setup?.profile, setup?.account) { mutableStateOf(emptyList<String>()) }
    var catalogueNotice by remember(setup?.machine, setup?.profile, setup?.account) { mutableStateOf<String?>("Reading model suggestions…") }
    LaunchedEffect(setup?.machine, setup?.profile, setup?.account) {
        setup?.let { chosen ->
            models = try {
                controller.reviewGateway.models(chosen.machine, chosen.profile, chosen.account).also { catalogueNotice = if (it.isEmpty()) "No model suggestions." else null }
            }
            catch (failure: ReviewCallFailure) {
                catalogueNotice = failure.message ?: "Model suggestions unavailable."
                emptyList()
            }
        }
    }
    val candidates = q.candidates()
    val blocks = reader.window?.blocks.orEmpty().filter { it.sealed }
    val lastSelected = blocks.indexOfLast { it.source in candidates }
    val starts = if (lastSelected >= 0) blocks.take(lastSelected + 1).distinctBy { it.source } else emptyList()
    var pickingStart by remember { mutableStateOf(false) }
    val preview = q.preview
    val validDirectory = setup?.cwd?.let(WorkingDirectoryPath::parse)?.encoded?.startsWith('/') == true
    val hasQuestion = q.question.segments.any { !it.text.isNullOrBlank() }
    val hosts = profiles.distinctBy { it.machine }
    val host = hosts.find { it.machine == setup?.machine }
    ModalBottomSheet(onDismissRequest = { if (!busy) onDismiss() }, shape = NidavellirShapes.Sheet) {
        Box(Modifier.fillMaxWidth().imePadding()) {
            SheetForm(actions = {
                val shown = q.selectedWorkspaceTrust
                val trustAction = if (q.requiresWorkspaceTrust) workspaceTrustAction(shown) else null
                WorkspaceTrustFormActions(host?.host ?: shown?.selection?.machine?.encoded.orEmpty(),
                    shown?.let { controller.profileIdentity(it.selection.machine, it.target.profile, it.target.provider) }, shown) {
                    if (preview == null || trustAction != null) {
                        key(trustAction) {
                            Button(
                                enabled = !busy && setup != null && (shown?.phase == WorkspaceTrustPhase.AwaitingReceipt ||
                                    origin != null && validDirectory && hasQuestion),
                                onClick = { act {
                                    if (trustAction != null) q.advanceWorkspaceTrust(shown)
                                    else if (q.hasPreparation) q.showPage(0)
                                    else q.prepare(requireNotNull(origin))
                                } },
                                modifier = Modifier.fillMaxWidth(),
                            ) { Text(trustAction ?: "Preview question") }
                        }
                    } else {
                        Button(enabled = !busy && (!q.confirmed || q.canResume), onClick = { act {
                            q.open(controller::awaitSession)
                            val child = q.child
                            if (child != null && q.status == null) {
                                controller.openTerminal(child)
                                onDismiss()
                            }
                        } }, modifier = Modifier.fillMaxWidth()) { Text(if (q.confirmed) "Resume opening" else "Open child") }
                    }
                }
            }) { suggestionsHeight ->
                SheetTitle("Ask in a new session")
                SessionChoiceField("Machine", hosts.map { SessionFormChoice(it.machine, it.host, editable) }, setup?.machine) { machine ->
                    if (machine != setup?.machine) {
                        profiles.firstOrNull { it.machine == machine }?.let { option -> choose(option, "", "") }
                    }
                }
                SessionChoiceField(
                    host?.let { "Launch on ${it.host}" } ?: "Launch",
                    profiles.filter { it.machine == setup?.machine }.map { SessionFormChoice(it.profile.key.encoded, it.profile.identity.mark(), editable) },
                    setup?.profile,
                ) { profile ->
                    profiles.firstOrNull { it.machine == setup?.machine && it.profile.key.encoded == profile }?.let { option ->
                        if (setup != null && setup.profile != profile) choose(option, "", setup.cwd)
                    }
                }
                OutlinedTextField(setup?.model.orEmpty(), { model -> setup?.let { q.setup = it.copy(model = model); draftChanged() } },
                    Modifier.fillMaxWidth(), enabled = setup != null && editable, singleLine = true,
                    label = { Text("model · blank uses the profile default") })
                catalogueNotice?.let { Text(it, color = Muted) }
                if (models.isNotEmpty()) Row(Modifier.horizontalScroll(rememberScrollState())) {
                    TextButton(enabled = editable, onClick = { q.setup = setup?.copy(model = ""); draftChanged() }) { Text("Profile default") }
                    models.forEach { model ->
                        TextButton(enabled = editable, onClick = { q.setup = setup?.copy(model = model); draftChanged() }) { Text(model) }
                    }
                }
                var directoryExpanded by remember(setup?.machine) { mutableStateOf(false) }
                val parentDirectory = parent.session.cwd?.takeIf { setup?.machine == parent.machineHandle && it.startsWith('/') }
                SuggestionField(
                    text = setup?.cwd.orEmpty(), label = host?.let { "directory on ${it.host}" } ?: "directory",
                    textStyle = MaterialTheme.typography.bodyLarge.copy(fontFamily = NidavellirType.Data, textDirection = TextDirection.Ltr),
                    enabled = setup != null && editable, expanded = directoryExpanded && parentDirectory != null,
                    onExpandedChange = { directoryExpanded = it },
                    onChange = { cwd -> setup?.let { q.setup = it.copy(cwd = cwd); draftChanged() } },
                    literal = setup?.cwd?.takeIf { validDirectory },
                    onAccept = { cwd ->
                        if (setup != null && cwd.startsWith('/') && WorkingDirectoryPath.parse(cwd) != null) {
                            if (cwd != setup.cwd) { q.setup = setup.copy(cwd = cwd); draftChanged() }
                            true
                        } else false
                    },
                    onNext = {}, onFocus = {}, maxSuggestionsHeight = suggestionsHeight,
                    message = if (!validDirectory) "enter an absolute directory on the destination machine." else null,
                    invalid = !validDirectory && !setup?.cwd.isNullOrEmpty(), modifier = Modifier,
                ) { chooseDirectory ->
                    parentDirectory?.let { path ->
                        item { SuggestionChoice({ chooseDirectory(path) }) { WorkingDirectoryPathLine(path, Modifier.fillMaxWidth()) } }
                    }
                }
                Text("parent  ${parent.session.tmuxName}", color = Muted)

                Row(verticalAlignment = Alignment.CenterVertically) {
                    Checkbox(q.includeChat, { q.includeChat = it; draftChanged() }, enabled = candidates.isNotEmpty() && editable)
                    Text(if (candidates.isNotEmpty()) "include chat through the last selected reply" else "include chat · needs a finished reply",
                        color = if (candidates.isNotEmpty()) Bone else Muted)
                }
                if (q.includeChat && (starts.isNotEmpty() || q.start != null)) {
                    Box {
                        TextButton(enabled = editable, onClick = { pickingStart = true }) {
                            Text(if (q.start == null) "Shorten history" else "Change history start")
                        }
                        DropdownMenu(expanded = pickingStart, onDismissRequest = { pickingStart = false }) {
                            DropdownMenuItem(text = { Text("First available item") }, onClick = {
                                pickingStart = false; q.start = null; draftChanged()
                            })
                            starts.forEach { block ->
                                DropdownMenuItem(text = { Text(block.visibleText.lineSequence().first().take(70)) }, onClick = {
                                    pickingStart = false; q.start = block.source; draftChanged()
                                })
                            }
                        }
                    }
                }
                SegmentField(q.question, "question · the cited excerpts travel with it", onChange = {
                    q.question.edit(it)
                    draftChanged()
                }, onCitation = {}, enabled = editable)
                preview?.let { preview ->
                    Text(listOfNotNull("to ${host?.host.orEmpty()}",
                        setup?.let { controller.profileIdentity(it.machine, it.profile, AgentProvider.parse(it.provider)) }?.mark(),
                        setup?.model?.takeIf { it.isNotBlank() }).joinToString(" · "),
                        color = Gold, style = MaterialTheme.typography.labelMedium)
                    Text("${preview.length} bytes" + if (preview.missingBefore) " · the beginning of the chat is missing" else "", color = Muted,
                        style = MaterialTheme.typography.labelMedium)
                    preview.manifest.objectAt("bounds")?.let { bounds ->
                        val from = bounds.objectAt("first")?.word("itemKind") ?: "first available item"
                        val through = bounds.objectAt("last")?.word("itemKind") ?: "selected reply"
                        Text("$from through $through", color = Muted, style = MaterialTheme.typography.labelMedium)
                    }
                    Column(Modifier.fillMaxWidth().heightIn(max = 220.dp).verticalScroll(rememberScrollState())) {
                        Text(preview.text, color = Bone, fontFamily = NidavellirType.Data)
                    }
                    if (preview.length > CONTEXT_PAGE_BYTES) Row(verticalAlignment = Alignment.CenterVertically) {
                        TextButton(enabled = !busy && preview.offset > 0, onClick = { act { q.showPage(preview.offset - CONTEXT_PAGE_BYTES) } }) { Text("Earlier bytes") }
                        Text("${preview.offset + 1}–${minOf(preview.offset + CONTEXT_PAGE_BYTES, preview.length)}", color = Muted)
                        TextButton(enabled = !busy && preview.offset + CONTEXT_PAGE_BYTES < preview.length,
                            onClick = { act { q.showPage(preview.offset + CONTEXT_PAGE_BYTES) } }) { Text("Later bytes") }
                    }
                }
                if (q.confirmed) {
                    TextButton(enabled = !busy, onClick = { act { q.checkResult(controller::awaitSession) } }) { Text("Check child") }
                    if (q.canFinish) TextButton(enabled = !busy, onClick = { act { q.finish(); onDismiss() } }) { Text("Done") }
                }
                q.status?.let { status ->
                    Text(status, color = Gold)
                    q.child?.let { child -> TextButton(onClick = {
                        if (controller.openAsideChild(child)) onDismiss() else q.status = "Child machine unavailable · check again"
                    }) { Text("Open ${child.session.tmuxName}") } }
                }
            }
        }
    }
}
