package skillsrc

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Fingerprint is the fingerprint of a folder's content: sha256 over (relative path + "\x00" + one byte
// for the executable bit + the size on 8 bytes + content) for each regular file, in
// path order. Used as the "ref" for local sources. A symlink dir is resolved once (resolveDir).
func Fingerprint(dir string) (string, error) {
	dir, err := resolveDir(dir)
	if err != nil {
		return "", err
	}
	files, err := walkFiles(dir)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	h := sha256.New()
	for _, f := range files {
		in, err := root.Open(filepath.FromSlash(f.rel))
		if err != nil {
			return "", err
		}
		// path, executable bit and size before the content: no collisions between files
		io.WriteString(h, f.rel+"\x00")
		exec := byte(0)
		if f.mode&0o111 != 0 {
			exec = 1
		}
		var meta [9]byte
		meta[0] = exec
		binary.BigEndian.PutUint64(meta[1:], uint64(f.size))
		h.Write(meta[:])
		var n int64
		n, err = io.Copy(h, in)
		if err == nil && n != f.size {
			err = fmt.Errorf("%s changed while reading", f.rel)
		}
		in.Close()
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileInfo describes a file prepared for install.
type FileInfo struct {
	Path      string `json:"path"` // relative, with /
	Size      int64  `json:"size"`
	Script    bool   `json:"script"`
	Sensitive bool   `json:"sensitive"`
}

// scriptExt: the extensions considered scripts (besides the executable bit).
var scriptExt = map[string]bool{
	".py": true, ".sh": true, ".js": true, ".mjs": true, ".ts": true, ".rb": true,
	".pl": true, ".ps1": true, ".bat": true, ".cmd": true,
}

// ListFiles: the regular files in dir (no symlinks and .git), sorted, with the Script mark.
func ListFiles(dir string) ([]FileInfo, error) {
	files, err := walkFiles(dir)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(files))
	for _, f := range files {
		script := scriptExt[strings.ToLower(path.Ext(f.rel))] || f.mode&0o111 != 0
		out = append(out, FileInfo{Path: f.rel, Size: f.size, Script: script, Sensitive: sensitive(f.rel)})
	}
	return out, nil
}

// sensitive: files that usually have secrets (.env, keys, registry credentials); the UI warns,
// but the files are copied.
func sensitive(rel string) bool {
	base := strings.ToLower(path.Base(rel))
	switch {
	case base == ".env", strings.HasPrefix(base, ".env."),
		strings.HasSuffix(base, ".pem"), strings.HasSuffix(base, ".key"),
		strings.HasPrefix(base, "id_rsa"), base == ".npmrc", base == ".pypirc":
		return true
	}
	return false
}

// Frontmatter reads name and description from the YAML frontmatter of a SKILL.md
// (only first-level keys; single/double quotes and multi-line > / | blocks).
// Without a frontmatter closed with "---": "", "".
func Frontmatter(skillMD []byte) (name, description string) {
	skillMD = bytes.TrimPrefix(skillMD, []byte("\ufeff"))
	sc := bufio.NewScanner(bytes.NewReader(skillMD))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return "", ""
	}
	values := map[string]string{}
	var block string // the key of a > or | block in progress
	var blockLines []string
	var folded bool
	endBlock := func() {
		if block == "" {
			return
		}
		sep := "\n"
		if folded {
			sep = " "
		}
		values[block] = strings.TrimSpace(strings.Join(blockLines, sep))
		block, blockLines = "", nil
	}
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "---" {
			endBlock()
			return values["name"], values["description"]
		}
		if block != "" {
			if line == "" || line[0] == ' ' || line[0] == '\t' {
				blockLines = append(blockLines, strings.TrimSpace(line))
				continue
			}
			endBlock()
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue // empty lines, nested keys, comments
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if key != "name" && key != "description" {
			continue
		}
		if strings.HasPrefix(val, ">") || strings.HasPrefix(val, "|") {
			block, folded = key, val[0] == '>'
			continue
		}
		values[key] = unquote(val)
	}
	return "", ""
}

// unquote removes the YAML quotes: "..." (with escapes) or '...' (” = ').
func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if s, err := strconv.Unquote(v); err == nil {
			return s
		}
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
	}
	return v
}
