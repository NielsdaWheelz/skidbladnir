import * as Schema from "effect/Schema";

import { IsoDateTime, NonNegativeInt, PositiveInt, ProjectId, TrimmedNonEmptyString } from "./baseSchemas.ts";

import { PullRequestActor, PullRequestLabel, PullRequestReaction, PullRequestState } from "./pullRequest.ts";

/**
 * Which tracker an issue lives in. Git hosts reuse their `SourceControlProviderKind` spelling
 * (`github`, `gitlab`); standalone trackers get their own (`linear`, `jira`). Branded apart from
 * the source control kind because the two sets are not the same: Bitbucket is a git host with no
 * tracker, and Linear is a tracker with no git host.
 */
export const IssueTrackerKind = TrimmedNonEmptyString.check(
  Schema.isMaxLength(64),
  Schema.isPattern(/^[a-z][a-z0-9-]*$/),
).pipe(Schema.brand("IssueTrackerKind"));

export type IssueTrackerKind = typeof IssueTrackerKind.Type;

export const IssueActor = PullRequestActor;

export type IssueActor = typeof IssueActor.Type;

export const IssueLabel = PullRequestLabel;

export type IssueLabel = typeof IssueLabel.Type;

/**
 * Where an issue stands: the tracker's own name for the state ("In Review", "Closed as not
 * planned"), which is what people read and what a move is asked for by, and the category every
 * tracker has, which only filters and colours key off. Nothing moves an issue to "open" or
 * "closed": it moves to one of the states its `IssueDetail.states` lists.
 */
export const IssueStateCategory = Schema.Literals(["open", "closed"]);

export type IssueStateCategory = typeof IssueStateCategory.Type;

export const IssueState = Schema.Struct({
  category: IssueStateCategory,
  name: TrimmedNonEmptyString,
  /** How a closed state ended, where the tracker says: `completed`, or its word for not done. */
  closeReason: Schema.optional(TrimmedNonEmptyString),
});

export type IssueState = typeof IssueState.Type;

/** What a listing asks for: either category, or both. */
export const IssueListState = Schema.Literals(["all", "open", "closed"]);

export type IssueListState = typeof IssueListState.Type;

export const IssueReaction = PullRequestReaction;

export type IssueReaction = typeof IssueReaction.Type;

/**
 * Addresses one issue: `scope` is the tracker's own container (`owner/repo`, a team key) and
 * `key` the issue's native id in it. `host` is absent for the kind's public host. `projectId`
 * names the project whose credentials serve the read, which need not own the issue.
 */
export const IssueRef = Schema.Struct({
  projectId: ProjectId,
  tracker: IssueTrackerKind,
  host: Schema.optional(TrimmedNonEmptyString),
  scope: TrimmedNonEmptyString,
  key: TrimmedNonEmptyString,
});

export type IssueRef = typeof IssueRef.Type;

/** One row of a listing. Carries everything a list needs and nothing a detail needs. */
export const IssueSummary = Schema.Struct({
  tracker: IssueTrackerKind,
  host: TrimmedNonEmptyString,
  scope: TrimmedNonEmptyString,
  key: TrimmedNonEmptyString,
  /** How the tracker writes the key for people: `#123` on a git host, `ENG-123` on Linear. */
  displayKey: TrimmedNonEmptyString,
  title: TrimmedNonEmptyString,
  url: TrimmedNonEmptyString,
  author: Schema.NullOr(IssueActor),
  state: IssueState,
  createdAt: IsoDateTime,
  updatedAt: IsoDateTime,
  closedAt: Schema.NullOr(IsoDateTime),
  assignees: Schema.Array(IssueActor),
  labels: Schema.Array(IssueLabel),
  commentCount: NonNegativeInt,
});

export type IssueSummary = typeof IssueSummary.Type;

export const IssueListEntry = Schema.Struct({
  ...IssueSummary.fields,
  projectId: ProjectId,
  projectTitle: TrimmedNonEmptyString,
});

export type IssueListEntry = typeof IssueListEntry.Type;

export const IssueComment = Schema.Struct({
  id: TrimmedNonEmptyString,
  author: Schema.NullOr(IssueActor),
  body: Schema.String,
  createdAt: IsoDateTime,
  url: Schema.NullOr(Schema.String),
  /** Absent from a tracker with no reactions, which differs from none on this comment. */
  reactions: Schema.optional(Schema.Array(IssueReaction)),
});

export type IssueComment = typeof IssueComment.Type;

/**
 * Something that happened to an issue that nobody wrote words for: it was closed, labelled,
 * assigned, renamed. Kinds are the common vocabulary; a tracker drops what it cannot map rather
 * than guessing.
 */
export const IssueEventKind = Schema.Literals([
  "closed",
  "reopened",
  "labeled",
  "unlabeled",
  "assigned",
  "unassigned",
  "renamed",
  "referenced",
  "state-changed",
]);

export type IssueEventKind = typeof IssueEventKind.Type;

export const IssueEventReference = Schema.Struct({
  repository: TrimmedNonEmptyString,
  number: PositiveInt,
  kind: Schema.Literals(["issue", "pull-request"]),
  url: TrimmedNonEmptyString,
});

export type IssueEventReference = typeof IssueEventReference.Type;

export const IssueEvent = Schema.Struct({
  id: TrimmedNonEmptyString,
  kind: IssueEventKind,
  actor: Schema.NullOr(IssueActor),
  createdAt: IsoDateTime,
  /** What the event was about, where it has a subject: a label name, a login, a new title. */
  detail: Schema.NullOr(TrimmedNonEmptyString),
  /** The issue or change request a `referenced` event came from, so a surface can open it. */
  reference: Schema.optional(IssueEventReference),
});

export type IssueEvent = typeof IssueEvent.Type;

/** A change request the tracker says closes or mentions this issue. */
export const IssueLinkedPullRequest = Schema.Struct({
  repository: TrimmedNonEmptyString,
  number: PositiveInt,
  title: TrimmedNonEmptyString,
  url: TrimmedNonEmptyString,
  state: PullRequestState,
  isDraft: Schema.Boolean,
  /** Merging it closes this issue, rather than only citing it. */
  closesIssue: Schema.Boolean,
});

export type IssueLinkedPullRequest = typeof IssueLinkedPullRequest.Type;

/**
 * What a tracker can do at all, so a surface never offers an action that would fail. The
 * service refuses a call outside these before it reaches the driver.
 */
export const IssueCapabilities = Schema.Struct({
  create: Schema.Boolean,
  /** Title and body can be rewritten after filing. */
  edit: Schema.Boolean,
  comment: Schema.Boolean,
  labels: Schema.Boolean,
  assignees: Schema.Boolean,
  /** Reactions can be read and written on the issue and its comments. */
  reactions: Schema.Boolean,
  /** The scope offers starting points for a new issue. */
  templates: Schema.Boolean,
  /** The tracker reports linked change requests of its own accord. */
  linkedPullRequests: Schema.Boolean,
  /** State changes arrive as events beside the comments, not only as comments. */
  events: Schema.Boolean,
  /** The tracker narrows a listing by free text itself. */
  search: Schema.Boolean,
});

export type IssueCapabilities = typeof IssueCapabilities.Type;

/**
 * What the signed-in account may do with this issue, which `capabilities` says nothing about.
 * A permission the tracker reports nothing about is granted, so a refusal comes from the
 * tracker, which says why, rather than from a missing control.
 */
export const IssueViewerPermissions = Schema.Struct({
  setState: Schema.Boolean,
  comment: Schema.Boolean,
  edit: Schema.Boolean,
  labels: Schema.Boolean,
  assignees: Schema.Boolean,
});

export type IssueViewerPermissions = typeof IssueViewerPermissions.Type;

export const IssueDetail = Schema.Struct({
  ...IssueSummary.fields,
  projectId: ProjectId,
  projectTitle: TrimmedNonEmptyString,
  /** False for an issue outside every project's scope, which is read-only through this server. */
  writable: Schema.Boolean,
  capabilities: IssueCapabilities,
  viewerPermissions: IssueViewerPermissions,
  /**
   * Every state this issue can be in, in the tracker's workflow order, its current one included.
   * Empty means its state cannot be changed from here.
   */
  states: Schema.Array(IssueState),
  /** The signed-in account, so a comment edit is offered only on the viewer's own remarks. */
  viewer: Schema.NullOr(TrimmedNonEmptyString),
  body: Schema.String,
  reactions: Schema.optional(Schema.Array(IssueReaction)),
  comments: Schema.Array(IssueComment),
  /** Where older comments carry on; null once the conversation is whole. */
  commentsCursor: Schema.NullOr(TrimmedNonEmptyString),
  events: Schema.Array(IssueEvent),
  linkedPullRequests: Schema.Array(IssueLinkedPullRequest),
});

export type IssueDetail = typeof IssueDetail.Type;

export const IssueCreateResult = Schema.Struct({
  key: TrimmedNonEmptyString,
  displayKey: TrimmedNonEmptyString,
  url: TrimmedNonEmptyString,
});

export type IssueCreateResult = typeof IssueCreateResult.Type;
