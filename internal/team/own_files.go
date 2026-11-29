package team

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"hobstack/internal/mcp"
	"hobstack/internal/store"
)

// An agent's files: what it created itself (task_changes, kind create: Write on a new file or a new file
// through the shell). It can delete them without asking the user: through the delete_files tool or, if it tried
// `rm -rf` and the Ask rule stopped it, HobStack deletes them in its place (recordDenials). Anything else stays with
// the user (the card in Needs you).

// maxOwnFiles: a folder with more files is not deleted automatically (the check would take long and it is suspect).
const maxOwnFiles = 5000

// notOwnError: a path that is not the agent's; the message reaches the agent.
type notOwnError struct{ msg string }

func (e notOwnError) Error() string { return e.msg }

// ownTargets checks all the paths (relative to the agent's folder or absolute inside it) and returns those that exist,
// absolute. Any path that is not the agent's stops everything (we do not delete half).
func (t *Team) ownTargets(a store.Agent, home string, paths []string) ([]string, error) {
	if home == "" {
		return nil, errors.New("your folder is unknown")
	}
	if len(paths) == 0 {
		return nil, errors.New("paths: the files or folders to delete, e.g. [\".scratch\"]")
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	created, err := t.st.AgentCreatedPaths(a.ID)
	if err != nil {
		return nil, err
	}
	var mkdirs []string // loaded only if needed (empty folders)
	var out []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(home, p)
		}
		abs = filepath.Clean(abs)
		rel, err := filepath.Rel(filepath.Clean(home), abs)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, notOwnError{p + " is not inside your folder"}
		}
		info, err := os.Lstat(abs)
		if errors.Is(err, fs.ErrNotExist) && !filepath.IsAbs(p) {
			// the command ran from a subfolder (cd earlier): look for the path among those created by the agent
			if sub, ok := uniqueCreatedDir(created, filepath.ToSlash(filepath.Clean(p))); ok {
				abs = filepath.Join(home, filepath.FromSlash(sub))
				rel = filepath.FromSlash(sub)
				info, err = os.Lstat(abs)
			}
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue // already deleted
		}
		if err != nil {
			return nil, err
		}
		// a symlink on the way could lead outside the folder
		parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
		if err != nil {
			return nil, err
		}
		if r, err := filepath.Rel(realHome, parent); err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return nil, notOwnError{p + " is not inside your folder"}
		}
		relSlash := filepath.ToSlash(rel)
		if !info.IsDir() {
			if !created[relSlash] {
				return nil, notOwnError{p + " was not created by you"}
			}
		} else {
			files := 0
			werr := filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					return nil
				}
				files++
				if files > maxOwnFiles {
					return notOwnError{fmt.Sprintf("%s has more than %d files", p, maxOwnFiles)}
				}
				r, _ := filepath.Rel(filepath.Clean(home), path)
				if !created[filepath.ToSlash(r)] {
					return notOwnError{filepath.ToSlash(r) + " (in " + p + ") was not created by you"}
				}
				return nil
			})
			if werr != nil {
				return nil, werr
			}
			if files == 0 {
				// an empty folder: the agent's if it had files created by it or it made it with mkdir
				if mkdirs == nil {
					if mkdirs, err = t.st.AgentMkdirCommands(a.ID); err != nil {
						return nil, err
					}
					if mkdirs == nil {
						mkdirs = []string{}
					}
				}
				if !hadFilesIn(created, relSlash) && !madeDir(mkdirs, relSlash) {
					return nil, notOwnError{p + " was not created by you"}
				}
			}
		}
		if tracked(home, rel) {
			return nil, notOwnError{p + " is tracked by git; HobStack only deletes files that are not committed"}
		}
		out = append(out, abs)
	}
	return out, nil
}

// uniqueCreatedDir: the only path created by the agent that ends in p (file) or has it as a folder
// (".scratch" -> "app/.scratch" from "app/.scratch/t.mjs"). Two matches = ambiguous, false.
func uniqueCreatedDir(created map[string]bool, p string) (string, bool) {
	found := map[string]bool{}
	for c := range created {
		if strings.HasSuffix(c, "/"+p) {
			found[c] = true
		}
		if i := strings.Index(c, "/"+p+"/"); i >= 0 {
			found[c[:i+1+len(p)]] = true
		}
	}
	if len(found) != 1 {
		return "", false
	}
	for f := range found {
		return f, true
	}
	return "", false
}

func hadFilesIn(created map[string]bool, dir string) bool {
	for p := range created {
		if strings.HasPrefix(p, dir+"/") {
			return true
		}
	}
	return false
}

// madeDir: an agent's mkdir command names the folder (e.g. `mkdir -p .scratch` or `mkdir .scratch/out`).
func madeDir(cmds []string, dir string) bool {
	for _, c := range cmds {
		for _, f := range strings.Fields(c) {
			f = strings.Trim(strings.TrimSuffix(strings.Trim(f, `"'`), "/"), "./")
			if f == strings.Trim(dir, "./") {
				return true
			}
		}
	}
	return false
}

// tracked: the path (or something in it) is in git. Without a git repo or without git: nothing tracked.
func tracked(home, rel string) bool {
	cmd := exec.Command("git", "-C", home, "ls-files", "--", rel)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// deleteOwn deletes the checked paths and records the deletion in the task's history.
func (t *Team) deleteOwn(task *store.Task, a store.Agent, home string, abs []string) []string {
	var done []string
	for _, p := range abs {
		if err := os.RemoveAll(p); err != nil {
			continue
		}
		rel, _ := filepath.Rel(home, p)
		done = append(done, filepath.ToSlash(rel))
	}
	if task != nil && len(done) > 0 {
		t.taskEvent(*task, "deleted_files", a.Name, fmt.Sprintf("%s deleted %s (created by %s)", a.Name, strings.Join(done, ", "), a.Name))
	}
	return done
}

// DeleteFiles: the delete_files MCP tool. Deletes only what the agent created, in its folder, uncommitted in git.
func (t *Team) DeleteFiles(c mcp.Caller, paths []string) (string, error) {
	t.work.Lock()
	defer t.work.Unlock()
	if c.TaskID == 0 {
		return "", errors.New("delete_files works only while you work on a task")
	}
	a, err := t.st.GetAgent(c.AgentID)
	if err != nil {
		return "", err
	}
	p, err := t.st.GetProject(c.ProjectID)
	if err != nil {
		return "", err
	}
	home := store.HomeFolder(a, p.Folders).Path
	abs, err := t.ownTargets(a, home, paths)
	if err != nil {
		var no notOwnError
		if errors.As(err, &no) {
			return "", fmt.Errorf("%s. You can delete only files and folders you created yourself; leave the rest", no.msg)
		}
		return "", err
	}
	if len(abs) == 0 {
		return "Nothing to delete: those paths do not exist.", nil
	}
	var task *store.Task
	if tk, err := t.st.GetTask(c.TaskID); err == nil {
		task = &tk
	}
	done := t.deleteOwn(task, a, home, abs)
	if len(done) < len(abs) {
		return fmt.Sprintf("Deleted %s; some paths could not be removed.", strings.Join(done, ", ")), nil
	}
	return "Deleted " + strings.Join(done, ", ") + ".", nil
}

// rmTargets: the paths from a simple `rm` command (-r / -f / -v flags and paths, without globs, variables or other
// commands chained with ; && |). ok = false for anything else.
func rmTargets(cmd string) ([]string, bool) {
	cmd = strings.TrimSpace(cmd)
	if strings.ContainsAny(cmd, ";&|<>$`*?[]{}~\\\n") {
		return nil, false
	}
	var fields []string
	var cur strings.Builder
	quote := byte(0)
	inField := false
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			quote, inField = ch, true
		case ch == ' ' || ch == '\t':
			if inField {
				fields = append(fields, cur.String())
				cur.Reset()
				inField = false
			}
		default:
			cur.WriteByte(ch)
			inField = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if inField {
		fields = append(fields, cur.String())
	}
	if len(fields) < 2 || (fields[0] != "rm" && fields[0] != "/bin/rm") {
		return nil, false
	}
	var paths []string
	flags := true
	for _, f := range fields[1:] {
		if flags && f == "--" {
			flags = false
			continue
		}
		if flags && strings.HasPrefix(f, "-") {
			if slices.Contains([]string{"--recursive", "--force", "--verbose"}, f) {
				continue
			}
			if strings.HasPrefix(f, "--") || strings.Trim(f[1:], "rRfv") != "" || len(f) == 1 {
				return nil, false
			}
			continue
		}
		paths = append(paths, f)
	}
	return paths, len(paths) > 0
}
