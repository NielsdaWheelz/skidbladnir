# make the account binding explicit in a launch request

the gateway uses an expected account and an empty defaults revision to infer
a pinned fresh launch. a desktop managed start has to fetch the defaults
revision before sending, even when the profile and interface are already
known. managed antigravity distinguishes an interactive active login from a
pinned subscriber on this boundary. see [launch admission](../../internal/sessions/agent_launch.go).

resolved when the launch request declares the binding directly and a desktop
managed start can dispatch without the preliminary read. verify stale
inventory, active-login switches, pinned subscribers and exact replay of the
same launch id against the host.
