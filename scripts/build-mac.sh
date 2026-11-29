#!/usr/bin/env bash
# Builds on macOS (with cgo, for the menu bar): hobstack_<v>_darwin_<arch>.tar.gz (arm64, amd64; the in-app
# update uses them) and HobStack-<v>.dmg with a universal HobStack.app (Apple Silicon + Intel).
#   scripts/build-mac.sh 1.0.5
#
# Signing (docs/macos-signing.md):
#   - without MACOS_SIGN_IDENTITY: ad-hoc signature (`--sign -`), no notarization; that is how it works locally, nothing to configure.
#   - with MACOS_SIGN_IDENTITY (e.g. "Developer ID Application: Name (TEAMID)"): Developer ID signature with hardened
#     runtime and timestamp, then notarization at Apple. Then MACOS_NOTARY_APPLE_ID,
#     MACOS_NOTARY_TEAM_ID and MACOS_NOTARY_PASSWORD (app-specific password) are also required; if one is missing, the script stops.
# Without `set -x`: the notarization password must not appear in the log.
set -euo pipefail
version="${1:?usage: scripts/build-mac.sh <version>}"
version="${version#v}"
cd "$(dirname "$0")/.."
[ "$(uname)" = Darwin ] || { echo "scripts/build-mac.sh needs macOS (cgo + Cocoa)" >&2; exit 1; }

identity="${MACOS_SIGN_IDENTITY:-}"
if [ -n "$identity" ]; then
  # with an identity, notarization is mandatory: we check the variables before the build, not after 5 minutes
  missing=()
  [ -n "${MACOS_NOTARY_APPLE_ID:-}" ] || missing+=(MACOS_NOTARY_APPLE_ID)
  [ -n "${MACOS_NOTARY_TEAM_ID:-}" ] || missing+=(MACOS_NOTARY_TEAM_ID)
  [ -n "${MACOS_NOTARY_PASSWORD:-}" ] || missing+=(MACOS_NOTARY_PASSWORD)
  if [ ${#missing[@]} -gt 0 ]; then
    echo "MACOS_SIGN_IDENTITY is set, but notarization needs: ${missing[*]}. Set them, or unset MACOS_SIGN_IDENTITY for an ad-hoc build." >&2
    exit 1
  fi
  echo "signing with: $identity"
else
  echo "MACOS_SIGN_IDENTITY not set: ad-hoc signing, no notarization"
fi

# sign signs a file (binary or .app): ad-hoc without an identity, otherwise Developer ID + hardened runtime + timestamp.
# The first argument is the path; the rest (e.g. --deep) go to codesign.
sign() {
  local path="$1"
  shift
  if [ -z "$identity" ]; then
    codesign --force "$@" --sign - "$path"
  else
    codesign --force "$@" --options runtime --timestamp --sign "$identity" "$path"
  fi
}

# notarize sends a file (.dmg or .zip) to Apple and waits for the verdict. On failure it writes the notarization log and exits
# with an error. The password goes only as an argument to notarytool, it is not displayed.
notarize() {
  local file="$1" out id status rc=0
  out="$work/notary-$(basename "$file").json"
  echo "notarizing $(basename "$file") (this can take a few minutes)"
  xcrun notarytool submit "$file" --apple-id "$MACOS_NOTARY_APPLE_ID" --team-id "$MACOS_NOTARY_TEAM_ID" \
    --password "$MACOS_NOTARY_PASSWORD" --wait --output-format json > "$out" || rc=$?
  # the exit code is not enough (it can be 0 even with status Invalid), so we also read the status from the JSON (plutil reads JSON)
  id="$(plutil -extract id raw -o - "$out" 2>/dev/null || true)"
  status="$(plutil -extract status raw -o - "$out" 2>/dev/null || true)"
  echo "notarization of $(basename "$file"): ${status:-unknown} (id ${id:-?}, exit $rc)"
  if [ "$rc" -ne 0 ] || [ "$status" != "Accepted" ]; then
    cat "$out" >&2
    if [ -n "$id" ]; then
      xcrun notarytool log "$id" --apple-id "$MACOS_NOTARY_APPLE_ID" --team-id "$MACOS_NOTARY_TEAM_ID" \
        --password "$MACOS_NOTARY_PASSWORD" >&2 || true
    fi
    exit 1
  fi
}

mkdir -p dist
rm -f dist/hobstack_*_darwin_* dist/HobStack-*.dmg
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
export MACOSX_DEPLOYMENT_TARGET=11.0
bins=()
for arch in arm64 amd64; do
  cc_arch="$arch"; [ "$arch" = amd64 ] && cc_arch=x86_64
  name="hobstack_${version}_darwin_${arch}"
  dir="$work/$name"
  mkdir -p "$dir"
  echo "building $name"
  CGO_ENABLED=1 GOOS=darwin GOARCH="$arch" CC="clang -arch $cc_arch" \
    go build -trimpath -ldflags "-s -w -X hobstack/internal/config.Version=${version}" -o "$dir/hobstack" ./cmd/hobstack
  sign "$dir/hobstack" # at least ad-hoc: Apple Silicon does not run unsigned binaries
  cp README.md LICENSE "$dir/"
  tar -C "$dir" -czf "dist/$name.tar.gz" .
  bins+=("$dir/hobstack")
done

echo "building HobStack.app"
app="$work/dmg/HobStack.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
lipo -create -output "$app/Contents/MacOS/hobstack" "${bins[@]}"
cp assets/hobstack.icns "$app/Contents/Resources/hobstack.icns"
sed "s/VERSION/${version}/g" installer/macos/Info.plist > "$app/Contents/Info.plist"
sign "$app" --deep # --deep is ok: the bundle has a single binary
codesign --verify --deep --strict "$app"
ln -s /Applications "$work/dmg/Applications"
echo "building HobStack-${version}.dmg"
dmg="dist/HobStack-${version}.dmg"
rm -f "$dmg"
hdiutil create -quiet -volname "HobStack" -srcfolder "$work/dmg" -ov -format UDZO "$dmg"

if [ -n "$identity" ]; then
  # the .dmg is signed too (without hardened runtime, which is only for code), notarized and gets the ticket
  codesign --force --timestamp --sign "$identity" "$dmg"
  notarize "$dmg"
  xcrun stapler staple "$dmg"

  # The binaries in the tar.gz: a plain binary cannot get a ticket (staple), but notarized it passes Gatekeeper's online
  # check. We send them together in a zip; the tar.gz files stay exactly as they are.
  mkdir -p "$work/notary-bins"
  for arch in arm64 amd64; do
    cp "$work/hobstack_${version}_darwin_${arch}/hobstack" "$work/notary-bins/hobstack_${arch}"
  done
  ditto -c -k --keepParent "$work/notary-bins" "$work/hobstack-bins.zip"
  notarize "$work/hobstack-bins.zip"

  # the final check, as Gatekeeper does it; a failure here stops the release
  echo "Gatekeeper check (.dmg):"
  spctl -a -t open --context context:primary-signature -v "$dmg"
  echo "Gatekeeper check (.app):"
  spctl -a -vv "$app"
fi
ls -la dist
