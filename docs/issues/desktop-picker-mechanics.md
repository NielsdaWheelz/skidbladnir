# share desktop choice mechanics

the new-session form and the group and parent editors share ranking or
candidate sources. their selection and settlement are still implemented
separately. see [the form core](../../internal/sessionui/create_form.go) and
[the group picker](../../internal/sessionui/group_entry.go).

resolved when the three surfaces share the operation that maintains the
candidate, accepts a visible choice and handles a vanished choice. verify
each surface's own filtering, clear, cancel and submission behavior.
