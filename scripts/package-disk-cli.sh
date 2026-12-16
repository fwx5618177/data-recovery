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
GOOS="$platform" GOARCH="$arch" CGO_ENABLED=0 go build -tags nodynamic -trimpath -ldflags "$flags" -o "$stage/$name" ./cmd/data-recovery-cli
# Share the release allowlist and relative paths, including offline links.
assets=()
while IFS= read -r file || [[ -n "$file" ]]; do
  file=${file%$'\r'}
  [[ -f "$file" ]] || { echo "Missing CLI package file: $file" >&2; exit 1; }
  assets+=("$file")
done < scripts/disk-cli-files.txt
if [[ -f LICENSE ]]; then assets+=(LICENSE); fi
(cd "$stage" && zip -q package.zip "$name")
zip -q "$stage/package.zip" "${assets[@]}"
unzip -tq "$stage/package.zip"
mv "$stage/package.zip" "$out"
echo "$out"
