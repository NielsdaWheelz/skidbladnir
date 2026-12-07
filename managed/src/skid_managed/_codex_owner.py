"""Own one Codex daemon until its worker closes the pipe, then drain it."""

import json
import os
import signal
import subprocess
import sys
import tempfile
import threading
from pathlib import Path


def main() -> int:
    executable, lease = sys.argv[1:]
    fds = (int(lease),) if lease else ()
    # macOS limits Unix socket paths to 104 bytes. The owner removes this
    # directory even when its originating worker has been killed.
    with tempfile.TemporaryDirectory(prefix="skid-codex-", dir="/tmp") as directory:
        path = Path(directory) / "rpc"
        with subprocess.Popen(
            [executable, "app-server", "--listen", f"unix://{path}"],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            pass_fds=fds,
        ) as child:
            if fds:
                os.close(fds[0])

            def drain_on_close() -> None:
                os.read(0, 1)
                child.send_signal(signal.SIGHUP)

            threading.Thread(target=drain_on_close, daemon=True).start()
            try:
                os.write(1, (json.dumps([child.pid, str(path)]) + "\n").encode())
            except BrokenPipeError:
                pass  # The closed input pipe also requests the native drain.
            return child.wait()


if __name__ == "__main__":
    sys.exit(main())
