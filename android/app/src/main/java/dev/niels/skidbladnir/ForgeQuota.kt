package dev.niels.skidbladnir

import java.time.Instant
import java.time.DateTimeException
import kotlinx.serialization.Transient
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put

@Serializable internal data class ProfileQuotaSummary(
    val version: Int, val fleetId: String, val configRevision: Long, val profiles: List<ProfileQuota>,
) {
    init { require(version == 2 && profiles.distinctBy { it.key }.size == profiles.size) }
}

@Serializable internal data class ProfileQuotaDetail(
    val version: Int, val fleetId: String, val configRevision: Long, val view: ProfileQuota, val route: ResetRoute? = null,
) {
    init { require(version == 2) }
}

@Serializable internal enum class QuotaReadState {
    @SerialName("ready") Ready,
    @SerialName("account_conflict") AccountConflict,
    @SerialName("unavailable") Unavailable,
}

@Serializable internal data class ProfileQuota(
    val key: ProfileKey,
    val label: String,
    val provider: AgentProvider,
    val state: QuotaReadState,
    val accountLabel: String? = null,
    val workspaceLabel: String? = null,
    val plan: String? = null,
    val fiveHour: QuotaWindow? = null,
    val sevenDay: QuotaWindow? = null,
    @Serializable(with = InstantSerializer::class) val windowsAt: Instant? = null,
    val meters: List<QuotaMeter> = emptyList(),
    val bankedCount: Int? = null,
    @Serializable(with = InstantSerializer::class) val countAt: Instant? = null,
    val expiryKnown: Boolean = false,
    @Serializable(with = InstantSerializer::class) val nextExpiry: Instant? = null,
    @Serializable(with = InstantSerializer::class) val expiryAt: Instant? = null,
    val claudeUsage: ClaudeQuota? = null,
    val antigravityUsage: AntigravityUsage? = null,
) {
    val identity get() = AgentIdentity.configured(provider.name, label)
    val accountName get() = listOfNotNull(accountLabel, workspaceLabel, plan).joinToString(" · ")
}

@Serializable internal data class AntigravityUsage(val buckets: List<AntigravityBucket>)

@Serializable internal data class AntigravityBucket(
    val id: String,
    val remainingFraction: Double? = null,
    val remainingAmount: Double? = null,
    val disabled: Boolean? = null,
    @Serializable(with = InstantSerializer::class) val resetsAt: Instant? = null,
    @Serializable(with = InstantSerializer::class) val observedAt: Instant,
) {
    val balance: String get() {
        val amount = remainingFraction?.toBigDecimal()?.movePointRight(2)?.stripTrailingZeros()?.toPlainString()?.plus("%")
            ?: remainingAmount?.toBigDecimal()?.stripTrailingZeros()?.toPlainString()
        return listOfNotNull("disabled".takeIf { disabled == true }, amount?.let { "$it left" })
            .joinToString(" · ").ifEmpty { "quota unknown" }
    }
}

@Serializable internal data class QuotaWindow(
    val usedPercent: Double,
    @Serializable(with = InstantSerializer::class) val resetsAt: Instant? = null,
)

@Serializable internal data class QuotaMeter(
    val label: String,
    @Serializable(with = InstantSerializer::class) val measuredAt: Instant? = null,
    val windows: List<QuotaMeterWindow>,
)

@Serializable internal data class QuotaMeterWindow(
    val durationMinutes: Int,
    val usedPercent: Double,
    @Serializable(with = InstantSerializer::class) val resetsAt: Instant? = null,
)

@Serializable internal data class ClaudeQuota(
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

@Serializable internal data class ResetRoute(
    val machine: MachineHandle, val accountScope: String, val seat: String,
    val count: Int, val order: JsonObject, val grants: List<QuotaGrant>,
) {
    @Transient val measuredAt: Instant = try {
        Instant.parse(requireNotNull(order["at"]?.jsonPrimitive?.contentOrNull))
    } catch (error: DateTimeException) {
        throw IllegalArgumentException("invalid observation time", error)
    }
}

@Serializable internal enum class QuotaOutcome(val text: String) {
    @SerialName("reset") Reset("Reset applied."),
    @SerialName("alreadyRedeemed") AlreadyRedeemed("Reset already redeemed."),
    @SerialName("noCredit") NoCredit("No reset credit available."),
    @SerialName("nothingToReset") NothingToReset("No eligible allowance to reset."),
}

@Serializable internal data class QuotaRedemption(val version: Int, val outcome: QuotaOutcome) {
    init { require(version == 2) }
}

// A terminal profile shows quota only when its account binding is verified.
internal fun ForgeForm.quotaTarget(): ProfileKey? = when (val launch = launch) {
    is LaunchChoice.Agent -> launch.profile
    is LaunchChoice.Terminal -> launch.profile.takeIf { launch.expectedAccount != null }
    null -> null
}

internal data class QuotaConfirmation(
    val profile: ProfileKey, val route: ResetRoute, val grant: QuotaGrant, val requestId: String,
    val profileMark: String, val accountName: String,
) {
    fun body(): String = buildJsonObject {
        put("accountScope", route.accountScope)
        put("seat", route.seat)
        put("count", route.count)
        put("order", route.order)
        put("requestId", requestId)
        put("grant", Json.encodeToJsonElement(grant))
    }.toString()
}

internal data class QuotaFeedback(val profileMark: String, val accountName: String, val message: String)

internal fun QuotaConfirmation.receipt(message: String) = QuotaFeedback(profileMark, accountName, message)
internal fun QuotaConfirmation.lostResponse() = receipt("Reset outcome unknown.")

internal data class ForgeQuotaState(
    val target: ProfileKey,
    val declared: Boolean? = null,
    val view: ProfileQuota? = null,
    val route: ResetRoute? = null,
    val reading: Boolean = false,
    val failed: Boolean = false,
    val selectedGrant: QuotaGrant? = null,
    val confirmation: QuotaConfirmation? = null,
    val spending: QuotaConfirmation? = null,
    val outcome: QuotaFeedback? = null,
) {
    fun selectableGrants(now: Instant): List<QuotaGrant> {
        if (reading || spending != null || failed) return emptyList()
        if (view?.state != QuotaReadState.Ready || view.provider != AgentProvider.Codex || route == null ||
            route.count <= 0 || route.count != view.bankedCount || !now.isBefore(route.measuredAt.plusSeconds(3600))) return emptyList()
        return route.grants.filter { it.expiresAt == null || it.expiresAt > now }
    }
}
