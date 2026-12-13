#!/usr/bin/env bash
# Package a self-contained CLI, AI instructions and human-readable guides.
set -euo pipefail
unset RELEASE_SIGNING_KEY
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
version="${RELEASE_VERSION:-}"
repo="${RELEASE_REPOSITORY:-${GITHUB_REPOSITORY:-}}"
if [[ -z "$version" && "${GITHUB_REF_TYPE:-}" == tag ]]; then version="${GITHUB_REF_NAME:-}"; fi
flags=''
if [[ -n "$version${RELEASE_PUBKEY_B64:-}${UPDATE_CONTROL_URL:-}${UPDATE_CONTROL_PUBKEY_B64:-}" ]]; then
  channel=$(GOOS="$(go env GOHOSTOS)" GOARCH="$(go env GOHOSTARCH)" go run ./cmd/update-manifest --check --version "$version" --repository "$repo")
  case "$platform" in
    windows) kind=pc ;;
    darwin) kind=mac ;;
    linux) kind=gnu ;;
    *) exit 2 ;;
  esac
  out="$PWD/build/bin/disk-cli-$version-$kind-$arch.zip"
  flags="-X data-recovery/cmd/data-recovery.updateRepoOwner=${repo%/*} -X data-recovery/cmd/data-recovery.updateRepoName=${repo#*/}"
  flags="$flags -X data-recovery/internal/updater.Version=$version -X data-recovery/internal/updater.DefaultChannel=$channel -X data-recovery/internal/updater.EmbeddedPublicKey=${RELEASE_PUBKEY_B64:?}"
  if [[ -n "${UPDATE_CONTROL_URL:-}" ]]; then
    flags="$flags -X data-recovery/internal/updater.ControlURL=$UPDATE_CONTROL_URL -X data-recovery/internal/updater.ControlPublicKey=${UPDATE_CONTROL_PUBKEY_B64:?}"
  fi
fi
GOOS="$platform" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "$flags" -o "$stage/$name" ./cmd/data-recovery-cli
for skill in disk-surface storage-wish; do
  mkdir -p "$stage/.agents/skills/$skill/agents"
  cp ".agents/skills/$skill/SKILL.md" "$stage/.agents/skills/$skill/"
  cp ".agents/skills/$skill/agents/openai.yaml" "$stage/.agents/skills/$skill/agents/"
done
mkdir -p "$stage/scripts"
cp scripts/capture-disk-window.ps1 scripts/test-capture-disk-window.ps1 scripts/verify-local.py scripts/verify-filesystems.py "$stage/scripts/"
guides=(DISK-SURFACE.md DISK-IMPORT.md DISK-CAPTURE.md CLI-COVERAGE.md CLI-RECOVERY.md RECOVERY-EVIDENCE.md WISH.md CONTENT-SEARCH.md NATIVE-AUDIT.md STORAGE-ARCHIVE.md CLOUD-PUBLISH.md UPDATES.md UPDATER-INSTALL.md UPDATER-CONTROL.md UPDATER-PAYLOAD.md SIGNING.md)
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
