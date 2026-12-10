package dev.niels.skidbladnir

/**
 * The phone's one owner of how an agent or profile is named (design language §5). [mark] spends one glyph
 * on the provider, for chips, facts and headings; [words] spends one word, for sentences, receipts and the session
 * sheet. Only this file composes a provider with a label, a model or an account state.
 */
internal sealed interface AgentIdentity {
    fun mark(): String = when (this) {
        is Configured -> "${provider.mark} $label"
        is Plain -> label
        is UnknownProfile -> "${provider.mark} unknown"
        Unverified -> "${NamedProvider.Antigravity.mark} unverified"
        is BareProvider -> "${provider.mark} ${provider.word}"
        is Model -> "${provider.mark} $model"
    }

    // The label slot names an account, so an exceptional account says what is wrong with it, noun first.
    fun words(): String = when (this) {
        is Configured -> "${provider.word} · $label"
        is Plain -> label
        is UnknownProfile -> "${provider.word} · account unknown"
        Unverified -> "${NamedProvider.Antigravity.word} · account unverified"
        is BareProvider -> provider.word
        is Model -> "${provider.word} · $model"
    }

    companion object {
        /** A configured profile. One without a provider, or with a provider this build cannot name, is plain. */
        fun configured(provider: AgentProvider?, label: String): AgentIdentity =
            provider?.let(::named)?.let { Configured(it, label) } ?: Plain(label)

        /**
         * An inventory agent; the host sends its label exactly when its profile matched. Codex and Claude accounts are
         * matched, so an unmatched one is unknown; an agy account is proved by its login, so an unproved one is unverified.
         */
        fun agent(provider: AgentProvider, label: String?): AgentIdentity? {
            if (label != null) return configured(provider, label)
            return when (val named = named(provider)) {
                NamedProvider.Codex, NamedProvider.Claude -> UnknownProfile(named)
                NamedProvider.Antigravity -> Unverified
                null -> null
            }
        }

        fun provider(wire: String): AgentIdentity = named(AgentProvider.parse(wire))?.let(::BareProvider) ?: Plain(wire)

        fun model(wire: String, model: String): AgentIdentity = named(AgentProvider.parse(wire))?.let { Model(it, model) } ?: Plain(model)
    }
}

private data class Configured(val provider: NamedProvider, val label: String) : AgentIdentity
private data class Plain(val label: String) : AgentIdentity
private data class UnknownProfile(val provider: NamedProvider) : AgentIdentity
private data object Unverified : AgentIdentity
private data class BareProvider(val provider: NamedProvider) : AgentIdentity
private data class Model(val provider: NamedProvider, val model: String) : AgentIdentity

// Marks are text: system font fallback draws them, since the bundled faces carry none of the three (o4).
private enum class NamedProvider(val mark: String, val word: String) {
    Codex("⬡", "codex"), Claude("✻", "claude"), Antigravity("✦", "agy"),
}

private fun named(provider: AgentProvider): NamedProvider? = when (provider) {
    AgentProvider.Codex -> NamedProvider.Codex
    AgentProvider.Claude -> NamedProvider.Claude
    AgentProvider.Antigravity -> NamedProvider.Antigravity
    AgentProvider.Unsupported -> null
}
