package dev.niels.skidbladnir

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.assertThrows
import org.junit.Test

class RecoveryCurrentTest {
    @Test fun coldRecoveryRowsRequireASlotAndCarryNoTerminal() {
        val stamp = "2026-12-08T08:00:00Z"
        val uuid = "d57005ae-7a22-439d-9408-265825ee990a"
        val row = """{"slot":{"sessionId":"$uuid","revision":4},"state":{"kind":"choose","value":{"reason":"ambiguous"}},"name":"work","observed_at":"$stamp"}"""
        fun page(r: String) = """{"currentProtocol":"$CURRENT_PROTOCOL","epoch":"$uuid","revision":3,"observed_at":"$stamp","expires_at":"$stamp","rows":[$r]}"""
        val current = decodeCurrentPage(page(row), first = true).rows.single()
        assertEquals(RecoverySlot(uuid, 4), current.slot)
        assertEquals(RecoveryState.Choose(RecoveryState.Reason("ambiguous")), current.state)
        val previousProtocol = page(row).replace("\"currentProtocol\":\"$CURRENT_PROTOCOL\",", "")
        assertThrows(LifecycleProtocolMismatch::class.java) {
            decodeCurrentPage(previousProtocol.replace("\"state\":", "\"legacyState\":"), first = true)
        }
        assertEquals(current, decodeCurrentPage(previousProtocol, first = false).rows.single())
        for (first in listOf(true, false)) assertThrows(LifecycleProtocolMismatch::class.java) {
            decodeCurrentPage(page(row).replace(CURRENT_PROTOCOL, "current/3"), first)
        }
        for (invalid in listOf(row.replace("choose", "closed"), row.replace("revision", "version"),
                row.replace("\"state\":", "\"missing\":"), row.dropLast(1) + ""","target":null}""")) {
            assertThrows(IllegalArgumentException::class.java) { decodeCurrentPage(page(invalid), first = true) }
        }
    }

    @Test fun recoveryVisitKeepsTheExactPaneAndAccountThroughARefresh() {
        fun id() = java.util.UUID.randomUUID().toString()
        val handle = MachineHandle("mh-" + "1".repeat(32))
        val authority = HostIdentity(LIFECYCLE_PROTOCOL, handle, "d-" + "2".repeat(32), id())
        val server = "v1-" + "a".repeat(32) + ".12.34"
        val target = LifecycleLiveTarget(LifecycleLiveAddress(authority.enrollment, handle, id()),
            LifecycleBinding.Owned(server, "$server.1", "%0", id()))
        val scope = RecoveryScope("claude-work", "Claude", "a".repeat(64))
        val candidate = RecoveryCandidate(id(), id(), "claude_registry")
        fun row(live: LifecycleLiveTarget) = requireNotNull(currentDisplay(live, "same name")).copy(
            lifecycleTargets = listOf(live), recoverySlot = RecoverySlot(id(), 2), recoveryScope = scope, recoveryCandidate = candidate,
        )
        val offered = row(target)
        val sibling = row(target.copy(address = target.address.copy(instance = id()),
            binding = (target.binding as LifecycleBinding.Owned).copy(pane = "%1")))
        val snapshot = SessionsResponse(MachineSummary(handle), java.time.Instant.EPOCH, null, emptyList(),
            listOf(sibling, offered), lifecycleAuthority = authority)
        val machine = MachineState(PairedMachine(handle, MachineLabel("work"), null), MachineAccess.Ready,
            InventoryState.Fresh(snapshot), PressureState())
        val selected = SessionTarget(handle, offered, authority.storeIncarnation)
        val conversation = ReviewConversation(scope.provider, scope.account, candidate.thread)
        assertTrue(offered.matchesRecovery(conversation))
        assertTrue(offered.matchesRecovery(conversation.copy(thread = candidate.nativeThread)))
        assertFalse(offered.matchesRecovery(conversation.copy(account = "b".repeat(64))))
        assertEquals(selected, machine.observedVisit(selected))
        val replacement = row(target.copy(binding = target.binding.copy(generation = id())))
        assertNull(machine.copy(inventory = InventoryState.Fresh(snapshot.copy(sessions = listOf(sibling, replacement)))).observedVisit(selected))
        assertNull(machine.observedVisit(selected.copy(visitStore = id())))
    }
}
