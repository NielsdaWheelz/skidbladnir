# back dismisses the phone’s pressure details and machine list together

open dashboard options, choose machines, tap a machine’s pressure rail, then go back. on the api 35 gesture-navigation emulator, both a left-edge back gesture and the back key returned to the dashboard. this happened before and after the pressure-state change. inspecting a second machine requires reopening the list.

resolve this when one back from details restores the machine list, a second back dismisses it, and the explicit dismiss button still closes the sheet directly. verify the system gesture and the back key.
