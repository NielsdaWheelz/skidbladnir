# native worktree handoff result

stable v0.1.13 returns the chosen path, branch, base, origin choice, setup outcome and continuation outcome to the initiating tool call. skid returns a submitted request id so the host can finish the source turn, verify writer release and start the receiver. the source writer can check its last submitted request for a host refusal. after a successful move the receiver can inspect its attached branch and path. the detailed final handoff result is unavailable through the native tool. [stable result](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/packages/contracts/src/worktreeMcp.ts#L49-L84) · [worker request](../../managed/src/skid_managed/_worktree_request.py)

close when each signed provider can recover the verified terminal outcome for its original request id after moving or reopening the same conversation, including setup and continuation dispositions, without retaining a second writer.
