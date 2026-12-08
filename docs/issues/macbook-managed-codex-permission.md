# verify managed codex launch after rollout

on 2026-12-07, skid v0.39.0 refused a new managed `work2` launch on desktop (`39130dc0-f288-4d3b-a998-a8353dc8b6a2`) and macbook (`a107d4c9-ba16-41c8-802b-638979d47d7e`). both requested full access. the worker required codex 0.171.0 to apply a permission preset. desktop's 0.174.0 app-server offered all three built-in permission profiles. the refusal happened before skid requested the list.

the candidate reads the provider's permission choices and checks the resulting thread. in a private macbook rehearsal, the released worker reproduced the refusal. the candidate opened a thread on the same account and provider with the requested full-access sandbox, approval policy and user reviewer. neither run sent a turn. the check and cleanup receipts are under `~/.local/state/dev-server/evidence/skid-launch-0174-{red,green}/` on macbook.

close after installing the change and opening a managed `work2` session through the desktop new-session form in the original checkout. confirm the thread's effective permission and close the disposable session.
