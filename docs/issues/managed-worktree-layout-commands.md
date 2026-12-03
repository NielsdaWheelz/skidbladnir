# project-defined worktree commands

stable t3 reads `worktreeLayout.create` and `remove` from the project. it checks approval for the exact command before running project code. skid reports `project_worktree_layout_requires_approval` before allocating a checkout on such a project.

a disposable project with a custom create command must be able to approve it, create the selected layout once, and reject an edited command until approved again. verify the remove command under the same authority and preserve the original project and any dirty checkout.
