#!/usr/bin/env bash
# Build a drag-to-install disk image. No Finder automation, elevation or
# changes to the source bundle. Keep the updater ZIP separate.
set -euo pipefail
umask 022
[[ $# == 2 ]] || { echo "Usage: package-macos.sh APP_BUNDLE OUTPUT.dmg" >&2; exit 2; }
app="$1"
out="$2"
[[ -d "$app" && ! -L "$app" && "$app" == *.app && -f "$app/Contents/Info.plist" && -x "$app/Contents/MacOS/DataRecovery" ]] || {
  echo "Expected a built DataRecovery.app" >&2; exit 1;
}
[[ "$out" == *.dmg && ! -e "$out" && ! -L "$out" ]] || { echo "Use a new .dmg file" >&2; exit 1; }
work="$(mktemp -d "${TMPDIR:-/tmp}/dr-image.XXXXXXXX")"
trap 'rm -rf "$work"' EXIT
mkdir "$work/root"
/usr/bin/ditto "$app" "$work/root/$(basename "$app")"
ln -s /Applications "$work/root/Applications"
/usr/bin/hdiutil create -quiet -volname "DataRecovery" -srcfolder "$work/root" \
  -fs HFS+ -format UDZO "$out"
/usr/bin/hdiutil verify -quiet "$out"
