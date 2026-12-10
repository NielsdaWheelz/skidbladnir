package dev.niels.skidbladnir

import androidx.compose.animation.animateColorAsState
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.ModalBottomSheetProperties
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextDirection
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ForgeSheet(
    forge: ForgeState,
    machines: List<MachineState>,
    controller: SkidbladnirController,
) {
    val savingUsagePrice = remember { mutableStateOf(false) }
    val pageVisible = forge.surface != ForgeSurface.Form
    var lit by remember { mutableStateOf(false) }
    var focusDirectoryOnReturn by remember { mutableStateOf(false) }
    val containerColor by animateColorAsState(
        targetValue = if (lit) ForgeGlow else DeepSurface,
        animationSpec = NidavellirMotion.ForgeWarmIn,
        label = "forge warm-in",
    )
    LaunchedEffect(Unit) { lit = true }

    ModalBottomSheet(
        onDismissRequest = when (forge.surface) {
            ForgeSurface.Quota -> controller::closeForgeQuota
            ForgeSurface.UsageHistory -> { { if (!savingUsagePrice.value) controller.closeUsageHistory() } }
            is ForgeSurface.Conversations -> controller::closeForgeConversations
            else -> controller::dismissForge
        },
        modifier = if (pageVisible) Modifier.fillMaxHeight() else Modifier,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        shape = NidavellirShapes.Sheet,
        containerColor = containerColor,
        sheetGesturesEnabled = forge.quota?.spending == null && !savingUsagePrice.value,
        properties = ModalBottomSheetProperties(shouldDismissOnBackPress = !pageVisible, shouldDismissOnClickOutside = !savingUsagePrice.value),
    ) {
        when (val surface = forge.surface) {
            ForgeSurface.Form -> ForgeFormContent(forge, machines, controller, focusDirectoryOnReturn) {
                focusDirectoryOnReturn = false
            }
            is ForgeSurface.DirectoryPicker -> WorkingDirectoryPickerScreen(
                picker = surface.picker,
                controller = controller,
                enabled = machines.singleOrNull { it.machine.handle == surface.picker.machine.handle }?.canMutate == true,
                onReturnToField = { focusDirectoryOnReturn = true },
            )
            is ForgeSurface.Conversations -> {
                val scope = surface.request.scope
                val machine = machines.singleOrNull { it.machine.handle == scope.machine }
                ForgeConversationScreen(surface, controller.profileIdentity(scope.machine, scope.profile.encoded, scope.provider.name).mark(),
                    forge.form.conversationDirectoryFilter() != null, forge.form.conversationScope(machine) == scope, controller,
                    forge.form.conversationScope(machine, allowCached = true) == scope)
            }
            ForgeSurface.Quota -> {
                val quota = checkNotNull(forge.quota)
                val chosen = machines.singleOrNull { it.machine.handle == forge.form.machineHandle }?.inventory?.lastSnapshot()?.profiles
                    ?.singleOrNull { it.key == quota.target }
                ForgeQuotaScreen(quota, (quota.view?.identity ?: chosen?.identity)?.mark(),
                    machines.any { it.machine.handle == quota.route?.machine && it.access == MachineAccess.Ready }, controller)
            }
            ForgeSurface.UsageHistory -> UsageHistoryScreen(machines.map { it.machine }.distinctBy { it.handle }, controller, savingUsagePrice)
        }
    }
}

internal data class SessionFormChoice<T>(val value: T, val label: String, val enabled: Boolean = true)

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun <T> SessionChoiceField(
    label: String,
    choices: List<SessionFormChoice<T>>,
    selected: T?,
    wrap: Boolean = false,
    onSelect: (T) -> Unit,
) {
    Text(label, color = Muted, style = MaterialTheme.typography.labelLarge)
    val chips: @Composable () -> Unit = {
        for (choice in choices) {
            key(choice.value) {
                FilterChip(
                    selected = choice.value == selected,
                    onClick = { onSelect(choice.value) },
                    enabled = choice.enabled,
                    label = { Text(choice.label, fontFamily = NidavellirType.Data) },
                )
            }
        }
    }
    if (wrap) {
        FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp)) { chips() }
    } else {
        Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) { chips() }
    }
}

private enum class ForgeEntryField { Directory, Group, Parent }

@Composable
private fun ForgeFormContent(
    forge: ForgeState,
    machines: List<MachineState>,
    controller: SkidbladnirController,
    requestDirectoryFocus: Boolean,
    onDirectoryFocused: () -> Unit,
) {
    var expandedField by remember { mutableStateOf<ForgeEntryField?>(null) }
    val directoryFocus = remember { FocusRequester() }
    val groupFocus = remember { FocusRequester() }
    LaunchedEffect(requestDirectoryFocus) {
        if (requestDirectoryFocus) {
            directoryFocus.requestFocus()
            onDirectoryFocused()
        }
    }
    val selected = forge.form.machineHandle?.let { handle ->
        machines.singleOrNull { it.machine.handle == handle }
    }
    val inventory = selected?.inventory?.lastSnapshot()
    val trust = forge.workspaceTrust
    val profile = inventory?.profiles?.singleOrNull { it.key == forge.form.profileKey }
    val trustAction = if (forge.launchId == null && (forge.form.managed && profile?.managed == true && profile.provider == AgentProvider.Claude || trust != null)) {
        workspaceTrustAction(trust)
    } else null
    val editable = !forge.pending && forge.launchId == null && trust?.phase != WorkspaceTrustPhase.AwaitingReceipt
    val fieldsEnabled = editable && selected?.canMutate == true
    val receiptRead = forge.launchId == null && trust?.phase == WorkspaceTrustPhase.AwaitingReceipt
    val rejection = forge.failure.launchRejection
    val inspection = forge.failure as? ForgeFailure.InspectTerminal
    val retained = forge.form.retained
    val shareId = forge.form.shareId
    val share = controller.composerEntry.inbox.singleOrNull { it.id == shareId }
    var pickingFor by remember { mutableStateOf<ForgeForm?>(null) }
    val pickingFiles = controller.composerEntry.pickingInitial
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { uris ->
        val original = pickingFor
        pickingFor = null
        val provider = profile?.provider
        if (uris.isNotEmpty() && original == forge.form && fieldsEnabled && shareId == null && forge.form.managed && profile?.managed == true && provider != null) {
            controller.composerEntry.pickInitial(uris, provider, forge.form)
        } else if (uris.isNotEmpty()) controller.composerEntry.notice = "destination changed · select the files again"
    }
    val canUseShare = shareId == null || share != null && (forge.launchId != null ||
        forge.form.managed && profile?.managed == true && profile.provider != null && !profile.retainedAccountScope.isNullOrBlank())
    val conversationScope = forge.form.conversationScope(selected)
    val agent = forge.form.launch as? LaunchChoice.Agent
    val mode = agent?.mode?.wire
    val placements = profile?.placements?.get(mode).orEmpty()
    val exactNative = retained?.nativePrior != null
    val canSetWorktree = !exactNative && WorkspacePlacement.Worktree.wire in placements
    val canSetScratch = retained == null && WorkspacePlacement.Scratch.wire in placements
    val canAddPaths = !exactNative && (if (forge.form.newWorktree) canSetWorktree
        else profile?.extraDirectories?.get(mode) is ExtraDirectoryCapability.Allowed)
    val canSubmitConversation = retained == null || forge.launchId != null || conversationScope?.canReopen(retained) == true
    val selectedAgent = if (exactNative) agent?.copy(mode = LaunchMode.Native) else agent
    val canSubmitProfile = forge.launchId != null || forge.form.launch == LaunchChoice.Terminal() ||
        profile != null && selectedAgent?.enrollmentScope != null && selectedAgent in profile.launches
    val staleEnrollment = forge.launchId == null && profile != null && (forge.form.launch as? LaunchChoice.Agent)?.let {
        it.enrollmentScope != profile.accountScope
    } == true

    SheetForm(actions = {
        WorkspaceTrustFormActions(selected?.machine?.label?.text.orEmpty(), controller::profileIdentity, trust) {
            if (staleEnrollment && forge.failure == ForgeFailure.None) {
                Text(FORGE_ENROLLMENT_CHANGED, color = noticeToneColor(NoticeTone.Failure))
            }
            (forge.failure as? ForgeFailure.Unresolved)?.let {
                Text(it.message, color = noticeToneColor(NoticeTone.Failure))
            }
            rejection?.takeIf { it.launchAttention == null && inspection == null && it.code != ApiErrorCode.GroupInvalid }?.let {
                Text(it.message, color = noticeToneColor(NoticeTone.Failure))
            }
            Button(
                onClick = { controller.forge(trust) },
                enabled = !pickingFiles && canUseShare && forge.admissibleSubmission() != null &&
                    (if (receiptRead) selected?.access == MachineAccess.Ready
                    else selected?.canMutate == true && canSubmitProfile && canSubmitConversation),
                modifier = Modifier.fillMaxWidth(),
            ) {
                if (forge.pending) {
                    CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                    Spacer(Modifier.width(8.dp))
                }
                Text(when {
                    forge.launchId != null -> "Check launch"
                    selected == null -> "Choose a machine"
                    trustAction != null -> trustAction
                    retained?.archived == true -> "Restore on ${selected.machine.label.text}"
                    exactNative -> "Resume native on ${selected.machine.label.text}"
                    retained != null -> "Resume on ${selected.machine.label.text}"
                    else -> "Create on ${selected.machine.label.text}"
                })
            }
        }
    }) { maxSuggestionsHeight ->
        SheetTitle("Create dwarf")
        Canvas(Modifier.fillMaxWidth().height(12.dp)) {
            drawFretBand(Gold.copy(alpha = 0.40f))
        }
        if (share != null) {
            Text("Shared draft", color = Gold)
            if (share.text.isNotEmpty()) Text(share.text, maxLines = 4)
            for (file in share.attachments) key(share.id, file) {
                val entry = controller.composerEntry
                val remove = { entry.removeInitialAttachment(share, file) }
                AttachmentPreviewChip(file.displayLabel, file.descriptor, host = false,
                    remove = remove.takeIf { editable && share.forge == null }) { output ->
                    readPrivateAttachment(entry.attachmentFile(share, file), file.descriptor, output)
                }
            }
            for (source in share.sources) Text(source.name)
            for (warning in share.warnings) Text(warning, color = Muted)
            TextButton(enabled = !forge.pending, onClick = { controller.discardForgeShare(share) }) { Text("Discard share") }
        } else if (shareId != null) {
            Text("Shared draft unavailable", color = Muted)
        } else if (editable) {
            if (forge.form.managed && profile?.managed == true && retained == null && profile.provider != null) {
                TextButton(enabled = fieldsEnabled && !pickingFiles, onClick = {
                    pickingFor = forge.form
                    pick.launch(arrayOf("*/*"))
                }) { Text("Attach file") }
            }
            for (item in controller.composerEntry.inbox) {
                val label = item.text.lineSequence().firstOrNull { it.isNotBlank() } ?: item.fileLabels.firstOrNull()
                TextButton(onClick = { controller.openShareForge(item) }) {
                    Text(listOfNotNull(if (item.forge == null) "Use shared draft" else "Check shared draft launch", label)
                        .joinToString(" · "), maxLines = 2)
                }
            }
        }
        SessionChoiceField(
            "Machine",
            machines.map { SessionFormChoice(it.machine.handle, forgeMachineChoiceLabel(it), editable) },
            forge.form.machineHandle,
        ) { handle -> controller.updateForgeDraft { it.copy(machineHandle = handle) } }
        if (machines.isNotEmpty() && editable) {
            TextButton(onClick = controller::openUsageHistory) {
                Text("Usage history")
            }
        }
        val quota = forge.quota
        if (forge.launchId == null && quota != null && quota.declared != false &&
            forge.form.launch is LaunchChoice.Agent &&
            (quota.view != null || profile?.provider != null)) {
            ForgeQuotaDisclosure(quota, controller::openForgeQuota)
        }
        if (selected == null) {
            Text(
                "Choose a machine to choose a working directory and launch.",
                color = Muted,
            )
        } else {
            if (!exactNative) SessionChoiceField(
                "Launch on ${selected.machine.label.text}",
                buildList<SessionFormChoice<LaunchChoice?>> {
                    for (choice in inventory?.profiles.orEmpty()) {
                        val choices = LaunchMode.entries.mapNotNull { mode ->
                            if (shareId != null && mode != LaunchMode.Managed) return@mapNotNull null
                            val launch = choice.launch(mode)
                            val label = "${choice.identity.mark()} · ${mode.wire}"
                            val ready = launch in choice.launches
                            when {
                                ready && launch.enrollmentScope != null -> SessionFormChoice<LaunchChoice?>(launch,
                                    if (choice.provider == AgentProvider.Antigravity && mode == LaunchMode.Managed) "$label · active login" else label,
                                    fieldsEnabled)
                                ready -> SessionFormChoice<LaunchChoice?>(launch, "$label · profile enrollment unavailable", false)
                                mode.wire in choice.unavailable -> SessionFormChoice<LaunchChoice?>(launch,
                                    "$label · ${profileReadiness(choice.unavailable.getValue(mode.wire))}", false)
                                else -> null
                            }
                        }
                        addAll(choices)
                        if (choices.isEmpty() && choice.launches.isEmpty()) add(SessionFormChoice(
                            choice.launch(LaunchMode.Native), "${choice.identity.mark()} · unavailable", false,
                        ))
                    }
                    if (shareId == null) add(SessionFormChoice(LaunchChoice.Terminal(), "Terminal", fieldsEnabled))
                },
                forge.form.launch, wrap = true,
            ) { launch -> controller.updateForgeDraft { it.copy(launch = launch) } }
            if (retained == null && (forge.form.launch == null || forge.form.managed) && fieldsEnabled) {
                NewThreadSettings(forge.form, selected, fieldsEnabled, controller)
            }
            if ((canSetWorktree || canSetScratch) && (retained == null || !retained.archived)) {
                SessionChoiceField(
                    "Checkout",
                    buildList {
                        add(SessionFormChoice("folder", if (retained == null) "Use this folder" else "Resume here", fieldsEnabled))
                        if (canSetWorktree) add(SessionFormChoice("worktree", if (retained == null) "New worktree" else "Fork in new worktree", fieldsEnabled))
                        if (canSetScratch) add(SessionFormChoice("scratch", "No project", fieldsEnabled))
                    },
                    if (forge.form.scratch) "scratch" else if (forge.form.newWorktree) "worktree" else "folder",
                ) { checkout -> controller.updateForgeDraft { it.copy(newWorktree = checkout == "worktree", scratch = checkout == "scratch") } }
            }
            if (canAddPaths && forge.launchId == null) {
                OutlinedTextField(
                    value = forge.form.additionalDirectoryText,
                    onValueChange = { value ->
                        controller.updateForgeDraft { it.copy(additionalDirectoryText = value, trustAdditionalDirs = false) }
                    },
                    modifier = Modifier.fillMaxWidth(),
                    enabled = fieldsEnabled,
                    label = { Text(if (forge.form.newWorktree) "Repositories (optional)" else "Additional directories (optional)") },
                    supportingText = { Text(if (forge.form.newWorktree) "One repository path per line. Leave empty to use the project defaults." else "One absolute path per line on the selected machine.") },
                    maxLines = 4,
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.None, autoCorrectEnabled = false),
                )
                if (!forge.form.newWorktree && profile?.provider == AgentProvider.Claude && forge.form.additionalDirectoryText.isNotBlank()) {
                    SessionChoiceField(
                        "Additional folder trust",
                        listOf(SessionFormChoice(false, "Use existing trust", fieldsEnabled),
                            SessionFormChoice(true, "Trust these folders for this launch", fieldsEnabled)),
                        forge.form.trustAdditionalDirs,
                    ) { trustOnce -> controller.updateForgeDraft { it.copy(trustAdditionalDirs = trustOnce) } }
                }
            }
            if (rejection != null && (rejection.launchAttention != null || inspection != null)) {
                val message = if (rejection.launchAttention != null) rejection.message else "Agent launch refused · ${rejection.message}"
                Text(message, color = noticeToneColor(NoticeTone.Failure))
                inspection?.let {
                    TextButton(onClick = { controller.inspectRefusedLaunch(it.pane) }) { Text("Inspect terminal") }
                }
            }
            if (shareId == null && conversationScope != null && forge.launchId == null) {
                val focus = LocalFocusManager.current
                val keyboard = LocalSoftwareKeyboardController.current
                TextButton(
                    onClick = {
                        focus.clearFocus()
                        keyboard?.hide()
                        controller.openForgeConversations()
                    },
                    enabled = fieldsEnabled,
                ) {
                    Text(if (retained == null) "Browse conversations" else "Choose another conversation")
                }
                if (canSetWorktree && forge.form.conversationDirectoryFilter() != null) {
                    TextButton(onClick = {
                        focus.clearFocus()
                        keyboard?.hide()
                        controller.openForgeConversations(worktrees = true)
                    }, enabled = fieldsEnabled) { Text("Browse worktrees") }
                }
            }
            if (retained != null) {
                Text(if (canSubmitConversation) retained.selectionLabel else "Profile changed or unavailable.",
                    style = MaterialTheme.typography.bodyLarge)
                Text(if (exactNative) "Uses the saved native terminal settings." else "Uses the saved working directory.", color = Muted)
                TextButton(
                    onClick = { controller.updateForgeDraft { it.copy(retained = null) } },
                    enabled = editable,
                ) { Text("Clear conversation") }
            }
            forgeUnavailableCopy(selected)?.let { notice ->
                Text(notice.message, color = noticeToneColor(notice.tone))
            }
        }
        if (exactNative) return@SheetForm
        OutlinedTextField(
            value = forge.form.optionalTmuxName,
            onValueChange = { value ->
                controller.updateForgeDraft { it.copy(optionalTmuxName = value) }
            },
            modifier = Modifier.fillMaxWidth(),
            enabled = fieldsEnabled,
            label = { Text("session name (optional)") },
            supportingText = { Text("leave blank to follow the terminal title.") },
            singleLine = true,
            keyboardOptions = KeyboardOptions(
                capitalization = KeyboardCapitalization.None,
                autoCorrectEnabled = false,
            ),
        )
        if (forge.form.launch is LaunchChoice.Agent && retained == null) OutlinedTextField(
            value = forge.form.objective,
            onValueChange = { value -> controller.updateForgeDraft { it.copy(objective = value) } },
            modifier = Modifier.fillMaxWidth(),
            enabled = fieldsEnabled,
            label = { Text("Objective (optional)") },
            minLines = 2,
            maxLines = 4,
        )
        if (retained == null && !forge.form.scratch) DirectoryField(
            forge = forge,
            machine = selected,
            enabled = fieldsEnabled,
            expanded = expandedField == ForgeEntryField.Directory,
            onExpandedChange = { expanded ->
                if (expanded) expandedField = ForgeEntryField.Directory
                else if (expandedField == ForgeEntryField.Directory) expandedField = null
            },
            maxSuggestionsHeight = maxSuggestionsHeight,
            controller = controller,
            modifier = Modifier.focusRequester(directoryFocus),
            onNext = { groupFocus.requestFocus() },
        )
        GroupField(
            draft = forge.form.group,
            labels = observedGroups(machines),
            rejection = rejection?.takeIf { it.code == ApiErrorCode.GroupInvalid }?.message,
            enabled = editable,
            expanded = expandedField == ForgeEntryField.Group,
            onExpandedChange = { expanded ->
                if (expanded) expandedField = ForgeEntryField.Group
                else if (expandedField == ForgeEntryField.Group) expandedField = null
            },
            maxSuggestionsHeight = maxSuggestionsHeight,
            onChange = { text -> controller.updateForgeDraft { it.copy(group = GroupDraft.Chosen(text)) } },
            modifier = Modifier.focusRequester(groupFocus),
        )
        val choices = machines.filter { it.canMutate }.flatMap { machine ->
            machine.inventory.lastSnapshot()?.sessions.orEmpty().filterNot { it.parentUnresolved }.map { session ->
                val target = SessionTarget(machine.machine.handle, session)
                ParentChoice(target.lifetime, "${session.tmuxName} on ${machine.machine.label.text}", target.lifecycleTarget())
            }
        }.sortedBy { it.label }
        val chosen = forge.form.parent
        val query = forge.form.parentQuery
        val focus = LocalFocusManager.current
        val keyboard = LocalSoftwareKeyboardController.current
        SuggestionField(
            text = chosen?.let { bound -> choices.find { it.lifetime == bound.lifetime }?.label ?: bound.label } ?: query,
            label = "parent (optional)",
            textStyle = MaterialTheme.typography.bodyLarge.copy(fontFamily = NidavellirType.Data),
            enabled = editable,
            expanded = expandedField == ForgeEntryField.Parent,
            onExpandedChange = { if (it) expandedField = ForgeEntryField.Parent else if (expandedField == ForgeEntryField.Parent) expandedField = null },
            onChange = { text -> controller.updateForgeDraft { it.copy(parent = null, parentQuery = text) } },
            literal = null, onAccept = { false }, onNext = {}, onFocus = {},
            maxSuggestionsHeight = maxSuggestionsHeight,
            message = when {
                chosen != null && choices.none { it.lifetime == chosen.lifetime } -> "selected parent unavailable"
                query.isNotEmpty() -> "choose a parent session"
                else -> null
            },
            invalid = false, modifier = Modifier,
        ) {
            fun choose(parent: ParentChoice?) {
                controller.updateForgeDraft { it.copy(parent = parent, parentQuery = "") }
                expandedField = null
                focus.clearFocus()
                keyboard?.hide()
            }
            item { SuggestionTextChoice("top-level") { choose(null) } }
            items(choices.filter { it.label.contains(query, ignoreCase = true) }, key = { dashboardCardKey(it.lifetime).encoded }) { parent ->
                SuggestionTextChoice(parent.label) { choose(parent) }
            }
        }
    }
}

@Composable
private fun DirectoryField(
    forge: ForgeState,
    machine: MachineState?,
    enabled: Boolean,
    expanded: Boolean,
    onExpandedChange: (Boolean) -> Unit,
    maxSuggestionsHeight: Dp,
    controller: SkidbladnirController,
    modifier: Modifier,
    onNext: () -> Unit,
) {
    val focus = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val input = classifyWorkingDirectory(forge.form.cwd)
    SuggestionField(
        text = forge.form.cwd,
        label = machine?.let { "directory on ${it.machine.label.text}" } ?: "directory",
        textStyle = MaterialTheme.typography.bodyLarge.copy(fontFamily = NidavellirType.Data,
            textDirection = TextDirection.Ltr),
        enabled = enabled,
        expanded = expanded,
        onExpandedChange = onExpandedChange,
        onChange = { text -> controller.updateForgeDraft { it.copy(cwd = text) } },
        literal = when (input) {
            WorkingDirectoryInput.Home -> "~"
            is WorkingDirectoryInput.Literal -> input.path.encoded
            WorkingDirectoryInput.Invalid, is WorkingDirectoryInput.Query -> null
        },
        onAccept = { value ->
            machine != null && controller.chooseWorkingDirectory(
                machine.machine.handle, requireNotNull(WorkingDirectoryPath.parse(value)),
            )
        },
        onNext = onNext,
        onFocus = controller::focusWorkingDirectory,
        maxSuggestionsHeight = maxSuggestionsHeight,
        message = when (input) {
            WorkingDirectoryInput.Home -> "home (~)"
            is WorkingDirectoryInput.Literal -> null
            is WorkingDirectoryInput.Query -> "choose a matching directory"
            WorkingDirectoryInput.Invalid -> "use ~, ~/… or an absolute path, or 1–8 search words."
        },
        invalid = input == WorkingDirectoryInput.Invalid,
        modifier = modifier,
    ) { choose ->
        if (input is WorkingDirectoryInput.Query) {
            val status = when (val search = forge.directorySearch) {
                DirectorySearchState.Idle -> "type to search visited directories"
                is DirectorySearchState.Loading -> "searching…"
                is DirectorySearchState.Failed -> gatewayFailureMessage(search.failure)
                is DirectorySearchState.Ready -> when {
                    search.result.directories.isEmpty() -> "no matching directories"
                    search.result.omitted -> "some directories are not shown"
                    else -> null
                }
            }
            status?.let { item(key = "status") { Text(it, color = Muted) } }
        }
        if (machine != null) {
            val handle = machine.machine.handle
            items(workingDirectoryChoices(forge, machine), key = { path ->
                dashboardFingerprint("skidbladnir.forge-directory.v1", handle.encoded, path.encoded)
            }) { path ->
                if (path.encoded == "~") {
                    SuggestionTextChoice("home (~)", { choose(path.encoded) })
                } else {
                    SuggestionChoice({ choose(path.encoded) }) {
                        WorkingDirectoryPathLine(path.encoded, Modifier.fillMaxWidth())
                    }
                }
            }
        }
        item(key = "browse") {
            SuggestionTextChoice("browse home") {
                focus.clearFocus()
                keyboard?.hide()
                controller.browseWorkingDirectoryHome()
            }
        }
    }
}

private fun forgeMachineChoiceLabel(machine: MachineState): String =
    machine.machine.label.text + machineRestriction(machine)?.let { " · ${it.word}" }.orEmpty()

private fun forgeUnavailableCopy(machine: MachineState): MachineNotice? =
    machineRestriction(machine)?.let { MachineNotice("${machine.machine.label.text} ${it.forgeWarning}", it.tone) }
