# claude needs a conditional steer

claude code 2.1.334 can accept a message while one turn is running and start it on the next turn. the python agent sdk 0.2.130 exposes no expected turn on streamed input. skid cannot promise that enter steers the displayed turn. the managed worker offers queue while claude is busy and accepts direct input while idle.

on macbook, the duplicate-steer fixture submitted a second identical message after the first appeared in the active root’s journal. native command lifecycle queued it, completed the original root, then started the second message on its own root. its result echoed only its own action uuid. skid has no safe client-side check across that boundary.

resolution requires an atomic provider operation that rejects a changed root before effect. prove two identical inputs bind different native user items on one root, then race its completion and prove refusal without a new turn.

[claude agent sdk](https://code.claude.com/docs/en/agent-sdk/python)
