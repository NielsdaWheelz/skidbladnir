package dev.niels.skidbladnir

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class AgentIdentityTest {
    private val stamp = "2026-12-10T08:00:00Z"
    private val epoch = "d57005ae-7a22-439d-9408-265825ee990a"
    private val target = productJson.encodeToString(LifecycleLiveTarget.serializer(), LifecycleLiveTarget(
        LifecycleLiveAddress("d-" + "2".repeat(32), MachineHandle("mh-" + "1".repeat(32)), "10000000-0000-4000-8000-000000000001"),
        LifecycleBinding.Managed("10000000-0000-4000-8000-000000000002",
            LifecycleAccount.Subscriber(LifecycleAccount.SubscriberValue("3".repeat(64))), "10000000-0000-4000-8000-000000000003"),
    ))

    // One /v2/current page: a single open row whose display carries [agent], beside the machine's [profiles].
    private fun page(agent: String, profiles: String = "[]") = decodeCurrentPage("""
        {"currentProtocol":"current/2","epoch":"$epoch","revision":1,"observed_at":"$stamp","expires_at":"$stamp",
         "profiles":$profiles,
         "rows":[{"slot":{"sessionId":"$epoch","revision":1},"name":"reviewer","observed_at":"$stamp",
                  "state":{"kind":"open","value":{"target":$target,"readiness":"ready","surface":"chat"}},
                  "display":{"tmuxName":"reviewer","nameMode":"automatic","character":{"key":"","displayName":""},
                             "status":{"sign":"idle","workContinues":false,"label":"idle"},"open":{"kind":"managed"},
                             "agent":$agent}}]}
    """.trimIndent(), first = true)

    private fun forms(identity: AgentIdentity?) = identity?.let { it.mark() to it.words() }

    private fun agentForms(agent: String) = forms(ExecutionContext.Local(null, page(agent).rows.single().display?.agent).identity)

    @Test fun everyKindRendersItsMarkAndItsWords() {
        assertEquals("✻ work 2" to "claude · work 2",
            agentForms("""{"provider":"Claude","pid":7,"startIdentity":"7.1","profile":"claude-work2","label":"work 2"}"""))
        assertEquals("⬡ unknown" to "codex · account unknown", agentForms("""{"provider":"Codex","pid":7,"startIdentity":"7.1"}"""))
        assertEquals("✦ unverified" to "agy · account unverified", agentForms("""{"provider":"Antigravity","pid":7,"startIdentity":"7.1"}"""))
        // A provider this build does not know names nothing it can mark: plain with a label, nothing without one.
        assertEquals("flash" to "flash", agentForms("""{"provider":"Gemini","pid":7,"startIdentity":"7.1","profile":"flash","label":"flash"}"""))
        assertEquals(null, agentForms("""{"provider":"Gemini","pid":7,"startIdentity":"7.1"}"""))

        val profiles = page("null", """[{"key":"build","label":"build"},{"key":"agy","label":"personal","provider":"Antigravity"},
            {"key":"flash","label":"flash","provider":"Gemini"}]""").profiles
        assertEquals(listOf("build" to "build", "✦ personal" to "agy · personal", "flash" to "flash"), profiles.map { forms(it.identity) })

        assertEquals("⬡ codex" to "codex", forms(AgentIdentity.provider("Codex")))
        assertEquals("⬡ gpt-5.5" to "codex · gpt-5.5", forms(AgentIdentity.model("Codex", "gpt-5.5")))
        // A turn without a model context records none; the row still names its provider, never a bare mark.
        assertEquals("⬡ codex" to "codex", forms(AgentIdentity.model("codex", "")))
        // Python descriptors spell providers in lowercase; display reads the spelling without case.
        assertEquals("✻ claude" to "claude", forms(AgentIdentity.provider("claude")))
        assertEquals("✦ gemini-3" to "agy · gemini-3", forms(AgentIdentity.model("antigravity", "gemini-3")))
        assertEquals("gemini" to "gemini", forms(AgentIdentity.provider("Gemini")))
        assertEquals("flash" to "flash", forms(AgentIdentity.model("Gemini", "flash")))
    }

    @Test fun anAgentCarriesALabelExactlyWhenItsProfileMatched() {
        for (agent in listOf("""{"provider":"Claude","pid":7,"startIdentity":"7.1","profile":"claude-work2"}""",
                """{"provider":"Claude","pid":7,"startIdentity":"7.1","label":"work 2"}""")) {
            assertThrows(IllegalArgumentException::class.java) { page(agent) }
            assertThrows(IllegalArgumentException::class.java) { productJson.decodeFromString<TerminalContext>("""{"agent":$agent}""") }
        }
    }
}
