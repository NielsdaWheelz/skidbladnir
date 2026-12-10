package dev.niels.skidbladnir

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.FilterChip
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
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

internal data class UsageHistoryFilter(val days: Int = 30, val provider: String = "", val account: String = "", val at: String = "")

@Serializable
internal data class UsageHistoryAccount(val id: String, val provider: String, val label: String) {
    val identity get() = AgentIdentity.configured(providerNamed(provider), label)
}

@Serializable
internal data class UsageHistoryTotals(
    val input: Long, val output: Long, val cacheRead: Long, val cacheWrite: Long, val reasoning: Long,
    val tokens: Long, val sessions: Long, val records: Long, val unpriced: Long, val costUsd: Double?,
    val premiumUsd: Double = 0.0, val reported: Long = 0,
)

@Serializable
internal data class UsageHistoryRow(val label: String, val provider: String = "", val totals: UsageHistoryTotals)

@Serializable
internal data class UsagePrice(
    val inputCostPerMillionTokens: Double, val outputCostPerMillionTokens: Double,
    val cacheReadCostPerMillionTokens: Double? = null, val cacheWriteCostPerMillionTokens: Double? = null,
)
private val usagePriceJson = kotlinx.serialization.json.Json(productJson) { explicitNulls = true }

@Serializable
internal data class UsagePriceChange(val model: String, val price: UsagePrice?) {
    fun body() = usagePriceJson.encodeToString(serializer(), this)
}

@Serializable
internal data class UsageHistoryReport(
    val days: Int, val from: String, val until: String, val timeZone: String,
    val retainedFrom: String? = null,
    val accounts: List<UsageHistoryAccount>, val incomplete: List<String>, val totals: UsageHistoryTotals,
    val models: List<UsageHistoryRow>, val periods: List<UsageHistoryRow>,
    val priceOverrides: Map<String, UsagePrice> = emptyMap(),
)

private val usageHistoryHttp = GatewayClient.http.newBuilder().readTimeout(2, TimeUnit.MINUTES).build()

internal suspend fun GatewayClient.usageHistory(
    credential: MachineCredential, filter: UsageHistoryFilter,
): GatewayResult<UsageHistoryReport> {
    val zone = ZoneId.systemDefault().id
    val parameters = buildMap {
        put("days", filter.days.toString())
        put("timeZone", zone)
        if (filter.at.isNotEmpty()) put("at", filter.at)
        if (filter.provider.isNotEmpty()) put("provider", filter.provider)
        if (filter.account.isNotEmpty()) put("account", filter.account)
    }
    suspend fun read(query: Map<String, String>) = call(credential, "GET", listOf("v1", "usage-history"), null, 200, { body ->
        productJson.decodeFromString<UsageHistoryReport>(body).also { report ->
            require(report.days == filter.days && report.timeZone == zone)
            require(runCatching {
                report.retainedFrom?.let(Instant::parse)
                Instant.parse(report.until) > Instant.parse(report.from)
            }.getOrDefault(false))
        }
    }, query = query, client = usageHistoryHttp, callTimeoutMillis = 120_000L, maximumResponseBytes = REVIEW_RESPONSE_BYTES)
    val result = read(parameters)
    val error = (result as? GatewayResult.Failure)?.failure as? GatewayFailure.Api
    return if ("at" in parameters && error?.code == ApiErrorCode.InvalidRequest) read(parameters - "at") else result
}

private val Long.count: String get() = NumberFormat.getIntegerInstance().format(this)

private fun Long.quantity(unit: String): String = "$count $unit" + if (this == 1L) "" else "s"

private fun usd(cost: Double): String {
    if (cost > 0 && cost < 0.01) return "<$0.01"
    return NumberFormat.getCurrencyInstance(Locale.US).apply {
        roundingMode = java.math.RoundingMode.HALF_UP
    }.format(java.math.BigDecimal.valueOf(cost))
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
private fun <T> HistoryMenu(name: String, label: String, choices: List<Pair<T, String>>, choose: (T) -> Unit) {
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

private fun Collection<UsageHistoryTotals>.combined(): UsageHistoryTotals {
    val costs = mapNotNull { it.costUsd }
    return UsageHistoryTotals(
        sumOf { it.input }, sumOf { it.output }, sumOf { it.cacheRead }, sumOf { it.cacheWrite }, sumOf { it.reasoning },
        sumOf { it.tokens }, sumOf { it.sessions }, sumOf { it.records }, sumOf { it.unpriced },
        costs.takeIf { it.isNotEmpty() }?.sum(), sumOf { it.premiumUsd }, sumOf { it.reported },
    )
}

private fun List<UsageHistoryRow>.combinedRows(): List<UsageHistoryRow> =
    groupBy { it.provider to it.label }.map { (key, rows) -> UsageHistoryRow(key.second, key.first, rows.map { it.totals }.combined()) }

@Composable
internal fun UsageHistoryScreen(machines: List<PairedMachine>, controller: SkidbladnirController, saving: MutableState<Boolean>) {
    var selected by remember { mutableStateOf<Set<MachineHandle>?>(null) }
    val included = machines.filter { selected?.contains(it.handle) != false }
    var days by remember { mutableIntStateOf(30) }
    var provider by remember { mutableStateOf("") }
    var account by remember(included, provider) { mutableStateOf<Pair<MachineHandle, String>?>(null) }
    var generation by remember { mutableIntStateOf(0) }
    var tokens by remember { mutableStateOf(false) }
    var editing by remember { mutableStateOf<List<PairedMachine>?>(null) }
    val targets = included.filter { account == null || it.handle == account?.first }
    var catalog by remember(machines) { mutableStateOf(emptyMap<MachineHandle, List<UsageHistoryAccount>>()) }
    var reads by remember(targets, days, provider, account, generation) {
        mutableStateOf(emptyMap<PairedMachine, GatewayResult<UsageHistoryReport>>())
    }
    LaunchedEffect(targets, days, provider, account, generation) {
        val filter = UsageHistoryFilter(days, provider, account?.second.orEmpty(), Instant.now().toString())
        for (m in targets) launch {
            val result = controller.readUsageHistory(m.handle, filter)
            reads = reads + (m to result)
            if (result is GatewayResult.Success) catalog = catalog + (m.handle to result.value.accounts)
        }
    }
    val reports = targets.mapNotNull { m -> (reads[m] as? GatewayResult.Success)?.value?.let { m to it } }.toMap()
    val labels = machines.associate { m ->
        m.handle to if (machines.count { it.label == m.label } > 1) "${m.label.text} · ${m.handle.encoded}" else m.label.text
    }
    fun back() {
        if (saving.value) return
        if (editing != null) editing = null else controller.closeUsageHistory()
    }
    ModalBackHandler(::back)
    SheetForm {
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            TextButton(onClick = ::back, enabled = !saving.value) { Text(if (editing != null) "Back to usage" else "Back to launch") }
            if (editing == null) TextButton(onClick = { generation++ }, enabled = targets.isNotEmpty()) { Text("Refresh") }
        }
        editing?.let { bound ->
            UsagePriceEditor(bound, labels, reports, controller, saving, onChanged = { generation++ })
            return@SheetForm
        }
        SheetTitle("Usage history")
        Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Machines")
            TextButton(onClick = { selected = null }) { Text("All") }
            TextButton(onClick = { selected = emptySet() }) { Text("None") }
            for (machine in machines) {
                val active = machine in included
                FilterChip(selected = active, onClick = {
                    val current = included.map { it.handle }.toSet()
                    selected = if (active) current - machine.handle else current + machine.handle
                }, label = { Text(labels.getValue(machine.handle)) })
            }
        }
        if (included.isEmpty()) { Text("Select a machine to view its usage."); return@SheetForm }
        TextButton(onClick = { editing = included }) { Text("Custom prices") }
        SessionChoiceField("Date range", listOf(1, 7, 30, 90).map {
            SessionFormChoice(it, if (it == 1) "24h" else "${it}d")
        }, days) { days = it }
        val accounts = included.flatMap { m -> catalog[m.handle].orEmpty().map { m to it } }
        val providers = accounts.map { it.second.provider }.distinct().sorted()
        if (providers.isNotEmpty()) {
            val choices = accounts.filter { provider.isEmpty() || it.second.provider == provider }.map { (m, a) ->
                (m.handle to a.id) to listOfNotNull(if (machines.size > 1) labels[m.handle] else null, a.identity.mark()).joinToString(" · ")
            }
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                HistoryMenu("Filter by provider", if (provider.isEmpty()) "All providers" else AgentIdentity.provider(provider).mark(),
                    listOf("" to "All providers") + providers.map { it to AgentIdentity.provider(it).mark() }) { provider = it }
                HistoryMenu("Filter by account", choices.find { it.first == account }?.second ?: "All accounts",
                    listOf(null to "All accounts") + choices) { account = it }
            }
        }
        if (reads.size < targets.size) Text("Reading local usage…", color = Muted)
        for ((machine, result) in reads) {
            if (result is GatewayResult.Failure) Text("${labels[machine.handle]} · usage unavailable", color = Muted)
        }
        val report = reports.values.firstOrNull()
        if (report != null) {
            val buckets = report.periods.map { it.label }
            val matching = reports.filterValues { candidate ->
                candidate.from == report.from && candidate.until == report.until && candidate.timeZone == report.timeZone &&
                    candidate.periods.map { it.label } == buckets
            }
            val totals = matching.values.map { it.totals }.combined()
            val models = matching.values.flatMap { it.models }.combinedRows().sortedByDescending { it.totals.tokens }
            val periods = report.periods.mapIndexed { index, period ->
                period.copy(totals = matching.values.map { it.periods[index].totals }.combined())
            }
            if (matching.size != targets.size) Text("Partial usage · ${matching.size} of ${targets.size} machines")
            val zone = ZoneId.of(report.timeZone)
            val date = DateTimeFormatter.ofPattern(if (days == 1) "MMM d, HH:mm" else "MMM d, yyyy").withZone(zone)
            val end = Instant.parse(report.until)
            val last = if (days == 1) end else end.minusNanos(1)
            val zoneLabel = DateTimeFormatter.ofPattern("z").withZone(zone).format(last)
            val partial = matching.values.any { it.retainedFrom != null }
            val range = if (partial) "Requested range · partial" else "Requested range"
            Text("$range · ${date.format(Instant.parse(report.from))} – ${date.format(last)} $zoneLabel")
            for ((machine, r) in reports) {
                if (machine !in matching) { Text("${labels[machine.handle]} · usage unavailable for this reporting window"); continue }
                val prefix = if (machines.size > 1) "${labels[machine.handle]} · " else ""
                r.retainedFrom?.let {
                    val start = Instant.parse(it)
                    val since = DateTimeFormatter.ofPattern("MMM d, yyyy HH:mm z").withZone(zone)
                    Text(prefix + if (start >= end) "No history retained in this range" else "Retained from ${since.format(start)}", color = Muted)
                }
                if (r.incomplete.isNotEmpty()) {
                    val missing = r.accounts.filter { it.id in r.incomplete }.map { it.identity.mark() }
                    Text("${prefix}Incomplete history · ${missing.joinToString()}", color = Muted)
                }
            }
            if (totals.records == 0L) {
                val incomplete = partial || matching.size < targets.size || matching.values.any { it.incomplete.isNotEmpty() }
                Text(if (incomplete) "No records in the available history." else "No usage recorded for this selection.")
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
                for ((title, rows) in listOf("By model" to models, (if (days == 1) "By hour" else "By day") to periods)) {
                    if (rows.isEmpty()) continue
                    HorizontalDivider()
                    Text(title, style = MaterialTheme.typography.titleMedium)
                    for (row in rows) {
                        Column {
                            // A period row carries no provider: its label is a date.
                            Text(if (row.provider.isEmpty()) row.label else AgentIdentity.model(row.provider, row.label).mark())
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

private val usageDecimal = Regex("""(?:[0-9]+(?:[.][0-9]*)?|[.][0-9]+)(?:[eE][+-]?[0-9]+)?""")

private fun usageRate(text: String): Double? = text.trim().replace(',', '.').let {
    if (usageDecimal.matches(it)) it.toDoubleOrNull()?.takeIf(Double::isFinite) else null
}

private data class UsagePriceEdits(val input: String?, val output: String?, val read: String?, val write: String?) {
    fun changes(model: String, machines: List<PairedMachine>, prices: Map<PairedMachine, UsagePrice?>): Map<PairedMachine, UsagePriceChange?> {
        val fields = listOf(input, output, read, write)
        if (model.isEmpty() || fields.all { it == null } || input?.isBlank() == true || output?.isBlank() == true ||
            fields.filterNotNull().any { it.isNotBlank() && usageRate(it) == null }) return emptyMap()

        val changes = mutableMapOf<PairedMachine, UsagePriceChange?>()
        for (machine in machines) {
            if (machine !in prices && fields.any { it == null }) {
                // This machine needs a baseline before it can receive its first write.
                changes[machine] = null
                continue
            }
            val prior = prices[machine]
            val rate = price(prior) ?: return emptyMap()
            if (rate != prior) changes[machine] = UsagePriceChange(model, rate)
        }
        return changes
    }

    fun price(prior: UsagePrice?): UsagePrice? {
        fun field(edit: String?, old: Double?) = if (edit == null) old else usageRate(edit)
        return UsagePrice(
            field(input, prior?.inputCostPerMillionTokens) ?: return null,
            field(output, prior?.outputCostPerMillionTokens) ?: return null,
            field(read, prior?.cacheReadCostPerMillionTokens), field(write, prior?.cacheWriteCostPerMillionTokens),
        )
    }
}

private data class UsagePriceOutcome(val label: String, val retry: Boolean = false)

private fun priceOutcome(result: GatewayResult<UsagePriceChange>): UsagePriceOutcome {
    if (result is GatewayResult.Success) return UsagePriceOutcome("Applied")
    val error = (result as GatewayResult.Failure).failure as? GatewayFailure.Api
    if (error != null && error.dispatch != MutationDispatch.Unknown) {
        if (error.httpStatus == null && error.dispatch == MutationDispatch.NotSent) {
            return UsagePriceOutcome("Not sent · ${error.message}", retry = true)
        }
        val status = error.httpStatus ?: 0
        if (status in 400..499 || error.dispatch == MutationDispatch.NotSent) {
            return UsagePriceOutcome("Rejected · ${error.message}", status == 408 || status == 429 || status >= 500)
        }
    }
    return UsagePriceOutcome("Unconfirmed", retry = true)
}

@Composable
private fun UsagePriceEditor(
    machines: List<PairedMachine>, labels: Map<MachineHandle, String>, reports: Map<PairedMachine, UsageHistoryReport>,
    controller: SkidbladnirController, saving: MutableState<Boolean>, onChanged: () -> Unit,
) {
    var catalog by remember(machines) { mutableStateOf(reports) }
    var reading by remember(machines) { mutableStateOf(machines.filterNot { it in catalog }.toSet()) }
    var applied by remember(machines) { mutableStateOf(emptyMap<Pair<MachineHandle, String>, UsagePrice?>()) }
    LaunchedEffect(machines) {
        val filter = UsageHistoryFilter(at = Instant.now().toString())
        for (m in reading) launch {
            val result = controller.readUsageHistory(m.handle, filter)
            if (result is GatewayResult.Success) catalog = catalog + (m to result.value)
            reading = reading - m
        }
    }
    val models = (catalog.values.flatMap { r -> r.models.map { it.label } + r.priceOverrides.keys } +
        applied.filterValues { it != null }.keys.map { it.second }).distinct().sorted()
    var model by remember { mutableStateOf("") }
    val name = model.trim()
    val current = machines.associateWith { m ->
        if ((m.handle to name) in applied) applied[m.handle to name] else catalog[m]?.priceOverrides?.get(name)
    }
    val loaded = current.filterKeys { it in catalog || (it.handle to name) in applied }
    val inputRates = loaded.values.map { it?.inputCostPerMillionTokens }.distinct()
    val outputRates = loaded.values.map { it?.outputCostPerMillionTokens }.distinct()
    val readRates = loaded.values.map { it?.cacheReadCostPerMillionTokens }.distinct()
    val writeRates = loaded.values.map { it?.cacheWriteCostPerMillionTokens }.distinct()
    var inputEdit by remember(name) { mutableStateOf<String?>(null) }
    var outputEdit by remember(name) { mutableStateOf<String?>(null) }
    var readEdit by remember(name) { mutableStateOf<String?>(null) }
    var writeEdit by remember(name) { mutableStateOf<String?>(null) }
    val complete = loaded.size == machines.size
    val edits = UsagePriceEdits(inputEdit, outputEdit, readEdit, writeEdit)
    var busy by saving
    var outcomes by remember(name) { mutableStateOf(emptyMap<PairedMachine, UsagePriceOutcome>()) }
    var last by remember(name) { mutableStateOf(emptyMap<PairedMachine, UsagePriceChange?>()) }
    val scope = rememberCoroutineScope()
    fun apply(plan: Map<PairedMachine, UsagePriceChange?>, retry: Boolean) {
        if (busy) return
        val destinations = plan.filterKeys { !retry || outcomes[it]?.retry == true }
        if (!retry) outcomes = emptyMap()
        busy = true
        last = plan
        scope.launch {
            try {
                coroutineScope {
                    for ((m, attempted) in destinations) launch {
                        var change = attempted
                        if (change == null) {
                            // No write was attempted. Recover this machine's own untouched fields first.
                            if (retry) {
                                val result = controller.readUsageHistory(m.handle, UsageHistoryFilter(at = Instant.now().toString()))
                                if (result is GatewayResult.Success) catalog = catalog + (m to result.value)
                            }
                            val local = catalog[m]
                            if (local == null) {
                                outcomes = outcomes + (m to UsagePriceOutcome("Current prices unavailable", retry = true))
                                return@launch
                            }
                            val price = edits.price(local.priceOverrides[name])
                            if (price == null) {
                                outcomes = outcomes + (m to UsagePriceOutcome("Input and output prices required"))
                                return@launch
                            }
                            change = UsagePriceChange(name, price)
                            last = last + (m to change)
                        }
                        val result = controller.writeUsagePrice(m.handle, change)
                        outcomes = outcomes + (m to priceOutcome(result))
                        if (result is GatewayResult.Success) applied = applied + ((m.handle to change.model) to change.price)
                    }
                }
                onChanged()
            } finally { busy = false }
        }
    }
    SheetTitle("Custom prices")
    Text(machines.joinToString { labels[it.handle] ?: it.label.text }, color = Muted)
    if (models.isNotEmpty() && !busy) HistoryMenu("Choose model", "Choose model", models.map { it to it }) { model = it }
    OutlinedTextField(model, { model = it }, label = { Text("Model") }, singleLine = true, enabled = !busy)
    if (loaded.values.distinct().size > 1 && name.isNotEmpty()) Text("Prices differ across these machines. Untouched fields keep each machine’s rate.", color = Muted)
    for (m in machines) if (m !in catalog) Text(
        "${labels[m.handle] ?: m.label.text} · " + if (m in reading) "reading prices…" else "current prices unavailable", color = Muted,
    )
    Text("USD per million tokens. Clear a cache field to use that machine’s input rate. Enter 0 for free tokens.", color = Muted)
    PriceField("Input", inputRates, inputEdit, complete, !busy) { inputEdit = it; last = emptyMap(); outcomes = emptyMap() }
    PriceField("Output", outputRates, outputEdit, complete, !busy) { outputEdit = it; last = emptyMap(); outcomes = emptyMap() }
    PriceField("Cache read", readRates, readEdit, complete, !busy) { readEdit = it; last = emptyMap(); outcomes = emptyMap() }
    PriceField("Cache write", writeRates, writeEdit, complete, !busy) { writeEdit = it; last = emptyMap(); outcomes = emptyMap() }
    val updates = edits.changes(name, machines, loaded)
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        TextButton(enabled = !busy && updates.isNotEmpty(), onClick = { apply(updates, false) }) { Text("Save price") }
        TextButton(enabled = !busy && name.isNotEmpty(), onClick = {
            apply(machines.associateWith { UsagePriceChange(name, null) }, false)
        }) { Text("Clear price") }
    }
    if (busy) Text("Updating prices…")
    for ((m, outcome) in outcomes) Text("${labels[m.handle] ?: m.label.text} · ${outcome.label}")
    if (outcomes.values.any { it.retry }) TextButton(enabled = !busy, onClick = { apply(last, true) }) { Text("Retry remaining machines") }
}

@Composable
private fun PriceField(label: String, rates: List<Double?>, edit: String?, complete: Boolean, enabled: Boolean, onEdit: (String) -> Unit) {
    val value = edit ?: if (complete) rates.singleOrNull()?.toString().orEmpty() else ""
    OutlinedTextField(value, onEdit, label = { Text(label) }, enabled = enabled, singleLine = true, placeholder = {
        if (edit == null) {
            if (!complete) Text("Unavailable") else if (rates.size > 1) Text("Mixed · keep per machine")
        }
    })
}
