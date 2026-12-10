# native claude misses a waiting question and an idle session

on december 10, 2026 around 18:58 utc, skid v0.41.4 recognized activity on two of six native claude 2.1.341 panes on desktop. the other four were unknown. all six provider registry records matched the live pid and process start.

- `t-b4cd83060645751f` showed an 80×24 selection form. claude reported `waiting` with `waitingFor` set to `input needed`. skid reported `layout_unknown` and two `skid terminal wait --state needs-input --timeout 2s` calls timed out. the live footer started with the navigation keys. skid expects “Enter to select” at column zero and a “Chat about this” row. [question detector](../../internal/agentcontrol/claude_families.go)
- `t-7d88845ff4c0b6a8` had an empty composer and a named context in its footer. claude reported idle. the extra footer label prevented skid from establishing idle. two more partial readings had waiting shell panels. a surviving shell alone does not establish whether the main turn is idle. [composer detector](../../internal/agentcontrol/claude_composer.go)

at 19:00:13 utc a second fleet read followed by each profile's `claude agents --json` matched all six process and session ids. claude reported idle, waiting for input, and busy twice on the four unknown rows. the two busy rows had shell panels. the other two rows agreed on idle. reproduce with `skid info HANDLE --explain --json=screen/2` and the same profile's provider listing. the existing [process-bound reader](../../internal/agentruntime/conversation.go) already resolves the session id.

resolved when idle, busy and waiting agree with the bound provider session across these layouts, the input wait fires on the visible question, and a changed foreground or stale record supplies no activity or input authority. classify the exact dialog and safe typing from the current pane.

the candidate passed the stock native claude pane and guarded-input rehearsals with a local model. installed provider and paired-client journeys remain open. [rehearsal evidence](../session-status.md#rehearsal-and-fleet-evidence)

the real cli wait passed on a held question and timed out on busy sessions and menus. after separating the metadata signal from recovery and avoiding duplicate pane checks, the final ten connected transitions were within 263 ms. a paired phone run remains open.
