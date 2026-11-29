# Remote editor: open another machine's folder in the local IDE

Status: deferred by the owner on 2026-11-27 ("let's defer the remote ide"). The
[right sidebar](../architecture.md#browser) opens a folder in an editor for a
session on this machine only. For a session on another machine the row is the fact
`no editor for other machines`, and a click on it does nothing. A changed file's
diff on another machine waits with it: a click there draws a notice.

## Problem

The owner wants the button to open a folder on another machine in the IDE on the
computer in front of him: "as long as it can also use remote (like use the local ide
to open a dir on a remote machine)". His IDE is IntelliJ IDEA. His install has no
command that does it.

## Impact

For a session on another machine he opens the folder by hand, through the IDE's
remote development window. No function of skid is lost.

## Evidence

Read on 2026-11-27 on a MacBook with IntelliJ IDEA 2026.2.3 (build `262.10968.63`),
no standalone Gateway app and no Toolbox. Nothing was launched, installed or
connected. "Read" means seen on the machine or in JetBrains' documentation;
"inferred" means reasoned from that.

### How JetBrains does it

A backend IDE runs on the far machine. A thin window, JetBrains Client, runs on the
local one. Gateway is the part that connects over SSH, installs the backend and
starts the client. IntelliJ IDEA bundles Gateway as a plugin and runs it as a second
process.

### This machine

- Read, JetBrains help "Command-line interface": for macOS it gives a wrapper script
  that runs `open -na "IntelliJ IDEA.app" --args "$@"`.
- Read: `IntelliJ IDEA.app/Contents/Resources/product-info.json` declares
  `launcherPath: ../MacOS/idea`, so `…/Contents/MacOS/idea <dir>` is the direct
  form. The launcher is not on the path.
- Inferred: both hand the folder to an instance that is already running.

### The link

- Read, `plugins/gateway-plugin/lib/intellij.remoteDev.util.jar`: the prefix is
  `jetbrains-gateway://connect`, followed by `#key=value&…`. The keys are `type`,
  `host`, `user`, `port`, `ssh`, `projectPath`, `idePath`, `deploy`, `productCode`,
  `buildNumber`, `sourceUrl`, `downloadLocation` and `heapSize`.
- Read, bytecode: `deploy` defaults to true. `deploy=false` needs `idePath`.
  Otherwise the link needs `sourceUrl`, or `productCode` with `buildNumber`.
  `ssh=<id>` names an SSH configuration saved in the IDE. A `host`, `user` and
  `port` that match no saved configuration fall to `getSshConfigFromDialogue`, a
  dialog.
- Read: Toolbox documents a different link,
  `jetbrains://gateway/ssh/environment?h=…&u=…&p=…&launchIde=true&ideHint=…&projectHint=…`.
  Its keys `launchIde`, `ideHint` and `projectHint` appear nowhere in the installed
  plugin.
- Read, a JetBrains support thread: after a link opens, the user must still click
  Connect. Not checked against 2026.2.

### Who opens the link

- Read, `gateway-plugin.jar!/META-INF/plugin.xml`: the IDE-side plugin registers no
  `appStarter`, `protocolHandler` or `jbProtocolCommand`. It registers only
  `gatewayUrlHandler` (`GatewayConnectionHandler`, `CodeWithMeUrlHandler`) and
  `gatewayConnectionProvider` (`SshGatewayConnectionProvider`).
- Read, `lib/modules/intellij.gateway.standalone.jar!/intellij.gateway.standalone.xml`:
  `<protocolHandler implementation="com.jetbrains.gateway.GatewayProtocolHandler"/>`
  for the scheme `jetbrains-gateway` (its legacy form is `jetbrainsgateway`), and the
  starters `installGatewayProtocolHandler` and `uninstallGatewayProtocolHandler`.
  This module loads only in the embedded Gateway process.
- Read, `Info.plist`: the app registers only the `idea:` scheme. Read, `lsregister`:
  nothing on the machine claims `jetbrains-gateway:`. So
  `open 'jetbrains-gateway://…'` has no target.
- Inferred: `idea 'jetbrains-gateway://…'` finds no handler in the main IDE.
- Read, IntelliJ IDEA 2026.2 help: no local command or link opens a remote project.
  It documents the far side, `remote-dev-server.sh run <path> --ssh-link-host …
  --ssh-link-user … --ssh-link-port …`, whose link goes into a web browser or
  Gateway's "Connect to a Running IDE".
- Read, Homebrew: the cask `jetbrains-gateway` exists at 2026.3.0.1. Inferred from
  the standalone module above: that app registers the scheme.

### It has worked from the IDE's window

- Read, `~/Library/Logs/JetBrains/IntelliJIdea2026.2/gateway/<timestamp>/launch.log`,
  from a connection made in the IDE's window on 2026-09-23: the IDE spawned
  `…/jbr/Contents/Home/bin/java … -Didea.platform.prefix=Gateway …
  com.intellij.idea.Main jetbrains-gateway://connect#type=ssh&deploy=false&ssh=<saved-config-id>&projectPath=…&productCode=IU&idePath=…`.
  The `idea.log` beside it says `Started remote IDE backend`.
- Read, the same logs: the window that opened was a downloaded JetBrains Client, not
  IntelliJ IDEA itself.
- That `launch.log` also records the full class path of the embedded Gateway, 433
  jars, all still present.

### The far machine

- Read, `GatewayBundle.properties:232`: "supports connections to remote Linux hosts
  only".
- Read, GoLand 2026.3 prerequisites (IntelliJ IDEA's page gives no numbers): Linux,
  x86_64 or arm64, glibc; 2 or more cores, 4 GB of memory and 5 GB of disk
  recommended. Gateway warns under 4 cores or 4 GB.
- Read, content length: the backend archive is 1.62 GB and expands to 3 to 4 GB
  under `~/.cache/JetBrains/RemoteDev/`. A 2.4 MB worker is copied first. The
  backend process takes 2 GB or more. State also lands in `~/.config/JetBrains`,
  `~/.local/share/JetBrains` and `.idea/` in the project.
- Read: the local client is 679 MB under
  `~/Library/Caches/JetBrains/JetBrainsClientDist`.
- The owner's three Linux machines, read over SSH on 2026-11-27.

| machine | system | memory, total and available | home free | backend present |
| --- | --- | --- | --- | --- |
| A | Ubuntu 24.04, x86_64, 4 cores | 7.6 GB, 4.0 GB | 42 GB | a WebStorm 2026.2.3 backend, 3.0 GB, with a process running |
| B | Arch, x86_64, 8 cores | 31 GB, 14 GB | 757 GB | none |
| C | Arch, x86_64, 8 cores, no swap | 15 GB, 13 GB | 430 GB | none |

### What skid knows about another machine

- Read: a client holds `{machine, name, origin}` for each machine
  (`fleet.Machine` in `internal/fleet/fleet.go`), and the folder of each session. An origin is
  exactly `https://<dns name>.ts.net:8443` ([trust](../architecture.md#trust-invariants),
  `ValidOrigin` in `internal/machine/name.go`).
- Read: the configuration has no machine keys and no endpoint overrides
  ([configuration invariant 1](../architecture.md#configuration-invariants)).
- So skid can pass a machine's name and DNS name. It has no SSH user and no port.
  One of the owner's machines uses a different user from the local one, and only
  `~/.ssh/config` knows it. `ssh -G <host>` prints the user, port and host name SSH
  would use.

## Routes

1. **The standalone Gateway app, or Toolbox.** Gateway registers
   `jetbrains-gateway:`, so the command is one line:
   `open 'jetbrains-gateway://connect#type=ssh&host=H&user=U&port=22&projectPath=P&productCode=IU&buildNumber=B'`,
   with `P` percent-encoded. The owner's command can fill `U` and the port from
   `ssh -G`. Unproved: that it connects without a click on a machine with no saved
   SSH configuration.
2. **Replay the IDE's own launch of its embedded Gateway.** It installs nothing
   locally. It depends on the class path copied from an old log and breaks on any
   IDE update. About a 60% chance it connects; clicks unknown. Not fit for a button.

Either way skid needs one more setting beside [`editor`](../architecture.md#5-configuration): shell
text run on the computer showing the browser, with the machine as `$1` and the folder
as `$2`. skid knows nothing of JetBrains or SSH.

## Trial of route 2, never run

`H`, `U` and `P` are the far machine, its SSH user and a percent-encoded empty folder
there. Pick the machine with the most room.

```sh
JB='/Applications/IntelliJ IDEA.app/Contents'
GW="$HOME/Library/Caches/JetBrains/IntelliJIdea2026.2/tmp/JetBrainsGateway"
OLD="$HOME/Library/Logs/JetBrains/IntelliJIdea2026.2/gateway/<timestamp>/launch.log"
LOG="$HOME/Library/Logs/JetBrains/IntelliJIdea2026.2/gateway/skid-trial"; mkdir -p "$LOG" &&
"$JB/jbr/Contents/Home/bin/java" \
 -cp "$(awk '/^ClassPath:/{f=1;next} /^ApplicationInfo:/{f=0} f&&NF' "$OLD" | paste -sd: -)" \
 -Didea.application.info.value="$GW/config/info.xml" \
 -Dstandalone.gateway.modules.classpath="$JB/plugins/gateway-plugin/lib/modules" \
 -Dcom.jetbrains.gateway.plugin.path.for.remote.dev.workers="$JB/plugins/gateway-plugin" \
 -Didea.additional.classpath="$JB/plugins/gateway-plugin/lib/gateway-standalone/gateway.core.jar:$JB/plugins/gateway-plugin/lib/gateway-standalone/gateway.jar" \
 $(tr -d "'" < "$JB/plugins/gateway-plugin/resources/gateway.vmoptions") \
 -Didea.platform.prefix=Gateway -Didea.parent.product=idea \
 -Didea.config.path="$GW/config" -Didea.system.path="$GW/system" -Didea.log.path="$LOG" \
 -Dgateway.trusted.host.ui.not.changeable=true \
 -Djna.boot.library.path="$JB/lib/jna/aarch64" -Dpty4j.preferred.native.folder="$JB/lib/pty4j" \
 -Dintellij.platform.runtime.repository.path="$JB/modules/module-descriptors.dat" \
 -Dskiko.library.path="$JB/lib/skiko-awt-runtime-all" -Dfile.encoding=UTF-8 \
 com.intellij.idea.Main \
 'jetbrains-gateway://connect#type=ssh&host=H&user=U&port=22&projectPath=P&productCode=IU&buildNumber=262.10968.63'
```

Watch for Gateway's "Trying to connect using the link", any SSH or "minimal
requirements" dialog, then a client window on the folder.

To undo: quit the client and Gateway. On the far machine stop the backend the trial
started, by its process id, and remove `~/.cache/JetBrains`, `~/.config/JetBrains`,
`~/.local/share/JetBrains`, `~/.java/.userPrefs/jetbrains` and the folder's `.idea/`,
if they were absent before. Locally remove the client under
`~/Library/Caches/JetBrains/JetBrainsClientDist` and the trial's log folder.

## Unproved

- A connection with no click.
- arm64 machines: the link's catalogue lookup hardcodes `Linux X86_64`.
- Whether a backend of the IDE's own build reuses the IDE's embedded frontend
  instead of downloading a client.
- Whether the JetBrains process that claims `jetbrains:` accepts Toolbox's links.
- Other editors. VS Code and its forks take `--remote ssh-remote+<host> <folder>`;
  not checked, since none is installed.

## Resolved when

The owner asks again and one command opens a far folder of his in his IDE, on a
Linux machine of his, and the right sidebar has the second setting; or he strikes
it.

## Sources

- [Command-line interface](https://www.jetbrains.com/help/idea/working-with-the-ide-features-from-command-line.html)
- [Connect and work with JetBrains Gateway, IntelliJ IDEA 2026.2](https://www.jetbrains.com/help/idea/2026.2/remote-development-a.html)
- [Remote development prerequisites, IntelliJ IDEA 2026.2](https://www.jetbrains.com/help/idea/2026.2/prerequisites.html)
- [Remote development prerequisites, GoLand](https://www.jetbrains.com/help/go/prerequisites.html)
- [Manage remote projects, Toolbox App](https://www.jetbrains.com/help/toolbox-app/gettings-started-with-ssh.html)
- [Automatically open JetBrains Gateway and connect, support thread](https://intellij-support.jetbrains.com/hc/en-us/community/posts/5504036610706-Automatically-open-Jetbrains-Gateway-and-connect-to-tcp-link-to-connect-to-remote-server)
