//go:build windows

package picker

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Available: PowerShell comes with Windows.
func Available() bool { return true }

// Pick opens FolderBrowserDialog through PowerShell. Empty output = canceled.
//
// PowerShell is started by HobStack in the background, and Windows does not let a background process bring its
// window to the front (foreground lock): without an owner, the dialog opened behind the browser. That is why
// the dialog gets as owner an invisible TopMost form (an owned window always stays above its owner),
// so it appears over the browser even if it does not get the focus.
func Pick(ctx context.Context) (string, error) {
	script := `[Console]::OutputEncoding=[System.Text.Encoding]::UTF8; ` +
		`Add-Type -AssemblyName System.Windows.Forms,System.Drawing; ` +
		`$o=New-Object System.Windows.Forms.Form; ` +
		`$o.TopMost=$true; $o.ShowInTaskbar=$false; $o.Opacity=0; ` +
		`$o.FormBorderStyle='None'; $o.StartPosition='CenterScreen'; $o.Size=New-Object System.Drawing.Size(1,1); ` +
		`$o.Show(); $o.Activate(); ` +
		`$d=New-Object System.Windows.Forms.FolderBrowserDialog; ` +
		`$d.Description='Choose the project folder'; ` +
		`$r=$d.ShowDialog($o); $o.Close(); ` +
		`if($r -eq 'OK'){ $d.SelectedPath }`
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", script).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 { // Output() puts stderr in ExitError
			return "", fmt.Errorf("folder dialog: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("folder dialog: %w", err)
	}
	path := strings.TrimSpace(string(out))
	if path == "" {
		return "", ErrCanceled
	}
	return path, nil
}
