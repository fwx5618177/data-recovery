#!/usr/bin/env bash
# Run after Wails/Go build and before packaging. No private keys in argv.
set +x
set -euo pipefail
umask 077
die() { printf '%s\n' "$*" >&2; exit 1; }
[[ $# -eq 2 || $# -eq 3 ]] || die "Usage: sign-release-macos.sh APP_BUNDLE CLI_BINARY [OUTPUT.dmg]"
dmg="${3:-}"
packager="$(dirname "$0")/package-macos.sh"
case "${REQUIRE_PLATFORM_SIGNING:-false}" in
  true|false) ;;
  *) die "REQUIRE_PLATFORM_SIGNING must be true or false" ;;
esac
identity="${MACOS_SIGN_IDENTITY:-}"
profile="${MACOS_NOTARY_PROFILE:-}"
keychain="${MACOS_SIGN_KEYCHAIN:-}"
key="${MACOS_NOTARY_KEY_FILE:-}"
key_id="${MACOS_NOTARY_KEY_ID:-}"
issuer="${MACOS_NOTARY_ISSUER_ID:-}"
p12_data="${MACOS_SIGN_P12_BASE64:-}"
p12_password="${MACOS_SIGN_P12_PASSWORD:-}"
key_data="${MACOS_NOTARY_KEY_BASE64:-}"
unset MACOS_SIGN_P12_BASE64 MACOS_SIGN_P12_PASSWORD MACOS_NOTARY_KEY_BASE64
if [[ -z "$identity$profile$key$key_id$issuer$keychain$p12_data$p12_password$key_data" ]]; then
  [[ "${REQUIRE_PLATFORM_SIGNING:-false}" == false ]] || die "macOS signing required but not configured"
  echo "::warning::macOS Developer ID signing and notarization skipped (not configured)"
  if [[ -n "$dmg" ]]; then bash "$packager" "$1" "$dmg"; fi
  exit 0
fi
[[ "$identity" == "Developer ID Application: "* || "$identity" =~ ^[0-9a-fA-F]{40}$ ]] ||
  die "Set MACOS_SIGN_IDENTITY to a Developer ID Application identity or certificate SHA-1"
[[ -d "$1" && ! -L "$1" && "$1" == *.app && -f "$1/Contents/Info.plist" ]] || die "Invalid app bundle"
[[ -f "$2" && -x "$2" && ! -L "$2" ]] || die "Invalid CLI binary"
app="$(cd -- "$1" && pwd -P)"
cli="$(cd -- "$(dirname -- "$2")" && pwd -P)/$(basename -- "$2")"
[[ "$cli" != "$app/"* ]] || die "Use a standalone CLI outside the app bundle"
work="$(mktemp -d "${TMPDIR:-/tmp}/dr-notary.XXXXXXXX")"
temporary_keychain=""
cleanup() {
  local exit_code=$?
  if [[ -n "$temporary_keychain" && -f "$temporary_keychain" ]]; then
    /usr/bin/security delete-keychain "$temporary_keychain" || exit_code=1
  fi
  rm -rf "$work"
  exit "$exit_code"
}
trap cleanup EXIT
if [[ -n "$key_data" ]]; then
  [[ -z "$key" ]] || die "Choose one API key source"
  key="$work/NotaryKey.p8"
  printf '%s' "$key_data" | /usr/bin/base64 -D > "$key"
  unset key_data
fi
auth=()
if [[ -n "$profile" ]]; then
  [[ -z "$key$key_id$issuer" ]] || die "Choose either a Keychain profile or an App Store Connect key"
  auth=(--keychain-profile "$profile")
  if [[ -n "${MACOS_NOTARY_KEYCHAIN:-}" ]]; then
    [[ -f "$MACOS_NOTARY_KEYCHAIN" ]] || die "Invalid notary keychain"
    auth+=(--keychain "$MACOS_NOTARY_KEYCHAIN")
  fi
else
  [[ -f "$key" && ! -L "$key" && -n "$key_id" && -n "$issuer" ]] ||
    die "Notarization requires a Keychain profile or a team API key, key ID and issuer ID"
  key="$(cd -- "$(dirname -- "$key")" && pwd -P)/$(basename -- "$key")"
  [[ "$key" != "$app/"* && "$key" != "$cli" ]] || die "Keep notary credentials outside release artifacts"
  auth=(--key "$key" --key-id "$key_id" --issuer "$issuer")
fi
if [[ -n "$p12_data$p12_password" ]]; then
  [[ -n "$p12_data" && -n "$p12_password" && -z "$keychain" ]] ||
    die "Provide both P12 credentials and omit MACOS_SIGN_KEYCHAIN"
  printf '%s' "$p12_data" | /usr/bin/base64 -D > "$work/signing.p12"
  unset p12_data
  temporary_keychain="$work/signing.keychain-db"
  keychain="$temporary_keychain"
  password="$(/usr/bin/openssl rand -hex 32)"
  # Use an isolated, job-owned keychain. Never replace the user's search list.
  /usr/bin/security create-keychain -p "$password" "$keychain"
  /usr/bin/security set-keychain-settings -lut 3600 "$keychain"
  /usr/bin/security unlock-keychain -p "$password" "$keychain"
  /usr/bin/security import "$work/signing.p12" -P "$p12_password" -k "$keychain" -T /usr/bin/codesign
  /usr/bin/security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$keychain" >/dev/null
  unset p12_password password
  rm -f "$work/signing.p12"
fi
sign=(--force --sign "$identity" --options runtime --timestamp)
if [[ -n "$keychain" ]]; then
  [[ -f "$keychain" ]] || die "Invalid signing keychain"
  sign+=(--keychain "$keychain")
fi

# Current Wails releases contain no separately distributed nested helpers.
# Verify nested code strictly rather than signing unknown payloads with --deep.
xcrun --find notarytool >/dev/null
xcrun --find stapler >/dev/null
mkdir "$work/payload"
for artifact in "$cli" "$app"; do
  /usr/bin/codesign "${sign[@]}" "$artifact"
  /usr/bin/codesign --verify --strict --deep --verbose=2 "$artifact"
  metadata="$(/usr/bin/codesign --display --verbose=4 "$artifact" 2>&1)"
  grep -q '^Authority=Developer ID Application: ' <<< "$metadata" || die "Invalid Developer ID authority"
  grep -q '^Timestamp=' <<< "$metadata" || die "Missing secure timestamp"
  /usr/bin/ditto "$artifact" "$work/payload/$(basename -- "$artifact")"
done
/usr/bin/ditto -c -k --sequesterRsrc "$work/payload" "$work/submission.zip"
notarize() {
  xcrun notarytool submit "$1" "${auth[@]}" --wait --timeout 45m \
    --output-format json --no-progress > "$work/receipt.json"
  local submission status
  submission="$(/usr/bin/plutil -extract id raw -o - "$work/receipt.json")"
  status="$(/usr/bin/plutil -extract status raw -o - "$work/receipt.json")"
  echo "Apple notarization $submission returned $status"
  [[ "$status" == Accepted ]] || die "Apple did not accept this submission"
}
notarize "$work/submission.zip"
# stapler supports bundles but not standalone executables. Both were submitted.
xcrun stapler staple "$app"
xcrun stapler validate "$app"
/usr/bin/codesign --verify --strict --deep "$app"
/usr/bin/codesign --verify --strict "$cli"
/usr/sbin/spctl --assess --type execute --verbose=2 "$app"
echo "Developer ID signatures and app notarization ticket verified"

if [[ -n "$dmg" ]]; then
  bash "$packager" "$app" "$dmg"
  /usr/bin/codesign "${sign[@]}" "$dmg"
  notarize "$dmg"
  xcrun stapler staple "$dmg"
  xcrun stapler validate "$dmg"
  /usr/bin/codesign --verify --strict "$dmg"
  /usr/bin/hdiutil verify -quiet "$dmg"
fi
