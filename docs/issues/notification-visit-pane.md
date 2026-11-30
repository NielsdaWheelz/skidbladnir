# which pane does a terminal visit acknowledge?

the current contract acknowledges the row read while entering a session. android
and the go terminal client send that row’s episode and pending ready generation
after the first nonempty output is presented. [notification contract](../architecture.md#12-notifications)

the code permits this sequence. the client captures pane a’s row. another tmux
client selects pane b before the entering client sees output. the attachment
follows the session and shows b. if the hub still holds a’s episode or ready
generation, it accepts the acknowledgement and clears a’s notice across devices.
this follows from source at `2451d0a`. the two-pane journey remains unverified.
[android visit](../../android/app/src/main/java/dev/niels/skidbladnir/TerminalAttachment.kt#L19),
[go visit](../../internal/terminalclient/terminal.go#L108),
[attachment](../../internal/tmux/attachment.go#L66),
[hub acknowledgement](../../internal/notifier/http.go#L129)

decide whether entering the session acknowledges the captured row or whether
the user must see the alerted pane. record the decision in the contract. verify
it with distinct output in a and b, an alert pending on a, and a switch after
the row read but before first output. check which pane appeared and whether the
hub still reports a’s alert. android’s inventory adoption is tracked separately.
[android control target adoption](../../android/app/src/main/java/dev/niels/skidbladnir/SkidbladnirController.kt)
