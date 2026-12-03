import { DatabaseSync } from "node:sqlite";

// A typed return belongs to the original authored message, including its frozen input digest.
export function agentOutput(archive: string, action: string, root: string, item: string, digest: string) {
  const db = new DatabaseSync(archive, { readOnly: true });
  try {
    const row = db.prepare(
      "SELECT w.value_json FROM workflow_outputs w JOIN authored a USING(action) WHERE a.action=? AND a.turn=? AND a.item=? AND w.digest=?",
    ).get(action, root, item, digest);
    if (!row) throw new Error("workflow input binding changed");
    if (typeof row.value_json === "string") return { output: JSON.parse(row.value_json) };
    const latest = db.prepare("SELECT turn FROM messages WHERE role IN ('assistant','user') ORDER BY sequence DESC LIMIT 1").get();
    return { latest: latest?.turn };
  } finally {
    db.close();
  }
}
