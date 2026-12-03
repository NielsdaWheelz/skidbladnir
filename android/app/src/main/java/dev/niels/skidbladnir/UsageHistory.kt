package dev.niels.skidbladnir

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.unit.dp
import java.text.NumberFormat
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import java.util.concurrent.TimeUnit
import kotlinx.serialization.Serializable

internal data class UsageHistoryFilter(val days: Int = 30, val provider: String = "", val account: String = "")

@Serializable
internal data class UsageHistoryAccount(val id: String, val provider: String, val label: String)

@Serializable
internal data class UsageHistoryTotals(
    val input: Long, val output: Long, val cacheRead: Long, val cacheWrite: Long, val reasoning: Long,
    val tokens: Long, val sessions: Long, val records: Long, val unpriced: Long, val costUsd: Double?,
    val premiumUsd: Double = 0.0, val reported: Long = 0,
)

@Serializable
internal data class UsageHistoryRow(val label: String, val provider: String = "", val totals: UsageHistoryTotals)

@Serializable
internal data class UsageHistoryReport(
    val days: Int, val from: String, val until: String, val timeZone: String,
    val retainedFrom: String? = null,
    val accounts: List<UsageHistoryAccount>, val incomplete: List<String>, val totals: UsageHistoryTotals,
    val models: List<UsageHistoryRow>, val periods: List<UsageHistoryRow>,
)

private val usageHistoryHttp = GatewayClient.http.newBuilder().readTimeout(2, TimeUnit.MINUTES).build()

internal suspend fun GatewayClient.usageHistory(
    credential: MachineCredential, filter: UsageHistoryFilter,
): GatewayResult<UsageHistoryReport> {
    val zone = ZoneId.systemDefault().id
    val parameters = buildMap {
        put("days", filter.days.toString())
        put("timeZone", zone)
        if (filter.provider.isNotEmpty()) put("provider", filter.provider)
        if (filter.account.isNotEmpty()) put("account", filter.account)
    }
    return call(credential, "GET", listOf("v1", "usage-history"), null, 200, { body ->
        productJson.decodeFromString<UsageHistoryReport>(body).also { report ->
            require(report.days == filter.days && report.timeZone == zone)
            require(runCatching {
                report.retainedFrom?.let(Instant::parse)
                Instant.parse(report.until) > Instant.parse(report.from)
            }.getOrDefault(false))
        }
    }, query = parameters, client = usageHistoryHttp, callTimeoutMillis = 120_000L, maximumResponseBytes = REVIEW_RESPONSE_BYTES)
}

private val Long.count: String get() = NumberFormat.getIntegerInstance().format(this)

private fun Long.quantity(unit: String): String = "$count $unit" + if (this == 1L) "" else "s"

private fun usd(cost: Double): String {
    if (cost > 0 && cost < 0.000001) return "<$0.000001"
    val usd = NumberFormat.getCurrencyInstance(Locale.US).apply { maximumFractionDigits = if (cost < 1) 6 else 2 }
    return usd.format(cost)
}

private fun UsageHistoryTotals.costLabel(): String {
    val amount = costUsd ?: return "Cost unavailable"
    val source = when (reported) {
        0L -> "estimated"
        records - unpriced -> "reported"
        else -> "reported + estimated"
    }
    return usd(amount) + if (unpriced > 0) " priced subtotal · $source" else " $source"
}

@Composable
private fun HistoryMenu(name: String, label: String, choices: List<Pair<String, String>>, choose: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    Box {
        OutlinedButton(
            onClick = { open = true },
            modifier = Modifier.semantics {
                contentDescription = "$name, $label"
                stateDescription = if (open) "Expanded" else "Collapsed"
            },
        ) { Text(label) }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            for ((value, title) in choices) DropdownMenuItem(
                text = { Text(title) }, onClick = { open = false; choose(value) },
            )
        }
    }
}

@Composable
internal fun UsageHistoryScreen(machine: PairedMachine?, controller: SkidbladnirController) {
    var filter by remember(machine) { mutableStateOf(UsageHistoryFilter()) }
    var generation by remember(machine) { mutableIntStateOf(0) }
    var tokens by remember { mutableStateOf(false) }
    var accounts by remember(machine) { mutableStateOf(emptyList<UsageHistoryAccount>()) }
    var result by remember(machine, filter, generation) { mutableStateOf<GatewayResult<UsageHistoryReport>?>(null) }
    LaunchedEffect(machine, filter, generation) {
        result = machine?.let { controller.readUsageHistory(it.handle, filter) } ?: GatewayResult.Failure(GatewayFailure.Transport)
        (result as? GatewayResult.Success)?.value?.let { accounts = it.accounts }
    }

    ModalBackHandler(controller::closeUsageHistory)
    SheetForm {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            TextButton(onClick = controller::closeUsageHistory) { Text("Back to launch") }
            TextButton(onClick = { generation++ }, enabled = result != null) { Text("Refresh") }
        }
        SheetTitle("Usage history")
        machine?.let { Text(it.label.text, color = Muted) }
        SessionChoiceField("Date range", listOf(1, 7, 30, 90).map {
            SessionFormChoice(it, if (it == 1) "24h" else "${it}d")
        }, filter.days) { filter = filter.copy(days = it) }

        val providers = accounts.map { it.provider }.distinct().sorted()
        val accountChoices = accounts.filter { filter.provider.isEmpty() || it.provider == filter.provider }.map { account ->
            val title = "${account.label} · ${account.provider}"
            account.id to if (accounts.count { it.label == account.label && it.provider == account.provider } > 1)
                "$title · ${account.id}" else title
        }
        if (providers.isNotEmpty()) {
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                HistoryMenu("Filter by provider", filter.provider.ifEmpty { "All providers" },
                    listOf("" to "All providers") + providers.map { it to it }) {
                    filter = filter.copy(provider = it, account = "")
                }
                HistoryMenu("Filter by account", accountChoices.firstOrNull { it.first == filter.account }?.second ?: "All accounts",
                    listOf("" to "All accounts") + accountChoices) { filter = filter.copy(account = it) }
            }
        }
        when (val read = result) {
            null -> Text("Reading local usage…", color = Muted)
            is GatewayResult.Failure -> Text("Usage history unavailable. Refresh to try again.", color = Muted)
            is GatewayResult.Success -> {
                val report = read.value
                val totals = report.totals
                val date = DateTimeFormatter.ofPattern(if (filter.days == 1) "MMM d, HH:mm" else "MMM d, yyyy")
                    .withZone(ZoneId.of(report.timeZone))
                val end = Instant.parse(report.until)
                Text("${date.format(Instant.parse(report.from))} – ${date.format(if (filter.days == 1) end else end.minusNanos(1))} · ${report.timeZone}", color = Muted)
                report.retainedFrom?.let {
                    val since = DateTimeFormatter.ofPattern("MMM d, yyyy HH:mm z").withZone(ZoneId.of(report.timeZone))
                    Text("Retained from ${since.format(Instant.parse(it))}", color = Muted)
                }
                if (report.incomplete.isNotEmpty()) {
                    val sources = report.incomplete.map { id -> accounts.find { it.id == id }?.label ?: id }
                    Text("Incomplete history · ${sources.joinToString()}", color = Muted)
                }
                if (totals.records == 0L) {
                    Text("No usage recorded for this selection.")
                } else {
                    SessionChoiceField("Show", listOf(SessionFormChoice(false, "Cost"), SessionFormChoice(true, "Tokens")), tokens) { tokens = it }
                    Text(if (tokens) "${totals.tokens.count} processed tokens" else totals.costLabel(), style = MaterialTheme.typography.headlineSmall)
                    Text(if (tokens) totals.costLabel() else "API-equivalent USD · ${totals.tokens.count} processed tokens", color = Muted)
                    if (totals.premiumUsd > 0) Text("Includes ${usd(totals.premiumUsd)} fast-tier premium", color = Muted)
                    if (totals.unpriced > 0) Text("No known rate for ${totals.unpriced.count} of ${totals.records.quantity("record")}.", color = Muted)
                    Text("${totals.sessions.quantity("session")} · ${totals.records.quantity("usage record")}", color = Muted)
                    HorizontalDivider()
                    Text("Token breakdown", style = MaterialTheme.typography.titleMedium)
                    Text("Uncached input  ${totals.input.count}\nCache read  ${totals.cacheRead.count}\nCache write  ${totals.cacheWrite.count}\nOutput  ${totals.output.count}  (includes ${totals.reasoning.count} reasoning)")
                    for ((title, rows) in listOf("By model" to report.models, (if (filter.days == 1) "By hour" else "By day") to report.periods)) {
                        if (rows.isEmpty()) continue
                        HorizontalDivider()
                        Text(title, style = MaterialTheme.typography.titleMedium)
                        for (row in rows) {
                            Column {
                                Text(listOf(row.provider, row.label).filter(String::isNotEmpty).joinToString(" · "))
                                val count = row.totals.tokens.quantity("token")
                                val cost = row.totals.costLabel()
                                Text(when {
                                    row.totals.records == 0L -> "No retained records"
                                    tokens -> "$count · $cost"
                                    else -> "$cost · $count"
                                }, color = Muted)
                            }
                        }
                    }
                }
            }
        }
    }
}
