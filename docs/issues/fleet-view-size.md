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

enrollment now measures its actual reply before consuming an invitation or
replacing a computer. a phone can join when its own public view fits.

resolved when an already enrolled client can fetch every newly accepted revision
within its current limit. test local apply, startup with a last good config and
origin changes near the boundary. distinguish the full computer view from the
phone's smaller public view and its 1 mib limit. preserve repair through removal
of members from an already oversized fleet. the status command separately reads
the complete response from the local gateway.
