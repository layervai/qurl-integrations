#!/usr/bin/env python3
"""Generate LayerV.Qurl manifests from verified release archives.

The caller must verify the Sigstore signature on checksums.txt first.
Verify the Windows ZIP bytes against it without running or extracting them.
"""
import argparse
import hashlib
import re
import zipfile
from pathlib import Path

PACKAGE = "LayerV.Qurl"
MANIFEST_VERSION = "1.12.0"
RELEASE_REPO = "https://github.com/layervai/qurl-integrations"
STABLE_TAG = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")
CHECKSUM_ENTRY = re.compile(r"([0-9a-fA-F]{64})[ \t]+\*?(.+)")
ARCHITECTURES = (("amd64", "x64"), ("arm64", "arm64"))


def generate(tag: str, downloads: Path, output: Path) -> None:
    if STABLE_TAG.fullmatch(tag) is None:
        raise ValueError("expected a stable CLI tag of the form vX.Y.Z")
    version = tag[1:]
    filenames = {
        f"qurl_{version}_windows_{goarch}.zip": architecture
        for goarch, architecture in ARCHITECTURES
    }
    checksums = {}
    for line in (downloads / "checksums.txt").read_text(encoding="utf-8").splitlines():
        match = CHECKSUM_ENTRY.fullmatch(line)
        if match is None:
            raise ValueError("malformed checksums.txt entry")
        digest, filename = match.groups()
        if filename in filenames:
            if filename in checksums:
                raise ValueError(f"duplicate checksum for {filename}")
            checksums[filename] = digest.upper()

    installers = []
    for filename, architecture in filenames.items():
        if filename not in checksums:
            raise ValueError(f"missing checksum for {filename}")
        archive = downloads / filename
        with archive.open("rb") as stream:
            actual = hashlib.file_digest(stream, "sha256").hexdigest().upper()
        if actual != checksums[filename]:
            raise ValueError(f"checksum mismatch for {filename}")
        with zipfile.ZipFile(archive) as package:
            if package.namelist().count("qurl.exe") != 1:
                raise ValueError(f"{filename} must contain exactly one root qurl.exe")
        installers.append(
            f"- Architecture: {architecture}\n"
            f"  InstallerUrl: {RELEASE_REPO}/releases/download/{tag}/{filename}\n"
            f"  InstallerSha256: {actual}\n"
        )

    # Match the existing community manifest's metadata and command alias.
    common = f"PackageIdentifier: {PACKAGE}\nPackageVersion: {version}\n"
    manifest_types = {
        "": ("version", "DefaultLocale: en-US\n"),
        ".installer": (
            "installer",
            "InstallerType: zip\n"
            "NestedInstallerType: portable\n"
            "NestedInstallerFiles:\n"
            "- RelativeFilePath: qurl.exe\n"
            "  PortableCommandAlias: qurl\n"
            "Installers:\n" + "".join(installers),
        ),
        ".locale.en-US": (
            "defaultLocale",
            "PackageLocale: en-US\n"
            "Publisher: LayerV\n"
            "PublisherUrl: https://layerv.ai/\n"
            "PrivacyUrl: https://layerv.ai/privacy/\n"
            "PackageName: Qurl\n"
            "PackageUrl: https://layerv.ai/qurl/\n"
            "License: MIT License\n"
            f"LicenseUrl: {RELEASE_REPO}/blob/{tag}/LICENSE\n"
            "ShortDescription: Share local apps and files privately with single-use, identity-bound links.\n"
            "Description: The qURL command-line tool shares local web apps, private APIs and files "
            "through expiring access links. It relies on LayerV's online service, connecting outbound "
            "to LayerV to publish resources and issue links, so an internet connection is required.\n",
        ),
    }
    output.mkdir(parents=True, exist_ok=False)
    for suffix, (kind, fields) in manifest_types.items():
        content = (
            f"# yaml-language-server: $schema=https://aka.ms/winget-manifest.{kind}.{MANIFEST_VERSION}.schema.json\n\n"
            f"{common}{fields}ManifestType: {kind}\nManifestVersion: {MANIFEST_VERSION}\n"
        )
        (output / f"{PACKAGE}{suffix}.yaml").write_text(content, encoding="utf-8", newline="\n")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--downloads", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    try:
        generate(args.tag, args.downloads, args.output)
    except (OSError, ValueError, zipfile.BadZipFile) as error:
        parser.exit(1, f"WinGet manifest generation failed: {error}\n")


if __name__ == "__main__":
    main()
