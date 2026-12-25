#!/bin/sh
# Signs a locally built Mako.app with this Mac's Apple Development certificate.
# macOS ties privacy permissions (folders, screen recording, microphone) to the
# signature: an ad hoc one changes with every build, so each install asks again.
# Without a valid certificate the ad hoc signature stays. Set
# MAKO_SIGN_IDENTITY to a certificate's SHA-1 to choose one.
set -eu

app="${1:-bin/mako.app}"
entitlements="$(dirname "$0")/wasmtime.entitlements"

# By fingerprint, not name: an expired certificate can share the valid one's name.
identity="${MAKO_SIGN_IDENTITY:-$(security find-identity -v -p codesigning | awk '/"Apple Development/ { print $2; exit }')}"
if [ -z "$identity" ]; then
	echo "sign-local: WARNING: no valid Apple Development certificate; $app stays signed ad hoc and macOS will ask for permissions again" >&2
	exit 0
fi

sign() { codesign --force --timestamp=none --sign "$identity" "$@"; }

# Inside out: the app's signature seals the ones within it.
for lib in "$app"/Contents/Frameworks/*.dylib; do
	sign "$lib"
done
sign --identifier dev.ironpark.mako.core "$app/Contents/MacOS/mako-core"
sign --identifier dev.ironpark.mako.daemon --entitlements "$entitlements" "$app/Contents/MacOS/makod"
sign --entitlements "$entitlements" "$app"

codesign --verify --deep --strict "$app"
echo "sign-local: signed $app with $identity"
