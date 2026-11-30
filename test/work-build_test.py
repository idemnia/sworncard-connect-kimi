#!/usr/bin/env python3

from __future__ import annotations

import hashlib
import importlib.util
import io
import json
import os
import stat
import subprocess
import sys
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path
from unittest import mock

sys.dont_write_bytecode = True


ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location("sworncard_work_build", ROOT / "work" / "build.py")
assert SPEC is not None and SPEC.loader is not None
BUILD = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = BUILD
SPEC.loader.exec_module(BUILD)


SETUP_SPEC = importlib.util.spec_from_file_location("sworncard_work_setup", ROOT / "work" / "setup.py")
assert SETUP_SPEC is not None and SETUP_SPEC.loader is not None
SETUP = importlib.util.module_from_spec(SETUP_SPEC)
SETUP_SPEC.loader.exec_module(SETUP)


class SetupTests(unittest.TestCase):
    def test_dialog_selects_and_registration_uses_the_public_connection(self):
        connection = "pc_" + "A" * 43
        manifest = {
            "connectionId": connection,
            "pluginId": "sworncard-work-" + hashlib.sha256(connection.encode("ascii")).hexdigest()[:20],
            "pluginDir": str(Path("/fixture-dir").resolve()),
        }
        runtime = object()
        result = subprocess.CompletedProcess([], 0, stdout=json.dumps(manifest))
        with mock.patch.object(SETUP, "work_runtime", return_value=runtime), mock.patch.object(
            SETUP.subprocess, "run", return_value=result
        ) as run, mock.patch.object(SETUP, "register", return_value="fixture-link") as register, mock.patch("builtins.print") as output:
            SETUP.setup()
        build, dialog = run.call_args_list
        self.assertEqual(build.args[0][:3], [sys.executable, "-I", "-B"])
        self.assertEqual(build.args[0][3].name, "build.py")
        self.assertEqual(dialog.args[0], [build.args[0][-1], "setup"])
        self.assertFalse(Path(build.args[0][-1]).parent.exists())
        register.assert_called_once_with(connection, manifest, runtime)
        output.assert_called_once_with("fixture-link")

    def test_cancelled_dialog_does_not_register(self):
        with mock.patch.object(SETUP, "work_runtime"), mock.patch.object(
            SETUP.subprocess, "run", side_effect=[None, subprocess.CalledProcessError(1, "native dialog")]
        ), mock.patch.object(SETUP, "register") as register:
            with self.assertRaises(subprocess.CalledProcessError):
                SETUP.setup()
        register.assert_not_called()

    def test_explicit_connection_is_preserved_and_must_match_the_native_result(self):
        connection = "pc_" + "A" * 43
        manifest = {
            "connectionId": connection,
            "pluginId": "sworncard-work-" + hashlib.sha256(connection.encode("ascii")).hexdigest()[:20],
            "pluginDir": str(Path("/fixture-dir").resolve()),
        }
        result = subprocess.CompletedProcess([], 0, stdout=json.dumps(manifest))
        with mock.patch.object(SETUP, "work_runtime", return_value=object()), mock.patch.object(
            SETUP.subprocess, "run", return_value=result
        ) as run, mock.patch.object(SETUP, "register", return_value="fixture-link") as register, mock.patch("builtins.print"):
            SETUP.setup(connection)
        self.assertEqual(run.call_args_list[1].args[0][-1], connection)
        register.assert_called_once_with(connection, manifest, mock.ANY)

        manifest["connectionId"] = "pc_" + "B" * 43
        result = subprocess.CompletedProcess([], 0, stdout=json.dumps(manifest))
        with mock.patch.object(SETUP, "work_runtime", return_value=object()), mock.patch.object(
            SETUP.subprocess, "run", return_value=result
        ), mock.patch.object(SETUP, "register") as register:
            with self.assertRaises(RuntimeError):
                SETUP.setup(connection)
        register.assert_not_called()


class BuildScriptTests(unittest.TestCase):
    def test_supported_native_targets_are_exact(self) -> None:
        with mock.patch.object(BUILD.platform, "system", return_value="Windows"), mock.patch.object(
            BUILD.platform, "machine", return_value="AMD64"
        ):
            self.assertEqual(BUILD.native_target(), ("windows", "amd64"))
        with mock.patch.object(BUILD.platform, "system", return_value="Darwin"), mock.patch.object(
            BUILD.platform, "machine", return_value="arm64"
        ):
            self.assertEqual(BUILD.native_target(), ("darwin", "arm64"))
        with mock.patch.object(BUILD.platform, "system", return_value="Linux"):
            with self.assertRaises(BUILD.BuildError):
                BUILD.native_target()

    def test_output_is_never_overwritten(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root / "source"
            output = root / "output"
            source.write_bytes(b"new")
            output.write_bytes(b"existing")
            with self.assertRaises(BUILD.BuildError):
                BUILD.publish_exclusive(source, output)
            self.assertEqual(output.read_bytes(), b"existing")

    def test_output_does_not_follow_a_dangling_symlink(self) -> None:
        if os.name == "nt":
            self.skipTest("creating symlinks is not available to ordinary Windows CI users")
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            output = root / "output"
            output.symlink_to(root / "missing")
            with self.assertRaises(BUILD.BuildError):
                BUILD.checked_output_path(str(output))

    def test_publish_does_not_unlink_when_exclusive_create_fails(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root / "source"
            source.write_bytes(b"synthetic")
            with mock.patch.object(BUILD.os, "open", side_effect=PermissionError), mock.patch.object(
                BUILD.Path, "unlink"
            ) as unlink:
                with self.assertRaises(PermissionError):
                    BUILD.publish_exclusive(source, root / "output")
                unlink.assert_not_called()

    def test_zip_extraction_rejects_traversal_and_links(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            traversal = root / "traversal.zip"
            with zipfile.ZipFile(traversal, "w") as archive:
                archive.writestr("go/../outside", b"bad")
            with self.assertRaises(BUILD.BuildError):
                BUILD.extract_zip_safely(traversal, root / "one")

            linked = root / "link.zip"
            info = zipfile.ZipInfo("go/bin/go.exe")
            info.create_system = 3
            info.external_attr = (stat.S_IFLNK | 0o777) << 16
            with zipfile.ZipFile(linked, "w") as archive:
                archive.writestr(info, "outside")
            with self.assertRaises(BUILD.BuildError):
                BUILD.extract_zip_safely(linked, root / "two")

    def test_archive_member_must_be_an_unambiguous_relative_path(self) -> None:
        for name in ("go/a/./b", "go/d:/file", "go/a//b", "go/file:stream"):
            with self.subTest(name=name), self.assertRaises(BUILD.BuildError):
                BUILD._safe_member_path(name)

    def test_zip_extraction_accepts_only_the_go_root(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            archive_path = root / "safe.zip"
            with zipfile.ZipFile(archive_path, "w") as archive:
                archive.writestr("go/bin/go.exe", b"synthetic")
            destination = root / "sdk"
            destination.mkdir()
            BUILD.extract_zip_safely(archive_path, destination)
            self.assertEqual((destination / "go" / "bin" / "go.exe").read_bytes(), b"synthetic")

    def test_tar_extraction_rejects_traversal_and_links(self) -> None:
        for name, member in (
            ("traversal", tarfile.TarInfo("go/../../outside")),
            ("link", tarfile.TarInfo("go/bin/go")),
        ):
            with self.subTest(name=name), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                archive_path = root / "sdk.tar.gz"
                if name == "link":
                    member.type = tarfile.SYMTYPE
                    member.linkname = "../../outside"
                else:
                    member.size = 1
                with tarfile.open(archive_path, "w:gz") as archive:
                    archive.addfile(member, io.BytesIO(b"x") if member.isfile() else None)
                with self.assertRaises(BUILD.BuildError):
                    BUILD.extract_tar_safely(archive_path, root / "sdk")

    def test_build_environment_ignores_external_go_and_compiler_overrides(self) -> None:
        poisoned = {
            "GOFLAGS": "-toolexec=untrusted",
            "GOOS": "plan9",
            "GOARCH": "386",
            "GOWORK": "/untrusted",
            "GOTOOLCHAIN": "auto",
            "GOPROXY": "https://untrusted.invalid",
            "GOSUMDB": "sum.untrusted.invalid",
            "CGO_ENABLED": "1",
            "CC": "/untrusted/cc",
            "CXX": "/untrusted/cxx",
            "PATH": "/untrusted/bin",
        }
        with tempfile.TemporaryDirectory() as temporary, mock.patch.dict(os.environ, poisoned, clear=False):
            root = Path(temporary)
            go = root / "go" / "bin" / "go.exe"
            go.parent.mkdir(parents=True)
            environment = BUILD.build_environment(root, go, ("windows", "amd64"))
        self.assertEqual(environment["GOFLAGS"], "")
        self.assertEqual(environment["GOOS"], "windows")
        self.assertEqual(environment["GOARCH"], "amd64")
        self.assertEqual(environment["GOWORK"], "off")
        self.assertEqual(environment["GOTOOLCHAIN"], "local")
        self.assertEqual(environment["GOPROXY"], "off")
        self.assertEqual(environment["GOSUMDB"], "off")
        self.assertEqual(environment["CGO_ENABLED"], "0")
        self.assertNotIn("CC", environment)
        self.assertNotIn("CXX", environment)
        self.assertNotIn("/untrusted/bin", environment["PATH"])

    def test_darwin_build_rewrites_the_linker_uuid_from_the_go_build_id(self) -> None:
        go = Path("/private/go/bin/go")
        output = Path("/private/output")
        darwin = BUILD.go_build_command(go, output, ("darwin", "arm64"))
        windows = BUILD.go_build_command(go, output, ("windows", "amd64"))
        self.assertIn("-ldflags=-B=gobuildid", darwin)
        self.assertNotIn("-ldflags", " ".join(windows))
        self.assertNotIn("-buildid=", " ".join(darwin + windows))


if __name__ == "__main__":
    unittest.main()
