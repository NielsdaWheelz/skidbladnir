import * as Context from "effect/Context";
import type * as Effect from "effect/Effect";
import type { MilestoneEvent } from "./contracts.ts";

export class MilestoneHub extends Context.Service<MilestoneHub, { readonly publish:(event:MilestoneEvent) => Effect.Effect<void> }>()("skid/workflows/MilestoneHub") {}
// These are stored references for a host with no configured forge backend.
export function normalizeThreadPullRequestKey(k: {host:string;repository:string;number:number;url?:string}) {
  return {host:k.host.trim().toLowerCase(),repository:k.repository.trim().toLowerCase(),number:k.number};
}
