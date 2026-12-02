# live passage workflow

desktop currently asks the user to open a second view and select the words again. its citation shows retained lines. the android review screen has the same limitation. the native historical fork also ties a side question to the source settings.

the [implementation spec](../terminal-passages.md) replaces that path. ordinary mac drag keeps copy and focus. option-drag saves from a finished reply. both clients get real conversation jumps and a choice of model for child questions.

| precedent | equivalent after the skid cutover |
| --- | --- |
| t3 lets you cite a reply, return to it, steer or queue, and start a side chat. [composer](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/docs/user/composer.md) · [side chats](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/docs/user/thread-sidebar.md#side-chats) | save a passage, press `q`, type, then enter to send or tab to queue during a turn. click its number to return. `a` starts a child. |
| opencode sends a quote and comment while keeping the main draft. [release notes](https://github.com/anomalyco/opencode/releases/tag/v2.2.5) | press `n`, write the note, then enter. the main draft stays where you left it. |
| vs code can start a side chat with history through the selected reply. [side questions](https://code.visualstudio.com/docs/agents/run/sessions/manage-sessions#ask-side-questions) | press `a`, choose the agent and model, check **include chat**, inspect the range, then enter on your question. |
| herdr collects several annotated passages into one message. [plugin guide](https://github.com/plannotator/herdr-annotate#annotate-terminal-text) | press `n` on the first passage, type, escape, then `n` on the next. send both comments together. |

close after the spec’s mac and physical android journeys, exact provider bindings, verified context transfer and hard-cut checks pass. at the cut, abandon legacy passage state, drafts and unfinished review sends. implementation is under test. see [fleet cutover](passage-collection-cutover.md), [claude steering](claude-conditional-steer.md) and [capacity refusal](terminal-passages-capacity.md).
