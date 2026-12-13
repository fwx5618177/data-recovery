#!/usr/bin/env bash
# Package a self-contained CLI, AI instructions and human-readable guides.
set -euo pipefail
cd "$(dirname "$0")/.."
platform="${1:-$(go env GOOS)}"
arch="${2:-$(go env GOARCH)}"
case "$platform/$arch" in
  windows/amd64|windows/arm64|darwin/amd64|darwin/arm64|linux/amd64|linux/arm64) ;;
  *) echo "Unsupported platform or architecture" >&2; exit 2 ;;
esac
mkdir -p build/bin
out="$PWD/build/bin/disk-cli-$platform-$arch.zip"
stage="$(mktemp -d "$PWD/build/bin/.disk-package.XXXXXXXX")"
trap 'rm -rf "$stage"' EXIT
name=data-recovery-cli
if [[ "$platform" == windows ]]; then name="$name.exe"; fi
GOOS="$platform" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -o "$stage/$name" ./cmd/data-recovery-cli
for skill in disk-surface storage-wish; do
  mkdir -p "$stage/.agents/skills/$skill/agents"
  cp ".agents/skills/$skill/SKILL.md" "$stage/.agents/skills/$skill/"
  cp ".agents/skills/$skill/agents/openai.yaml" "$stage/.agents/skills/$skill/agents/"
done
mkdir -p "$stage/scripts"
cp scripts/capture-disk-window.ps1 scripts/test-capture-disk-window.ps1 scripts/verify-local.py scripts/verify-filesystems.py "$stage/scripts/"
guides=(DISK-SURFACE.md DISK-IMPORT.md DISK-CAPTURE.md CLI-COVERAGE.md CLI-RECOVERY.md RECOVERY-EVIDENCE.md WISH.md CONTENT-SEARCH.md NATIVE-AUDIT.md STORAGE-ARCHIVE.md CLOUD-PUBLISH.md)
cp "${guides[@]}" "$stage/"
assets=("$name" .agents scripts "${guides[@]}")
if [[ -f LICENSE ]]; then cp LICENSE "$stage/"; assets+=(LICENSE); fi
(
 cd "$stage"
 zip -q -r package.zip "${assets[@]}"
 unzip -tq package.zip
 mv package.zip "$out"
)
echo "$out"
