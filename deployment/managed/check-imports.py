"""Load the installed worker and its native extensions without opening a session."""

from importlib import import_module
from pathlib import Path
from pkgutil import walk_packages
from sysconfig import get_path

import skid_managed
from claude_agent_sdk import ClaudeSDKClient
from claude_agent_sdk._internal.transport.subprocess_cli import SubprocessCLITransport
from websockets.asyncio.client import unix_connect

for module in walk_packages(skid_managed.__path__, skid_managed.__name__ + "."):
    import_module(module.name)

site = Path(get_path("purelib"))
for path in sorted(site.rglob("*.so")):
    parts = (*path.relative_to(site).parent.parts, path.name.partition(".")[0])
    if all(part.isidentifier() for part in parts):
        import_module(".".join(parts))
