# provider nouns use mixed casing

product copy mixes `Claude` with `claude` and `Codex` with `codex`. the same
provider reads differently across screens, weakening the link between its
display name and the command the owner types.

- `internal/sessionui/usage_detail_view.go:126` prints `open claude usage settings`.
- `android/app/src/main/java/dev/niels/skidbladnir/NewThreadSettings.kt:336` prints
  `Claude sets the actual threshold. It may be lower.`
- `internal/sessionui/passages_shortcuts.go:96` prints `save Codex feedback zip`.

resolved when a source audit and rendered checks on desktop, cli and phone
find lowercase provider nouns in product copy, as specified in
[design language §4](../design-language.md#4-voice).
