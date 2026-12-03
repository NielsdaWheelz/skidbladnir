# macbook docker desktop cannot start x86 containers

a privileged linux systemd test ran inside the shared docker desktop vm. afterward, the stock ubuntu x86 shell returned `exec format error`. removing the test container left that failure in place. existing nexus containers were still running.

on december 2, 2026 two fresh, unprivileged containers reproduced the failure. both shell binaries had x86-64 elf headers. a third fixture labeled amd64 started because its shell was actually arm64. evidence is in `joined-linux-install/shared-runtime-elf-check.json`. the stock linux release rehearsal has its own disposable vm.

close when docker desktop starts the stock ubuntu x86 shell and both prior nexus services are healthy. a desktop restart needs a window when those services can be interrupted.
