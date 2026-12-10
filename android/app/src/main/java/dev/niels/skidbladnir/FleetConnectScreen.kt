package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

internal enum class FleetConnectMode { Install, Reconnect }
internal enum class FleetConnectPhase { Ready, Scanning, Connecting, Failed, ResetRequired }

@Composable
internal fun FleetConnectScreen(
    state: SkidbladnirUiState.FleetConnect,
    tailscaleInstalled: Boolean,
    draftRecovery: DraftRecovery,
    profileIdentity: (MachineHandle, String, String) -> AgentIdentity,
    onConnect: () -> Unit,
    onTailscale: () -> Unit,
) {
    val resetRequired = state.phase == FleetConnectPhase.ResetRequired
    val pending = state.phase == FleetConnectPhase.Scanning || state.phase == FleetConnectPhase.Connecting
    val title = if (resetRequired) "Fleet reset required" else when (state.mode) {
        FleetConnectMode.Install -> "Connect your fleet"
        FleetConnectMode.Reconnect -> "Reconnect fleet"
    }
    val body = if (resetRequired) {
        "Saved pairing details are unreadable. Reset the app’s data, then connect again."
    } else when (state.mode) {
        FleetConnectMode.Install ->
            "Sign in to Tailscale, then scan a fresh fleet invite from a connected computer."
        FleetConnectMode.Reconnect ->
            "Scan a fresh invite from a computer in the same fleet to reconnect this phone."
    }
    val primaryAction = if (resetRequired) null else when (state.mode) {
        FleetConnectMode.Install -> "Connect"
        FleetConnectMode.Reconnect -> "Reconnect fleet"
    }
    val progress = when (state.phase) {
        FleetConnectPhase.Scanning -> "Scanning a fresh fleet invite…"
        FleetConnectPhase.Connecting -> "Connecting to your fleet…"
        FleetConnectPhase.Ready, FleetConnectPhase.Failed, FleetConnectPhase.ResetRequired -> null
    }
    Column(
        modifier = Modifier
            .fillMaxSize()
            .systemBarsPadding()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 24.dp, vertical = 32.dp),
        verticalArrangement = Arrangement.Center,
    ) {
        Text(
            text = "SKÍÐBLAÐNIR",
            style = MaterialTheme.typography.headlineLarge,
            fontWeight = FontWeight.SemiBold,
        )
        Text(
            text = title,
            style = MaterialTheme.typography.titleLarge,
            fontWeight = FontWeight.Medium,
            modifier = Modifier.padding(top = 32.dp),
        )
        Text(
            text = body,
            color = Muted,
            modifier = Modifier.padding(top = 8.dp),
        )
        DraftRecoveryEntry(draftRecovery, profileIdentity)
        if (progress != null) {
            CircularProgressIndicator(
                modifier = Modifier.padding(top = 24.dp),
                strokeWidth = 2.dp,
            )
            Text(progress, modifier = Modifier.padding(top = 12.dp))
        }
        if (state.phase == FleetConnectPhase.Failed) {
            Spacer(Modifier.height(16.dp))
            NoticePanel(tone = NoticeTone.Failure, body = "Couldn’t connect this phone. Scan a fresh fleet invite to retry.")
        }
        Spacer(Modifier.height(20.dp))
        primaryAction?.let { action ->
            Button(
                onClick = onConnect,
                enabled = state.phase == FleetConnectPhase.Ready || state.phase == FleetConnectPhase.Failed,
                modifier = Modifier.fillMaxWidth(),
            ) { Text(action) }
        }
        if (!resetRequired) {
            OutlinedButton(
                onClick = onTailscale,
                enabled = !pending,
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 8.dp),
            ) { Text(if (tailscaleInstalled) "Open Tailscale" else "Install Tailscale") }
            Text(
                text = "Skíðblaðnir opens Tailscale but cannot sign in or control the VPN for you.",
                color = Muted,
                style = MaterialTheme.typography.labelMedium,
                modifier = Modifier.padding(top = 12.dp),
            )
        }
    }
}
