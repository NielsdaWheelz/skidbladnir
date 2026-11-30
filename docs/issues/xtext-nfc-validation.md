# session objectives reject some valid nfc text

`validateObjective` in `internal/sessions/validation.go` uses
`norm.NFC.IsNormalString` from x/text v0.41. its stream-safe handling and its
treatment of backward-combining starters reject some already-normalized
objectives. a creation then answers 422 `ObjectiveInvalid`.

to reproduce, post `{"kind":"terminal","cwd":"~","objective":"sᬵ̩́"}` to
`/v1/sessions`. x/text transforms the objective into `śᬵ̩`. plain nfc keeps
the submitted text. a second case is u+00e1 followed by thirty u+0301 marks.
a scratch gateway at `8772799` accepted the first string as a group label on
2026-10-22.

resolved when creation accepts both objectives and returns their original
bytes, while still rejecting decomposed text. group and profile admission
already share `internal/nfc.Normalize`.
