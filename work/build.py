#!/usr/bin/env python3
"""Reproducibly build the local Kimi Work client from reviewed source."""

from __future__ import annotations

import hashlib
import os
import platform
import shutil
import ssl
import stat
import subprocess
import sys
import tarfile
import tempfile
import urllib.error
import urllib.parse
import urllib.request
import zipfile
from pathlib import Path, PurePosixPath


GO_VERSION = "1.27.4"
MAX_EXTRACTED_BYTES = 1_000_000_000
OFFICIAL_DOWNLOAD_HOSTS = frozenset({"go.dev", "dl.google.com"})

SDK = {
    ("windows", "amd64"): {
        "filename": f"go{GO_VERSION}.windows-amd64.zip",
        "sha256": "178ab98950ac69ab25069307dc6ade79f3816e414cce95b4da166a115cde1e7e",
        "size": 79_077_744,
    },
    ("darwin", "arm64"): {
        "filename": f"go{GO_VERSION}.darwin-arm64.tar.gz",
        "sha256": "91a44a2b8a716600ad94a4f143e156116620db8828086a6e3602291be9bd0bb4",
        "size": 68_231_011,
    },
}


class BuildError(RuntimeError):
    """A user-actionable, secret-free build failure."""


def native_target() -> tuple[str, str]:
    system = platform.system().lower()
    machine = platform.machine().lower()
    if system == "windows" and machine in {"amd64", "x86_64"}:
        return "windows", "amd64"
    if system == "darwin" and machine in {"arm64", "aarch64"}:
        return "darwin", "arm64"
    raise BuildError("supported build hosts are Windows x64 and macOS Apple silicon")


def checked_output_path(value: str) -> Path:
    if not value or "\x00" in value:
        raise BuildError("an output path is required")
    output = Path(os.path.abspath(Path(value).expanduser()))
    if os.path.lexists(output):
        raise BuildError("the output path already exists; choose a new path")
    if not output.parent.is_dir():
        raise BuildError("the output directory does not exist")
    return output


def _minimal_probe_environment() -> dict[str, str]:
    environment: dict[str, str] = {
        "GOENV": "off",
        "GOTOOLCHAIN": "local",
        "GOWORK": "off",
    }
    for name in ("SYSTEMROOT", "WINDIR", "COMSPEC", "PATHEXT", "TEMP", "TMP"):
        if name in os.environ:
            environment[name] = os.environ[name]
    return environment


def go_identity(go: Path) -> str | None:
    try:
        completed = subprocess.run(
            [str(go), "version"],
            check=True,
            capture_output=True,
            text=True,
            timeout=15,
            env=_minimal_probe_environment(),
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return completed.stdout.strip()


def exact_go(go: Path, target: tuple[str, str]) -> bool:
    return go_identity(go) == f"go version go{GO_VERSION} {target[0]}/{target[1]}"


def _validate_download_url(value: str) -> None:
    parsed = urllib.parse.urlsplit(value)
    if (
        parsed.scheme != "https"
        or parsed.hostname not in OFFICIAL_DOWNLOAD_HOSTS
        or parsed.username is not None
        or parsed.password is not None
    ):
        raise BuildError("Go SDK download left the approved official HTTPS hosts")


class _OfficialRedirectHandler(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):  # type: ignore[no-untyped-def]
        _validate_download_url(newurl)
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def download_sdk(destination: Path, metadata: dict[str, object]) -> None:
    filename = str(metadata["filename"])
    url = f"https://go.dev/dl/{filename}"
    _validate_download_url(url)
    request = urllib.request.Request(url, headers={"User-Agent": "SwornCard-KimiWork-source-build/1"})
    opener = urllib.request.build_opener(
        urllib.request.HTTPSHandler(context=ssl.create_default_context()),
        _OfficialRedirectHandler(),
    )
    digest = hashlib.sha256()
    count = 0
    try:
        with opener.open(request, timeout=60) as response, destination.open("xb") as output:
            _validate_download_url(response.geturl())
            while True:
                chunk = response.read(1024 * 1024)
                if not chunk:
                    break
                count += len(chunk)
                if count > int(metadata["size"]):
                    raise BuildError("Go SDK download exceeded its pinned size")
                digest.update(chunk)
                output.write(chunk)
    except BuildError:
        destination.unlink(missing_ok=True)
        raise
    except (OSError, urllib.error.URLError) as exc:
        destination.unlink(missing_ok=True)
        raise BuildError("could not download the pinned Go SDK over HTTPS") from exc
    if count != int(metadata["size"]) or digest.hexdigest() != metadata["sha256"]:
        destination.unlink(missing_ok=True)
        raise BuildError("the downloaded Go SDK did not match its pinned digest and size")


def _safe_member_path(name: str) -> tuple[str, ...]:
    if not name or "\x00" in name or "\\" in name:
        raise BuildError("the Go SDK archive contains an unsafe path")
    raw_parts = name.split("/")
    if name.startswith("/") or any(
        part in {"", ".", ".."} or ":" in part for part in raw_parts
    ):
        raise BuildError("the Go SDK archive contains an unsafe path")
    path = PurePosixPath(*raw_parts)
    if not path.parts or path.parts[0] != "go":
        raise BuildError("the Go SDK archive has an unexpected root")
    return path.parts


def _claim_member(seen: set[str], parts: tuple[str, ...]) -> None:
    key = "/".join(parts).casefold()
    if key in seen:
        raise BuildError("the Go SDK archive contains a duplicate path")
    seen.add(key)


def extract_zip_safely(archive: Path, destination: Path) -> None:
    seen: set[str] = set()
    total = 0
    try:
        with zipfile.ZipFile(archive) as source:
            for member in source.infolist():
                parts = _safe_member_path(member.filename.rstrip("/"))
                _claim_member(seen, parts)
                mode = (member.external_attr >> 16) & 0xFFFF
                kind = stat.S_IFMT(mode)
                if kind not in {0, stat.S_IFREG, stat.S_IFDIR}:
                    raise BuildError("the Go SDK archive contains a link or special file")
                target = destination.joinpath(*parts)
                if member.is_dir() or kind == stat.S_IFDIR:
                    target.mkdir(parents=True, exist_ok=False)
                    continue
                total += member.file_size
                if total > MAX_EXTRACTED_BYTES:
                    raise BuildError("the Go SDK archive expands beyond the allowed size")
                target.parent.mkdir(parents=True, exist_ok=True)
                with source.open(member) as input_file, target.open("xb") as output_file:
                    shutil.copyfileobj(input_file, output_file, 1024 * 1024)
    except (OSError, zipfile.BadZipFile) as exc:
        raise BuildError("could not safely extract the pinned Go SDK") from exc


def extract_tar_safely(archive: Path, destination: Path) -> None:
    seen: set[str] = set()
    total = 0
    try:
        with tarfile.open(archive, mode="r:gz") as source:
            for member in source:
                parts = _safe_member_path(member.name.rstrip("/"))
                _claim_member(seen, parts)
                target = destination.joinpath(*parts)
                if member.isdir():
                    target.mkdir(parents=True, exist_ok=False)
                    continue
                if not member.isfile():
                    raise BuildError("the Go SDK archive contains a link or special file")
                total += member.size
                if total > MAX_EXTRACTED_BYTES:
                    raise BuildError("the Go SDK archive expands beyond the allowed size")
                input_file = source.extractfile(member)
                if input_file is None:
                    raise BuildError("the Go SDK archive contains an unreadable file")
                target.parent.mkdir(parents=True, exist_ok=True)
                with input_file, target.open("xb") as output_file:
                    shutil.copyfileobj(input_file, output_file, 1024 * 1024)
                target.chmod(member.mode & 0o777)
    except (OSError, tarfile.TarError) as exc:
        raise BuildError("could not safely extract the pinned Go SDK") from exc


def acquire_go(private: Path, target: tuple[str, str]) -> Path:
    installed = shutil.which("go")
    if installed:
        candidate = Path(installed).resolve()
        if exact_go(candidate, target):
            return candidate

    metadata = SDK[target]
    archive = private / str(metadata["filename"])
    download_sdk(archive, metadata)
    sdk_root = private / "sdk"
    sdk_root.mkdir(mode=0o700)
    if target[0] == "windows":
        extract_zip_safely(archive, sdk_root)
        go = sdk_root / "go" / "bin" / "go.exe"
    else:
        extract_tar_safely(archive, sdk_root)
        go = sdk_root / "go" / "bin" / "go"
    archive.unlink()
    if not exact_go(go, target):
        raise BuildError("the extracted Go SDK identity did not match the pinned platform")
    return go


def _start_apple_tool_install() -> None:
    try:
        subprocess.run(["/usr/bin/xcode-select", "--install"], check=False, timeout=15)
    except (OSError, subprocess.SubprocessError):
        pass
    raise BuildError(
        "Apple Command Line Tools are required. Complete the standard "
        "xcode-select --install window, then rerun this build before entering a PAT."
    )


def macos_toolchain() -> tuple[Path, Path]:
    try:
        clang_result = subprocess.run(
            ["/usr/bin/xcrun", "--find", "clang"],
            check=True,
            capture_output=True,
            text=True,
            timeout=15,
        )
        sdk_result = subprocess.run(
            ["/usr/bin/xcrun", "--sdk", "macosx", "--show-sdk-path"],
            check=True,
            capture_output=True,
            text=True,
            timeout=15,
        )
    except (OSError, subprocess.SubprocessError):
        _start_apple_tool_install()
    clang = Path(clang_result.stdout.strip())
    sdk = Path(sdk_result.stdout.strip())
    if not clang.is_absolute() or not clang.is_file() or not sdk.is_absolute() or not sdk.is_dir():
        _start_apple_tool_install()
    return clang.resolve(), sdk.resolve()


def build_environment(
    private: Path,
    go: Path,
    target: tuple[str, str],
    mac_tools: tuple[Path, Path] | None = None,
) -> dict[str, str]:
    environment = _minimal_probe_environment()
    for name in ("HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "LANG", "LC_ALL"):
        if name in os.environ:
            environment[name] = os.environ[name]

    cache = private / "cache"
    module_cache = private / "modules"
    workspace = private / "gopath"
    temporary = private / "gotmp"
    for directory in (cache, module_cache, workspace, temporary):
        directory.mkdir(mode=0o700)

    environment.update(
        {
            "CGO_ENABLED": "0" if target[0] == "windows" else "1",
            "GOCACHE": str(cache),
            "GOMODCACHE": str(module_cache),
            "GOENV": "off",
            "GOFLAGS": "",
            "GOOS": target[0],
            "GOARCH": target[1],
            "GOPATH": str(workspace),
            "GOPROXY": "off",
            "GOSUMDB": "off",
            "GOTOOLCHAIN": "local",
            "GOTMPDIR": str(temporary),
            "GOWORK": "off",
        }
    )
    if target[0] == "windows":
        system_root = environment.get("SYSTEMROOT") or environment.get("WINDIR", r"C:\Windows")
        environment["PATH"] = os.pathsep.join(
            [str(go.parent), str(Path(system_root) / "System32"), system_root]
        )
    else:
        if mac_tools is None:
            raise BuildError("the macOS compiler and SDK were not selected")
        clang, sdk = mac_tools
        environment.update(
            {
                "CC": str(clang),
                "SDKROOT": str(sdk),
                "PATH": os.pathsep.join([str(go.parent), "/usr/bin", "/bin", "/usr/sbin", "/sbin"]),
            }
        )
    return environment


def require_standard_library_module(source: Path) -> None:
    try:
        lines = (source / "go.mod").read_text(encoding="utf-8").splitlines()
    except OSError as exc:
        raise BuildError("could not read the reviewed Go module") from exc
    forbidden = {"require", "replace", "exclude", "retract", "tool", "toolchain"}
    for line in lines:
        token = line.split("//", 1)[0].strip().split(maxsplit=1)
        if token and token[0] in forbidden:
            raise BuildError("the Work client module is not standard-library-only")


def publish_exclusive(source: Path, output: Path) -> None:
    descriptor = -1
    created = False
    try:
        descriptor = os.open(output, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o700)
        created = True
        with source.open("rb") as input_file, os.fdopen(descriptor, "wb") as output_file:
            descriptor = -1
            shutil.copyfileobj(input_file, output_file, 1024 * 1024)
            output_file.flush()
            os.fsync(output_file.fileno())
        output.chmod(0o700)
    except FileExistsError as exc:
        raise BuildError("the output path already exists; it was not overwritten") from exc
    except OSError:
        if created:
            output.unlink(missing_ok=True)
        raise
    finally:
        if descriptor >= 0:
            os.close(descriptor)


def go_build_command(go: Path, built: Path, target: tuple[str, str]) -> list[str]:
    command = [
        str(go),
        "build",
        "-buildvcs=false",
        "-trimpath",
    ]
    if target[0] == "darwin":
        # Keep Go's deterministic build ID. After external linking, cmd/link
        # replaces Apple's random LC_UUID with the UUID derived from that ID.
        command.append("-ldflags=-B=gobuildid")
    return command + ["-o", str(built), "."]


def build(output: Path) -> None:
    target = native_target()
    source = Path(__file__).resolve().parent
    require_standard_library_module(source)
    with tempfile.TemporaryDirectory(prefix="sworncard-work-build-") as temporary_name:
        private = Path(temporary_name)
        tools = macos_toolchain() if target[0] == "darwin" else None
        go = acquire_go(private, target)
        environment = build_environment(private, go, target, tools)
        built = private / ("sworncard-work.exe" if target[0] == "windows" else "sworncard-work")
        try:
            subprocess.run(
                go_build_command(go, built, target),
                cwd=source,
                env=environment,
                check=True,
            )
        except (OSError, subprocess.SubprocessError) as exc:
            raise BuildError("the reviewed Work client source did not compile") from exc
        if not built.is_file():
            raise BuildError("the Go build did not produce a client binary")
        publish_exclusive(built, output)


def main(argv: list[str]) -> int:
    if len(argv) != 2:
        print("Usage: python3 build.py <outputPath>", file=sys.stderr)
        return 2
    try:
        output = checked_output_path(argv[1])
        build(output)
    except BuildError as exc:
        print(f"Build failed: {exc}", file=sys.stderr)
        return 1
    except OSError:
        print("Build failed: the requested output could not be written", file=sys.stderr)
        return 1
    print(f"Built SwornCard Kimi Work client: {output}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
