#!/usr/bin/env bash
set -euo pipefail

binary="${1:?Expected the path to the Jarvis executable}"
: "${APPLE_DEVELOPER_ID_P12:?Missing APPLE_DEVELOPER_ID_P12}"
: "${APPLE_DEVELOPER_ID_P12_PASSWORD:?Missing APPLE_DEVELOPER_ID_P12_PASSWORD}"
: "${APPLE_TEAM_ID:?Missing APPLE_TEAM_ID}"
: "${APPLE_API_KEY_P8:?Missing APPLE_API_KEY_P8}"
: "${APPLE_API_KEY_ID:?Missing APPLE_API_KEY_ID}"
: "${APPLE_API_ISSUER_ID:?Missing APPLE_API_ISSUER_ID}"

work="$(mktemp -d "${RUNNER_TEMP:?}/jarvis-signing.XXXXXX")"
keychain="$work/signing.keychain-db"
cleanup() {
  security delete-keychain "$keychain" 2>/dev/null || true
  rm -rf "$work"
}
trap cleanup EXIT

umask 077
printf '%s' "$APPLE_DEVELOPER_ID_P12" | /usr/bin/base64 -D > "$work/identity.p12"
printf '%s' "$APPLE_API_KEY_P8" > "$work/key.p8"
password="$(openssl rand -hex 32)"
security create-keychain -p "$password" "$keychain"
security set-keychain-settings -lut 7200 "$keychain"
security unlock-keychain -p "$password" "$keychain"
security import "$work/identity.p12" -f pkcs12 -P "$APPLE_DEVELOPER_ID_P12_PASSWORD" \
  -T /usr/bin/codesign -k "$keychain"

# Include the issuing CA in the signature even when the exported P12 contains only the leaf.
for certificate in DeveloperIDCA DeveloperIDG2CA; do
  curl --fail --silent --show-error --location --retry 3 \
    "https://www.apple.com/certificateauthority/$certificate.cer" -o "$work/$certificate.cer"
done
(
  cd "$work"
  shasum -a 256 -c <<'CHECKSUMS'
7afc9d01a62f03a2de9637936d4afe68090d2de18d03f29c88cfb0b1ba63587f  DeveloperIDCA.cer
f16cd3c54c7f83cea4bf1a3e6a0819c8aaa8e4a1528fd144715f350643d2df3a  DeveloperIDG2CA.cer
CHECKSUMS
)
for certificate in "$work"/*.cer; do
  if ! result="$(security import "$certificate" -f x509 -k "$keychain" 2>&1)"; then
    if [[ "$result" != *"already exists in the keychain"* ]]; then
      echo "$result" >&2
      exit 1
    fi
  fi
done

security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$password" "$keychain" >/dev/null
security list-keychains -d user -s "$keychain" "$HOME/Library/Keychains/login.keychain-db"
identity="$(security find-identity -v -p codesigning "$keychain" |
  awk -v team="($APPLE_TEAM_ID)" 'index($0, "Developer ID Application:") && index($0, team) { print $2; exit }')"
if [[ -z "$identity" ]]; then
  echo "No valid Developer ID Application identity for the configured team" >&2
  exit 1
fi

codesign --force --keychain "$keychain" --sign "$identity" --options runtime --timestamp "$binary"
codesign --verify --strict --verbose=2 "$binary"
codesign --display --extract-certificates="$work/chain" "$binary"
openssl x509 -inform DER -in "$work/chain1" -noout -subject | grep -F 'Developer ID Certification Authority'

/usr/bin/zip -q -j -X "$work/submission.zip" "$binary"
auth=(--key "$work/key.p8" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER_ID")
submit_status=0
xcrun notarytool submit "$work/submission.zip" "${auth[@]}" --wait --output-format json \
  > "$work/result.json" || submit_status=$?
cat "$work/result.json"
if (( submit_status != 0 )) || ! jq -e '.status == "Accepted" and (.id | type == "string")' "$work/result.json" >/dev/null; then
  if id="$(jq -er '.id // empty' "$work/result.json")"; then
    xcrun notarytool log "$id" "${auth[@]}" || true
  fi
  echo "Apple did not accept the notarization submission" >&2
  exit 1
fi
