package dev.niels.skidbladnir

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable internal enum class TerminalWriteOutcome {
    @SerialName("written") Written, @SerialName("unknown") Unknown,
}
@Serializable internal data class TerminalWriteResult(val outcome: TerminalWriteOutcome)
internal fun terminalStopMessage(result: TerminalWriteResult): String = when (result.outcome) {
    TerminalWriteOutcome.Written -> "interrupt key sent; stopping is unconfirmed."
    TerminalWriteOutcome.Unknown -> TERMINAL_INPUT_UNKNOWN
}
internal const val TERMINAL_INPUT_UNKNOWN = "could not confirm terminal input. inspect the terminal before trying again."
internal const val TERMINAL_SHARED_WORK = "work shared elsewhere or running remotely may continue."
internal const val TERMINAL_STOP_ACTION = "send interrupt"
internal const val CLOSE_SESSION_ACTION = "close session"

internal fun closeConsequence(codex: Boolean, native: Boolean): String =
    (if (native) "stops current terminal work. " else "") +
        "saved history stays. unfinished work may be lost. $TERMINAL_SHARED_WORK" +
        if (codex) " affected codex builds can also stop an unrelated program." else ""
