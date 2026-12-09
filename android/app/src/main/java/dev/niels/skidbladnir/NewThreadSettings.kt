package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import java.text.NumberFormat
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable internal data class ThreadSelection(
    val profile: String, val provider: String, val account: String, val model: String = "", val effort: String = "",
) {
    fun matches(choice: ProfileChoice) = choice.key.encoded == profile && choice.provider?.name == provider && choice.accountScope == account
}

internal data class ReviewedThreadSelection(val selection: ThreadSelection, val revision: String)

@Serializable internal data class ThreadPreference(val selection: ThreadSelection? = null, val permission: String = "")
@Serializable internal data class NewThreadDefaults(
    val effective: ThreadPreference, val environment: ThreadPreference, val project: ThreadPreference,
    val defaultsRevision: String = "", val source: String = "", val modelEfforts: Map<String, String> = emptyMap(),
    val unavailable: String = "", val supportsClaudeCompactionWindow: Boolean = false,
)

internal data class ScopedThreadDefaults(
    val machine: MachineHandle, val cwd: String, val profile: LaunchChoice?, val report: NewThreadDefaults,
)

private val defaultsPath = listOf("new-thread-defaults")

@Composable
internal fun NewThreadSettings(form: ForgeForm, machine: MachineState, enabled: Boolean, controller: SkidbladnirController) {
    val handle = machine.machine.handle
    val cwd = form.defaultsDirectory ?: return
    val profiles = machine.inventory.lastSnapshot()?.profiles.orEmpty().filter { it.managed && it.provider != null && !it.accountScope.isNullOrBlank() }
    val explicitProfile = (form.launch as? LaunchChoice.Agent)?.profile
    var revision by remember { mutableIntStateOf(0) }
    var problem by remember(handle, cwd, explicitProfile) { mutableStateOf<String?>(null) }
    var expanded by remember(handle, cwd, explicitProfile) { mutableStateOf(false) }
    LaunchedEffect(expanded, handle, cwd, explicitProfile, profiles, revision) {
        if (!expanded) return@LaunchedEffect
        problem = null
        try {
            val parameters = buildMap { put("cwd", cwd); explicitProfile?.let { put("profile", it.encoded) } }
            val report = controller.reviewGateway.read<NewThreadDefaults>(handle, "GET", defaultsPath, query = parameters)
            require(report.defaultsRevision.isNotBlank()) { "The machine did not return a defaults revision." }
            val choice = report.effective.selection
            require(choice == null || profiles.any(choice::matches) && (explicitProfile == null || explicitProfile.encoded == choice.profile)) {
                "The saved profile or account is unavailable."
            }
            controller.applyNewThreadDefaults(handle, cwd, form.launch, report)
        } catch (failure: CancellationException) {
            throw failure
        } catch (failure: Exception) {
            controller.applyNewThreadDefaults(handle, cwd, form.launch, null)
            problem = failure.message ?: "Could not read new-thread defaults."
        }
    }
    TextButton(onClick = { expanded = !expanded }, enabled = enabled) { Text(if (expanded) "Close new-thread options" else "New-thread options") }
    val report = form.defaults
    if (problem != null) {
        Text(problem.orEmpty(), color = Muted)
        TextButton(onClick = { revision++ }, enabled = enabled) { Text("Retry new-thread defaults") }
    }
    if (report == null) return
    val effective = report.effective
    val active = effective.selection
    if (active != null) {
        val label = profiles.firstOrNull(active::matches)?.label ?: active.profile
        val model = (form.options?.selection?.model ?: active.model).ifEmpty { "Provider model" }
        val effort = (form.options?.selection?.effort ?: active.effort).ifEmpty { "provider effort" }
        val source = when {
            form.options != null -> "This launch"
            report.source == "project" -> "Project default"
            report.source == "environment" -> "Machine default"
            report.source == "remembered" -> "Last used"
            else -> "Provider default"
        }
        Text("$source · $label · $model · $effort")
    } else if (report.unavailable.isNotBlank()) Text(report.unavailable, color = Muted)
    else if (explicitProfile == null) Text("Choose a launch profile or set a default.", color = Muted)
    val access = active?.let { selection -> profiles.singleOrNull(selection::matches) }?.access?.get(LaunchMode.Managed.wire)
    when {
        access is LaunchAccess.Fixed && access.value.policy == LaunchAccessPolicy.SandboxedReview ->
            Text("Sandboxed · tools follow the provider review policy", color = Muted)
        form.parent != null -> Text("Supervised · parent branch", color = Muted)
        access is LaunchAccess.Selectable && effective.permission.isNotBlank() ->
            Text("${effective.permission} preference · subject to native policy", color = Muted)
    }
    if (!expanded) return
    val scopes = (if (explicitProfile != null) listOf("This launch") else emptyList()) +
        (if (cwd.isNotEmpty()) listOf("This project") else emptyList()) + "This machine"
    var scope by remember(handle, cwd, explicitProfile) { mutableStateOf(scopes.first()) }
    SessionChoiceField("Apply to", scopes.map { SessionFormChoice(it, it, enabled) }, scope) { scope = it }
    val preference = when (scope) {
        "This project" -> report.project
        "This machine" -> report.environment
        else -> effective.copy(selection = active?.copy(model = form.options?.selection?.model ?: active.model, effort = form.options?.selection?.effort ?: active.effort))
    }
    key(scope, preference, handle, cwd) {
        PreferenceEditor(scope, preference, profiles.filter { scope != "This launch" || it.key == explicitProfile }, handle, controller, enabled, active, report.modelEfforts, report.supportsClaudeCompactionWindow) { selection, permission ->
            if (scope == "This launch") {
                controller.setNewThreadSelection(selection, report.defaultsRevision)
            } else {
                val body = buildJsonObject {
                    put("cwd", if (scope == "This project") cwd else "")
                    put("selection", selection?.let { productJson.encodeToJsonElement(ThreadSelection.serializer(), it) } ?: JsonNull)
                    put("permission", permission)
                }
                controller.reviewGateway.request(handle, "PUT", defaultsPath, body)
                controller.applyNewThreadDefaults(handle, cwd, form.launch, null)
                revision++
            }
            expanded = false
        }
    }
}

@Composable
private fun PreferenceEditor(
    scope: String, saved: ThreadPreference, profiles: List<ProfileChoice>, handle: MachineHandle,
    controller: SkidbladnirController, enabled: Boolean, active: ThreadSelection?, modelEfforts: Map<String, String>, supportsWindow: Boolean,
    save: suspend (ThreadSelection?, String) -> Unit,
) {
    var selection by remember { mutableStateOf(saved.selection) }
    var permission by remember { mutableStateOf(saved.permission) }
    var saving by remember { mutableStateOf(false) }
    var problem by remember { mutableStateOf<String?>(null) }
    val coroutine = rememberCoroutineScope()
    val choice = selection
    val profile = profiles.singleOrNull { choice?.matches(it) == true }
    val editable = enabled && !saving
    val options = listOf(SessionFormChoice<String?>(null, "Inherit", editable)) +
        profiles.map { SessionFormChoice<String?>(it.key.encoded, it.label, editable) }
    SessionChoiceField("Profile", options, choice?.profile) { id ->
        selection = profiles.singleOrNull { it.key.encoded == id }?.let {
            if (choice?.matches(it) == true) choice else ThreadSelection(it.key.encoded, requireNotNull(it.provider).name, requireNotNull(it.accountScope))
        }
    }
    if (choice != null && profile == null) Text("Saved profile or account is unavailable.", color = Muted)
    if (choice != null && profile != null) {
        if (profile.provider == AgentProvider.Claude) {
            if (supportsWindow) key(handle, choice.profile, choice.account) {
                ClaudeCompactionSetting(handle, profile, controller.reviewGateway, editable)
            } else Text("Summary window · update host to edit", color = Muted)
        }
        var models by remember(handle, choice.profile, choice.account) { mutableStateOf<List<String>>(emptyList()) }
        var catalogueNotice by remember(handle, choice.profile, choice.account) { mutableStateOf<String?>("Reading model suggestions…") }
        LaunchedEffect(handle, choice.profile, choice.account) {
            try {
                models = controller.reviewGateway.models(handle, choice.profile, choice.account)
                catalogueNotice = if (models.isEmpty()) "No model suggestions." else null
            } catch (failure: CancellationException) {
                throw failure
            } catch (failure: Exception) {
                catalogueNotice = failure.message ?: "Model catalogue unavailable."
            }
        }
        fun selectModel(name: String) {
            if (name != choice.model) selection = choice.copy(model = name,
                effort = modelEfforts[name].takeIf { active?.matches(profile) == true }.orEmpty())
        }
        var open by remember { mutableStateOf(false) }
        var typeModel by remember(choice.profile, choice.account) { mutableStateOf(false) }
        Box {
            OutlinedButton(onClick = { open = true }, enabled = editable) { Text("Model · " + choice.model.ifEmpty { "Provider default" }) }
            DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
                for (name in (listOf("") + models).distinct()) {
                    DropdownMenuItem(text = { Text(name.ifEmpty { "Provider default" }) }, onClick = {
                        selectModel(name)
                        typeModel = false
                        open = false
                    })
                }
                DropdownMenuItem(text = { Text("Enter model name") }, onClick = { typeModel = true; open = false })
            }
        }
        if (typeModel) {
            OutlinedTextField(value = choice.model, onValueChange = ::selectModel,
                label = { Text("Native model name") }, singleLine = true, enabled = editable, modifier = Modifier.fillMaxWidth())
        }
        catalogueNotice?.let { Text(it, color = Muted) }
        OutlinedTextField(value = choice.effort, onValueChange = { selection = choice.copy(effort = it) },
            modifier = Modifier.fillMaxWidth(), label = { Text("Reasoning effort") }, placeholder = { Text("Provider default") },
            singleLine = true, enabled = editable)
    }
    val selectable = (if (choice == null) profiles else listOfNotNull(profile))
        .flatMap { (it.access[LaunchMode.Managed.wire] as? LaunchAccess.Selectable)?.value?.levels.orEmpty() }
        .distinct()
    if (scope != "This launch" && selectable.isNotEmpty()) {
        val permissions = listOf("") + selectable
        SessionChoiceField("Permission preference", permissions.map { SessionFormChoice(it, it.ifEmpty { "Inherit" }, editable) }, permission) { permission = it }
    }
    problem?.let { Text(it, color = Muted) }
    TextButton(enabled = editable && (choice == null || profile != null), onClick = {
        saving = true
        problem = null
        coroutine.launch {
            try {
                save(selection?.let { it.copy(model = it.model.trim(), effort = it.effort.trim()) }, permission)
            } catch (failure: CancellationException) {
                throw failure
            } catch (failure: Exception) {
                problem = failure.message ?: "Could not save new-thread settings."
            } finally {
                saving = false
            }
        }
    }) { Text(if (scope == "This launch") "Apply to launch" else "Save defaults") }
}

@Serializable private data class CompactionWindow(
    val profile: String, val account: String, val revision: Int, val autoCompactWindow: Int?,
)

@Composable
private fun ClaudeCompactionSetting(handle: MachineHandle, profile: ProfileChoice, gateway: ReviewGateway, enabled: Boolean) {
    val profileKey = profile.key.encoded
    val account = requireNotNull(profile.accountScope)
    var open by remember { mutableStateOf(false) }
    var reselect by remember { mutableStateOf(false) }
    var check by remember { mutableStateOf(false) }
    var saved by remember { mutableStateOf<CompactionWindow?>(null) }
    var text by remember { mutableStateOf("") }
    var waiting by remember { mutableStateOf(false) }
    var problem by remember { mutableStateOf<String?>(null) }
    var notice by remember { mutableStateOf<String?>(null) }
    val coroutine = rememberCoroutineScope()
    fun exchange(save: Boolean, preview: Boolean = false) {
        if (waiting || reselect) return
        val raw = text.trim()
        val value = raw.toIntOrNull()
        if (save && raw.isNotEmpty() && (raw.any { it !in '0'..'9' } || value == null || value !in 100_000..1_000_000)) {
            problem = "Enter 100,000–1,000,000 tokens using digits, or leave blank."
            return
        }
        val body = if (save) buildJsonObject {
            put("profile", profileKey)
            put("account", account)
            put("expectedRevision", requireNotNull(saved).revision)
            put("autoCompactWindow", value)
        } else null
        if (!preview) open = true
        waiting = true
        problem = null
        notice = null
        coroutine.launch {
            try {
                val result = gateway.read<CompactionWindow>(handle, if (save) "PUT" else "GET", listOf("claude-compaction-window"),
                    body = body, query = if (save) emptyMap() else mapOf("profile" to profileKey, "account" to account))
                require(result.profile == profileKey && result.account == account && result.revision >= 0)
                saved = result
                val current = result.autoCompactWindow?.toString().orEmpty()
                if (check && current != text) {
                    problem = "Saved window · " + current.ifEmpty { "profile default" } +
                        ". Your edit · " + text.ifEmpty { "profile default" } + ". Save window replaces it."
                } else {
                    text = current
                    if (check) problem = "Saved window · " + current.ifEmpty { "profile default" }
                }
                check = false
                if (save) {
                    open = false
                    notice = "Saved · new conversations use " + (result.autoCompactWindow?.let { "$it tokens" } ?: "profile default")
                }
            } catch (failure: CancellationException) {
                throw failure
            } catch (failure: Exception) {
                saved = null
                check = check || save
                val refusal = failure as? ReviewCallFailure
                reselect = refusal?.wireCode in setOf("ClaudeCompactionAccountChanged", "ClaudeCompactionProfileUnavailable")
                problem = when (refusal?.wireCode) {
                    "ClaudeCompactionWindowStale" -> "Changed elsewhere. Not saved. Reload to check."
                    "ClaudeCompactionProfileUnavailable" -> if (save) "Profile unavailable. Not saved. Go back to select a profile." else "Claude profile unavailable. Go back to select a profile."
                    "ClaudeCompactionHomeUnavailable" -> if (save) "Account home unavailable. Not saved. Reload to check." else "Account home unavailable. Reload to check."
                    "ClaudeCompactionAccountChanged" -> if (save) "Account changed. Not saved. Go back to select its current account." else "Account changed. Go back to select its current account."
                    else -> when {
                        save && refusal?.notSent == true -> "Not sent. Reload to check the saved window."
                        save -> "Save not confirmed. Reload to check."
                        else -> "Could not read the setting. Reload to check."
                    }
                }
            } finally {
                waiting = false
            }
        }
    }
    LaunchedEffect(handle, profileKey, account) { exchange(false, preview = true) }
    if (!open) {
        val window = saved
        val summary = when {
            reselect -> "Select a profile"
            window != null -> window.autoCompactWindow?.let { NumberFormat.getIntegerInstance().format(it) + " tokens" } ?: "Profile default"
            waiting -> "Reading profile…"
            else -> "Unavailable · open to retry"
        }
        OutlinedButton(onClick = { exchange(false) }, enabled = enabled && !waiting && !reselect) { Text("Summary window · $summary") }
        notice?.let { Text(it, color = Muted) }
        return
    }
    AlertDialog(
        onDismissRequest = { if (!waiting) { open = false; check = false } },
        title = { Text("Summary window") },
        text = {
            Column {
                Text(profile.label + (if (profile.label == profileKey) "" else " ($profileKey)") + " · new conversations only")
                OutlinedTextField(value = text, onValueChange = { text = it; problem = null },
                    label = { Text("Window in tokens") }, placeholder = { Text("Use profile default") },
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), singleLine = true,
                    enabled = enabled && !waiting && saved != null, modifier = Modifier.fillMaxWidth())
                if (saved != null && text.isNotEmpty()) TextButton(onClick = { text = ""; problem = null }, enabled = enabled && !waiting) { Text("Clear") }
                Text("100,000–1,000,000 tokens. Leave blank to use the profile default.", color = Muted)
                Text("Claude sets the actual threshold. It may be lower.", color = Muted)
                problem?.let { Text(it, color = Muted) }
            }
        },
        confirmButton = {
            if (!reselect) TextButton(enabled = enabled && !waiting, onClick = { exchange(saved != null) }) {
                Text(if (waiting) "Waiting…" else if (saved == null) "Reload" else "Save window")
            }
        },
        dismissButton = { TextButton(enabled = !waiting, onClick = { open = false; check = false }) { Text(if (reselect) "Back" else "Cancel") } },
    )
}
