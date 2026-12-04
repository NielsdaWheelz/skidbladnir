# unexpected character in a new draft

one ghostty rehearsal on `e1b8fe8b` sent `yRead README.md…` to claude. the screen recording first showed an empty composer, then a lone `y`, then the literal paste starting with `R`. the saved conversation matched the screen. this matters because a stray character can change the prompt.

the original `script -qF` recording captured terminal output only. on the same installation, a fresh unwrapped ghostty session kept its draft empty and preserved the entire paste. a separate input-recording run received two complete terminal mode reports ending in `$y`; neither changed the draft. the source of the original byte remains unknown.

if it recurs, capture input and output for the affected surface and the draft revision before pasting. a literal incoming key explains an edit. a draft change from a terminal response or without an input event calls for a fix at the decoder or editor with an exact-byte replay. removing leading letters from prompts would corrupt intentional text.
