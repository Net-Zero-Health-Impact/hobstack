package skillsrc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const testSHA = "1ed29a0"

// tarEntry is an entry of the test archive; Type 0 = regular file.
type tarEntry struct {
	Name string
	Body string
	Size int64 // if > 0, the content is Size zero bytes (big files)
	Type byte
	Link string
	Mode int64
}

// writeTar writes the entries as tar.gz into w, with the given compression level.
// Returns the error (not t.Fatal), so it can also be called from the test server's handler.
func writeTar(w io.Writer, level int, entries []tarEntry) error {
	gz, err := gzip.NewWriterLevel(w, level)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	// like GitHub: a global pax header with the commit
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header",
		PAXRecords: map[string]string{"comment": testSHA}}); err != nil {
		return err
	}
	for _, e := range entries {
		h := &tar.Header{Name: e.Name, Mode: e.Mode, Typeflag: e.Type, Linkname: e.Link}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		var body io.Reader = strings.NewReader(e.Body)
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(e.Body))
			if e.Size > 0 {
				h.Size = e.Size
				body = io.LimitReader(zeros{}, e.Size)
			}
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := io.Copy(tw, body); err != nil {
				return err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// tarball builds the archive in memory; names get the prefix "<repo>-<sha>/".
func tarball(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	for i := range entries {
		if !strings.HasPrefix(entries[i].Name, "/") && !strings.HasPrefix(entries[i].Name, "!") {
			entries[i].Name = "skills-" + testSHA + "/" + entries[i].Name
		}
		entries[i].Name = strings.TrimPrefix(entries[i].Name, "!")
	}
	var buf bytes.Buffer
	if err := writeTar(&buf, gzip.DefaultCompression, entries); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fetchRemote serves the given archive at /cl/o/skills/tar.gz/<sha>.
func fetchRemote(t *testing.T, archive []byte) *Remote {
	return testRemote(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/cl/o/skills/tar.gz/"+testSHA {
			http.NotFound(w, req)
			return
		}
		w.Write(archive)
	})
}

func skill(name string) string {
	return "---\nname: " + name + "\ndescription: d\n---\n"
}

// listDir returns the relative paths (with /) of the files in dir.
func listDir(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func fetch(t *testing.T, r *Remote, id string) (string, string, error) {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "dest")
	p, err := r.Fetch(context.Background(), "o/skills", testSHA, id, dest)
	return p, dest, err
}

func TestFetchSkillsDirFirst(t *testing.T) {
	r := fetchRemote(t, tarball(t,
		tarEntry{Name: "README.md", Body: "readme"},
		tarEntry{Name: "pdf/SKILL.md", Body: skill("pdf")},
		tarEntry{Name: "skills/pdf/SKILL.md", Body: skill("pdf")},
		tarEntry{Name: "skills/pdf/scripts/run.py", Body: "print(1)", Mode: 0o755},
		tarEntry{Name: "skills/pdf/.git/config", Body: "x"},
		tarEntry{Name: "skills/pdf/lnk", Type: tar.TypeSymlink, Link: "/etc/passwd"},
		tarEntry{Name: "skills/pdf/hard", Type: tar.TypeLink, Link: "skills-" + testSHA + "/README.md"},
		tarEntry{Name: "skills/pdf/fifo", Type: tar.TypeFifo},
		tarEntry{Name: "skills/docx/SKILL.md", Body: skill("docx")},
	))
	p, dest, err := fetch(t, r, "pdf")
	if err != nil {
		t.Fatal(err)
	}
	if p != "skills/pdf" {
		t.Errorf("path = %q", p)
	}
	got := listDir(t, dest)
	if strings.Join(got, ",") != "SKILL.md,scripts/run.py" {
		t.Errorf("files = %v", got)
	}
	files, err := ListFiles(dest)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || !files[1].Script || files[0].Script {
		t.Errorf("ListFiles = %+v", files)
	}
}

func TestFetchNamedFolderThenFrontmatter(t *testing.T) {
	r := fetchRemote(t, tarball(t,
		tarEntry{Name: "deep/a/tool/SKILL.md", Body: skill("tool")},
		tarEntry{Name: "x/tool/SKILL.md", Body: skill("tool")},
		tarEntry{Name: "x/tool/a.txt", Body: "a"},
		tarEntry{Name: "plugins/b/other/SKILL.md", Body: skill("helper")},
		tarEntry{Name: "plugins/b/other/h.md", Body: "h"},
		tarEntry{Name: "plugins/a/zz/SKILL.md", Body: skill("helper")},
	))
	// rule 2: folder named "tool", the shortest wins
	p, dest, err := fetch(t, r, "tool")
	if err != nil || p != "x/tool" {
		t.Fatalf("tool: %q %v", p, err)
	}
	if got := listDir(t, dest); strings.Join(got, ",") != "SKILL.md,a.txt" {
		t.Errorf("files = %v", got)
	}
	// rule 3: frontmatter name; same length -> alphabetical
	p, _, err = fetch(t, r, "helper")
	if err != nil || p != "plugins/a/zz" {
		t.Fatalf("helper: %q %v", p, err)
	}
	// none
	_, _, err = fetch(t, r, "missing")
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "Couldn't find the skill missing in o/skills") {
		t.Errorf("missing: %v", err)
	}
}

func TestFetchRootSkill(t *testing.T) {
	r := fetchRemote(t, tarball(t,
		tarEntry{Name: "SKILL.md", Body: skill("skills")},
		tarEntry{Name: "ref.md", Body: "r"},
	))
	p, dest, err := fetch(t, r, "skills")
	if err != nil || p != "" {
		t.Fatalf("root: %q %v", p, err)
	}
	if got := listDir(t, dest); strings.Join(got, ",") != "SKILL.md,ref.md" {
		t.Errorf("files = %v", got)
	}
}

func TestFetchHostile(t *testing.T) {
	for name, e := range map[string]tarEntry{
		"dotdot":   {Name: "skills/pdf/../../evil", Body: "x"},
		"absolute": {Name: "/etc/evil", Body: "x"},
		"top-dots": {Name: "!../evil", Body: "x"},
	} {
		t.Run(name, func(t *testing.T) {
			r := fetchRemote(t, tarball(t, tarEntry{Name: "skills/pdf/SKILL.md", Body: skill("pdf")}, e))
			_, dest, err := fetch(t, r, "pdf")
			if err == nil {
				t.Fatal("hostile archive accepted")
			}
			if !errors.Is(err, ErrBadArchive) || !strings.Contains(err.Error(), "path") {
				t.Errorf("unexpected error: %v", err)
			}
			if got := listDir(t, filepath.Dir(dest)); len(got) != 0 {
				t.Errorf("files written: %v", got)
			}
		})
	}
}

func TestFetchLimits(t *testing.T) {
	many := []tarEntry{{Name: "skills/big/SKILL.md", Body: skill("big")}}
	for i := 0; i < 200; i++ {
		many = append(many, tarEntry{Name: fmt.Sprintf("skills/big/f%03d.txt", i), Body: "x"})
	}
	// 200 files in another folder do not matter
	other := append([]tarEntry{}, many...)
	for i := range other {
		other[i].Name = strings.Replace(other[i].Name, "skills/big/", "skills/other/", 1)
	}
	r := fetchRemote(t, tarball(t, append(append(many, other...), tarEntry{Name: "skills/ok/SKILL.md", Body: skill("ok")})...))
	if _, _, err := fetch(t, r, "big"); !errors.Is(err, ErrTooLarge) || !strings.Contains(err.Error(), "200 files") {
		t.Errorf("201 files: %v", err)
	}
	if _, _, err := fetch(t, r, "ok"); err != nil {
		t.Errorf("small skill next to big ones: %v", err)
	}

	r = fetchRemote(t, tarball(t,
		tarEntry{Name: "skills/huge/SKILL.md", Body: skill("huge")},
		tarEntry{Name: "skills/huge/blob.bin", Size: 11 << 20},
	))
	if _, _, err := fetch(t, r, "huge"); !errors.Is(err, ErrTooLarge) || !strings.Contains(err.Error(), "10 MB") {
		t.Errorf("11 MB: %v", err)
	}
}

func TestFetchArchiveOver50MB(t *testing.T) {
	r := testRemote(t, func(w http.ResponseWriter, req *http.Request) {
		// no compression, so the archive gets past 50 MB
		_ = writeTar(w, gzip.NoCompression, []tarEntry{
			{Name: "skills-" + testSHA + "/skills/pdf/SKILL.md", Body: skill("pdf")},
			{Name: "skills-" + testSHA + "/big.bin", Size: 51 << 20},
		})
	})
	_, _, err := fetch(t, r, "pdf")
	if !errors.Is(err, ErrTooLarge) || !strings.Contains(err.Error(), "50 MB") {
		t.Errorf("err = %v", err)
	}
}

func TestFetchUnpackedLimit(t *testing.T) {
	old := maxUnpacked
	maxUnpacked = 1 << 20
	t.Cleanup(func() { maxUnpacked = old })
	r := fetchRemote(t, tarball(t,
		tarEntry{Name: "skills/pdf/SKILL.md", Body: skill("pdf")},
		tarEntry{Name: "zeros.bin", Size: 2 << 20}, // compresses to a few KB
	))
	if _, _, err := fetch(t, r, "pdf"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v", err)
	}
}

func TestFetchErrors(t *testing.T) {
	r := testRemote(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/cl/o/limit/tar.gz/" + testSHA:
			http.Error(w, "slow", 429)
		case "/cl/o/broken/tar.gz/" + testSHA:
			w.Write([]byte("not a gzip"))
		default:
			http.NotFound(w, req)
		}
	})
	ctx := context.Background()
	dest := t.TempDir()
	if _, err := r.Fetch(ctx, "o/limit", testSHA, "pdf", dest); !errors.Is(err, ErrRateLimited) {
		t.Errorf("429: %v", err)
	}
	if _, err := r.Fetch(ctx, "o/broken", testSHA, "pdf", dest); !errors.Is(err, ErrBadArchive) {
		t.Errorf("broken: %v", err)
	}
	if _, err := r.Fetch(ctx, "o/missing", testSHA, "pdf", dest); !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v", err)
	}
	if _, err := r.Fetch(ctx, "o/x", "../x", "pdf", dest); err == nil {
		t.Error("bad sha accepted")
	}
	if _, err := r.Fetch(ctx, "o/x", testSHA, "../pdf", dest); err == nil {
		t.Error("bad skill id accepted")
	}
}

// Entries outside the chosen folder are not written, so they cannot break Fetch.
func TestFetchIgnoresOtherEntries(t *testing.T) {
	r := fetchRemote(t, tarball(t,
		tarEntry{Name: "README", Body: "file"},
		tarEntry{Name: "readme/notes.md", Body: "dir on a case-insensitive disk"},
		tarEntry{Name: "docs/" + strings.Repeat("n", 300), Body: "long name"},
		tarEntry{Name: "skills/pdf/SKILL.md", Body: skill("pdf")},
	))
	p, dest, err := fetch(t, r, "pdf")
	if err != nil || p != "skills/pdf" {
		t.Fatalf("%q %v", p, err)
	}
	if got := listDir(t, dest); strings.Join(got, ",") != "SKILL.md" {
		t.Errorf("files = %v", got)
	}
}

// The unarchive limit counts every entry, including the skipped ones (.git/, names with \\).
func TestFetchUnpackedLimitCountsSkipped(t *testing.T) {
	old := maxUnpacked
	maxUnpacked = 1 << 20
	t.Cleanup(func() { maxUnpacked = old })
	for _, name := range []string{".git/objects/pack/big.pack", `odd\\name.bin`} {
		r := fetchRemote(t, tarball(t,
			tarEntry{Name: "skills/pdf/SKILL.md", Body: skill("pdf")},
			tarEntry{Name: name, Size: 2 << 20},
		))
		if _, _, err := fetch(t, r, "pdf"); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// staging folders left in the destination's parent
func leftovers(t *testing.T, parent string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(parent, ".staging-src-*"))
	return m
}

func TestFetchNoLeftovers(t *testing.T) {
	ok := tarball(t, tarEntry{Name: "skills/pdf/SKILL.md", Body: skill("pdf")})
	started := make(chan struct{}, 1)
	r := testRemote(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/cl/o/ok/tar.gz/" + testSHA:
			w.Write(ok)
		case "/cl/o/bad/tar.gz/" + testSHA:
			w.Write([]byte("garbage"))
		case "/cl/o/slow/tar.gz/" + testSHA:
			w.Write(ok[:10])
			w.(http.Flusher).Flush()
			started <- struct{}{}
			<-req.Context().Done()
		}
	})
	for _, repo := range []string{"o/ok", "o/bad", "o/slow"} {
		parent := t.TempDir()
		dest := filepath.Join(parent, "dest")
		ctx, cancel := context.WithCancel(context.Background())
		if repo == "o/slow" {
			go func() { <-started; cancel() }()
		}
		_, err := r.Fetch(ctx, repo, testSHA, "pdf", dest)
		cancel()
		if (repo == "o/ok") != (err == nil) {
			t.Errorf("%s: %v", repo, err)
		}
		if repo == "o/slow" && !errors.Is(err, context.Canceled) {
			t.Errorf("cancel: %v", err)
		}
		if l := leftovers(t, parent); len(l) != 0 {
			t.Errorf("%s left %v", repo, l)
		}
	}
}
