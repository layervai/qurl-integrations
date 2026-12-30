#!/usr/bin/env python3
"""Offline regression tests for WinGet manifests."""
import hashlib
import runpy
import tempfile
import unittest
import zipfile
from pathlib import Path

generate = runpy.run_path(
    str(Path(__file__).with_name("generate-winget-manifests.py"))
)["generate"]


class ManifestTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.downloads = Path(self.temp.name) / "downloads"
        self.downloads.mkdir()
        self.output = Path(self.temp.name) / "manifests"
        self.tag = "v4.18.0"
        self.names = [
            "qurl_4.18.0_windows_amd64.zip",
            "qurl_4.18.0_windows_arm64.zip",
        ]
        for name in self.names:
            with zipfile.ZipFile(self.downloads / name, "w") as archive:
                archive.writestr("qurl.exe", name)
        self.checksum_file = self.downloads / "checksums.txt"
        self.write_checksums()

    def write_checksums(self):
        self.checksum_file.write_text(
            "".join(
                f"{hashlib.sha256((self.downloads / name).read_bytes()).hexdigest()}  {name}\n"
                for name in self.names
            ),
            encoding="utf-8",
        )

    def test_native_architectures_and_exact_release(self):
        generate(self.tag, self.downloads, self.output)
        self.assertEqual(
            sorted(path.name for path in self.output.iterdir()),
            ["LayerV.Qurl.installer.yaml", "LayerV.Qurl.locale.en-US.yaml", "LayerV.Qurl.yaml"],
        )
        for path in self.output.iterdir():
            content = path.read_text(encoding="utf-8")
            self.assertIn("PackageIdentifier: LayerV.Qurl\n", content)
            self.assertIn("PackageVersion: 4.18.0\n", content)
        installer = (self.output / "LayerV.Qurl.installer.yaml").read_text(encoding="utf-8")
        self.assertIn("NestedInstallerType: portable\n", installer)
        self.assertIn("PortableCommandAlias: qurl\n", installer)
        for architecture, name in zip(("x64", "arm64"), self.names):
            digest = hashlib.sha256((self.downloads / name).read_bytes()).hexdigest().upper()
            self.assertIn(
                f"- Architecture: {architecture}\n"
                f"  InstallerUrl: https://github.com/layervai/qurl-integrations/releases/download/v4.18.0/{name}\n"
                f"  InstallerSha256: {digest}\n",
                installer,
            )

    def test_invalid_tags(self):
        for tag in ("4.18.0", "v4.18.0-rc.1", "slack-v4.18.0", "v04.18.0", "v4.18.0/extra"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                generate(tag, self.downloads, self.output)
        self.assertFalse(self.output.exists())

    def test_missing_checksum(self):
        self.checksum_file.write_text(self.checksum_file.read_text().splitlines()[0] + "\n")
        with self.assertRaisesRegex(ValueError, "missing checksum"):
            generate(self.tag, self.downloads, self.output)
        self.assertFalse(self.output.exists())

    def test_duplicate_checksum(self):
        content = self.checksum_file.read_text(encoding="utf-8")
        self.checksum_file.write_text(content + content, encoding="utf-8")
        with self.assertRaisesRegex(ValueError, "duplicate checksum"):
            generate(self.tag, self.downloads, self.output)
        self.assertFalse(self.output.exists())

    def test_changed_archive(self):
        (self.downloads / self.names[0]).write_bytes(b"modified")
        with self.assertRaisesRegex(ValueError, "checksum mismatch"):
            generate(self.tag, self.downloads, self.output)
        self.assertFalse(self.output.exists())

    def test_missing_executable(self):
        with zipfile.ZipFile(self.downloads / self.names[0], "w") as archive:
            archive.writestr("nested/qurl.exe", b"binary")
        self.write_checksums()
        with self.assertRaisesRegex(ValueError, "root qurl.exe"):
            generate(self.tag, self.downloads, self.output)
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    unittest.main()
