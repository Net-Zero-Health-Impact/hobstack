// Package clipfiles reads the paths of files copied to the system clipboard (Finder, Explorer).
// Firefox gives the page only the first file on paste; the server, being local, can read them all.
// The implementations differ on each OS (see clipfiles_*.go).
package clipfiles

import (
	"net/url"
	"strings"
)

// Max: how many paths Paths returns (the rest are ignored)
const Max = 50

// parseLines: one path per line (the output of osascript / PowerShell), without empty lines, at most Max
func parseLines(out string) []string {
	var paths []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		paths = append(paths, l)
		if len(paths) == Max {
			break
		}
	}
	return paths
}

// parseURIList: text/uri-list (Linux): only the file:// URIs, decoded; the comments (#) are skipped
func parseURIList(out string) []string {
	var paths []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		u, err := url.Parse(l)
		if err != nil || u.Scheme != "file" || u.Path == "" {
			continue
		}
		paths = append(paths, u.Path)
		if len(paths) == Max {
			break
		}
	}
	return paths
}
