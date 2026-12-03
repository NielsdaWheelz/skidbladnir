# removing a worktree with initialized submodules

skid retains a task folder if a member has a private submodule git directory. that directory can hold branches, reflogs and stashes independently of the superproject. ordinary git worktree removal refuses an initialized submodule even when the checkout is clean. in a disposable linked checkout, submodule deinit changed the main repository's local config and git still refused removal.

closure requires removing a clean task folder with initialized submodules through the normal confirmation, retaining unique submodule history and dirty or ignored files, and proving the original project's config, a sibling checkout and their submodule registrations survive.
