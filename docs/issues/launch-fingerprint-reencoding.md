# host re-encoding can strand a reserved launch

the gateway decodes the request before handing it to `LaunchService.put`. the service normalizes and re-encodes the command, then compares the sha256 of that encoding with the stored fingerprint. a gateway restart between reservation and dispatch leaves a row that only an identical put can drive. if the upgraded encoder produces different bytes, even replaying the exact sealed client request conflicts. get still reports `reserved`. the desktop keeps the receipt and the user cannot complete that launch.

the relevant boundaries are `lifecycleLaunch` in `internal/gateway/lifecycle.go` and `put`, `reserve` and `arm` in `internal/lifecycle/launch.go`. this follows from the code. the frequency of incompatible encoder changes is unknown.

resolved when a cross-version check reserves under the old encoder, interrupts the handler before arm, changes the host encoding, then replays the original wire bytes under the original key and reaches one settled birth. a changed request under that key must still conflict.
