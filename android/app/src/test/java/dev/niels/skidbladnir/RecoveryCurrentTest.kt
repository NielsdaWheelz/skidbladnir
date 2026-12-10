package dev.niels.skidbladnir

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class RecoveryCurrentTest {
    @Test fun coldRecoveryRowsRequireASlotAndCarryNoTerminal() {
        val stamp = "2026-12-08T08:00:00Z"
        val uuid = "d57005ae-7a22-439d-9408-265825ee990a"
        val row = """{"slot":{"sessionId":"$uuid","revision":4},"state":{"kind":"choose","value":{"reason":"ambiguous"}},"name":"work","observed_at":"$stamp"}"""
        fun page(r: String) = """{"currentProtocol":"current/3","epoch":"$uuid","revision":3,"observed_at":"$stamp","expires_at":"$stamp","rows":[$r]}"""
        val current = decodeCurrentPage(page(row), first = true).rows.single()
        assertEquals(RecoverySlot(uuid, 4), current.slot)
        assertEquals(RecoveryState.Choose(RecoveryState.Reason("ambiguous")), current.state)
        val previousProtocol = page(row).replace("\"currentProtocol\":\"current/3\",", "")
        assertThrows(LifecycleProtocolMismatch::class.java) {
            decodeCurrentPage(previousProtocol.replace("\"state\":", "\"legacyState\":"), first = true)
        }
        assertEquals(current, decodeCurrentPage(previousProtocol, first = false).rows.single())
        for (invalid in listOf(row.replace("choose", "closed"), row.replace("revision", "version"),
                row.replace("\"state\":", "\"missing\":"), row.dropLast(1) + ""","target":null}""")) {
            assertThrows(IllegalArgumentException::class.java) { decodeCurrentPage(page(invalid), first = true) }
        }
    }
}
