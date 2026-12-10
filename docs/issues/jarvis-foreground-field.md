# jarvis must accept `foreground` before skid releases

- problem: skid's inventory rows replaced `activeCommand` with `foreground`, on the row (`fleetclient.Session`) and on each `rawPanes` entry (`api.RawPane`). jarvis validates `skid ... --json` rows with closed pydantic models (`extra="forbid"`): `AgentTerminal` and `_RawPane` in `src/jarvis/agent_tools.py`.
- impact: the first row or pane with a running program fails validation on every jarvis inventory read. the key is omitted when empty, so the failure is intermittent.
- fix: the companion patch adds `foreground: str | None = None` to both models and drops `activeCommand`. jarvis deploys it before skid's bar release (desktop-bar §10.1, cut 16).
- resolved when: jarvis on every host carries the patch, and `skid list --json` with a skid shell running `sleep 600` parses in jarvis.
