package dev.niels.skidbladnir

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class LifecycleCloseTest {
    private val root = LifecycleLiveTarget(
        LifecycleLiveAddress("d-" + "2".repeat(32), MachineHandle("mh-" + "1".repeat(32)),
            "10000000-0000-4000-8000-000000000001"),
        LifecycleBinding.Managed("10000000-0000-4000-8000-000000000002",
            LifecycleAccount.Subscriber(LifecycleAccount.SubscriberValue("3".repeat(64))),
            "10000000-0000-4000-8000-000000000003"),
    )
    private val key = LifecycleOperationKey("10000000-0000-4000-8000-000000000004", "10000000-0000-4000-8000-000000000005")
    private val selection = LifecycleCloseSelection(root, key.storeIncarnation, "managed")
    private val closed = LifecycleCloseReceipt(LifecycleClosePhase.Closed, root.address)
    private val proof = LifecycleCloseEffect(LifecycleCloseEffectPhase.Closed,
        exitProof = "exact exit", writer = "provider_released")

    @Test
    fun onlyAProvedCloseEndsTheSelectedTarget() {
        val claimed = productJson.decodeFromString<LifecycleCloseReceipt>(
            """{"phase":"closed","root":{"enrollment":"${root.address.enrollment}","host":"${root.address.host.encoded}","instance":"${root.address.instance}"}}""",
        )
        assertThrows(IllegalArgumentException::class.java) {
            CheckedLifecycleClose.check(claimed, selection, key, null)
        }
        assertThrows(IllegalArgumentException::class.java) {
            CheckedLifecycleClose.check(closed.copy(phase = LifecycleClosePhase.NeedsConfirmation), selection, key, null)
        }
        val terminalOnly = LifecycleCloseEffect(LifecycleCloseEffectPhase.Unresolved, terminal = "outer_closed")
        assertEquals(emptySet<LifecycleLiveTarget>(), CheckedLifecycleClose.check(
            closed.copy(phase = LifecycleClosePhase.Unresolved, effect = terminalOnly), selection, key, null,
        ).ended)
        assertEquals(emptySet<LifecycleLiveTarget>(), CheckedLifecycleClose.check(
            closed.copy(historical = true, effect = proof), selection, key, null,
        ).ended)
        assertEquals(setOf(root), CheckedLifecycleClose.check(closed.copy(effect = proof), selection, key, null).ended)
    }
}
