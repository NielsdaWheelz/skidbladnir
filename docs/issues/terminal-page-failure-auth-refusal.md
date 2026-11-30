# terminal page failure can discard a queued authentication refusal

an authenticated terminal socket can receive `Unauthenticated` just before
the page fails. page failure retires the attachment, so the queued socket
callback is ignored and the phone stays on the reconnect panel. the normal
authority downgrade and return to sessions do not run.

reproduced in `completion-v1-before-device/gaps.json` and
`completion-v1-after-device/gaps.json` on api 36. hold delivery of the real
socket refusal, fail its still-current page, then release the callback.

resolved when this ordering applies the refusal to the still-installed
authority that received it. a late callback from an obsolete attachment must
still leave a replacement attachment or newer authority alone.
