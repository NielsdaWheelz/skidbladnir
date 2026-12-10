# text fields drop the standard editing keys

problem: no text field in the desktop tui implements the editing vocabulary terminals deliver. the composer's `editKey` (`internal/sessionui/passages_editor.go:1146`) binds about a dozen keys and drops the rest. of roughly 25 other text surfaces only the action form has a movable caret; the rest append and erase at the end. several bind editing chords to app actions.

impact, ghostty on macos with its default config, bytes traced through the compositor's tmux:

- cmd+backspace arrives as `ctrl+u`, cmd+←/→ as `ctrl+a`/`ctrl+e`, option+backspace as `alt+backspace`, ctrl+backspace as `ctrl+h`. the composer drops all of them.
- option+→ arrives as `alt+f` and opens the attachment picker (`passages_shortcuts.go:343`), because reader shortcuts run before the editor (`passages_view.go:1147`). option+← arrives as `alt+b` and does nothing.
- tmux reports ghostty's super as meta, so a cmd chord ghostty does not consume arrives as alt. cmd+c with no terminal selection toggles compaction (`alt+c`, `passages_shortcuts.go:388`); cmd+x withdraws a pending edit (`alt+x`, :373). inferred from source, not pressed.
- in the browser, ctrl+c quits skid from any text field when nothing is busy, including a half-written initial prompt (`keys.go:114`). ctrl+a, ctrl+b, ctrl+e and ctrl+w open actions in the new-session form (`create_prompt.go:542-556`, `create.go:563-644`).
- home and end go to the ends of the draft, not the line (`passages_editor.go:1183`).
- terminal.app sends shift+enter as a plain return, which submits. the composer has no other newline chord (ctrl+j, alt+enter, `\` then enter).
- browser fields and nine pickers erase a rune, not a grapheme (`keys.go:36`).

evidence: code read at `2b141af9`. ghostty `2f1c682` (`src/config/Config.zig:7461-7491` macos text keybinds, `src/input/function_keys.zig:184` ctrl+backspace as `\x08`); tmux `tty-keys.c:1166` (super read as meta); ultraviolet `6c9e17dc`. a probe drove tmux 3.8-skid4 with the compositor's key settings from a stand-in terminal on linux. terminal.app and iterm2 bytes are recalled, not captured. related: [painted carets](painted-carets.md), [approval keyboard reach](approval-keyboard-reach.md), [session extended keys](session-extended-keys.md).

plan: [desktop polish](../desktop-polish.md).

resolved when, in ghostty with default settings, every text field deletes a word back (`alt+backspace`, `ctrl+w`, `ctrl+h`), kills to line start and end (`ctrl+u`, `ctrl+k`), moves by word and line (`alt+b`/`alt+f`, `alt+←/→`, `ctrl+←/→`, `ctrl+a`/`ctrl+e`, home/end on the visual row), yanks (`ctrl+y`), undoes (`ctrl+_`, `ctrl+-`, ghostty's cmd+z) and inserts a newline with `ctrl+j`; no editing chord opens an action while a field has focus; and ctrl+c never discards typed text.
