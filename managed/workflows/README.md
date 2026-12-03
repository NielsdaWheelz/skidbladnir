# workflow engine

skid runs trusted local typescript definitions with the t3 workflow implementation from [v0.1.13](https://github.com/pingdotgg/t3code/tree/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/apps/server/src/workflows). the original license is in [license.t3](../src/skid_managed/LICENSE.t3).

`t3/` contains the definition loader, engine, durable steps and waits, store, seven workflow migrations, sqlite client, and their contract declarations. the sql patch preserves t3's transaction behavior with effect 4.1.5. each workflow project selects its default provider and model from a live session in that folder. a workflow can also name its model explicitly. the gateway owns these settings, the selected agent session and deliveries. `engine.ts` connects them on an inherited socket. a saved definition executes with the local operator's access when workflows are enabled.

`build DEST` uses node 26.13.1, the npm lockfile and esbuild. it emits `skid-workflow.mjs` and the license notices of the packages actually bundled. the release supplies its own node executable. the installed host needs neither npm nor a network connection to run a workflow.

a linked agent step takes a fleet machine handle in `environment`, or in `thread: {threadId, environment}` to continue a conversation. a new thread uses the destination project's selected provider and model. pass `model` when that folder has no default. the origin keeps the run and its checkpoints. the destination owns the agent input, result and cancellation. removing the fleet member withdraws access to all three.

a typed agent step gives the selected provider a scoped `t3_submit_output` tool. the native call identifies its conversation and turn. the bundled t3 validator checks the submitted json against that step’s schema and returns correction details to the agent. the accepted value stays with the original input in the app conversation. the assistant’s ordinary reply stays available separately.

a registered github project uses its checkout’s `gh` account to list issues and pull requests. an opened trigger starts once per matching url seen after activation. a poll can see at most 100 results. openings outside that page can be missed. skid keeps each handled url in the workflow database because github can index an older opening after a newer one. a local agent step with an explicit issue shows its verified link on the conversation. if the tracker cannot confirm it, the agent turn still runs.

a workflow with a `t3.webhook` trigger has a secret http path. `skid workflow hooks --machine NAME` lists enabled hooks. prepend the gateway address to the path. a retry with the same delivery id returns the same run. each hook admits 60 new runs per minute and requests up to 1 mib. set `webhooksDisabled` to true in the machine’s private `workflows/settings.json` to turn off inbound triggers while local workflows continue.

when a definition cannot load, ordinary sessions remain available. the workflow control shows the definition directory. pause workflows, edit the file there, then enable them again. a leading dot keeps a definition out of the loader. the gateway retries an unexpected exit once within a minute and holds a recurring startup failure for repair. durable steps resume from their saved checkpoints.
