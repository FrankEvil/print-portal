#!/bin/bash
# Publish only a validated package for an existing version tag. Never clobber
# previously published assets or publish a pre-existing draft.
set -euo pipefail
TAG="${1:?version tag required}"
FPK="${2:?verified FPK path required}"
REGISTRY="${3:?image registry required}"
[[ "$TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || {
  echo "Expected a version tag, got $TAG" >&2
  exit 1
}
VERSION="${TAG#v}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python3 "$ROOT/scripts/verify-fpk.py" "$FPK" "$VERSION" "$REGISTRY"

NAME="$(basename "$FPK")"
SHA="$FPK.sha256"
(cd "$(dirname "$FPK")" && sha256sum "$NAME" > "$NAME.sha256")
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
if gh release view "$TAG" --json isDraft,assets > "$WORK/release.json" 2> "$WORK/error"; then
  jq -e '(.isDraft | type == "boolean") and (.assets | type == "array")' "$WORK/release.json" >/dev/null
  if jq -e '.isDraft' "$WORK/release.json" >/dev/null; then
    echo "Existing draft for $TAG; refusing to publish or modify it." >&2
    exit 1
  fi
  if jq -e --arg name "$NAME" '.assets | any(.name == $name)' "$WORK/release.json" >/dev/null; then
    echo "Release $TAG already contains $NAME. Leaving it unchanged."
    exit 0
  fi
  if jq -e --arg name "$NAME.sha256" '.assets | any(.name == $name)' "$WORK/release.json" >/dev/null; then
    echo "Existing checksum without FPK; refusing to replace it." >&2
    exit 1
  fi
  gh release upload "$TAG" "$FPK" "$SHA"
else
  if ! grep -Eqi 'release not found|HTTP 404' "$WORK/error"; then
    cat "$WORK/error" >&2
    exit 1
  fi
  cat > "$WORK/notes.md" <<EOF
## 飞牛 fnOS 安装包

下载本页 Assets 中的 \`$NAME\`（x86_64 / ARM64 通用），在飞牛应用中心选择手动安装。Source code 是源码，不是安装包。

- 安装时需联网拉取双架构镜像，默认镜像地址：\`$REGISTRY/frankevil/print-portal:$VERSION\`。
- 自动校验安装包结构、校验值及配置测试；不代表已完成每个机型的真机安装测试。
- 从手动 Docker 部署迁移前，请备份原有数据和 CUPS 配置。

[安装与配置说明](https://github.com/FrankEvil/print-portal/blob/$TAG/docs/FNOS_PACKAGE.md) · SHA-256 见 \`$NAME.sha256\`。
EOF
  flags=(--verify-tag)
  if [[ "$VERSION" == *-* ]]; then flags+=(--prerelease); fi
  gh release create "$TAG" "$FPK" "$SHA" \
      --title "Print Portal $TAG · fnOS 通用安装包" --notes-file "$WORK/notes.md" \
      --generate-notes "${flags[@]}"
fi

# Check the published bytes using an anonymous request, not the upload receipt.
curl --fail --silent --show-error --location --retry 3 --retry-all-errors \
  "https://github.com/${GH_REPO:?GH_REPO required}/releases/download/$TAG/$NAME" \
  -o "$WORK/$NAME"
cmp "$FPK" "$WORK/$NAME"
curl --fail --silent --show-error --location --retry 3 --retry-all-errors "https://github.com/$GH_REPO/releases/download/$TAG/$NAME.sha256" -o "$WORK/$NAME.sha256"
cmp "$SHA" "$WORK/$NAME.sha256"
echo "Published and verified $TAG / $NAME"
