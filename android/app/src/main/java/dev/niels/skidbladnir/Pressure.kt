package dev.niels.skidbladnir

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement

@Serializable internal enum class PressureLevel { Normal, Warm, Hot, Unknown }
@Serializable internal enum class PressurePhase { Steady, Recovering }
@Serializable internal enum class PressureReason(val label: String) {
    Memory("memory"), Disk("disk"), Load("load"),
    CpuPsi("CPU pressure"), MemoryPsi("memory pressure"), IoPsi("I/O pressure"),
}
@Serializable internal enum class SystemMemoryPressure { Normal, Warning, Critical }
@Serializable internal enum class PressureSignalState { Informational, Normal, Warm, Hot }

@Serializable
internal enum class PressureMetric(
    val shortLabel: String,
    val fullLabel: String,
    val signal: (PressureSignals) -> PressureSignal?,
) {
    @SerialName("cpuPercent") CpuPercent("CPU", "CPU used", PressureSignals::cpuPercent),
    @SerialName("normalizedLoad") NormalizedLoad("LOAD", "normalized load", PressureSignals::normalizedLoad),
    @SerialName("memoryAvailablePercent") MemoryAvailablePercent("MEM", "RAM available", PressureSignals::memoryAvailablePercent),
    @SerialName("swapUsedPercent") SwapUsedPercent("SWAP", "swap used", PressureSignals::swapUsedPercent),
    @SerialName("diskAvailablePercent") DiskAvailablePercent("DISK", "disk available", PressureSignals::diskAvailablePercent),
    @SerialName("cpuPsiSomeAvg60Percent") CpuPsiSomeAvg60Percent("CPU PSI", "CPU PSI some, 60-second average", PressureSignals::cpuPsiSomeAvg60Percent),
    @SerialName("memoryPsiFullAvg60Percent") MemoryPsiFullAvg60Percent("MEM PSI", "memory PSI full, 60-second average", PressureSignals::memoryPsiFullAvg60Percent),
    @SerialName("ioPsiFullAvg60Percent") IoPsiFullAvg60Percent("I/O PSI", "I/O PSI full, 60-second average", PressureSignals::ioPsiFullAvg60Percent),
    @SerialName("memoryPressure") MemoryPressure("MEM", "system memory pressure", PressureSignals::memoryPressure),
}

internal sealed interface PressureSignal {
    val state: PressureSignalState

    @Serializable data class Number(val value: Double, override val state: PressureSignalState) : PressureSignal
    @Serializable data class Memory(val value: SystemMemoryPressure, override val state: PressureSignalState) : PressureSignal
}

@Serializable internal data class PressureSignals(
    val cpuPercent: PressureSignal.Number? = null,
    val normalizedLoad: PressureSignal.Number? = null,
    val memoryAvailablePercent: PressureSignal.Number? = null,
    val swapUsedPercent: PressureSignal.Number? = null,
    val diskAvailablePercent: PressureSignal.Number? = null,
    val cpuPsiSomeAvg60Percent: PressureSignal.Number? = null,
    val memoryPsiFullAvg60Percent: PressureSignal.Number? = null,
    val ioPsiFullAvg60Percent: PressureSignal.Number? = null,
    val memoryPressure: PressureSignal.Memory? = null,
)

@Serializable internal data class PressureSample<S>(
    val level: PressureLevel,
    val phase: PressurePhase,
    val reasons: List<PressureReason>,
    val signals: S,
    val missing: List<PressureMetric>,
)

@Serializable internal data class PressurePoint(val level: PressureLevel)
@Serializable internal data class PressureSnapshot<S>(
    val unsupported: List<PressureMetric>,
    val current: PressureSample<S>,
    val history: List<PressurePoint>,
)

internal typealias PressureResponse = PressureSnapshot<PressureSignals>

// The signal value contract also admits nonfinite values spelled as numeric strings.
private val pressureJson = Json(productJson) { allowSpecialFloatingPointValues = true }
internal fun decodePressureResponse(body: String): PressureResponse {
    // An overwritten signals object contributes neither values nor failures to the selected sample.
    val snapshot = productJson.decodeFromString<PressureSnapshot<JsonObject>>(body)
    val current = snapshot.current
    val signals = pressureJson.decodeFromJsonElement<PressureSignals>(current.signals)
    return PressureSnapshot(snapshot.unsupported,
        PressureSample(current.level, current.phase, current.reasons, signals, current.missing), snapshot.history)
}

internal sealed interface PressureState {
    data object Reading : PressureState
    data class Fresh(val response: PressureResponse) : PressureState
    data class Stale(val response: PressureResponse, val cause: GatewayFailure) : PressureState
    data class Unavailable(val cause: GatewayFailure) : PressureState
}

internal fun PressureState.response(): PressureResponse? = when (this) {
    PressureState.Reading, is PressureState.Unavailable -> null
    is PressureState.Fresh -> response
    is PressureState.Stale -> response
}

internal fun PressureState.downgraded(cause: GatewayFailure): PressureState = when (this) {
    is PressureState.Fresh -> PressureState.Stale(response, cause)
    is PressureState.Stale -> PressureState.Stale(response, cause)
    PressureState.Reading, is PressureState.Unavailable -> PressureState.Unavailable(cause)
}
