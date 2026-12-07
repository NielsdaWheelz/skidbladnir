# terminal launch crashes with an older android webview

opening a terminal crashes on the mac's stock android 34 emulator with google webview 113.0.5672.136. at least one required web message port capability fails the terminal constructor's check. this affects ordinary agent launch after a successful receipt, including resuming a saved conversation.

reproduced on december 1, 2026. in forge, select a retained codex conversation and submit it. the emulator sent the exact archive restore claim and received a created receipt, then android logged an `IllegalStateException` in `LockedTerminalWebView.requireWebMessagePort`. the launcher returned to the home screen.

resolution requires a repeat on the older webview that preserves the launch result and presents a recoverable update path. on a webview with the required capability, the same launch must open the claimed pane.
