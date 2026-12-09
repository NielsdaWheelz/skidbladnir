package dev.niels.skidbladnir

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test

class InventoryTest {
    @Test fun coldRecoveryRowsRequireASlotAndCarryNoTerminal() {
        val stamp = "2026-12-08T08:00:00Z"
        val uuid = "d57005ae-7a22-439d-9408-265825ee990a"
        val row = """{"slot":{"sessionId":"$uuid","revision":4},"state":{"kind":"choose","value":{"reason":"ambiguous"}},"name":"work","observed_at":"$stamp"}"""
        fun page(r: String) = """{"epoch":"$uuid","revision":3,"observed_at":"$stamp","expires_at":"$stamp","rows":[$r]}"""
        val current = decodeCurrentPage(page(row)).rows.single()
        assertEquals(RecoverySlot(uuid, 4), current.slot)
        assertEquals(RecoveryState.Choose(RecoveryState.Reason("ambiguous")), current.state)
        for (invalid in listOf(row.replace("choose", "closed"), row.replace("revision", "version"),
                row.replace("\"state\":", "\"missing\":"), row.dropLast(1) + ""","target":null}""")) {
            assertThrows(IllegalArgumentException::class.java) { decodeCurrentPage(page(invalid)) }
        }
    }

    private val mixed = requireNotNull(javaClass.getResourceAsStream("/agy-inventory.json")).bufferedReader().use { it.readText() }

    @Test
    fun keepsRowsButOnlyGrantsKnownActions() {
        val inventory = decodeSessionsResponse(mixed)
        assertEquals(mapOf(
            "shell" to listOf(LaunchMode.Native),
            "codex" to listOf(LaunchMode.Native, LaunchMode.Managed),
            "claude" to listOf(LaunchMode.Managed),
            "agy" to listOf(LaunchMode.Native),
            "future" to emptyList(),
            "pending" to emptyList(),
        ), inventory.profiles.associate { it.key.encoded to it.launches.map { launch -> launch.mode } })
        assertEquals("Future agent", inventory.profiles.single { it.key.encoded == "future" }.label)
        assertEquals("settings_missing", inventory.profiles.single { it.key.encoded == "agy" }.unavailable["managed"])
        assertEquals(listOf("shell", "codex", "future", "future surface"), inventory.sessions.map { it.tmuxName })
        val sessions = inventory.sessions.associateBy { it.tmuxName }
        assertNull(sessions.getValue("codex").openNotice)
        assertEquals("unsupported session", sessions.getValue("future").openNotice)
        assertEquals("unsupported session", sessions.getValue("future surface").openNotice)
    }

    @Test
    fun refusesMismatchedTargetEvenForAnUnknownProvider() {
        val invalid = mixed.replace(
            "\"5e0e4f92-3d34-43b8-a7a4-a0f257096550\",\"tmuxId\":\"\",\"identityToken\":\"\",\"paneId\":\"\"",
            "\"5e0e4f92-3d34-43b8-a7a4-a0f257096550\",\"tmuxId\":\"\",\"identityToken\":\"\",\"paneId\":\"%9\"",
        )
        assertThrows(IllegalArgumentException::class.java) { decodeSessionsResponse(invalid) }
    }
}
