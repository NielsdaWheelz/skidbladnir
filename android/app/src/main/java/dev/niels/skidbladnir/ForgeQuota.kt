package dev.niels.skidbladnir

import java.time.Instant
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonObject

@Serializable internal data class ProfileQuotaSummary(
    val machine: MachineSummary,
    val profiles: List<ProfileQuota>,
    val claudeAccounts: List<ClaudeQuota>,
)

@Serializable internal data class ProfileQuotaDetail(
    val machine: MachineSummary,
    @Serializable(with = InstantSerializer::class) val observedAt: Instant,
    val profile: ProfileQuota,
    val claudeUsage: ClaudeQuota? = null,
)

@Serializable internal enum class QuotaReadState {
    @SerialName("ok") Measured,
    @SerialName("no_login") SignedOut,
    @SerialName("unavailable") Unavailable,
}

@Serializable internal data class ProfileQuota(
    val key: ProfileKey,
    val label: String,
    val provider: AgentProvider,
    val accountScope: String? = null,
    val accountLabel: String? = null,
    val workspaceLabel: String? = null,
    val plan: String? = null,
    val readState: QuotaReadState,
    val report: QuotaReport? = null,
    val claudeAccount: String? = null,
) {
    val accountIdentity: List<String> get() =
        listOfNotNull(
            report?.accountLabel ?: accountLabel ?: report?.seat?.let { "Verified Codex seat ${it.take(8)}" },
            report?.workspaceLabel ?: workspaceLabel,
            report?.plan ?: plan,
        )
}

@Serializable internal data class QuotaReport(
    @Serializable(with = InstantSerializer::class) val reportedAt: Instant,
    val fiveHour: QuotaWindow? = null,
    val sevenDay: QuotaWindow? = null,
    val seat: String? = null,
    val accountLabel: String? = null,
    val workspaceLabel: String? = null,
    val plan: String? = null,
    val meters: List<QuotaMeter> = emptyList(),
    val bankedCount: Int? = null,
    val grants: List<QuotaGrant>? = null,
)

@Serializable internal data class QuotaWindow(
    val usedPercent: Double,
    @Serializable(with = InstantSerializer::class) val resetsAt: Instant? = null,
)

@Serializable internal data class QuotaMeter(
    val id: String,
    val label: String,
    val windows: List<QuotaMeterWindow>,
)

@Serializable internal data class QuotaMeterWindow(
    val durationMinutes: Int,
    val usedPercent: Double,
    @Serializable(with = InstantSerializer::class) val resetsAt: Instant? = null,
)

@Serializable internal data class ClaudeQuota(
    val account: String,
    val fiveHour: ClaudeQuotaWindow? = null,
    val sevenDay: ClaudeQuotaWindow? = null,
    val fableSevenDay: ClaudeQuotaWindow? = null,
)

@Serializable internal data class ClaudeQuotaWindow(
    val usage: ClaudeQuotaAmount? = null,
    val reset: ClaudeQuotaDeadline? = null,
)

@Serializable internal data class ClaudeQuotaAmount(
    val usedPercent: Double,
    @Serializable(with = InstantSerializer::class) val fetchedAt: Instant,
)

@Serializable internal data class ClaudeQuotaDeadline(
    @Serializable(with = InstantSerializer::class) val resetsAt: Instant?,
    @Serializable(with = InstantSerializer::class) val fetchedAt: Instant,
)

@Serializable internal data class TerminalQuota(val fiveHour: QuotaWindow? = null, val sevenDay: QuotaWindow? = null) {
    val windowCount: Int get() = listOfNotNull(fiveHour, sevenDay).size
}

@Serializable internal data class QuotaGrant(
    val id: String,
    val type: String,
    val title: String,
    val description: String,
    @Serializable(with = InstantSerializer::class) val expiresAt: Instant?,
) {
    val displayTitle: String get() = title.ifBlank { "Banked reset" }
    val displayCoverage: String get() = description.ifBlank { "Coverage unavailable" }
}

@Serializable internal enum class QuotaOutcome {
    @SerialName("reset") Reset,
    @SerialName("alreadyRedeemed") AlreadyRedeemed,
    @SerialName("noCredit") NoCredit,
    @SerialName("nothingToReset") NothingToReset,
}

@Serializable internal data class QuotaRedemption(val outcome: QuotaOutcome, val message: String)

internal data class ForgeQuotaTarget(val machine: MachineHandle, val profile: ProfileKey)

internal fun ForgeForm.quotaTarget(): ForgeQuotaTarget? {
    val handle = machineHandle ?: return null
    val agent = launch as? LaunchChoice.Agent ?: return null
    return ForgeQuotaTarget(handle, agent.profile)
}

internal data class ForgeQuotaSummary(val profile: ProfileQuota, val claudeUsage: ClaudeQuota?)

internal data class QuotaConfirmation(
    val target: ForgeQuotaTarget,
    val accountScope: String,
    val seat: String,
    val grant: QuotaGrant,
    val requestId: String,
    val targetName: String,
    val accountName: String,
) {
    fun body(): String = buildJsonObject {
        put("accountScope", accountScope)
        put("seat", seat)
        put("requestId", requestId)
        putJsonObject("grant") {
            put("id", grant.id)
            put("type", grant.type)
            put("title", grant.title)
            put("description", grant.description)
            put("expiresAt", grant.expiresAt?.let { JsonPrimitive(it.toString()) } ?: JsonNull)
        }
    }.toString()
}

internal enum class QuotaFeedbackKind { Provider, NotSent, Unknown }

internal data class QuotaFeedback(
    val confirmation: QuotaConfirmation,
    val message: String,
    val kind: QuotaFeedbackKind = QuotaFeedbackKind.Provider,
)

internal fun QuotaConfirmation.lostResponse() =
    QuotaFeedback(this, "Refresh to check the current balance.", QuotaFeedbackKind.Unknown)

internal data class ForgeQuotaState(
    val target: ForgeQuotaTarget,
    val summary: ForgeQuotaSummary? = null,
    val summaryFailed: Boolean = false,
    val detail: ProfileQuotaDetail? = null,
    val reading: Boolean = false,
    val readError: String? = null,
    val stale: Boolean = false,
    val selectedGrant: QuotaGrant? = null,
    val confirmation: QuotaConfirmation? = null,
    val spending: QuotaConfirmation? = null,
    val outcome: QuotaFeedback? = null,
) {
    fun selectableGrants(now: Instant): List<QuotaGrant> {
        if (reading || stale || spending != null) return emptyList()
        val profile = detail?.profile ?: return emptyList()
        val report = profile.report ?: return emptyList()
        if (profile.provider != AgentProvider.Codex || profile.readState != QuotaReadState.Measured ||
            profile.accountScope == null || report.seat == null ||
            (report.bankedCount ?: 0) <= 0) return emptyList()
        return report.grants.orEmpty().filter { it.expiresAt == null || it.expiresAt > now }
    }
}

internal fun MachineState.terminalQuota(profile: ProfileChoice, expectedScope: String?): Pair<TerminalQuota, Instant>? {
    val inventory = (inventory as? InventoryState.Fresh)?.snapshot?.inventory ?: return null
    if (profile.provider != AgentProvider.Codex || expectedScope == null || profile.accountScope != expectedScope) return null
    val usage = inventory.sessions.asSequence()
        .filter { it.connection == null && it.agent?.provider == AgentProvider.Codex && it.agent.profile == profile.key }
        .mapNotNull { it.terminalUsage }
        .maxByOrNull { it.windowCount }?.takeIf { it.windowCount > 0 } ?: return null
    return usage to inventory.observedAt
}
