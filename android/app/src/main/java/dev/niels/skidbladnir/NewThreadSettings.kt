package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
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

@Serializable internal data class ThreadPreference(val selection: ThreadSelection? = null, val permission: String = "")
@Serializable internal data class NewThreadDefaults(
    val effective: ThreadPreference, val environment: ThreadPreference, val project: ThreadPreference,
    val defaultsRevision: String = "", val source: String = "", val modelEfforts: Map<String, String> = emptyMap(),
    val unavailable: String = "",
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
    LaunchedEffect(handle, cwd, explicitProfile, profiles, revision) {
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
        val model = (form.options?.model ?: active.model).ifEmpty { "Provider model" }
        val effort = (form.options?.effort ?: active.effort).ifEmpty { "provider effort" }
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
    if (form.parent != null) Text("Supervised · parent branch", color = Muted)
    else if (effective.permission.isNotBlank()) Text("${effective.permission} preference · subject to native policy", color = Muted)
    TextButton(onClick = { expanded = !expanded }, enabled = enabled) { Text(if (expanded) "Close new-thread options" else "New-thread options") }
    if (!expanded) return
    var scope by remember(handle, cwd) { mutableStateOf("This launch") }
    val scopes = listOf("This launch") + (if (cwd.isNotEmpty()) listOf("This project") else emptyList()) + "This machine"
    SessionChoiceField("Apply to", scopes.map { SessionFormChoice(it, it, enabled) }, scope) { scope = it }
    val preference = when (scope) {
        "This project" -> report.project
        "This machine" -> report.environment
        else -> effective.copy(selection = active?.copy(model = form.options?.model ?: active.model, effort = form.options?.effort ?: active.effort))
    }
    key(scope, preference, handle, cwd) {
        PreferenceEditor(scope, preference, profiles, handle, controller, enabled, active, report.modelEfforts) { selection, permission ->
            if (scope == "This launch") {
                controller.setNewThreadSelection(selection)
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
    controller: SkidbladnirController, enabled: Boolean, active: ThreadSelection?, modelEfforts: Map<String, String>,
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
        var models by remember(choice.profile, choice.account) { mutableStateOf<List<String>>(emptyList()) }
        var catalogueProblem by remember(choice.profile, choice.account) { mutableStateOf<String?>(null) }
        LaunchedEffect(handle, choice.profile, choice.account) {
            try {
                models = controller.reviewGateway.models(handle, choice.profile, choice.account)
            } catch (failure: CancellationException) {
                throw failure
            } catch (failure: Exception) {
                catalogueProblem = failure.message ?: "Model catalogue unavailable."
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
        catalogueProblem?.let { Text(it, color = Muted) }
        OutlinedTextField(value = choice.effort, onValueChange = { selection = choice.copy(effort = it) },
            modifier = Modifier.fillMaxWidth(), label = { Text("Reasoning effort") }, placeholder = { Text("Provider default") },
            singleLine = true, enabled = editable)
    }
    if (scope != "This launch") {
        val permissions = listOf("", "Supervised", "Auto-accept edits", "Auto", "Full access")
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
