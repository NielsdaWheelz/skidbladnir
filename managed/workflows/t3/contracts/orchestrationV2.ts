import * as Schema from "effect/Schema";

import { GitRefName, TrimmedNonEmptyString } from "./baseSchemas.ts";

import { PROJECT_TRACKED_FOLDERS_MAX } from "./project.ts";

export const OrchestrationV2ThreadLaunchWorkspaceStrategy = Schema.Union([
  Schema.Struct({
    type: Schema.Literal("root"),
    branch: Schema.optional(GitRefName),
  }),
  Schema.Struct({
    type: Schema.Literal("existing_worktree"),
    worktreePath: TrimmedNonEmptyString,
    branch: Schema.optional(GitRefName),
  }),
  Schema.Struct({
    type: Schema.Literal("worktree"),
    baseRef: GitRefName,
    branch: Schema.optional(GitRefName),
    startFromOrigin: Schema.optional(Schema.Boolean),
    repositories: Schema.optional(
      Schema.Array(Schema.Struct({ path: TrimmedNonEmptyString }))
        .check(Schema.isMaxLength(PROJECT_TRACKED_FOLDERS_MAX))
        .annotate({
          description: "Tracked Git folders to give a worktree. Default: all, or none above 8.",
        }),
    ),
  }),
]);

export type OrchestrationV2ThreadLaunchWorkspaceStrategy =
  typeof OrchestrationV2ThreadLaunchWorkspaceStrategy.Type;
