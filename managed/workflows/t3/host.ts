import * as Context from "effect/Context";
import type * as Effect from "effect/Effect";
import type { MilestoneEvent } from "./contracts.ts";

export class MilestoneHub extends Context.Service<
  MilestoneHub,
  { readonly publish: (event: MilestoneEvent) => Effect.Effect<void> }
>()("skid/workflows/MilestoneHub") {}

// T3's shared/git canonicalPathSegment. Retained forge references still need
// consistent path spelling on a host with no configured forge integration.
function canonicalPathSegment(segment: string): string {
  try {
    return encodeURIComponent(decodeURIComponent(segment).toLowerCase()).toLowerCase();
  } catch {
    return segment.toLowerCase();
  }
}

export function normalizeThreadPullRequestKey(key: {
  host: string;
  repository: string;
  number: number;
  url?: string;
}) {
  return {
    host: key.host.trim().toLowerCase(),
    repository: key.repository.trim().split("/").map(canonicalPathSegment).join("/"),
    number: key.number,
  };
}
