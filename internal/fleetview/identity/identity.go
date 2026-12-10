package identity

import (
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// Identity is what a surface shows for one agent or profile: Mark in lanes,
// chips and headings, Words in sentences, the cli, the caption and search.
// Only this file composes a provider with a label, a model or a word, so no
// surface names the provider twice. The zero Identity names nothing.
type Identity struct{ mark, words string }

func (id Identity) Mark() string  { return id.mark }
func (id Identity) Words() string { return id.words }

// Configured names a profile's account. A profile without a provider is plain.
func Configured(provider, label string) Identity { return parseProvider(provider).name(label, label) }

// Agent names an inventory agent. Without a matched profile its account is
// unknown, or unverified for agy, whose accounts the hub verifies.
func Agent(provider, profile, label string) Identity {
	if profile != "" {
		return Configured(provider, label)
	}
	p := parseProvider(provider)
	switch p {
	case antigravity:
		return p.name("unverified", "account unverified")
	case codex, claude:
		return p.name("unknown", "account unknown")
	default:
		return Identity{}
	}
}

// ProfileIdentity names a profile key, as a saved scope or a request keeps it,
// by its host's current label; an empty provider is one the caller does not
// know. Until the host lists the key under that provider, whether it has not
// answered yet or no longer has the key, nothing is known of the account, so
// only the provider is named.
func ProfileIdentity(profiles []api.Profile, provider, key string) Identity {
	p := parseProvider(provider)
	for _, profile := range profiles {
		if profile.Key == key && (provider == "" || p != (providerMark{}) && parseProvider(profile.Provider) == p) {
			return Configured(profile.Provider, profile.Label)
		}
	}
	return Provider(provider)
}

// Provider names a provider without an account, as filters and item owners
// do. An unrecognised one is plain, and lowercase like all copy; an empty one
// names nothing.
func Provider(provider string) Identity {
	if p := parseProvider(provider); p != (providerMark{}) {
		return Identity{p.mark + " " + p.word, p.word}
	}
	return Configured("", strings.ToLower(provider))
}

// Model names the model a provider ran.
func Model(provider, model string) Identity {
	if model == "" {
		return Provider(provider)
	}
	return parseProvider(provider).name(model, model)
}

// A mark is a text glyph of one cell: east asian width n, no emoji
// presentation. The zero providerMark is no provider.
type providerMark struct{ mark, word string }

var (
	codex       = providerMark{"⬡", "codex"}
	claude      = providerMark{"✻", "claude"}
	antigravity = providerMark{"✦", "agy"}
)

// parseProvider is the one place display reads the wire's spelling, which
// arrives in either case. An unrecognised string has no provider.
func parseProvider(wire string) providerMark {
	switch strings.ToLower(wire) {
	case "codex":
		return codex
	case "claude":
		return claude
	case "antigravity":
		return antigravity
	default:
		return providerMark{}
	}
}

func (p providerMark) name(markText, wordsText string) Identity {
	markText, wordsText = displaytext.SingleLine(markText), displaytext.SingleLine(wordsText)
	if p == (providerMark{}) {
		return Identity{markText, wordsText}
	}
	return Identity{p.mark + " " + markText, p.word + " · " + wordsText}
}
