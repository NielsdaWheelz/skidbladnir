// One private worker connection to a stock agent. Only the host can start a turn.
import { createHash, randomUUID } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";
import * as NodeCrypto from "@effect/platform-node/NodeCrypto";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Deferred from "effect/Deferred";
import * as Stream from "effect/Stream";
import * as Exit from "effect/Exit";
import * as Scope from "effect/Scope";
import * as References from "effect/References";
import * as SecureRandom from "effect/crypto/SecureRandom";
import * as FileSystem from "effect/FileSystem";
import * as Path from "effect/Path";
import * as Spawner from "effect/process/ChildProcessSpawner";
import { isAntigravityUserInputRequest } from "t3-antigravity/provider/acp/AntigravityProtocol.ts";
import { makeAntigravityAcpRuntime } from "t3-antigravity/provider/acp/AntigravityAcpSupport.ts";
import { makeAntigravityAcpAdapterFlavor } from "t3-antigravity/orchestration-v2/Adapters/AntigravityAdapterV2.ts";

const services = Layer.merge(NodeServices.layer, NodeCrypto.layer);
const scope = Effect.runSync(Scope.make());
const run = (task) =>
  Effect.runPromise(
    task.pipe(
      Effect.provideService(Scope.Scope, scope),
      Effect.provideService(References.CurrentLoggers, new Set()),
      Effect.provide(services),
    ),
  );
const emit = (value) => process.stdout.write(JSON.stringify(value) + "\n");
let connection;
let opening = false;
let active;
let closing = false;
const decisions = new Map();
const repliesBeingWritten = new Set();
const requestIds = new Set();
const visit = randomUUID();

function policy(options) {
  const settingsPath = path.join(options.home, ".gemini/antigravity-cli/settings.json");
  const settings = JSON.parse(fs.readFileSync(settingsPath, "utf8"));
  if (
    options.billing !== "included" ||
    settings.useG1Credits !== false ||
    settings.auth?.type !== "oauth-personal" ||
    settings.modelProvider ||
    settings.gcp != null ||
    settings.customModelsConfig != null ||
    settings.sandboxProxy != null ||
    settings.permissions != null ||
    settings.allowNonWorkspaceAccess === true ||
    !options.expectedAccount ||
    !/^[a-f0-9]{64}$/.test(options.expectedAccount)
  )
    throw Error("subscriber_funding_unverified");
  if (
    !Array.isArray(settings.trustedWorkspaces) ||
    !settings.trustedWorkspaces.some(
      (workspace) =>
        path.isAbsolute(workspace) && path.resolve(workspace) === fs.realpathSync(options.cwd),
    )
  )
    throw Error("workspace_untrusted");
  // Narrow delegated starts need an externally enforced tool, filesystem and memory grant.
  if (
    options.grant !== "interactive-profile" ||
    settings.enableTerminalSandbox !== true ||
    !["strict", "request-review"].includes(settings.toolPermission)
  )
    throw Error("unsupported_grant");
}
function open(options) {
  for (const p of [options.home, options.executable, options.cwd]) {
    if (typeof p !== "string" || !path.isAbsolute(p)) throw Error("invalid_profile");
  }
  policy(options);
  if (
    createHash("sha256").update(fs.readFileSync(options.executable)).digest("hex") !==
    options.sha256
  )
    throw Error("unqualified_executable");
  return Effect.gen(function* () {
    const childProcessSpawner = yield* Spawner.ChildProcessSpawner;
    const random = yield* SecureRandom.SecureRandom;
    const fileSystem = yield* FileSystem.FileSystem;
    const paths = yield* Path.Path;
    const flavor = makeAntigravityAcpAdapterFlavor({
      profileDirectory: path.join(options.home, ".gemini"),
      random,
      fileSystem,
      path: paths,
      defaultModel: Effect.undefined,
      withProcess: (_close, task) => task,
      makeRuntime: (input) =>
        makeAntigravityAcpRuntime({
          ...input,
          childProcessSpawner,
          // The session's stock tools own approved access. Skid does not serve arbitrary file reads.
          clientFileReads: false,
          sessionSystemPromptAppend: options.instructions,
          spawn: {
            command: options.executable,
            args: [
              "acp",
              "--stdio",
              "--sandbox",
              "--gemini-dir",
              path.join(options.home, ".gemini"),
              "--app-data-dir",
              "antigravity-cli",
              "--include-default-customizations=false",
            ],
            cwd: options.cwd,
            env: {
              HOME: options.home,
              PATH: "/usr/bin:/bin",
              LANG: "C.UTF-8",
              AGY_CLI_DISABLE_AUTO_UPDATE: "true",
              BROWSER: "/usr/bin/false",
            },
            extendEnv: false,
          },
          // The callback runs after the protocol writer acknowledges its write.
          onOutgoingResponse: (requestId) =>
            Effect.sync(() => {
              if (repliesBeingWritten.has(requestId)) {
                emit({
                  event: "answer_written",
                  request: visit + ":" + requestId,
                });
                repliesBeingWritten.delete(requestId);
              }
            }),
          protocolLogging: {
            logOutgoing: true,
            logger: (event) =>
              Effect.sync(() => {
                const packet = event.payload;
                if (
                  active &&
                  event.stage === "decoded" &&
                  packet?._tag === "Request" &&
                  packet.tag === "session/prompt" &&
                  !active.requestId
                ) {
                  active.requestId = "acp:" + visit + ":" + String(packet.id);
                }
              }),
          },
        }),
    });
    const runtime = yield* flavor.makeRuntime({
      cwd: options.cwd,
      ...(options.resume ? { resumeSessionId: options.resume } : {}),
      ownDetachedProcessGroup: false,
    });
    const started = yield* runtime.start();
    if (options.resume && started.sessionId !== options.resume) throw Error("wrong_conversation");
    // The provider must identify the subscriber of THIS execution. A tier, home,
    // saved login or supported authentication method cannot establish that fact.
    const metadata = started.sessionSetupResult._meta?.antigravity;
    // Stock builds currently evidenced by Skid report only tier here. Such builds
    // remain unavailable. The release qualification must record this exact field
    // for an executable before offering its managed launcher.
    const email = metadata?.email;
    if (
      typeof email !== "string" ||
      !email.trim() ||
      createHash("sha256")
        .update(
          "Antigravity\0" +
            fs.realpathSync(path.join(options.home, ".gemini")) +
            "\0" +
            email.trim().toLowerCase(),
        )
        .digest("hex") !== options.expectedAccount
    )
      throw Error("account_unverified");
    if (metadata?.tier?.id !== options.tier || !options.tier) throw Error("tier_unverified");
    const config = started.sessionSetupResult.configOptions ?? [];
    for (const [category, expected] of [
      ["model", options.model],
      ["thought_level", options.effort],
    ]) {
      if (!expected) continue;
      const field = config.find(
        (option) => option.category === category && option.type === "select",
      );
      if (!field) throw Error("selection_unavailable");
      if (field.currentValue !== expected) yield* runtime.setConfigOption(field.id, expected);
      const actual = (yield* runtime.getConfigOptions).find((o) => o.id === field.id);
      if (actual?.currentValue !== expected) throw Error("selection_unverified");
    }
    const thread = started.sessionId;
    yield* runtime.getEvents().pipe(
      Stream.runForEach((event) => {
        if (event._tag === "EventStreamBarrier")
          return Deferred.succeed(event.acknowledge, undefined);
        return Effect.sync(() => {
          if (!active) return;
          if (event._tag === "AssistantItemStarted") {
            active.item = event.itemId;
            active.text = "";
          } else if (event._tag === "ContentDelta" && event.itemId === active.item) {
            const content = event.rawPayload?.update?.content;
            if (content?.type !== "text") {
              active.overflow = true;
              return;
            }
            // T3 bounds display deltas at 65,536 characters. The action receipt
            // requires the original bytes from the same normalized notification.
            const text = content.text;
            active.bytes += Buffer.byteLength(text);
            if (active.bytes > 16 * 1024 * 1024) {
              active.overflow = true;
              return;
            }
            active.text += text;
            emit({
              event: "text",
              action: active.id,
              prompt: active.requestId,
              item: event.itemId,
              text,
            });
          } else if (event._tag === "ToolCallUpdated") {
            if (event.toolCall.status === "completed" || event.toolCall.status === "failed")
              active.tools.delete(event.toolCall.toolCallId);
            else active.tools.add(event.toolCall.toolCallId);
          }
        });
      }),
      Effect.forkIn(scope),
    );
    yield* runtime.handleRequestPermission((request, context) =>
      Effect.promise(async () => {
        if (
          !connection ||
          closing ||
          request.sessionId !== thread ||
          isAntigravityUserInputRequest(request) ||
          requestIds.has(visit + ":" + context.requestId)
        )
          return { outcome: { outcome: "cancelled" } };
        // ACP identifies this session, tool call and JSON-RPC request. It
        // supplies no parent prompt for an asynchronous permission callback.
        const key = visit + ":" + context.requestId;
        const options = request.options.filter(
          (o) => o.kind === "allow_once" || o.kind === "reject_once",
        );
        if (!options.length) return { outcome: { outcome: "cancelled" } };
        requestIds.add(key);
        const result = new Promise((resolve) =>
          decisions.set(key, {
            resolve,
            options,
            nativeId: context.requestId,
          }),
        );
        emit({
          event: "permission",
          thread,
          toolCall: request.toolCall.toolCallId,
          request: key,
          tool: request.toolCall.title ?? "",
          options,
        });
        const choice = await result;
        return {
          outcome:
            choice === null ? { outcome: "cancelled" } : { outcome: "selected", optionId: choice },
        };
      }),
    );
    const effective = yield* runtime.getConfigOptions;
    const selected = (category) =>
      effective.find((o) => o.category === category && o.type === "select")?.currentValue;
    return {
      thread,
      runtime,
      watchPromptOutcome: flavor.watchPromptOutcome,
      options,
      model: selected("model"),
      effort: selected("thought_level"),
    };
  });
}
function reason(error) {
  const text = String(error);
  const known = [
    "account_unverified",
    "tier_unverified",
    "subscriber_funding_unverified",
    "unsupported_grant",
    "workspace_untrusted",
    "invalid_profile",
    "unqualified_executable",
    "wrong_conversation",
    "selection_unavailable",
    "selection_unverified",
  ];
  return known.find((value) => text.includes(value)) ?? "provider_unavailable";
}
async function request(msg) {
  if (msg.op === "open" && !opening && !connection) {
    opening = true;
    try {
      connection = await run(open(msg));
      emit({
        event: "opened",
        thread: connection.thread,
        model: connection.model,
        effort: connection.effort,
      });
    } catch (error) {
      emit({ event: "refused", reason: reason(error) });
      await close();
    }
    return;
  }
  if (msg.op === "close") return close();
  if (!connection || closing) throw Error("not_open");
  if (msg.op === "answer") {
    const pending = decisions.get(msg.request);
    if (
      !pending ||
      !pending.options.some((o) => o.optionId === msg.choice)
    )
      throw Error("stale_permission");
    try {
      policy(connection.options);
    } catch {
      // A provider permission can sit open across a funding or workspace change.
      // Cancel the callback on its own connection without recording an allowed write.
      decisions.delete(msg.request);
      pending.resolve(null);
      emit({ event: "disconnected", thread: connection.thread });
      await close();
      return;
    }
    decisions.delete(msg.request);
    repliesBeingWritten.add(pending.nativeId);
    pending.resolve(msg.choice);
    return;
  }
  if (
    msg.op !== "prompt" ||
    active ||
    decisions.size ||
    repliesBeingWritten.size ||
    typeof msg.action !== "string" ||
    !msg.action ||
    typeof msg.text !== "string" ||
    !msg.text
  )
    throw Error("invalid_prompt");
  try {
    policy(connection.options);
  } catch (error) {
    emit({ event: "refused", action: msg.action, reason: reason(error) });
    return;
  }
  const turn = { id: msg.action, text: "", bytes: 0, overflow: false, tools: new Set() };
  active = turn;
  try {
    const checkOutcome = await run(connection.watchPromptOutcome(connection.thread));
    const result = await run(
      connection.runtime.prompt({ prompt: [{ type: "text", text: msg.text }] }),
    );
    await run(connection.runtime.drainEvents);
    const failure = await run(checkOutcome(result));
    if (!turn.requestId) throw Error("unconfirmed_prompt");
    if (failure) {
      emit({
        event: "failed",
        action: turn.id,
        thread: connection.thread,
        prompt: turn.requestId,
        reason: "provider_error",
      });
      return;
    }
    if (
      turn.overflow ||
      turn.tools.size
    )
      throw Error("unsettled_prompt");
    emit({
      event: "finished",
      action: turn.id,
      thread: connection.thread,
      stopReason: result.stopReason,
      prompt: turn.requestId,
      item: turn.item,
      text: turn.text,
    });
  } catch {
    emit({ event: "unknown", action: turn.id, thread: connection.thread });
    await close();
  } finally {
    active = undefined;
  }
}
async function close() {
  if (closing) return;
  closing = true;
  for (const d of decisions.values()) d.resolve(null);
  decisions.clear();
  await run(Scope.close(scope, Exit.void));
  process.stdin.destroy();
}
const input = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });
for await (const line of input) {
  try {
    const msg = JSON.parse(line);
    request(msg).catch((error) =>
      emit({ event: "refused", action: msg.action, reason: reason(error) }),
    );
  } catch {
    emit({ event: "refused", reason: "invalid_request" });
  }
}
await close();
