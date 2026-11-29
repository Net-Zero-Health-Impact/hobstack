//go:build darwin

package selfupdate

import (
	"log"
	"os/exec"
	"path/filepath"
	"strings"
)

// afterSwap: in HobStack.app the new binary changes the bundle's contents, so the version in Info.plist is
// updated and the bundle is signed again ad-hoc (otherwise macOS may see it as modified).
// The GitHub releases come signed with Developer ID and notarized (docs/macos-signing.md); after an in-app
// update the signature becomes ad-hoc. That is acceptable: files downloaded by the app itself do not get the
// quarantine attribute (com.apple.quarantine), so Gatekeeper no longer checks them and the app keeps starting.
func afterSwap(exe, version string) {
	macos := filepath.Dir(exe)
	if filepath.Base(macos) != "MacOS" || !strings.HasSuffix(filepath.Dir(filepath.Dir(macos)), ".app") {
		return // plain binary, not in a .app
	}
	app := filepath.Dir(filepath.Dir(macos))
	plist := filepath.Join(app, "Contents", "Info.plist")
	for _, key := range []string{"CFBundleShortVersionString", "CFBundleVersion"} {
		if out, err := exec.Command("plutil", "-replace", key, "-string", version, plist).CombinedOutput(); err != nil {
			log.Printf("update: Info.plist %s: %v %s", key, err, out)
		}
	}
	if out, err := exec.Command("codesign", "--force", "--deep", "--sign", "-", app).CombinedOutput(); err != nil {
		log.Printf("update: signing %s: %v %s", app, err, out)
	}
}
