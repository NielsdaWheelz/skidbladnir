import * as Schema from "effect/Schema";

import { GitRefName, ForwardCompatibleArray, IsoDateTime, NonNegativeInt, PositiveInt, ProjectId, TrimmedNonEmptyString } from "./baseSchemas.ts";

import { SourceControlProviderKind } from "./sourceControl.ts";

export const PullRequestState = Schema.Literals(["open", "closed", "merged"]);

export type PullRequestState = typeof PullRequestState.Type;

export const PullRequestListState = Schema.Literals(["all", "open", "closed", "merged"]);

export type PullRequestListState = typeof PullRequestListState.Type;

export const PullRequestReviewDecision = Schema.Literals([
  "approved",
  "changes-requested",
  "review-required",
]);

export type PullRequestReviewDecision = typeof PullRequestReviewDecision.Type;

export const PullRequestChecksState = Schema.Literals(["passing", "failing", "pending"]);

export type PullRequestChecksState = typeof PullRequestChecksState.Type;

export const PullRequestMergeability = Schema.Literals(["mergeable", "conflicting", "unknown"]);

export type PullRequestMergeability = typeof PullRequestMergeability.Type;

/** `fast-forward` refuses unless the head contains the base, where `rebase` rewrites the branch onto it. */
export const PullRequestMergeMethod = Schema.Literals([
  "merge",
  "squash",
  "rebase",
  "fast-forward",
]);

export type PullRequestMergeMethod = typeof PullRequestMergeMethod.Type;

export const PullRequestAction = Schema.Literals([
  "merge",
  "ready",
  "draft",
  "close",
  "reopen",
  "delete-branch",
  "update-branch",
  "enable-auto-merge",
  "disable-auto-merge",
  "revert",
  "approve-workflows",
]);

export type PullRequestAction = typeof PullRequestAction.Type;

export const PullRequestUpdateMethod = Schema.Literals(["merge", "rebase"]);

export type PullRequestUpdateMethod = typeof PullRequestUpdateMethod.Type;

export const PullRequestBaseComparison = Schema.Literals(["up-to-date", "behind", "unknown"]);

export type PullRequestBaseComparison = typeof PullRequestBaseComparison.Type;

export const PullRequestActor = Schema.Struct({
  isBot: Schema.optional(Schema.Boolean),
  login: TrimmedNonEmptyString,
  name: Schema.NullOr(Schema.String),
  avatarUrl: Schema.NullOr(Schema.String),
});

export type PullRequestActor = typeof PullRequestActor.Type;

export const PullRequestLabel = Schema.Struct({
  name: TrimmedNonEmptyString,
  color: Schema.NullOr(Schema.String),
  description: Schema.optional(Schema.NullOr(Schema.String)),
});

export type PullRequestLabel = typeof PullRequestLabel.Type;

export const PullRequestCheckStatus = Schema.Literals([
  "pending",
  "action-required",
  "success",
  "failure",
  "skipped",
  "neutral",
  "cancelled",
]);

export type PullRequestCheckStatus = typeof PullRequestCheckStatus.Type;

export const PullRequestCheck = Schema.Struct({
  name: TrimmedNonEmptyString,
  status: PullRequestCheckStatus,
  description: Schema.NullOr(Schema.String),
  url: Schema.NullOr(Schema.String),
  required: Schema.optional(Schema.Boolean),
  /**
   * Not a check: it stands for ones the host could not list, such as workflow runs awaiting
   * approval when that read fails, so nothing waits on it or counts it as passing.
   */
  placeholder: Schema.optional(Schema.Boolean),
});

export type PullRequestCheck = typeof PullRequestCheck.Type;

export const PullRequestReactionContent = Schema.Literals([
  "thumbs-up",
  "thumbs-down",
  "laugh",
  "hooray",
  "confused",
  "heart",
  "rocket",
  "eyes",
]);

export type PullRequestReactionContent = typeof PullRequestReactionContent.Type;

export const PullRequestReaction = Schema.Struct({
  content: PullRequestReactionContent,
  count: PositiveInt,
  /** Excludes the viewer's login when viewerHasReacted; count still includes them. */
  actors: Schema.Array(TrimmedNonEmptyString),
  viewerHasReacted: Schema.Boolean,
});

export type PullRequestReaction = typeof PullRequestReaction.Type;

export const PullRequestReviewVerdict = Schema.Literals(["comment", "approve", "request-changes"]);

export type PullRequestReviewVerdict = typeof PullRequestReviewVerdict.Type;

export const PullRequestReviewCapabilities = Schema.Struct({
  inlineComment: Schema.Boolean,
  /**
   * An inline comment can cover a range of lines rather than its last one. Absent, as from a
   * server that predates it, means one line.
   */
  rangeComment: Schema.optional(Schema.Boolean),
  reply: Schema.Boolean,
  resolve: Schema.Boolean,
  verdicts: ForwardCompatibleArray(PullRequestReviewVerdict),
});

export type PullRequestReviewCapabilities = typeof PullRequestReviewCapabilities.Type;

export const PullRequestEditCapabilities = Schema.Struct({
  changeRequest: Schema.Boolean,
  comment: Schema.Boolean,
  maintainerEdits: Schema.optional(Schema.Boolean),
});

export type PullRequestEditCapabilities = typeof PullRequestEditCapabilities.Type;

export const PullRequestReviewerCapabilities = Schema.Struct({
  request: Schema.Boolean,
  listCandidates: Schema.Boolean,
  /**
   * Reviewer candidates take a `query` the host matches past the first page. Absent, as from a
   * server that predates it, means the client narrows the loaded page itself.
   */
  searchCandidates: Schema.optional(Schema.Boolean),
});

export type PullRequestReviewerCapabilities = typeof PullRequestReviewerCapabilities.Type;

export const PullRequestViewedFilesStore = Schema.Literals(["host", "environment"]);

export type PullRequestViewedFilesStore = typeof PullRequestViewedFilesStore.Type;

/** `#` references issues (and GitHub pull requests); `!` references GitLab merge requests. */
export const PullRequestReferenceSigil = Schema.Literals(["#", "!"]);

export type PullRequestReferenceSigil = typeof PullRequestReferenceSigil.Type;

export const PullRequestCapabilities = Schema.Struct({
  diff: Schema.Boolean,
  comment: Schema.Boolean,
  actions: ForwardCompatibleArray(PullRequestAction),
  mergeMethods: ForwardCompatibleArray(PullRequestMergeMethod),
  deleteBranch: Schema.optional(Schema.Boolean),
  /**
   * Absent where it cannot at all, which is every host that has not said otherwise — so a
   * provider that says nothing offers nothing.
   */
  updateMethods: Schema.optional(ForwardCompatibleArray(PullRequestUpdateMethod)),
  search: Schema.Boolean,
  reactions: Schema.optional(Schema.Boolean),
  viewedFiles: Schema.optional(PullRequestViewedFilesStore),
  review: PullRequestReviewCapabilities,
  reviewers: PullRequestReviewerCapabilities,
  edit: Schema.optional(PullRequestEditCapabilities),
  stacks: Schema.optional(Schema.Boolean),
  stackActions: Schema.optional(Schema.Boolean),
  /** Stack actions also arm and cancel auto-merge for a layer and the open layers below it. */
  stackAutoMerge: Schema.optional(Schema.Boolean),
  labels: Schema.optional(Schema.Boolean),
  /** The host searches the repository's users, so composers can complete `@login`. */
  mentions: Schema.optional(Schema.Boolean),
  /** The sigils whose issue and change request references composers can complete. */
  referenceSigils: Schema.optional(ForwardCompatibleArray(PullRequestReferenceSigil)),
  /**
   * Every head gets at least one check, so a head that has gone a while without any means none
   * reported rather than that the repository runs none. Absent means an empty list says nothing.
   */
  checksAlwaysReport: Schema.optional(Schema.Boolean),
  /** The diff can read one file the paged diff withheld as too large (`PullRequestDiffInput.path`). */
  withheldFileDiff: Schema.optional(Schema.Boolean),
});

export type PullRequestCapabilities = typeof PullRequestCapabilities.Type;

/** Unreported host permissions are granted. */
export const PullRequestViewerPermissions = Schema.Struct({
  stackRebase: Schema.optional(Schema.Boolean),
  actions: ForwardCompatibleArray(PullRequestAction),
  comment: Schema.Boolean,
  resolve: Schema.Boolean,
  verdicts: ForwardCompatibleArray(PullRequestReviewVerdict),
  requestReviewers: Schema.Boolean,
  updateMethods: Schema.optional(ForwardCompatibleArray(PullRequestUpdateMethod)),
  labels: Schema.optional(Schema.Boolean),
  editChangeRequest: Schema.optional(Schema.Boolean),
  maintainerEdits: Schema.optional(Schema.Boolean),
});

export type PullRequestViewerPermissions = typeof PullRequestViewerPermissions.Type;

export const PullRequestMergeCapabilities = Schema.Struct({
  merge: Schema.Boolean,
  squash: Schema.Boolean,
  rebase: Schema.Boolean,
  /** Optional so servers that predate it still decode; absent means not allowed. */
  "fast-forward": Schema.optional(Schema.Boolean),
});

export type PullRequestMergeCapabilities = typeof PullRequestMergeCapabilities.Type;

export const PullRequestStackMembership = Schema.Struct({
  number: PositiveInt,
  position: PositiveInt,
  size: PositiveInt,
  base: GitRefName,
});

export type PullRequestStackMembership = typeof PullRequestStackMembership.Type;

/** Who can read a pull request on a host that can hide one in a public repository. */
export const PullRequestVisibility = Schema.Literals(["public", "private"]);

export type PullRequestVisibility = typeof PullRequestVisibility.Type;

export const PullRequestListEntry = Schema.Struct({
  stack: Schema.optional(PullRequestStackMembership),
  provider: SourceControlProviderKind,
  host: TrimmedNonEmptyString,
  projectId: ProjectId,
  projectTitle: TrimmedNonEmptyString,
  repository: TrimmedNonEmptyString,
  number: PositiveInt,
  title: TrimmedNonEmptyString,
  url: TrimmedNonEmptyString,
  author: Schema.NullOr(PullRequestActor),
  headBranch: GitRefName,
  baseBranch: GitRefName,
  state: PullRequestState,
  isDraft: Schema.Boolean,
  mergeability: PullRequestMergeability,
  rebaseRequired: Schema.optional(Schema.Boolean),
  /** Zero until fetched through `PullRequestListStatsInput`; GitHub listings omit counts. */
  additions: NonNegativeInt,
  deletions: NonNegativeInt,
  createdAt: IsoDateTime,
  updatedAt: IsoDateTime,
  observedAt: Schema.optional(Schema.Finite),
  viewerReviewRequested: Schema.Boolean,
  labels: Schema.Array(PullRequestLabel),
  reviewDecision: Schema.optional(PullRequestReviewDecision),
  checksState: Schema.optional(PullRequestChecksState),
  /** Absent where the host has no private pull requests or names no visibility. */
  visibility: Schema.optional(PullRequestVisibility),
});

export type PullRequestListEntry = typeof PullRequestListEntry.Type;

export const PullRequestRef = Schema.Struct({
  projectId: ProjectId,
  host: Schema.optional(TrimmedNonEmptyString),
  expectedAccountId: Schema.optional(TrimmedNonEmptyString),
  allowStale: Schema.optional(Schema.Boolean),
  repository: TrimmedNonEmptyString,
  number: PositiveInt,
});

export type PullRequestRef = typeof PullRequestRef.Type;

/** The host's merge queue letting go of a pull request without merging it, newest first. */
export const PullRequestMergeQueueRemoval = Schema.Struct({
  id: TrimmedNonEmptyString,
  removedAt: IsoDateTime,
  reason: Schema.NullOr(Schema.String),
});

export type PullRequestMergeQueueRemoval = typeof PullRequestMergeQueueRemoval.Type;

export const PullRequestDetail = Schema.Struct({
  provider: SourceControlProviderKind,
  capabilities: PullRequestCapabilities,
  viewerPermissions: PullRequestViewerPermissions,
  projectId: ProjectId,
  projectTitle: TrimmedNonEmptyString,
  workspaceRoot: TrimmedNonEmptyString,
  repository: TrimmedNonEmptyString,
  number: PositiveInt,
  title: TrimmedNonEmptyString,
  body: Schema.String,
  url: TrimmedNonEmptyString,
  author: Schema.NullOr(PullRequestActor),
  state: PullRequestState,
  isDraft: Schema.Boolean,
  mergeability: PullRequestMergeability,
  rebaseRequired: Schema.optional(Schema.Boolean),
  additions: NonNegativeInt,
  deletions: NonNegativeInt,
  changedFiles: NonNegativeInt,
  headBranch: GitRefName,
  headRepositoryNameWithOwner: Schema.optional(Schema.NullOr(TrimmedNonEmptyString)),
  headSha: Schema.optional(TrimmedNonEmptyString),
  baseBranch: GitRefName,
  createdAt: IsoDateTime,
  updatedAt: IsoDateTime,
  observedAt: Schema.optional(Schema.Finite),
  mergedAt: Schema.NullOr(IsoDateTime),
  mergeCommitSha: Schema.optional(TrimmedNonEmptyString),
  mergedBy: Schema.optional(PullRequestActor),
  closedAt: Schema.NullOr(IsoDateTime),
  reviewers: Schema.Array(PullRequestActor),
  labels: Schema.Array(PullRequestLabel),
  checks: Schema.Array(PullRequestCheck),
  mergeCapabilities: PullRequestMergeCapabilities,
  viewer: Schema.optional(TrimmedNonEmptyString),
  baseComparison: Schema.optional(PullRequestBaseComparison),
  behindBy: Schema.optional(NonNegativeInt),
  /** Absent means the host does not report auto-merge state, not that it is off. */
  autoMergeEnabled: Schema.optional(Schema.Boolean),
  autoMergeMethod: Schema.optional(PullRequestMergeMethod),
  workflowApprovalsRequired: Schema.optional(NonNegativeInt),
  /** Absent where the host has no merge queue or does not report one. */
  mergeQueueRemoval: Schema.optional(PullRequestMergeQueueRemoval),
  maintainerCanModify: Schema.optional(Schema.Boolean),
  /** Absent where the host has no private pull requests or names no visibility. */
  visibility: Schema.optional(PullRequestVisibility),
});

export type PullRequestDetail = typeof PullRequestDetail.Type;

export const PullRequestCommentKind = Schema.Literals([
  "issue-comment",
  "review-comment",
  "review",
]);
export type PullRequestCommentKind = typeof PullRequestCommentKind.Type;

export const PullRequestComment = Schema.Struct({
  id: TrimmedNonEmptyString,
  kind: PullRequestCommentKind,
  author: Schema.NullOr(PullRequestActor),
  body: Schema.String,
  createdAt: IsoDateTime,
  editedAt: Schema.optional(Schema.NullOr(IsoDateTime)),
  url: Schema.NullOr(Schema.String),
  path: Schema.NullOr(Schema.String),
  reviewState: Schema.NullOr(Schema.String),
  reactions: Schema.optional(Schema.Array(PullRequestReaction)),
  canEdit: Schema.optional(Schema.Boolean),
});
export type PullRequestComment = typeof PullRequestComment.Type;
