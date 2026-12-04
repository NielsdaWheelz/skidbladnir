import * as Effect from "effect/Effect";
import * as Schema from "effect/Schema";

import { IsoDateTime, NonNegativeInt, PositiveInt, TrimmedNonEmptyString } from "./baseSchemas.ts";

export const ThreadPullRequestKey = Schema.Struct({
  host: TrimmedNonEmptyString,
  repository: TrimmedNonEmptyString,
  number: PositiveInt,
});

export type ThreadPullRequestKey = typeof ThreadPullRequestKey.Type;

export const ThreadPullRequestWatch = Schema.Struct({
  startedAt: IsoDateTime,
  headSha: Schema.NullOr(TrimmedNonEmptyString),
  failedChecks: Schema.Array(TrimmedNonEmptyString),
  passed: Schema.Boolean,
  passedChecks: Schema.Array(TrimmedNonEmptyString).pipe(
    Schema.withDecodingDefault(Effect.succeed([])),
  ),
  /**
   * Marks one wake owed once every check has finished: the checks still pending when the required
   * ones passed early, or the failed ones while a failure keeps the required ones from passing.
   */
  owedChecks: Schema.optional(Schema.Array(TrimmedNonEmptyString)),
  /** Approval holds keyed by workflow run URL, or check name when no run URL is known. */
  awaitingApproval: Schema.optional(Schema.Array(TrimmedNonEmptyString)),
  /** The agent was told checks await approval on this head, so later ones stay quiet. */
  approvalAnnounced: Schema.optional(Schema.Boolean),
  /** A close or merge already announced while the final comment page was unavailable. */
  terminalNotice: Schema.optional(Schema.Literals(["closed", "merged"])),
  remarksThrough: IsoDateTime,
  /** Latest id and version at remarksThrough, so equal-time arrivals and edits are observable. */
  remarkIds: Schema.Array(TrimmedNonEmptyString),
  /** Versions observed during this watch, including remarks already present when it started. */
  remarkVersions: Schema.optional(Schema.Record(Schema.String, Schema.String)),
  conflicting: Schema.Boolean,
  rebaseRequired: Schema.optional(Schema.Boolean),
  /** Last removal seen; null after an empty read, absent before the first read. */
  mergeQueueRemovalId: Schema.optional(Schema.NullOr(TrimmedNonEmptyString)),
  /** Older watches counted comment-only wakes. New observations keep this zero. */
  wakes: NonNegativeInt,
  /**
   * What is already on the pull request is recorded, not reported: conflicts on the first read, and
   * checks on the first read that can be trusted to show them (one with a head and a full check read).
   */
  awaitingBaseline: Schema.optional(Schema.Literals(["all", "checks"])),
  /**
   * When the head was first read without any check, until a check shows up or the agent is told
   * none did. Null once either happened; absent on watches saved before it existed.
   */
  checksAwaitedSince: Schema.optional(Schema.NullOr(IsoDateTime)),
  /**
   * Whether the host was still running checks on the head at the last read. Only then does the
   * watch keep its thread waiting; absent on watches not read since it existed.
   */
  checksPending: Schema.optional(Schema.Boolean),
  /** How long the watch holds its thread. Absent means until every check finished. */
  until: Schema.optional(Schema.Literal("merged")),
});
export type ThreadPullRequestWatch = typeof ThreadPullRequestWatch.Type;
