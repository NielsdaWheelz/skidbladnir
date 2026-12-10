package dev.niels.skidbladnir

/**
 * The phone's one owner of how an agent or profile is named. [mark] spends one glyph on the provider, in facts, chips,
 * menus, headings and quota receipts; [words] spends one word, in sentences, delivery receipts and the session sheet.
 * Only it composes a provider with a label, a model or an account state. Marks are text: system font fallback draws
 * them, since the bundled faces carry none of the three.
 */
internal sealed interface AgentIdentity {
    fun mark(): String = when (this) {
        is Configured -> "${provider.mark} $label"
        is Plain -> text
        is UnknownProfile -> "${provider.mark} unknown"
        Unverified -> "${NamedProvider.Antigravity.mark} unverified"
        is BareProvider -> "${provider.mark} ${provider.word}"
        is Model -> "${provider.mark} $model"
    }

    // The label slot names an account, so an exceptional account says what is wrong with it, noun first.
    fun words(): String = when (this) {
        is Configured -> "${provider.word} · $label"
        is Plain -> text
        is UnknownProfile -> "${provider.word} · account unknown"
        Unverified -> "${NamedProvider.Antigravity.word} · account unverified"
        is BareProvider -> provider.word
        is Model -> "${provider.word} · $model"
    }

    companion object {
        fun configured(provider: AgentProvider?, label: String): AgentIdentity = named(provider)?.let { Configured(it, label) } ?: Plain(label)

        // The host sends an agent's label exactly when its profile matched. Codex and claude accounts are matched, so an
        // unmatched one is unknown; an agy account is proved by its login, so an unproved one is unverified.
        fun agent(provider: AgentProvider, label: String?): AgentIdentity? {
            if (label != null) return configured(provider, label)
            return when (val named = named(provider)) {
                NamedProvider.Codex, NamedProvider.Claude -> UnknownProfile(named)
                NamedProvider.Antigravity -> Unverified
                null -> null
            }
        }

        fun provider(spelling: String): AgentIdentity = named(providerNamed(spelling))?.let(::BareProvider) ?: Plain(spelling.lowercase())

        fun model(spelling: String, model: String): AgentIdentity =
            if (model.isEmpty()) provider(spelling) else named(providerNamed(spelling))?.let { Model(it, model) } ?: Plain(model)
    }
}

private data class Configured(val provider: NamedProvider, val label: String) : AgentIdentity
private data class Plain(val text: String) : AgentIdentity
private data class UnknownProfile(val provider: NamedProvider) : AgentIdentity
private data object Unverified : AgentIdentity
private data class BareProvider(val provider: NamedProvider) : AgentIdentity
private data class Model(val provider: NamedProvider, val model: String) : AgentIdentity

// AgentProvider less Unsupported, so no kind can hold a provider it cannot mark.
private enum class NamedProvider(val mark: String, val word: String) { Codex("⬡", "codex"), Claude("✻", "claude"), Antigravity("✦", "agy") }

private fun named(provider: AgentProvider?) = when (provider) {
    AgentProvider.Codex -> NamedProvider.Codex
    AgentProvider.Claude -> NamedProvider.Claude
    AgentProvider.Antigravity -> NamedProvider.Antigravity
    AgentProvider.Unsupported, null -> null
}

// Python descriptors spell providers in lowercase, so display reads an untyped spelling without case. The serializer stays exact.
internal fun providerNamed(spelling: String) = AgentProvider.entries.firstOrNull { it.name.equals(spelling, ignoreCase = true) }
