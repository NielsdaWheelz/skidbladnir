# workflow engine

skid runs trusted local typescript definitions with the t3 workflow implementation from [v0.1.13](https://github.com/pingdotgg/t3code/tree/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/apps/server/src/workflows). the original license is in [license.t3](LICENSE.t3).

`t3/` contains the definition loader, engine, durable steps and waits, store, seven workflow migrations, sqlite client, and their contract declarations. the sql patch preserves t3's transaction behavior with effect 4.1.5. the gateway owns host settings, the selected agent session and deliveries. `engine.ts` connects them on an inherited socket. a saved definition executes with the local operator's access when workflows are enabled.

`build DEST` uses node 26.13.1, the npm lockfile and esbuild. it emits `skid-workflow.mjs` and the license notices of the packages actually bundled. the release supplies its own node executable. the installed host needs neither npm nor a network connection to run a workflow.
