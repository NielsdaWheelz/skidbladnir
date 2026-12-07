# peer replies and delegation

a peer can send a reply to its caller. a delegated assignment can also request a durable result. both use an ordinary agent session.

## peer return addresses

- `skid send` and `skid start --stdin` from a skid-launched agent prepend one line, then preserve the original brief byte for byte. example copy is “alice on macbook · `skid reply 9f20ab.UMoh_1iytHZHPl87`”. the command takes the answer on stdin. bob decides whether to use it. `reply` makes one direct managed delivery and adds no reply instruction.
- native tool shells can inherit a stamped `SKID_REPLY_TO`. the calling process must descend from the stamped foreground. for a managed tool shell the cli finds the enrolled local writer in host inventory and verifies its pid and process start identity against the caller’s kernel ancestry. this works with a scrubbed environment. a stale stamp gives one-way delivery. `--reply-to REF` supplies an explicit source for detached callers.
- the address combines a unique machine prefix and 12 bytes of a sha-256 digest. a native digest binds the terminal lifetime and pane. a managed digest binds the app conversation. both bind the provider, pid and process start identity. the recipient resolves exactly one live match and checks it again before writing. the printed address carries no user authority. the composed message has a 32 kib text limit and a 64 kib wire limit. creation and input have separate receipts for a partial start.

`reply` returns its action id. if its response is lost, use `skid send --ref REF --id UUID --observe` with the captured ref and action id. [terminal contract](architecture.md#7-observation-and-agent-control)

## delegated answers

for a local `skid start --delegate --worktree --stdin`, the parent records its current commit when it accepts the task. the child starts there, including unpublished commits and detached heads. other project repositories use the parent's branch when available. a parent in a plain multi-repository worktree passes its selected repositories to the child. the delegated prompt accepts 120,000 utf-16 units after trimming surrounding whitespace. retrying an accepted task reuses its original child and input. delegated tasks on another machine use that machine's project checkout.

jarvis persists a launch uuid and an input uuid before submitting work. the caller chooses direct or queue. a direct message can steer an active turn and share its answer. a queued message receives its own turn. a provider queue id confirms custody. jarvis waits for the accepted user item and receiving turn before it reads the answer. after a lost reply it observes the original uuid.

jarvis invokes the configured skid binary by absolute path. it records the verified result and its wake together, then acknowledges that action's sealed bytes. settled historical delegations retain their stored outcome. drain pending assignments on the installed release before switching. [managed session contract](managed-session-parity.md) · [passage-era job design](https://github.com/NielsdaWheelz/skidbladnir/blob/c438f907/docs/agent-delegation.md)

## native research

for a managed parent, choose a task uuid and save it before submitting. run these commands from that parent. use the same execution machine throughout.

```sh
skid start --delegate --native-assignment --machine macbook --profile antigravity-personal --id "$task_id" --stdin < assignment.json
skid start --delegate --machine macbook --id "$task_id" --observe
```

`assignment.json` carries the whole brief, the files the child can read and the included billing selection. for an enclosed dataset it can be this small.

```json
{"brief":"two transects recorded 8 of 20 and 15 of 30 occupied plots. compare occupancy and explain what can be inferred from these samples.","files":[],"ownConversationTaskControl":true,"billing":"included"}
```

each file has `name`, `sha256` and `contentsBase64`. skid takes the permission and interaction mode from the managed parent. the complete json input fits in 65,536 utf-8 bytes. after a lost submit reply, observe the saved task id. the receipt names the child input id. skid returns the answer inline when the complete parent message fits in 32,768 utf-8 bytes and prompt trimming preserves it exactly. an accepted, steered or queued receipt lets skid acknowledge that inline answer. a queued receipt means the parent’s delivery queue holds the message.

if the answer ends in whitespace the parent would trim, or the message exceeds the byte limit, the wake carries the child’s result and acknowledgement commands. fetch and keep the complete verified bytes before acknowledging them. the child retains its seal until then.
