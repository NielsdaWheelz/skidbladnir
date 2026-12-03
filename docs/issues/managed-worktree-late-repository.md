# adding a repository to an existing worktree thread

stable t3 can attach a tracked repository after a thread starts. skid persists the repository selection at launch. its saved conversation reopens with those same checkout paths.

closure requires selecting a repository on a running thread, verifying its new branch and writable root in the provider, and reopening the same conversation with the added checkout. a concurrent or repeated selection must preserve every existing checkout.
