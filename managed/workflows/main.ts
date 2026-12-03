if (process.argv.length === 3 && process.argv[2] === "--version") {
  console.log("skid-workflows/1");
  process.exit(0);
}

if (process.argv.length === 8 && process.argv[2] === "--agent-output") {
  const [, , , archive, action, root, item, digest] = process.argv;
  const { agentOutput } = await import("./agentOutput.ts");
  console.log(JSON.stringify(agentOutput(archive!, action!, root!, item!, digest!)));
  process.exit(0);
}

// Observation never loads a definition or enables the workflow runtime.
if (process.argv[2] === "--receipt" && process.argv.length === 7) {
  const [, , , state, operation, action, target] = process.argv;
  const { DatabaseSync } = await import("node:sqlite");
  const { join } = await import("node:path");
  const db = new DatabaseSync(join(state!, "runs.sqlite"), { readOnly: true });
  try {
    let proof;
    if (operation === "answer") {
      const { answerSignal } = await import("./receipts.ts");
      proof = db.prepare("SELECT 1 FROM workflow_signals WHERE signal_id = ?")
        .get(answerSignal(action!, target!));
    } else if (operation === "cancel") {
      proof = db.prepare(
        "SELECT run_id FROM workflow_runs WHERE run_id = ? AND status = 'cancelled' AND detail = ?",
      ).get(target!, "cancelled by skid action " + action);
    } else if (operation === "start") {
      const rows = db.prepare("SELECT run_id FROM workflow_runs WHERE idempotency_key = ? LIMIT 2")
        .all(action!);
      if (rows.length === 1) proof = rows[0];
    }
    console.log(JSON.stringify({ confirmed: proof !== undefined, run: proof?.run_id }));
  } finally {
    db.close();
  }
  process.exit(0);
}
if (process.argv.length === 3 && process.argv[2] === "--check-output") {
  const { readFileSync } = await import("node:fs");
  const { checkOutput, rejectionText } = await import("./t3/runOutput.ts");
  const { runPromise } = await import("effect/Effect");
  const { isFailure } = await import("effect/Result");
  const { schema, json } = JSON.parse(readFileSync(0, "utf8"));
  if (typeof json !== "string" || json.length > 200_000) {
    console.log(JSON.stringify({ error: "The submitted JSON text exceeds 200000 characters." }));
    process.exit(0);
  }
  const result = await runPromise(checkOutput(schema, json));
  console.log(JSON.stringify(isFailure(result)
    ? { error: rejectionText(result.failure) }
    : { json: JSON.stringify(result.success) }));
  process.exit(0);
}
// A watch read evaluates forge data only. It never opens a workflow database.
if (process.argv.length === 3 && process.argv[2] === "--pull-watch") {
  const { readFileSync } = await import("node:fs");
  const { observePullWatch } = await import("./t3/observePullWatch.ts");
  console.log(JSON.stringify(observePullWatch(JSON.parse(readFileSync(0, "utf8")))));
  process.exit(0);
}
await import("./engine.ts");
