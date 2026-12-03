// The gateway owns this process and its private channel. Workflow definitions
// keep their normal stdout, stderr and native TypeScript module semantics.
import * as NodeCrypto from "@effect/platform-node/NodeCrypto";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as Effect from "effect/Effect";
import * as Duration from "effect/Duration";
import * as Option from "effect/Option";
import * as Result from "effect/Result";
import { WebhookRequest } from "./t3/triggers.ts";
import { outputSchemaProblem } from "./t3/runOutput.ts";
import { agentOutput } from "./agentOutput.ts";
import * as Layer from "effect/Layer";
import * as SqlClient from "effect/sql/SqlClient";
import * as Schema from "effect/Schema";
import { randomUUID } from "node:crypto";
import { Socket } from "node:net";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { answerSignal, questionTarget } from "./receipts.ts";
import * as Engine from "./t3/WorkflowEngine.ts";
import * as Runtime from "./t3/WorkflowRuntime.ts";
import { WorkflowAgents, WorkflowAgentError, AgentResult, AgentTurn } from "./t3/WorkflowAgents.ts";
import { WorkflowForge, WorkflowForgeError, unavailable } from "./t3/WorkflowForge.ts";
import { issueRows, pullRequestRows } from "./forge.ts";
import { Workflows } from "./t3/Workflows.ts";
import * as Database from "./t3/nodeSqliteClient.ts";
import runs from "./t3/migrations/110_Workflows.ts";
import skipped from "./t3/migrations/113_WorkflowSkippedRuns.ts";
import indexes from "./t3/migrations/114_WorkflowRunIndexes.ts";
import tags from "./t3/migrations/115_WorkflowRunTags.ts";
import sender from "./t3/migrations/117_WorkflowMailSender.ts";
import pools from "./t3/migrations/118_WorkflowPools.ts";
import subjects from "./t3/migrations/119_WorkflowRunSubject.ts";

const root = process.argv[2];
if (!root || process.argv.length !== 3) throw new Error("workflow state directory required");
const wire = new Socket({ fd: 3, readable: true, writable: true });
const lines = createInterface({ input: wire });
const send = (data: unknown) => wire.write(JSON.stringify(data) + "\n");

type ObjectValue = Record<string, unknown>;
function record(value: unknown): ObjectValue {
  if (value === null || typeof value !== "object" || Array.isArray(value)) throw new Error("expected an object");
  return value as ObjectValue;
}
function string(value: unknown): string {
  if (typeof value !== "string" || value.length === 0) throw new Error("expected text");
  return value;
}
const pending = new Map<string, { resolve: (value: unknown) => void; reject: (error: Error) => void }>();
function host<A>(op: string, input: unknown, decode: (value: unknown) => A) {
  return Effect.tryPromise({
    try: (signal) => new Promise<A>((resolve, reject) => {
      const id = randomUUID();
      const abort = () => {
        pending.delete(id);
        send({ cancel: id });
        reject(new Error("workflow step cancelled"));
      };
      signal.addEventListener("abort", abort, { once: true });
      pending.set(id, { resolve(value) {
        signal.removeEventListener("abort", abort);
        try { resolve(decode(value)); } catch (e) { reject(e); }
      }, reject(error) { signal.removeEventListener("abort",abort); reject(error); } });
      send({ agent:id, op, input });
    }),
    catch: (e) => new WorkflowAgentError({ reason: e instanceof Error ? e.message : String(e) }),
  });
}

const agents = Layer.succeed(WorkflowAgents, WorkflowAgents.of({
  start: (input) => {
    if (input.outputSchema === undefined) return host("start", input, Schema.decodeUnknownSync(AgentTurn));
    const text = input.prompt.trim();
    const problem = ["/compact", "/logout"].includes(text.toLowerCase()) || /^\/goal(?:\s|$)/u.test(text)
      ? "A command cannot be asked for a result. Ask for it in a message."
      : outputSchemaProblem(input.outputSchema);
    if (problem) return Effect.fail(new WorkflowAgentError({ reason: problem }));
    return host("start", input, Schema.decodeUnknownSync(AgentTurn));
  },
  result: (turn, options) => host("result", { turn, quietMs:options?.quiet === undefined ? undefined : Duration.toMillis(options.quiet) }, Schema.decodeUnknownSync(AgentResult)),
  interrupt: (turn) => host("interrupt", turn, Schema.decodeUnknownSync(Schema.Literals(["stopped","ended"]))),
}));

const trackerError = (error: WorkflowAgentError) => new WorkflowForgeError({ reason: error.reason });
const forge = Layer.succeed(WorkflowForge, WorkflowForge.of({
  issues: { ...unavailable.issues, list: query => host("forge.issues.list", query, issueRows).pipe(Effect.mapError(trackerError)) },
  pullRequests: { ...unavailable.pullRequests, list: query => host("forge.pullRequests.list", query, pullRequestRows).pipe(Effect.mapError(trackerError)) },
}));

const program = Effect.gen(function*() {
  const sql = yield* SqlClient.SqlClient;
  yield* sql.withTransaction(Effect.gen(function*() {
    yield* sql`CREATE TABLE IF NOT EXISTS skid_workflow_migrations (name TEXT PRIMARY KEY)`;
    for (const [name, apply] of Object.entries({ runs, skipped, indexes, tags, sender, pools, subjects })) {
      const known = yield* sql`SELECT name FROM skid_workflow_migrations WHERE name=${name}`;
      if (known.length === 0) {
        yield* apply;
        yield* sql`INSERT INTO skid_workflow_migrations (name) VALUES (${name})`;
      }
    }
    yield* sql`CREATE TABLE IF NOT EXISTS skid_workflow_opened_items (
      trigger_id TEXT NOT NULL REFERENCES workflow_triggers(trigger_id) ON DELETE CASCADE,
      url TEXT NOT NULL,
      PRIMARY KEY (trigger_id, url)
    ) WITHOUT ROWID`;
  }));
  const directory = join(root, "definitions");
  const gated = yield* Runtime.gate(Runtime.make(
    Effect.succeed(definitions => Engine.layer(definitions).pipe(Layer.provide(Layer.merge(agents, forge)))),
    directory,
    sql`SELECT 1 FROM workflow_runs LIMIT 1`.pipe(Effect.map(rows => rows.length > 0), Effect.orDie),
  ), directory);
  const run = Effect.runPromiseWith(gated.context);
  function command(op: string, args: ObjectValue) {
    return Effect.gen(function*() {
      const service = yield* Workflows;
      const defs = yield* Runtime.WorkflowDefinitions;
      switch (op) {
        case "enable": yield* gated.turn(args.enabled === true); return { enabled: args.enabled === true };
        case "hooks": return { hooks: yield* service.hooks };
        case "deliver": {
          const request = record(args.request);
          if (typeof request.body !== "string") throw new Error("expected webhook bytes");
          const body = new TextDecoder().decode(Buffer.from(request.body, "base64"));
          const result = yield* service.deliver({
            hookId: string(args.hookId), token: string(args.token),
            request: Schema.decodeUnknownSync(WebhookRequest)({ ...request, body }),
          }).pipe(Effect.result);
          if (Result.isFailure(result)) {
            if (result.failure._tag === "WorkflowHookBusyError") return { error: "rate_limited" };
            if (result.failure._tag === "WorkflowInputError") return { error: "invalid_request", problem: result.failure.problem };
            return { error: "internal_error" };
          }
          return Option.isSome(result.success) ? { runId: result.success.value.runId } : { error: "hook_not_found" };
        }
        case "snapshot": {
          const files = yield* defs.read;
          const list = yield* service.list();
          const visible = yield* service.questions;
          const waits = yield* sql<{run_id:string;name:string;token:string;opened_at:string}>`
            SELECT run_id,name,token,opened_at FROM workflow_waits
            WHERE request_json IS NOT NULL AND signalled_at IS NULL`;
          const tokens = new Map(waits.map(w => [JSON.stringify([w.run_id,w.name,w.opened_at]),w.token]));
          const questions = visible.flatMap(q => {
            const token=tokens.get(JSON.stringify([q.runId,q.name,q.askedAt]));
            return token===undefined ? [] : [{...q,token}];
          });
          return {
            files: files.files.map(({name, workflows, problems}) => ({name,workflows,problems})),
            problems: files.problems,
            runs: list.map(({runId, workflow, title, status, detail, updatedAt}) => ({runId, workflow, title, status, detail, updatedAt})),
            questions,
          };
        }
        case "definition": {
          const files = yield* defs.read;
          const found = files.files.find(f => f.name === string(args.file));
          if (!found) throw new Error("workflow definition not found");
          return found;
        }
        case "save": return yield* defs.save(string(args.file), string(args.source));
        case "remove": return yield* defs.remove(string(args.file));
        case "start": return yield* service.start(string(args.workflow), args.input ?? {}, {
          idempotencyKey: string(args.action),
          ...(args.version === undefined ? {} : {version: Schema.decodeUnknownSync(Schema.Int)(args.version)}),
        });
        case "get": return yield* service.get(string(args.run));
        case "agent-output":
          return agentOutput(string(args.archive), string(args.action), string(args.root), string(args.item), string(args.digest));
        case "answer": {
          const run = string(args.run);
          const token = string(args.token);
          const signal = answerSignal(string(args.action), questionTarget(run, token));
          yield* service.answer(
            run,
            string(args.question),
            Schema.decodeUnknownSync(Schema.Json)(args.value),
            undefined,
            { token, signal },
          );
          return {};
        }
        case "resume": yield* service.resume(string(args.run)); return {};
        case "cancel": {
          const target=string(args.run);
          const reason="cancelled by skid action "+string(args.action);
          yield* service.cancel(target,reason);
          const confirmed=yield* sql`SELECT 1 FROM workflow_runs WHERE run_id=${target} AND status='cancelled' AND detail=${reason}`;
          if(confirmed.length!==1) throw new Error("the run had already ended");
          return {};
        }
        default: throw new Error("unknown workflow command");
      }
    });
  }
  yield* Effect.promise(() => new Promise<void>(resolve => {
    lines.on("line", line => {
      let message: ObjectValue;
      try { message = record(JSON.parse(line)); } catch { wire.destroy(); return; }
      if (typeof message.reply === "string") {
        const call = pending.get(message.reply);
        if (call) {
          pending.delete(message.reply);
          if (typeof message.error === "string") call.reject(new Error(message.error));
          else call.resolve(message.result);
        }
        return;
      }
      if (typeof message.id !== "string" || typeof message.op !== "string") {wire.destroy();return;}
      const id = message.id;
      const args = message.args === undefined ? {} : record(message.args);
      void run(command(message.op, args)).then(
        result => send({id,result}),
        e => send({id,error:e instanceof Error ? e.message : String(e)}),
      );
    });
    lines.once("close", () => {
      for (const [id, call] of pending) {pending.delete(id); call.reject(new Error("workflow gateway disconnected"));}
      resolve();
    });
  }));
});

await Effect.runPromise(Effect.scoped(program).pipe(Effect.provide(Layer.mergeAll(
  Database.layer({filename:join(root, "runs.sqlite")}), NodeServices.layer, NodeCrypto.layer,
))));
