# live passage workflow

the [implementation spec](../terminal-passages.md) puts passage actions inside the managed conversation. ordinary mac drag keeps copy and focus. option-drag saves from a finished reply. both clients get exact conversation jumps and a choice of model for child questions.

| precedent | equivalent after the skid cutover |
| --- | --- |
| t3 lets you cite a reply, return to it, steer or queue, and start a side chat. [composer](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/docs/user/composer.md) · [side chats](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/docs/user/thread-sidebar.md#side-chats) | save a passage, press `q`, type, then enter to send or tab to queue during a turn. click its number to return. `a` starts a child. |
| opencode sends a quote and comment while keeping the main draft. [release notes](https://github.com/anomalyco/opencode/releases/tag/v2.2.5) | press `n`, write the note, then enter. the main draft stays where you left it. |
| vs code can start a side chat with history through the selected reply. [side questions](https://code.visualstudio.com/docs/agents/run/sessions/manage-sessions#ask-side-questions) | press `a`, choose the agent and model, check **include chat**, inspect the range, then enter on your question. |
| herdr collects several annotated passages into one message. [plugin guide](https://github.com/plannotator/herdr-annotate#annotate-terminal-text) | press `n` on the first passage, type, escape, then `n` on the next. send both comments together. |

the owner deferred the physical mac and android journeys and requested cleanup. the temporary tests were removed after automated and live verification. detached mac tests exercised exact provider bindings and context transfer in both directions. claude steering was observed both in the original turn and in the next turn, with each action recorded once. fleet cutover and physical input verification remain open. see [fleet cutover](passage-collection-cutover.md), [android acceptance](android-passages.md) and [capacity refusal](terminal-passages-capacity.md).
