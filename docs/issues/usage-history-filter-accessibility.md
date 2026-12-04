# usage history filter announcements on android

the provider and account filters open, accept a selection, and expose their names. whether a screen reader announces their expanded or collapsed state remains unverified. this matters when the user navigates the menu without sight.

at b6c6f34c on a private api 36 emulator, the native accessibility nodes exposed the filter name and selection. both closed buttons returned null from `getStateDescription()`. with the account menu open, the underlying button was absent from the inspected accessibility windows. compose sets a state description on each button. the probe did not read api 36's separate expanded-state field or run talkback. the captured output is in `managed-usage-history/android/reviewed-replay/accessible-states.txt`.

resolve by checking both controls with talkback or its native accessibility contract when opening, choosing and dismissing a menu. the user should hear the filter, current choice and state, then regain focus on that filter after dismissal.
