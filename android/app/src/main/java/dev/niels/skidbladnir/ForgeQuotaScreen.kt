package dev.niels.skidbladnir

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import android.view.KeyEvent
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.DateTimeFormatterBuilder
import java.time.format.FormatStyle
import kotlinx.coroutines.delay

private const val CLAUDE_USAGE_SETTINGS = "https://claude.ai/settings/usage"
private const val CODEX_USAGE_SETTINGS = "https://chatgpt.com/codex/settings/usage"

@Composable
internal fun ForgeQuotaDisclosure(
    quota: ForgeQuotaState?,
    machine: MachineState,
    profile: ProfileChoice,
    onOpen: () -> Unit,
) {
    val summary = quota?.summary
    val native = summary?.profile?.report
    val claude = summary?.claudeUsage
    val terminal = machine.terminalQuota(profile, if (summary == null) profile.accountScope else summary.profile.accountScope)?.first
    val subscription = listOfNotNull(
        (native?.fiveHour?.usedPercent ?: claude?.fiveHour?.usage?.usedPercent)?.let { "5h · ${remaining(it)}" },
        (native?.sevenDay?.usedPercent ?: claude?.sevenDay?.usage?.usedPercent)?.let { "7d · ${remaining(it)}" },
    )
    val estimates = listOfNotNull(
        terminal?.fiveHour?.let { "5h · ~${remaining(it.usedPercent)}" },
        terminal?.sevenDay?.let { "7d · ~${remaining(it.usedPercent)}" },
    )
    val amount = when {
        subscription.isNotEmpty() -> subscription.joinToString("   ·   ") +
            if (quota?.summaryFailed == true || summary?.profile?.readState == QuotaReadState.Unavailable) " · retained" else ""
        estimates.isNotEmpty() -> estimates.joinToString("   ·   ") + " · terminal estimate"
        summary != null || quota?.summaryFailed == true -> "Allowance unavailable"
        else -> "Checking allowance…"
    }
    Column {
        Text(amount, color = Muted, style = MaterialTheme.typography.bodyMedium)
        TextButton(onClick = onOpen) { Text("Usage and resets") }
    }
}

@Composable
internal fun ForgeQuotaScreen(
    quota: ForgeQuotaState,
    machine: MachineState,
    choice: ProfileChoice?,
    controller: SkidbladnirController,
) {
    val selected = quota.selectedGrant
    val profile = quota.detail?.profile
    val title = "${profile?.label ?: choice?.label ?: quota.target.profile.encoded} · ${machine.machine.label.text}"
    val identity = profile?.accountIdentity.orEmpty().joinToString(" · ")
    val back: () -> Unit = if (selected == null) controller::closeForgeQuota else controller::cancelForgeQuotaGrant
    if (quota.confirmation == null) ModalBackHandler(back)
    var now by remember { mutableStateOf(Instant.now()) }
    LaunchedEffect(Unit) {
        while (true) {
            delay(30_000)
            now = Instant.now()
        }
    }
    val context = LocalContext.current
    var linkError by remember { mutableStateOf(false) }
    val openLink: (String) -> Unit = { url ->
        linkError = try {
            context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url)))
            false
        } catch (_: ActivityNotFoundException) {
            true
        }
    }

    SheetForm {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            TextButton(onClick = back, enabled = quota.spending == null) {
                Text(if (selected == null) "Back to launch" else "Back to allowance")
            }
            TextButton(
                onClick = { controller.refreshForgeQuota(userEdit = true) },
                enabled = !quota.reading && quota.spending == null,
            ) { Text("Refresh") }
        }
        SheetTitle("Usage and resets")
        Text(title, style = MaterialTheme.typography.titleMedium)
        if (identity.isNotEmpty()) Text(identity)
        quota.outcome?.let {
            val message = when (it.kind) {
                QuotaFeedbackKind.Provider -> it.message
                QuotaFeedbackKind.NotSent -> "Nothing was sent. ${it.message}"
                QuotaFeedbackKind.Unknown -> "Outcome unknown. ${it.message}"
            }
            val target = it.confirmation
            val same = target.target == quota.target && profile != null && profile.accountScope == target.accountScope &&
                profile.report?.seat == target.seat
            val receipt = if (same) message else listOf(
                "Originally selected · ${target.targetName}", target.accountName, message,
            ).filter(String::isNotEmpty).joinToString("\n")
            Text(receipt, modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite })
        }
        if (quota.spending != null) Text("Using reset…", color = Muted)
        if (quota.reading) Text("Checking allowance…", color = Muted)
        if (quota.stale) Text("Retained reading · balances stale", color = Muted)
        quota.readError?.let { Text(it, color = Muted) }
        if (linkError) Text("No browser is available.", color = Muted)
        if (selected != null) {
            HorizontalDivider()
            Text(selected.displayTitle, style = MaterialTheme.typography.titleMedium)
            Text(selected.displayCoverage)
            Text(expiryText(selected.expiresAt), color = Muted)
            Button(onClick = controller::reviewForgeQuotaSpend,
                enabled = machine.canMutate && selected in quota.selectableGrants(now)) {
                Text("Use this reset")
            }
        } else {
            when (profile?.provider ?: choice?.provider) {
                AgentProvider.Codex -> {
                    val report = profile?.report
                    val windowsShown = report != null &&
                        (report.meters.isNotEmpty() || report.fiveHour != null || report.sevenDay != null)
                    if (windowsShown) {
                        Text(measurementText(report.reportedAt, now), color = Muted)
                        if (report.meters.isEmpty()) {
                            report.fiveHour?.let { Text(windowText("5h", it.usedPercent, it.resetsAt, now)) }
                            report.sevenDay?.let { Text(windowText("7d", it.usedPercent, it.resetsAt, now)) }
                        } else for (meter in report.meters) {
                            Text(meter.label.ifBlank { meter.id }, style = MaterialTheme.typography.titleSmall)
                            for (window in meter.windows) {
                                Text(windowText(durationText(window.durationMinutes), window.usedPercent, window.resetsAt, now))
                            }
                        }
                    } else if (!quota.reading) {
                        Text("Native allowance unavailable", color = Muted)
                        val expectedScope = if (profile == null) choice?.accountScope else profile.accountScope
                        choice?.let { machine.terminalQuota(it, expectedScope) }?.let { (terminal, sampledAt) ->
                            Text("Terminal estimate · ${measurementText(sampledAt, now)}", color = Muted)
                            terminal.fiveHour?.let { Text(windowText("5h", it.usedPercent, null, now, estimate = true)) }
                            terminal.sevenDay?.let { Text(windowText("7d", it.usedPercent, null, now, estimate = true)) }
                        }
                    }
                    if (!quota.reading || report != null) {
                        HorizontalDivider()
                        val count = report?.bankedCount
                        Text(when (count) {
                            null -> "Banked reset balance unknown"
                            1 -> "1 banked reset"
                            else -> "$count banked resets"
                        }, style = MaterialTheme.typography.titleMedium)
                        val grants = quota.selectableGrants(now)
                        for (grant in grants) {
                            TextButton(onClick = { controller.selectForgeQuotaGrant(grant) }, enabled = machine.canMutate) {
                                Text(grant.displayTitle)
                            }
                        }
                        if (count != null && count > grants.size && !quota.reading && !quota.stale && quota.spending == null) {
                            Text("Some banked grants are unavailable here.", color = Muted)
                            TextButton(onClick = { openLink(CODEX_USAGE_SETTINGS) }) { Text("Open Codex usage settings") }
                        }
                    }
                }
                AgentProvider.Claude -> {
                    Text("Match this profile’s account in the browser to manage its resets.", color = Muted)
                    TextButton(onClick = { openLink(CLAUDE_USAGE_SETTINGS) }) { Text("Open Claude usage settings") }
                    val claude = quota.detail?.claudeUsage
                    if (claude == null && !quota.reading) {
                        Text(if (profile?.readState == QuotaReadState.SignedOut) "No Claude sign-in reported"
                            else "Claude allowance unavailable", color = Muted)
                    }
                    for ((label, window) in listOf(
                        "5h" to claude?.fiveHour, "7d" to claude?.sevenDay, "Fable · 7d" to claude?.fableSevenDay,
                    )) {
                        if (window == null) continue
                        Text(windowText(label, window.usage?.usedPercent, window.reset?.resetsAt, now,
                            noDeadline = window.reset != null && window.reset.resetsAt == null))
                        window.usage?.let { Text(measurementText(it.fetchedAt, now), color = Muted) }
                        window.reset?.takeIf { it.fetchedAt != window.usage?.fetchedAt }?.let {
                            Text("Refill checked ${localTime(it.fetchedAt)}", color = Muted)
                        }
                    }
                    if (claude != null && profile?.readState == QuotaReadState.Unavailable) {
                        Text("Retained reading", color = Muted)
                    }
                }
                null -> if (!quota.reading) Text("Allowance unavailable", color = Muted)
            }
        }
    }
    quota.confirmation?.let { confirmation ->
        ConfirmForgeQuotaReset(
            confirmation, machine.canMutate && confirmation.grant in quota.selectableGrants(now),
            onCancel = controller::cancelForgeQuotaConfirmation,
            onConfirm = { controller.confirmForgeQuotaSpend(confirmation) },
        )
    }
}

@Composable
private fun ConfirmForgeQuotaReset(
    confirmation: QuotaConfirmation,
    enabled: Boolean,
    onCancel: () -> Unit,
    onConfirm: () -> Unit,
) {
    val cancelFocus = remember(confirmation) { FocusRequester() }
    var pressed by remember(confirmation) { mutableStateOf<Int?>(null) }
    AlertDialog(
        modifier = Modifier.onPreviewKeyEvent { event ->
            val key = event.nativeKeyEvent
            if (key.keyCode != KeyEvent.KEYCODE_ENTER && key.keyCode != KeyEvent.KEYCODE_NUMPAD_ENTER &&
                key.keyCode != KeyEvent.KEYCODE_DPAD_CENTER && key.keyCode != KeyEvent.KEYCODE_SPACE) {
                false
            } else when (key.action) {
                KeyEvent.ACTION_DOWN -> if (key.repeatCount > 0) true else {
                    pressed = key.keyCode
                    false
                }
                KeyEvent.ACTION_UP -> (pressed != key.keyCode).also { pressed = null }
                else -> true
            }
        },
        onDismissRequest = onCancel,
        title = { Text("Use this banked reset?") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(confirmation.targetName)
                if (confirmation.accountName.isNotEmpty()) Text(confirmation.accountName)
                Text(confirmation.grant.displayTitle)
                Text(confirmation.grant.displayCoverage)
                Text(expiryText(confirmation.grant.expiresAt))
                Text("This spends one grant and cannot be undone.")
            }
        },
        dismissButton = {
            TextButton(
                modifier = Modifier.focusRequester(cancelFocus).focusProperties { canFocus = true },
                onClick = onCancel,
            ) { Text("Cancel") }
        },
        confirmButton = {
            Button(onClick = onConfirm, enabled = enabled, shape = NidavellirShapes.Cleft) { Text("Confirm reset") }
        },
    )
    LaunchedEffect(cancelFocus) { cancelFocus.requestFocus() }
}

private fun remaining(used: Double) = "${100 - used.coerceIn(0.0, 100.0).toInt()}% remaining"

private fun durationText(minutes: Int): String = when {
    minutes % 1440 == 0 -> "${minutes / 1440}d"
    minutes % 60 == 0 -> "${minutes / 60}h"
    else -> "${minutes}m"
}

private fun windowText(
    label: String, used: Double?, resetsAt: Instant?, now: Instant, estimate: Boolean = false, noDeadline: Boolean = false,
): String {
    val amount = used?.let { (if (estimate) "~" else "") + remaining(it) } ?: "remaining unavailable"
    val reset = when {
        noDeadline -> "no scheduled refill"
        resetsAt == null -> "refill time unavailable"
        resetsAt <= now -> "refill time passed · ${localTime(resetsAt, precise = true)}"
        else -> "refills ${localTime(resetsAt, precise = true)}"
    }
    return "$label · $amount · $reset"
}

private fun expiryText(expiresAt: Instant?) =
    if (expiresAt == null) "Does not expire" else "Expires ${localTime(expiresAt, precise = true)}"

private fun measurementText(at: Instant, now: Instant): String {
    val age = Duration.between(at, now).toMinutes().coerceAtLeast(0)
    return "Measured ${localTime(at)} · ${if (age == 0L) "less than 1m old" else "${age}m old"}"
}

private fun localTime(at: Instant, precise: Boolean = false): String {
    val formatter = if (precise) {
        DateTimeFormatterBuilder().appendLocalized(FormatStyle.MEDIUM, FormatStyle.MEDIUM)
            .appendLiteral(' ').appendOffset("+HH:MM", "+00:00").toFormatter()
    } else DateTimeFormatter.ofLocalizedDateTime(FormatStyle.MEDIUM, FormatStyle.SHORT)
    return formatter.withZone(ZoneId.systemDefault()).format(at)
}
