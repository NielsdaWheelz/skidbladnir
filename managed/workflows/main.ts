if (process.argv.length === 3 && process.argv[2] === "--version") {
  console.log("skid-workflows/1");
  process.exit(0);
}
// A lost acknowledgment is recovered from the same durable native operation. Reading
// it never loads a definition or activates an engine on a machine where workflows are off.
if (process.argv[2] === "--receipt" && process.argv.length === 7) {
  const [, , , state, operation, action, run] = process.argv;
  const { DatabaseSync } = await import("node:sqlite");
  const { join }=await import("node:path");
  const db = new DatabaseSync(join(state!, "runs.sqlite"), {readOnly:true});
  try {
    let proof;
    if (operation === "answer") {
      proof = db.prepare("SELECT 1 FROM workflow_signals WHERE signal_id = ?").get("skid-answer/"+action);
    } else if (operation === "cancel") {
      proof = db.prepare("SELECT run_id FROM workflow_runs WHERE run_id=? AND status='cancelled' AND detail=?").get(run!, "cancelled by skid action "+action);
    } else if (operation === "start") {
      const rows=db.prepare("SELECT run_id FROM workflow_runs WHERE idempotency_key=? LIMIT 2").all(action!);
      if (rows.length===1) proof=rows[0];
    }
    console.log(JSON.stringify({confirmed:proof!==undefined,run:proof?.run_id}));
  } finally { db.close(); }
  process.exit(0);
}
await import("./engine.ts");
