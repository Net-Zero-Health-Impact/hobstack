package prompt

import (
	"fmt"
	"strings"
)

// maxFiles limits how many project files appear in the turn message.
const maxFiles = 50

// FileRef is a project file: the displayed name and the path on disk.
type FileRef struct {
	Name string
	Path string
}

// FilesBlock lists the project's files for the agent. Without files it returns "".
func FilesBlock(files []FileRef) string {
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Project files (you can read them with Read):")
	for i, f := range files {
		if i == maxFiles {
			fmt.Fprintf(&b, "\n- ... and %d more files", len(files)-maxFiles)
			break
		}
		fmt.Fprintf(&b, "\n- %s (%s)", f.Path, f.Name)
	}
	return b.String()
}
