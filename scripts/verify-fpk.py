#!/usr/bin/env python3
"""Check the actual universal fnOS package before publishing it."""
import hashlib
import io
import json
from pathlib import Path, PurePosixPath
import subprocess
import sys
import tarfile


def members(archive):
    entries = archive.getmembers()
    names = [item.name for item in entries]
    assert len(names) == len(set(names)), "duplicate archive entry"
    assert all(not PurePosixPath(n).is_absolute() and ".." not in PurePosixPath(n).parts
               for n in names), "invalid archive path"
    assert all(item.isfile() or item.isdir() for item in entries), "unexpected archive entry"
    return entries


def read(archive, name):
    with archive.extractfile(name) as stream:
        return stream.read()


def main(path, version, registry):
    assert path.name == f"print-portal_{version}_all.fpk"
    with tarfile.open(path, "r:gz") as fpk:
        entries = members(fpk)
        manifest = dict(tuple(map(str.strip, line.split("=", 1)))
                        for line in read(fpk, "manifest").decode().splitlines() if "=" in line)
        assert manifest["appname"] == "print-portal"
        assert manifest["version"] == version and manifest["platform"] == "all"
        payload = read(fpk, "app.tgz")
        assert manifest["checksum"] == hashlib.md5(payload).hexdigest()
        for file in ("config/resource", "config/privilege", "ui/config", "wizard/install", "wizard/config"):
            json.loads(read(fpk, file))
        for file in ("ICON.PNG", "ICON_256.PNG", "print-portal.sc"):
            assert fpk.getmember(file).size > 0
        for entry in entries:
            if entry.isfile() and entry.name.startswith("cmd/"):
                if entry.name != "cmd/direct-settings":
                    assert entry.mode & 0o111, f"{entry.name} is not executable"
                subprocess.run(["bash", "-n"], input=read(fpk, entry.name), check=True)
        setup = read(fpk, "cmd/service-setup").decode()
        assert f"DEFAULT_IMAGE_REGISTRY={registry}\n" in setup
        with tarfile.open(fileobj=io.BytesIO(payload), mode="r:gz") as app:
            app_entries = members(app)
            compose = read(app, "docker/docker-compose.yaml").decode()
            assert "${VERSION}" not in compose
            assert f"{registry}/frankevil/print-portal:{version}" in compose
            assert f"PRINT_PORTAL_VERSION={version}" in compose
            for entry in app_entries:
                if entry.isfile() and entry.name.startswith("ui/"):
                    assert read(app, entry.name) == read(fpk, entry.name)
    print(f"PASS {path.name}: {version}, all, {registry}, SHA-256 {hashlib.sha256(path.read_bytes()).hexdigest()}")


if __name__ == "__main__":
    main(Path(sys.argv[1]), sys.argv[2], sys.argv[3])
