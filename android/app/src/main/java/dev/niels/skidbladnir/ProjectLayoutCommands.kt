package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString

@Serializable
internal data class ProjectLayoutCommand(val kind: String, val command: String, val sha256: String, val approved: Boolean)

@Serializable
internal data class ProjectLayoutSelection(
    val project: String, val kind: String, val command: String? = null, val sha256: String? = null,
)

@Serializable
internal data class StaleLayoutGrant(val project: String, val kind: String, val sha256: String)

@Serializable
internal data class ProjectLayoutSettings(
    val project: String, val commands: List<ProjectLayoutCommand>, val staleGrants: List<StaleLayoutGrant> = emptyList(),
    val problem: String? = null,
)

internal suspend fun requestLayoutSettings(
    credential: MachineCredential, cwd: String, selection: ProjectLayoutSelection?, revoke: Boolean,
): ProjectLayoutSettings? {
    val route = listOf("v1", "worktree-layout")
    if (selection != null) {
        val changed = GatewayClient.call(credential, "PUT", route + if (revoke) "revoke" else "approve",
            productJson.encodeToString(selection), 200, { productJson.decodeFromString<ProjectLayoutSettings>(it) })
        if (changed !is GatewayResult.Success) return null
    }
    val result = GatewayClient.call(credential, "GET", route, null, 200,
        { productJson.decodeFromString<ProjectLayoutSettings>(it) }, query = mapOf("cwd" to cwd))
    val kinds = setOf("create", "remove")
    return (result as? GatewayResult.Success)?.value?.takeIf { view ->
        view.project.startsWith('/') && !view.project.hasDisplayUnsafeCodePoint() &&
            view.commands.distinctBy { it.kind }.size == view.commands.size &&
            view.commands.all { it.kind in kinds && it.sha256 == sha256(it.command.encodeToByteArray()) } &&
            view.staleGrants.all { it.kind in kinds && it.project.startsWith('/') &&
                !it.project.hasDisplayUnsafeCodePoint() && it.sha256.matches(Regex("[0-9a-f]{64}")) }
    }
}

@Composable
internal fun ProjectLayoutCommands(request: ForgeConversationRequest, enabled: Boolean, controller: SkidbladnirController) {
    key(request) {
        val cwd = request.cwd ?: return@key
        val scope = rememberCoroutineScope()
        var open by remember { mutableStateOf(false) }
        var busy by remember { mutableStateOf(false) }
        var settings by remember { mutableStateOf<ProjectLayoutSettings?>(null) }
        var notice by remember { mutableStateOf("") }
        fun load(selection: ProjectLayoutSelection? = null, revoke: Boolean = false) {
            if (busy || !enabled) return
            open = true
            busy = true
            notice = ""
            scope.launch {
                try {
                    settings = controller.worktreeLayout(request, selection, revoke)
                    if (settings == null) notice = if (selection == null) "Could not read project commands." else
                        "Change unconfirmed. Read the current project commands again."
                } finally {
                    busy = false
                }
            }
        }
        TextButton(enabled = enabled && !busy, onClick = { load() }) { Text("Review project layout commands") }
        if (open) AlertDialog(
            onDismissRequest = { open = false },
            title = { Text("Project layout commands") },
            text = {
                Column(Modifier.verticalScroll(rememberScrollState())) {
                    Text(settings?.project ?: cwd)
                    if (busy) Text("Checking…")
                    if (notice.isNotBlank()) {
                        Text(notice)
                        TextButton(enabled = !busy, onClick = { load() }) { Text("Read again") }
                    }
                    val entries = settings?.commands
                    if (settings?.problem != null) Text("The project layout configuration is invalid.")
                    else if (entries?.isEmpty() == true) Text("This project declares no layout commands.")
                    settings?.staleGrants.orEmpty().forEach { grant ->
                        Text("Previous ${grant.kind} approval for ${grant.project}")
                        SelectionContainer { Text(grant.sha256) }
                        TextButton(enabled = enabled && !busy, onClick = {
                            load(ProjectLayoutSelection(grant.project, grant.kind, sha256 = grant.sha256), revoke = true)
                        }) { Text("Revoke previous approval") }
                    }
                    entries.orEmpty().forEach { entry ->
                        Text(if (entry.kind == "create") "Create worktree" else "Remove worktree")
                        SelectionContainer { Text(buildString {
                            entry.command.codePoints().forEach { cp ->
                                val c = String(Character.toChars(cp))
                                if (cp != 10 && cp != 9 && c.hasDisplayUnsafeCodePoint()) append("\\u{%x}".format(cp))
                                else append(c)
                            }
                        }) }
                        TextButton(enabled = enabled && !busy, onClick = {
                            settings?.let { load(ProjectLayoutSelection(it.project, entry.kind, command = entry.command), entry.approved) }
                        }) {
                            Text(if (entry.approved) "Revoke approval" else "Approve exact command")
                        }
                    }
                }
            },
            confirmButton = { TextButton(onClick = { open = false }) { Text("Done") } },
        )
    }
}
