# attention shared helpers

`internal/attention` owns the hub's notification contract. its `SingleLine`
sanitizer and `StateDirectory` lookup also serve unrelated client code.

`attention.StateDirectory` accepts an absolute `XDG_STATE_HOME` even with
`HOME` unset or relative `XDG_CONFIG_HOME` or `XDG_DATA_HOME`. otherwise it
uses `$HOME/.local/state` when `XDG_STATE_HOME` is unset or empty. an
unavailable home or relative state root returns `attention.ErrUnavailable`.
`install.Paths` always requires a home and validates config, data and state
in order, returning the home error or a variable-specific diagnostic. using
it in clients would reject working setups and change their errors.

`SingleLine` replaces unicode control, format, line and paragraph separator
characters with spaces in six packages. moving it to `fleetview` or
`sessionui` would give `fleetclient` an import cycle. keep the shared
implementation until a lower-level owner simplifies those dependencies.

resolve when each helper has a cohesive owner and the notification wire
package can drop both. preserve the state-only lookup and its caller-visible
errors, the installer's independent directory checks and the shared display
semantics.
