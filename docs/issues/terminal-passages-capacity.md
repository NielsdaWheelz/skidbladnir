# retry after a model refuses the first question

claude can record a child question and then reject it before inference. a revised question sent into the same native thread still includes the rejected input. the worker reports the capacity refusal and keeps the original input receipt. a shorter question after this outcome still needs a fresh native thread in the same skid child.

on macbook, claude code 2.1.334 with `claude-haiku-4-5-20251001` returned `terminal_reason=prompt_too_long` and api status 400 for an 833,388-byte synthetic input. a 43-byte query in the same native session returned the same refusal. the initial refusal reported zero inference tokens. native sdk rewind restores files. it does not truncate a conversation.

the current sdk client, receiver, editor epoch and worker history belong to one native thread. swapping the sdk client alone would invalidate the child's bound target and could misattribute the earlier receipt. the earlier provider history should remain inspectable. a safe retry needs a verified new backing thread or a native preflight that proves the exact first input fits before appending it.

resolution requires one skid child, one recorded failed first attempt, a shorter revised action accepted exactly once after reconnect, and both original custody and destination account/model still verifiable. repeat with a lost launch or admission response.
