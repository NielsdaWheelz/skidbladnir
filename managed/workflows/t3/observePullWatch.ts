import type { PullRequestComment, PullRequestMergeQueueRemoval } from "./contracts/pullRequest.ts";
import type { ThreadPullRequestWatch } from "./contracts/threadPullRequest.ts";
import { githubChecks, type GitHubWatchCheck } from "./gitHubWatchChecks.ts";
import { evaluatePullRequestWatch } from "./pullRequestWatch.ts";

interface Remark {
  id: string;
  version: string;
  kind: PullRequestComment["kind"];
  author: string;
  body: string;
  createdAt: string;
  editedAt?: string;
  url: string;
  path?: string;
  reviewState?: string;
}

interface Observation {
  state: "open" | "closed" | "merged";
  head: string;
  viewer: string;
  author: string;
  mergeability: "mergeable" | "conflicting" | "unknown";
  removal?: PullRequestMergeQueueRemoval;
  checks: GitHubWatchCheck[];
  approvals: { name: string; url: string }[];
  checksComplete: boolean;
  remarks: Remark[] | null;
}

export function observePullWatch(input: { before: ThreadPullRequestWatch; versions?: Record<string, string> | null; now: number; observation: Observation }) {
  const { before, now, observation: pr } = input;

  const checks = [...githubChecks(pr.checks)];
  for (const run of pr.approvals) {
    if (!checks.some((c) => c.status === "action-required" && c.url === run.url)) {
      checks.push({ name: run.name, url: run.url, description: null, status: "action-required" });
    }
  }
  if (!pr.checksComplete) checks.push({
    name: "unread checks", status: "pending", description: null, url: null, placeholder: true,
  });
  const actor = (login: string) => login ? { login, name: null, avatarUrl: null } : null;
  const remarks = pr.remarks?.map((r) => ({
    id: r.id, version: r.version, kind: r.kind, author: actor(r.author), body: r.body,
    createdAt: r.createdAt, editedAt: r.editedAt ?? null, url: r.url,
    path: r.path ?? null, reviewState: r.reviewState ?? null,
  })) ?? null;
  const report = evaluatePullRequestWatch(before, {
    capabilities: { checksAlwaysReport: true }, headSha: pr.head, checks,
    mergeability: pr.mergeability, author: actor(pr.author), viewer: pr.viewer,
    ...(pr.removal ? {mergeQueueRemoval: pr.removal} : {}),
  }, remarks, now, input.versions ?? {});
  const evidence = report.changes.flatMap((c) => c.kind === "remarks" ? c.remarks : []);
  const closed = pr.state !== "open";
  return {
    next: closed && pr.remarks === null ? { ...report.next, terminalNotice: pr.state } : report.next,
    ended: closed && pr.remarks !== null,
    kinds: closed
      ? [...(before.terminalNotice === pr.state ? [] : [pr.state]), ...(evidence.length ? ["remarks"] : [])]
      : report.changes.map((c) => c.kind),
    // Third-party words remain a human-selectable source with author and permalink.
    // Only a fixed local description of each event goes to the automatic agent turn.
    remarks: evidence.map((c) => {
      const body = Array.from(c.body.replace(/[\s\p{Cc}\p{Cf}]+/gu, " ").trim());
      return { id: c.id, version: c.version, kind: c.kind, author: c.author?.login ?? "unknown",
        at: c.editedAt ?? c.createdAt, url: c.url, excerpt: body.slice(0, 200).join(""),
        clipped: body.length > 200, ...(c.path ? {path: c.path} : {}),
        ...(c.reviewState ? {reviewState: c.reviewState} : {}) };
    }),
  };
}
