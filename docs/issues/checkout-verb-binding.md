# bind local git effects to the reviewed checkout

the checkout release withholds commit, fast-forward pull and push. their existing adapters choose a branch or destination again inside git. the read surfaces and the other checkout commands can ship under the agreed cutover rules.

- commit needs the captured tree and parent, ordinary hook and signing behavior, and preservation of later staging and worktree edits. a checkout switch between the final check and porcelain can move the write to a different branch at the same tip.
- pull needs the reviewed local branch, remote ref and oid, together with git's dirty-file protection and index/worktree updates. a same-tip switch can redirect stock pull.
- push needs the reviewed source oid and effective destination. a new push url can redirect a named remote even with an explicit refspec. a qualified adapter must also preserve the named pre-push hook and tracking configuration.

prove each adapter with real git in disposable worktrees. force the switch or url change after its final check. include ordinary hooks, signing when configured and later staging. enable each verb only when every case either applies to the reviewed destination or refuses before effects.
