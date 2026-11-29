#!/usr/bin/env python3
"""Verify signed Pigo release assets fetched over HTTPS, then smoke-test an installation."""

import argparse
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import urllib.parse
import urllib.request

from verify_candidate import check, verify_archives

MAX_MANIFEST = 64 << 10
MAX_ARCHIVE = 24 << 20


def https(url):
    parts = urllib.parse.urlsplit(url)
    return parts.scheme == "https" and parts.hostname and not (
        parts.username or parts.password or parts.fragment
    )


class HTTPSRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        check(https(newurl), "refused a non-HTTPS release redirect")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def fetch(base, name, target, maximum):
    url = f"{base.rstrip('/')}/{name}"
    opener = urllib.request.build_opener(HTTPSRedirect)
    with opener.open(url, timeout=30) as source, target.open("xb") as dest:
        check(https(source.geturl()), "release response did not use HTTPS")
        used = 0
        for chunk in iter(lambda: source.read(64 << 10), b""):
            used += len(chunk)
            check(used <= maximum, f"{name} exceeds the release size limit")
            dest.write(chunk)


def verify_signature(directory, keyring):
    check(keyring.is_file(), "a trusted public keyring is required")
    verifier = shutil.which("gpgv")
    check(verifier, "gpgv is required for release signature verification")
    with tempfile.TemporaryDirectory(prefix="pigo-gpgv-") as home:
        result = subprocess.run([
            verifier, "--homedir", home, "--keyring", str(keyring.resolve()),
            str(directory / "SHA256SUMS.asc"), str(directory / "SHA256SUMS"),
        ], capture_output=True, timeout=20)
    check(result.returncode == 0, "release checksum signature does not match the trusted keyring")


def assets(version):
    return [f"pigo_{version}_{target}.tar.gz" for target in ("darwin_arm64", "linux_amd64")]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("base_url", help="HTTPS directory containing the release assets")
    parser.add_argument("--version", required=True, help="exact stable version, including v prefix")
    parser.add_argument("--keyring", type=Path, required=True, help="independently trusted GPG public keyring")
    opts = parser.parse_args()
    check(re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", opts.version), "expected a stable vX.Y.Z version")
    check(https(opts.base_url) and not urllib.parse.urlsplit(opts.base_url).query, "expected a public HTTPS base directory")
    with tempfile.TemporaryDirectory(prefix="pigo-public-") as tmp:
        directory = Path(tmp)
        for name in ("SHA256SUMS", "SHA256SUMS.asc"):
            fetch(opts.base_url, name, directory / name, MAX_MANIFEST)
        verify_signature(directory, opts.keyring)
        names = assets(opts.version)
        for name in names:
            fetch(opts.base_url, name, directory / name, MAX_ARCHIVE)
        check(set(verify_archives(directory)) == set(names), "signed archives do not match the requested release version")
        verifier = Path(__file__).resolve().with_name("verify_candidate.py")
        subprocess.run([sys.executable, str(verifier), str(directory), "--require-tag", "--require-license"], check=True)


if __name__ == "__main__":
    main()
