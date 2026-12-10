# an unsettled launch receipt can outlive its original terminal

an exact launch observation can remain `unknown` after a native birth succeeded and its tmux server retired. the receipt preserves the historical effect, and the browser keeps the journal pending because the launch has no current binding.

observed on macbook with v0.41.5 on december 10, 2026. draft `…7c02cf41` had a matching birth and receipt, a retired tmux lifetime, and no pending first input or attachments. the journal was archived intact after checking those facts. the gateway ledger still reports the original operation as unresolved. the rollout and journal reconciliation were recorded in [#567](https://github.com/NielsdaWheelz/skidbladnir/pull/567).

resolved when an exact observation can distinguish a proved historical launch whose terminal ended from a launch whose effect is genuinely unknown, and the browser can settle its journal without reissuing the launch or any input.
