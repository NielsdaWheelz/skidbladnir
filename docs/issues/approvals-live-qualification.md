# approvals live qualification

the live claude prerequisite for the approvals cutover is open. the
macbook's enrolled `claude-work` profile reported `loggedIn=false` on 2026-12-10 and the isolated
worker launch refused before raising a request. native subprocess fixtures are
not evidence of an authenticated live approval.

evidence on macbook:
`~/.local/state/dev-server/evidence/approvals-resume-20261210/p2-claude-work-live`
(check log sha256
`6f1e94e057c6623348cfb527eeeadeaf29b32afa8b3ef790ddb1e2bdd92ef1a9`).
the owner was asked to sign in on macbook. rerun the live claude cases in
`docs/approvals-and-reader-focus.md` §11 from a disposable trusted project
without changing account-wide grants. reopen the resulting receipts, including
the persistent local rule's original and restored bytes.

