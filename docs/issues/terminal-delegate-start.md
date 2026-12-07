# delegated shell launch rejected

v0.38.0 advertises `skid start NAME --machine HOST --terminal --delegate` for starting a shell under the caller. on 2026-12-07 the installed cli rejected that form before dispatch. the start parser requires a profile whenever `--delegate` is present, including for a terminal. specifying the same parent with `--parent HANDLE` created the child.

verify that the documented command creates one ordinary shell under the calling session, with its own terminal handle.
