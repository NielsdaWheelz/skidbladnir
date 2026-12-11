# a first managed launch can report unconfirmed permission

on december 10, 2026, the first managed launch in two batches refused with `launch_permission_unconfirmed`. an identical retry was admitted each time. codex 0.174 acknowledges a same-policy settings update before appending its native checkpoint, but skid read the checkpoint as soon as the reply arrived.

the worker now waits up to 250 ms after the reply for the first complete record on the same rollout. it still refuses missing or mismatched evidence and does not retry the launch. a file-backed replay verified delayed and split writes, and refused absent, mismatched, oversized, or replaced records.

to close this issue, rehearse a fresh default full-access launch with signed codex on macbook. the original operation must open without another launch request and allow exact close. a nondelegating read-only launch does not exercise this checkpoint.
