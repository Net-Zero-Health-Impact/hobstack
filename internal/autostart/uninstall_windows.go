//go:build windows

package autostart

// uninstallKey: the installer's entry in Add/Remove Programs (installer/hobstack.nsi).
const uninstallKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\HobStack`

// SetInstalledVersion puts the current version in Add/Remove Programs after an in-app update
// (only if HobStack was installed with the installer).
func SetInstalledVersion(version string) {
	if _, err := reg("query", uninstallKey, "/v", "DisplayVersion"); err != nil {
		return
	}
	reg("add", uninstallKey, "/v", "DisplayVersion", "/t", "REG_SZ", "/d", version, "/f")
}
