# claude background group controls

action forms owns whole-session supervisor jobs. workflow children and agent shell tasks have their own identities and controls. the retained conversation picker selects a saved root by account and cwd.

claude code 2.1.334 and agent sdk 0.2.130 verified the following under an isolated loopback model.

| native action | observed effect |
| --- | --- |
| `/fork` | creates a distinct waiting supervisor job, writer birth and saved root. the original root remains writable. the sdk separately read the retained source chain under the new uuid. |
| `claude attach <id>` and ctrl+z | the native terminal attaches and detaches with the same job, cwd, root, pid and birth. input sent while attached appears only under the new root. the piped attach command ignored stream-json flags and delivered no typed input. |
| `claude rm <id>` | removes the job and exits its writer. the exact saved root and siblings survive. respawn and remove-then-resume reused the job id and root with different writer births. the native command has no expected-birth parameter. |

the managed waiting fork uses the sdk's exact retained copy, then starts its first native background writer. managed launch refuses a live or pending owner of the selected root. inspection reads the provider roster and reports the actual background writer. the old saved fork remains separately openable through normal managed birth. the exact work2 fable/medium first-party bypass tuple has fixture-backed grants for fork and inspection. enrolled contact, prompted fork, attach after stop, and dirty-worktree removal require separate verification.

fork recovery preserves the verified saved uuid before requesting a writer. a public unknown receipt carries that uuid and distinguishes an unsent launch from an unconfirmed writer. observing or repeating the same action id does not dispatch another fork. a contended account lease reports busy on ordinary resume. the launched writer's effective model, effort and permission mode still lack independent readback. the pinned invocation and account were verified against the private fixture.

typed attach and detach need a supported local endpoint that binds the existing born writer and carries typed input, output and native decisions. the existing sdk client starts a process, and the saved-message sdk reads retained items. the native terminal remains an option for interactive attachment. exact managed removal requires a native operation conditional on the observed job generation. a check before an id-only native command leaves a replacement window. close after the desktop, android and jarvis paths exercise the existing writer and verify generation-scoped removal, including surviving siblings and saved root.

[native report](https://code.claude.com/docs/en/agent-view) · native evidence · managed evidence

the earlier native effect receipt reopened at sha256 `51b926088eb2bca6bb9ee782b56ddf7ca75751b60af5222c645807f4b3dfc9b8`. its private supervisor, terminal, fixture and detached checkout were removed.
