package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject

// A saved switch pins its original destination across inventory schema changes.
@Serializable internal data class SwitchProfile(val key: ProfileKey, val provider: AgentProvider, val accountScope: String)

@Serializable internal data class ProviderSwitch(
    val id: String, val source: JsonObject, val epoch: String, val profile: SwitchProfile,
)

@Serializable internal data class ProviderSwitchReceipt(
    val id: String, val thread: String, val state: String, val phase: String, val request: JsonObject,
    val reason: String? = null, val target: JsonObject? = null,
)

@Composable internal fun ProviderSwitchDialog(
    choices: List<ProfileChoice>, dismiss: () -> Unit, choose: (ProfileChoice) -> Unit,
) {
    AlertDialog(
        onDismissRequest = dismiss,
        title = { Text("Switch provider") },
        text = {
            Column(Modifier.verticalScroll(rememberScrollState())) {
                Text("Keep this conversation and draft. Choose the next profile.")
                for (profile in choices) TextButton(onClick = { choose(profile) }) {
                    Text(profile.label + " · " + profile.key.encoded)
                }
            }
        },
        confirmButton = {}, dismissButton = { TextButton(onClick = dismiss) { Text("Cancel") } },
    )
}
