#!/bin/bash
# Test release automation against local fixtures only; no GitHub or Docker calls.
set -euo pipefail
root="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
fixture="$tmp/fixture"
mkdir -p "$fixture/scripts" "$fixture/deployments/fnos-app/print-portal" "$tmp/bin"
cp "$root/scripts/build-fpk.sh" "$fixture/scripts/"
cp -R "$root/deployments/fnos-app/print-portal/fnos" "$fixture/deployments/fnos-app/print-portal/"
export GH_REPO=example/test MOCK_LOG="$tmp/log" MOCK_MODE FPK
export PATH="$tmp/bin:$PATH"
cat > "$tmp/bin/gh" <<'MOCK'
#!/bin/bash
set -eu
printf '%s\n' "$*" >> "$MOCK_LOG"
[ "$1" = release ]
case "$2" in
  view)
    case "$MOCK_MODE" in
      new|prerelease) echo 'release not found' >&2; exit 1 ;;
      existing) echo '{"isDraft":false,"assets":[{"name":"print-portal_0.0.1_all.fpk"}]}' ;;
      draft) echo '{"isDraft":true,"assets":[]}' ;;
      missing) echo '{"isDraft":false,"assets":[]}' ;;
      checksum) echo '{"isDraft":false,"assets":[{"name":"print-portal_0.0.1_all.fpk.sha256"}]}' ;;
      denied) echo 'HTTP 403' >&2; exit 1 ;;
      *) exit 2 ;;
    esac ;;
  create) [[ "$*" == *--verify-tag* && "$*" != *--clobber* ]] ;;
  upload) [[ "$*" != *--clobber* ]] ;;
  *) exit 2 ;;
esac
MOCK
cat > "$tmp/bin/curl" <<'MOCK'
#!/bin/bash
set -eu
printf '%s\n' "curl $*" >> "$MOCK_LOG"
last=""
url=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    https://github.com/example/test/releases/download/*) url="$1" ;;
    -o) shift; last="$1" ;;
  esac
  shift
done
[ -n "$url" ] && [ -n "$last" ]
if [[ "$url" == *.sha256 ]]; then cp "$FPK.sha256" "$last"; else cp "$FPK" "$last"; fi
MOCK
chmod +x "$tmp/bin/gh" "$tmp/bin/curl"
FPK="$(VERSION=0.0.1 PLATFORM=all IMAGE_REGISTRY=ghcr.io bash "$fixture/scripts/build-fpk.sh")"
python3 "$root/scripts/verify-fpk.py" "$FPK" 0.0.1 ghcr.io
run_release() { bash "$root/scripts/release-fpk.sh" v0.0.1 "$FPK" ghcr.io; }
for mode in new missing existing draft checksum denied; do
  MOCK_MODE="$mode"
  : > "$MOCK_LOG"
  case "$mode" in
    new)
      run_release
      grep -q 'release create v0.0.1' "$MOCK_LOG"
      [[ $(grep -c '^curl ' "$MOCK_LOG") == 2 ]]
      ;;
    missing)
      run_release
      grep -q 'release upload v0.0.1' "$MOCK_LOG"
      [[ $(grep -c '^curl ' "$MOCK_LOG") == 2 ]]
      ;;
    existing)
      run_release
      [[ $(wc -l < "$MOCK_LOG") == 1 ]]
      ;;
    draft|checksum|denied)
      if run_release; then echo "unexpected success for $mode" >&2; exit 1; fi
      [[ $(wc -l < "$MOCK_LOG") == 1 ]]
      ;;
  esac
done
# Pre-release tags must not be marked stable.
MOCK_MODE=prerelease
: > "$MOCK_LOG"
FPK="$(VERSION=0.0.2-rc.1 PLATFORM=all IMAGE_REGISTRY=ghcr.io bash "$fixture/scripts/build-fpk.sh")"
bash "$root/scripts/release-fpk.sh" v0.0.2-rc.1 "$FPK" ghcr.io
grep -q -- '--prerelease' "$MOCK_LOG"

# Wrong registry or invalid contents must not contact GitHub.
: > "$MOCK_LOG"
if bash "$root/scripts/release-fpk.sh" v0.0.2-rc.1 "$FPK" registry.cn-hangzhou.aliyuncs.com; then exit 1; fi
[[ ! -s "$MOCK_LOG" ]]

# Exercise pre-pull using the actual packed hook and a Docker double. A GHCR
# package must never take an unrelated ACR image, and both variants must agree
# with the Compose default.
cat > "$tmp/bin/docker" <<'MOCK'
#!/bin/bash
set -eu
printf '%s\n' "$*" >> "$MOCK_LOG"
case "$1 ${2:-}" in
  'image inspect') exit 1 ;;
  'manifest inspect'|'pull -q'|'tag '*|'rmi '*) exit 0 ;;
esac
[ "$1" = info ]
MOCK
chmod +x "$tmp/bin/docker"
for registry in registry.cn-hangzhou.aliyuncs.com ghcr.io; do
  FPK="$(VERSION=0.0.3 PLATFORM=all IMAGE_REGISTRY="$registry" bash "$fixture/scripts/build-fpk.sh")"
  python3 "$root/scripts/verify-fpk.py" "$FPK" 0.0.3 "$registry"
  mkdir -p "$tmp/$registry"
  tar -xzf "$FPK" -C "$tmp/$registry"
  : > "$MOCK_LOG"
  (
    unset PRINT_PORTAL_IMAGE PRINT_PORTAL_SKIP_PREPULL
    . "$tmp/$registry/cmd/service-setup"
    # read_pkg_version resolves the staged manifest when invoked from its file.
    prepull_image
  )
  grep -q "image inspect $registry/frankevil/print-portal:0.0.3" "$MOCK_LOG"
  if [ "$registry" = ghcr.io ]; then
    ! grep -q 'registry.cn-hangzhou.aliyuncs.com' "$MOCK_LOG"
    grep -q 'tag ghcr.nju.edu.cn/frankevil/print-portal:0.0.3 ghcr.io/frankevil/print-portal:0.0.3' "$MOCK_LOG"
  else
    grep -q "pull -q $registry/frankevil/print-portal:0.0.3" "$MOCK_LOG"
  fi
done

# Detect missing architectures and mismatched public registry manifests.
python3 - "$tmp" <<'PY'
import json, pathlib, sys
p = pathlib.Path(sys.argv[1])
def entry(arch, digest):
    return {"platform": {"architecture": arch, "os": "linux"}, "digest": "sha256:" + digest * 64}
good = [entry("amd64", "a"), entry("arm64", "b")]
for name, value in (("good", good), ("bad", good[:1]), ("different", [good[0], entry("arm64", "c")])):
    (p / (name + ".json")).write_text(json.dumps({"manifests": value}))
PY
python3 "$root/scripts/verify-image-index.py" "$tmp/good.json" "$tmp/good.json"
if python3 "$root/scripts/verify-image-index.py" "$tmp/bad.json"; then exit 1; fi
if python3 "$root/scripts/verify-image-index.py" "$tmp/good.json" "$tmp/different.json"; then exit 1; fi
echo 'PASS fnOS automatic release: version, package, publish, retry guards, registry checks'
