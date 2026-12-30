#!/usr/bin/env python3
"""Require both supported image platforms and optionally compare the mirrors."""
import json
from pathlib import Path
import re
import sys


def platform_digests(path):
    entries = json.loads(Path(path).read_text())["manifests"]
    digests = {}
    for entry in entries:
        platform = entry.get("platform", {})
        arch = platform.get("architecture")
        if platform.get("os") != "linux" or arch not in ("amd64", "arm64"):
            continue
        digest = entry["digest"]
        assert re.fullmatch(r"sha256:[0-9a-f]{64}", digest)
        assert arch not in digests, f"multiple images for {arch}"
        digests[arch] = digest
    assert set(digests) == {"amd64", "arm64"}, f"missing architectures: {digests}"
    return digests


if __name__ == "__main__":
    images = platform_digests(sys.argv[1])
    if len(sys.argv) > 2:
        assert images == platform_digests(sys.argv[2]), "registry platform digests differ"
    print("PASS image index:", images)
