# the desktop input wrapper swallows the managed reader's wheel

main `d32dd685`, introduced in `d2913e7a`. in an 80-column, 24-row standalone reader with 90 synthetic blocks, a wheel-up report sent through a private pseudo-terminal left the top row at 71. sending the same decoded wheel directly through the same bubble tea program moved the top to 68. the local installed release `v0.40.2` predates the wrapper.

the desktop browser and standalone reader wrap decoded mouse events with the current input lease. bubble tea dispatches concrete mouse messages to the last painted frame before model update. skid unwraps the event inside update, after that dispatch point. the reader then has no routed mouse event. [input decoder](../../internal/sessionui/reader_terminal.go) · [model update](../../internal/sessionui/session.go) · [painted-frame routing](../../internal/sessionui/desktop_frame.go) · [reader dispatch](../../internal/sessionui/reader.go)

close when a wheel report through a private pseudo-terminal moves the transcript once in both the desktop session list's managed view and standalone `skid enter`. verify the frame under the pointer owns the event and an event from a retired lease has no effect.
