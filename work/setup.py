"""Build the personal Work client, open the native PAT dialog and register its card."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile


def work_runtime():
    if sys.platform == "win32":
        profile_dir = os.environ.get("APPDATA")
        if not profile_dir or not Path(profile_dir).is_absolute():
            raise RuntimeError("Open setup in your local Windows Kimi Work profile (APPDATA is unavailable)")
        profile = Path(profile_dir) / "kimi-desktop"
        apps = []
    elif sys.platform == "darwin":
        profile = Path.home() / "Library/Application Support/kimi-desktop"
        apps = [folder / "Kimi.app/Contents/Resources/resources/daimon-bundle"
                for folder in (Path("/Applications"), Path.home() / "Applications")]
    else:
        raise RuntimeError("Use Kimi Work on Windows x64 or an Apple silicon Mac")
    roots = [bundle / "app/daimon" for bundle in [profile / "daimon-bundle", *apps]]
    active = os.environ.get("DAIMON_ADAPTER_PACKAGE_ROOT")
    if active and Path(active).is_absolute():
        roots.append(Path(active))
    for root in roots:
        cli = root / "dist/src/runner/cli.js"
        validator = root / "assets/builtin-skills/plugin-builder/scripts/validate_plugin.py"
        if cli.is_file() and validator.is_file():
            break
    else:
        raise RuntimeError("Open a local Kimi Work chat with Plugin Builder installed")
    share = Path(os.environ.get("KIMI_SHARE_DIR") or profile / "daimon-share")
    if not share.is_absolute() or not (share / "daimon").is_dir():
        raise RuntimeError("The active Kimi Work profile is unavailable; open Work and try again")
    # Work's node.cmd delegates to KIMI_DESKTOP_RUNTIME_NODE on Windows.
    nodes = [os.environ.get(name) for name in
             ("KIMI_DESKTOP_RUNTIME_NODE", "DAIMON_BUNDLE_NODE_BIN", "DAIMON_NODE_BIN")]
    pattern = "*/node.exe" if sys.platform == "win32" else "*/bin/node"
    nodes.extend(sorted((root.parent.parent / "runtime/node").glob(pattern), reverse=True))
    nodes.append(shutil.which("node"))
    for node in nodes:
        if not node or (sys.platform == "win32" and Path(node).suffix.lower() != ".exe"):
            continue
        if Path(node).is_absolute() and Path(node).is_file():
            return Path(node), cli, validator, share
    raise RuntimeError("Kimi Work's Node runtime was not found in this session")


def register(connection, plugin, runtime):
    name = "sworncard-work-" + hashlib.sha256(connection.encode("ascii")).hexdigest()[:20]
    directory = plugin.get("pluginDir") if isinstance(plugin, dict) else None
    if (not isinstance(plugin, dict) or plugin.get("pluginId") != name or
            not isinstance(directory, str) or not Path(directory).is_absolute()):
        raise RuntimeError("The local client did not return its personal plugin directory")
    node, cli, validator, share = runtime
    subprocess.run([sys.executable, "-I", "-B", validator, directory],
                   check=True, stdout=subprocess.DEVNULL)
    cmd = [node, cli, "kimi-plugin", "register-personal", directory, "--share-dir", share, "--json"]
    result = subprocess.run(cmd, check=True, stdout=subprocess.PIPE, encoding="utf-8")
    # Standalone Work may print an informational startup line before its JSON.
    raw = result.stdout[result.stdout.find("{"):]
    card = json.loads(raw)
    link = "kimi-work://plugin?id=" + name
    if (card.get("ok") is not True or card.get("id") != name or
            card.get("market") != "personal" or card.get("link") != link):
        raise RuntimeError("Work did not confirm registration in the Personal catalog")
    return link


def setup(connection=None):
    if connection is not None and (not isinstance(connection, str) or not re.fullmatch(r"pc_[A-Za-z0-9_-]{43}", connection)):
        raise RuntimeError("Invalid explicit SwornCard connection ID")
    runtime = work_runtime()
    with tempfile.TemporaryDirectory(prefix="sworncard-work-") as folder:
        binary = Path(folder) / ("sworncard-work.exe" if sys.platform == "win32" else "sworncard-work")
        subprocess.run([sys.executable, "-I", "-B", Path(__file__).with_name("build.py"), binary], check=True)
        # Only the native program accesses the PAT. Its stdout contains public registration data.
        command = [binary, "setup"]
        if connection is not None:
            command.append(connection)
        result = subprocess.run(command, check=True, stdout=subprocess.PIPE, encoding="utf-8")
        plugin = json.loads(result.stdout)
        selected = plugin.get("connectionId") if isinstance(plugin, dict) else None
        if not isinstance(selected, str) or not re.fullmatch(r"pc_[A-Za-z0-9_-]{43}", selected):
            raise RuntimeError("The local client did not return its public connection ID")
        if connection is not None and selected != connection:
            raise RuntimeError("PAT does not match the connection selected in the cabinet")
        link = register(selected, plugin, runtime)
    print(link)


if __name__ == "__main__":
    try:
        if len(sys.argv) > 2:
            raise RuntimeError("Usage: setup.py [public connection ID]")
        setup(sys.argv[1] if len(sys.argv) == 2 else None)
    except (OSError, ValueError, RuntimeError, subprocess.CalledProcessError) as exc:
        # The helper and the vendor CLI report the failing step on stderr.
        sys.exit(str(exc) if isinstance(exc, RuntimeError) else "Kimi Work setup did not complete")
