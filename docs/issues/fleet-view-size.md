# hub can accept settings its peers cannot read

a computer copies the hub's full fleet view through a 4 mib response limit.
the hub presently accepts a configuration and serves that view without
checking its encoded size. a peer then keeps its previous settings.

a private hub accepted a 37,035-byte config with 132 distinct profiles sharing
one yaml launch-command alias. local apply returned 200. the authenticated
computer view returned 200 and 4,243,911 bytes. the ordinary peer client
rejected it as too large. the commands were never run. a 66-profile control
produced a readable 2,122,145-byte computer view, even though its private
fleet document exceeded 4 mib.

resolved when every accepted revision can be fetched by its enrolled clients
within their current limits. measure the encoded computer view, including
its trailing newline, separately from the phone's smaller public projection
and 1 mib limit. exercise apply, startup with a last good config, enrollment
and re-enrollment, and an origin change near the boundary. a refused join
must leave its invitation usable. an already oversized fleet must remain
repairable, including through removals. check status replies independently.
