// Projections follow T3's GitHub issue and pull-request list entries. The
// checkout owns GitHub access; the workflow owns the meaning of these rows.
import * as Schema from "effect/Schema";
import { Issue, PullRequest } from "./t3/WorkflowForge.ts";

const text = Schema.NullOr(Schema.String);
const actor = Schema.Struct({
  login: Schema.String,
  name: Schema.optional(text),
  avatarUrl: text,
});
const label = Schema.Struct({ name: Schema.String, color: text });
const nodes = <A extends Schema.Top>(item: A) =>
  Schema.Struct({ nodes: Schema.Array(Schema.NullOr(item)) });
const present = <A>(value: A | null): value is A => value !== null;

const common = {
  number: Schema.Int,
  title: Schema.String,
  url: Schema.String,
  state: Schema.String,
  createdAt: Schema.String,
  updatedAt: Schema.String,
  author: Schema.NullOr(actor),
  repository: Schema.Struct({ nameWithOwner: Schema.String }),
  labels: nodes(label),
};

const issue = Schema.Struct({
  ...common,
  closedAt: text,
  stateReason: text,
  status: Schema.optional(
    Schema.NullOr(
      Schema.Struct({
        name: Schema.String,
        category: Schema.Struct({ state: Schema.String, stateReason: text }),
      }),
    ),
  ),
  assignees: nodes(actor),
  comments: Schema.Struct({ totalCount: Schema.Int }),
});

const pull = Schema.Struct({
  ...common,
  headRefName: Schema.String,
  baseRefName: Schema.String,
  isDraft: Schema.Boolean,
  mergeable: Schema.String,
  reviewDecision: text,
  reviewRequests: nodes(
    Schema.Struct({
      requestedReviewer: Schema.NullOr(
        Schema.Struct({ login: Schema.optional(Schema.String) }),
      ),
    }),
  ),
  commits: nodes(
    Schema.Struct({
      commit: Schema.Struct({
        statusCheckRollup: Schema.NullOr(
          Schema.Struct({ state: Schema.String }),
        ),
      }),
    }),
  ),
});

const listing = Schema.Struct({
  projectId: Schema.String,
  projectTitle: Schema.String,
  repository: Schema.String,
  viewer: Schema.String,
  rows: Schema.Array(Schema.Unknown),
});
const member = Schema.decodeUnknownSync(
  Schema.NullOr(Schema.Struct({ __typename: Schema.String })),
);

function listRows<A>(
  raw: unknown,
  kind: string,
  decode: (value: unknown) => A,
) {
  const list = Schema.decodeUnknownSync(listing)(raw);
  // A GitHub search can return a null or another member of its result union.
  return {
    list,
    rows: list.rows.flatMap((row) =>
      member(row)?.__typename === kind ? [decode(row)] : [],
    ),
  };
}

const normalizeActor = (a: typeof actor.Type) => ({
  login: a.login,
  name: a.name ?? null,
  avatarUrl: a.avatarUrl,
});
function base(
  list: typeof listing.Type,
  row: typeof issue.Type | typeof pull.Type,
  route: string,
) {
  const scope = row.repository.nameWithOwner;
  if (
    scope.toLowerCase() !== list.repository.toLowerCase() ||
    row.url.toLowerCase() !==
      `https://github.com/${scope}/${route}/${row.number}`.toLowerCase()
  )
    throw new Error("GitHub returned an item outside the selected repository");
  return {
    projectId: list.projectId,
    projectTitle: list.projectTitle,
    host: "github.com",
    title: row.title,
    url: row.url,
    author: row.author && normalizeActor(row.author),
    labels: row.labels.nodes.filter(present),
    createdAt: row.createdAt,
    updatedAt: row.updatedAt,
  };
}

export function issueRows(raw: unknown) {
  const { list, rows } = listRows(
    raw,
    "Issue",
    Schema.decodeUnknownSync(issue),
  );
  return rows.map((row) => {
    const category = row.status?.category;
    const reason = (category ? category.stateReason : row.stateReason)
      ?.toLowerCase()
      .replaceAll("_", "-");
    const name =
      reason === "completed"
        ? "Completed"
        : reason === "not-planned"
          ? "Not planned"
          : reason === "duplicate"
            ? "Duplicate"
            : undefined;
    const state =
      (category?.state ?? row.state) === "OPEN"
        ? { category: "open", name: row.status?.name ?? "Open" }
        : (category?.state ?? row.state) === "CLOSED"
          ? {
              category: "closed",
              name: row.status?.name ?? name ?? "Closed",
              ...(name ? { closeReason: reason } : {}),
            }
          : undefined;
    return Schema.decodeUnknownSync(Issue)({
      ...base(list, row, "issues"),
      tracker: "github",
      scope: row.repository.nameWithOwner,
      key: String(row.number),
      displayKey: "#" + row.number,
      closedAt: row.closedAt,
      state,
      assignees: row.assignees.nodes.filter(present).map(normalizeActor),
      commentCount: row.comments.totalCount,
    });
  });
}
export function pullRequestRows(raw: unknown) {
  const { list, rows } = listRows(
    raw,
    "PullRequest",
    Schema.decodeUnknownSync(pull),
  );
  return rows.map((row) => {
    const rollup = row.commits.nodes[0]?.commit.statusCheckRollup?.state;
    const checksState =
      rollup === "SUCCESS"
        ? "passing"
        : rollup === "FAILURE" || rollup === "ERROR"
          ? "failing"
          : rollup === "PENDING" || rollup === "EXPECTED"
            ? "pending"
            : undefined;
    return Schema.decodeUnknownSync(PullRequest)({
      ...base(list, row, "pull"),
      provider: "github",
      repository: row.repository.nameWithOwner,
      number: row.number,
      headBranch: row.headRefName,
      baseBranch: row.baseRefName,
      state: row.state.toLowerCase(),
      isDraft: row.isDraft,
      mergeability: row.mergeable.toLowerCase(),
      additions: 0,
      deletions: 0,
      viewerReviewRequested: row.reviewRequests.nodes.some(
        (x) =>
          x?.requestedReviewer?.login?.toLowerCase() ===
          list.viewer.toLowerCase(),
      ),
      ...(row.reviewDecision
        ? {
            reviewDecision: row.reviewDecision
              .toLowerCase()
              .replaceAll("_", "-"),
          }
        : {}),
      ...(checksState ? { checksState } : {}),
    });
  });
}
