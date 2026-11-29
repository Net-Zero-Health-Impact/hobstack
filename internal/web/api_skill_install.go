package web

// Library -> Skills -> "+ Add skill": search on skills.sh (and the Official list), skills from Claude,
// preparing a skill in a working folder (token, 30 min), Install, then the source and Update.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"hobstack/internal/library"
	"hobstack/internal/mcp"
	"hobstack/internal/skillsrc"
	"hobstack/internal/store"
)

const (
	skillsDownMsg  = "Skills search is not reachable right now. Try again in a minute."
	githubDownMsg  = "GitHub is not reachable right now. Try again in a minute."
	rateLimitedMsg = "GitHub is rate limiting requests; try again in a few minutes."
	noSkillMDMsg   = "This folder has no SKILL.md."
	unknownLocal   = "Unknown local skill."
	sourceGoneMsg  = "Source no longer on this machine."
	prepGoneMsg    = "This skill is no longer prepared. Open it again."
	copyFailedMsg  = "The skill files could not be copied."
	staleMsg       = "The skill changed since this update was prepared; open it again."
	notUpdatable   = "Only published skills can be updated."

	prepTTL = 30 * time.Minute // how long a prepared folder lives
)

// --- preparations (in memory only) ---

// prepared is a skill brought into a working folder, waiting for Install (itemID 0) or Update (the item's itemID).
// The fields no longer change once the preparation enters the map.
type prepared struct {
	dir         string
	name        string // the name suggested in Library
	description string
	files       []skillsrc.FileInfo
	source      store.LibrarySource // Ref = the reference brought now
	itemID      int64
	baseRef     string // on Update: the item's ref when it was prepared (a different ref now = stale preparation)
	created     time.Time
}

type preparations struct {
	mu sync.Mutex
	m  map[string]*prepared
}

func newPreparations() *preparations { return &preparations{m: map[string]*prepared{}} }

func expired(pr *prepared, now time.Time) bool { return now.Sub(pr.created) >= prepTTL }

// add puts the preparation in the map and returns the token (32 random hex). It first cleans up expired preparations.
func (p *preparations) add(pr *prepared, now time.Time) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b[:])
	var old []string
	p.mu.Lock()
	for t, x := range p.m {
		if expired(x, now) {
			old = append(old, x.dir)
			delete(p.m, t)
		}
	}
	p.m[token] = pr
	p.mu.Unlock()
	for _, d := range old {
		os.RemoveAll(d)
	}
	return token, nil
}

// get returns the preparation; take=true also removes it from the map (only once, under lock: two Installs on the same
// token cannot both take the preparation). An expired preparation is deleted and not returned.
func (p *preparations) get(token string, now time.Time, take bool) (*prepared, bool) {
	p.mu.Lock()
	pr, ok := p.m[token]
	if ok && (take || expired(pr, now)) {
		delete(p.m, token)
	}
	p.mu.Unlock()
	if !ok {
		return nil, false
	}
	if expired(pr, now) {
		os.RemoveAll(pr.dir)
		return nil, false
	}
	return pr, true
}

// drop removes the preparation and deletes its folder (the window was closed).
func (p *preparations) drop(token string) {
	p.mu.Lock()
	pr, ok := p.m[token]
	delete(p.m, token)
	p.mu.Unlock()
	if ok {
		os.RemoveAll(pr.dir)
	}
}

// dirOf: the folder of a preparation ("" if it does not exist); for tests.
func (p *preparations) dirOf(token string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pr, ok := p.m[token]; ok {
		return pr.dir
	}
	return ""
}

// --- "In library" ---

// skillIndex: which skills Library already has, by name and by source.
type skillIndex struct {
	names      map[string]bool
	github     map[string]bool // repo (lowercase) + "\x00" + path
	githubBase map[string]bool // repo + "\x00" + folder name (skills.sh results have no path)
	local      map[string]bool // kind + "\x00" + path; plugin by key: localKey
}

// localKey: the key of a local source in skillIndex.local. Plugins saved by key (Repo = name@marketplace,
// Path = the skill name) have no absolute path: a new version of the plugin is still "In library".
func localKey(kind, repo, p string) string {
	if kind == store.SourcePlugin && repo != "" {
		return kind + "\x00" + repo + "\x00" + p
	}
	return kind + "\x00" + p
}

func (s *Server) skillLibraryIndex() (skillIndex, error) {
	ix := skillIndex{names: map[string]bool{}, github: map[string]bool{}, githubBase: map[string]bool{}, local: map[string]bool{}}
	// in any state: even a hidden item has the name taken (Install would give 409)
	items, err := s.st.ListLibraryItemsAnyStatus(store.KindSkill)
	if err != nil {
		return ix, err
	}
	for _, it := range items {
		ix.names[it.Name] = true
	}
	sources, err := s.st.ListLibrarySources()
	if err != nil {
		return ix, err
	}
	for _, src := range sources {
		if src.Kind == store.SourceGitHub {
			repo := strings.ToLower(src.Repo)
			ix.github[repo+"\x00"+src.Path] = true
			ix.githubBase[repo+"\x00"+folderName(src.Repo, src.Path)] = true
		} else {
			ix.local[localKey(src.Kind, src.Repo, src.Path)] = true
		}
	}
	return ix, nil
}

// folderName: the name of the skill folder; at the repo root, the repo name.
func folderName(repo, p string) string {
	if p == "" {
		_, name, _ := strings.Cut(repo, "/")
		return name
	}
	return path.Base(p)
}

// suggestName makes a valid Library name ([a-z][a-z0-9-], 2-40) from a skill name; "" if it has no letters/digits.
func suggestName(raw string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(raw) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	name := b.String()
	if name == "" {
		return ""
	}
	if name[0] < 'a' || name[0] > 'z' || len(name) < 2 {
		name = "skill-" + name
	}
	if len(name) > 40 {
		name = strings.TrimRight(name[:40], "-")
	}
	return name
}

// clipDescription: the description from the frontmatter, at most 300 characters (the Library limit).
func clipDescription(d string) string {
	d = strings.Join(strings.Fields(d), " ")
	if r := []rune(d); len(r) > 300 {
		return string(r[:299]) + "…"
	}
	return d
}

// --- errors ---

// remoteErr translates the errors from skillsrc; notFound replaces the message for ErrNotFound (when the error
// message has a URL), "" = the error message.
func remoteErr(w http.ResponseWriter, err error, notFound string) {
	switch {
	case errors.Is(err, skillsrc.ErrRateLimited):
		writeErr(w, http.StatusServiceUnavailable, rateLimitedMsg)
	case errors.Is(err, skillsrc.ErrNotFound):
		if notFound == "" {
			notFound = err.Error()
		}
		writeErr(w, http.StatusNotFound, notFound)
	case errors.Is(err, skillsrc.ErrBadArchive), errors.Is(err, skillsrc.ErrTooLarge):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, skillsrc.ErrUnavailable):
		writeErr(w, http.StatusBadGateway, githubDownMsg)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeErr(w, http.StatusBadGateway, githubDownMsg)
	default:
		fail(w, err)
	}
}

// --- search and skills from Claude ---

type hitView struct {
	skillsrc.Hit
	Repo      string `json:"repo"`
	InLibrary bool   `json:"inLibrary"`
}

type officialView struct {
	skillsrc.Official
	Repo      string `json:"repo"`
	SkillID   string `json:"skillId"`
	InLibrary bool   `json:"inLibrary"`
}

// searchSkills: GET /api/library/skills/search?q= — skills.sh; empty q = the Official list (anthropics/skills).
func (s *Server) searchSkills(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	ix, err := s.skillLibraryIndex()
	if err != nil {
		fail(w, err)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		list, err := s.skills.Official(r.Context())
		if err != nil {
			if errors.Is(err, skillsrc.ErrRateLimited) {
				writeErr(w, http.StatusServiceUnavailable, rateLimitedMsg)
			} else {
				writeErr(w, http.StatusBadGateway, skillsDownMsg)
			}
			return
		}
		out := make([]officialView, 0, len(list))
		for _, o := range list {
			in := ix.names[suggestName(o.Name)] || ix.github[strings.ToLower(skillsrc.OfficialRepo)+"\x00"+o.Path]
			out = append(out, officialView{Official: o, Repo: skillsrc.OfficialRepo, SkillID: o.Name, InLibrary: in})
		}
		writeJSON(w, http.StatusOK, map[string]any{"official": out})
		return
	}
	hits, err := s.skills.Search(r.Context(), q)
	if err != nil {
		writeErr(w, http.StatusBadGateway, skillsDownMsg)
		return
	}
	out := make([]hitView, 0, len(hits))
	for _, h := range hits {
		in := ix.names[suggestName(h.Name)] || ix.names[suggestName(h.SkillID)] ||
			ix.githubBase[strings.ToLower(h.Source)+"\x00"+h.SkillID]
		out = append(out, hitView{Hit: h, Repo: h.Source, InLibrary: in})
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": out})
}

type localSkillView struct {
	skillsrc.LocalSkill
	InLibrary bool `json:"inLibrary"`
}

// localSkills: GET /api/library/skills/local — skills from Claude Code, claude.ai and plugins.
func (s *Server) localSkills(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	out := []localSkillView{}
	home, err := s.home()
	if err != nil || home == "" {
		writeJSON(w, http.StatusOK, map[string]any{"skills": out})
		return
	}
	ix, err := s.skillLibraryIndex()
	if err != nil {
		fail(w, err)
		return
	}
	for _, ls := range skillsrc.LocalSkills(home) {
		in := ix.names[suggestName(ls.Name)] || ix.local[localKey(ls.Kind, "", ls.Path)] ||
			(ls.PluginKey != "" && ix.local[localKey(ls.Kind, ls.PluginKey, ls.Name)])
		out = append(out, localSkillView{LocalSkill: ls, InLibrary: in})
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": out})
}

// --- preparation ---

// sourceInfo: the source as the Install window sees it.
type sourceInfo struct {
	Kind  string `json:"kind"`
	Repo  string `json:"repo"`
	Path  string `json:"path"`
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

type prepView struct {
	Token       string              `json:"token"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Files       []skillsrc.FileInfo `json:"files"`
	Source      sourceInfo          `json:"source"`
	Diff        []fileChange        `json:"diff,omitempty"` // only at source/prepare
}

func viewOf(token string, pr *prepared, diff []fileChange) prepView {
	src := pr.source
	return prepView{Token: token, Name: pr.name, Description: pr.description, Files: pr.files, Diff: diff,
		Source: sourceInfo{Kind: src.Kind, Repo: src.Repo, Path: src.Path, Ref: src.Ref, Label: src.Label}}
}

// fill completes the files, the suggested name and the description from the brought folder. false = the error response
// is already written and the folder deleted.
func fill(w http.ResponseWriter, pr *prepared, fallbackName string) bool {
	files, err := skillsrc.ListFiles(pr.dir)
	if err != nil {
		os.RemoveAll(pr.dir)
		fail(w, err)
		return false
	}
	hasMD := false
	for _, f := range files {
		hasMD = hasMD || f.Path == "SKILL.md"
	}
	if !hasMD {
		os.RemoveAll(pr.dir)
		writeErr(w, http.StatusUnprocessableEntity, noSkillMDMsg)
		return false
	}
	md, err := library.ReadFileIn(pr.dir, "SKILL.md")
	if err != nil && !errors.Is(err, library.ErrTooBig) {
		os.RemoveAll(pr.dir)
		fail(w, err)
		return false
	}
	fmName, desc := skillsrc.Frontmatter(md)
	pr.files, pr.description = files, clipDescription(desc)
	if pr.name == "" {
		pr.name = suggestName(fmName)
	}
	if pr.name == "" {
		pr.name = suggestName(fallbackName)
	}
	return true
}

// store puts the preparation in the map and writes the response.
func (s *Server) storePrep(w http.ResponseWriter, pr *prepared, diff []fileChange) {
	pr.created = s.now()
	token, err := s.preps.add(pr, pr.created)
	if err != nil {
		os.RemoveAll(pr.dir)
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewOf(token, pr, diff))
}

// fetchGitHub brings skillID from the repo at commit sha into dir. The returned ref is the last commit on the
// skill's folder up to sha (same content as at sha), so the path check does not see a false update; if GitHub does not
// answer the second request (e.g. rate limit) sha stays, and skillsrc.CheckSource recognizes it as the same content.
func (s *Server) fetchGitHub(ctx context.Context, repo, sha, skillID, dir string) (store.LibrarySource, error) {
	p, err := s.skills.Fetch(ctx, repo, sha, skillID, dir)
	if err != nil {
		return store.LibrarySource{}, err
	}
	ref := sha
	if p != "" {
		if c, err := s.skills.PathCommitAt(ctx, repo, p, sha); err == nil {
			ref = c
		}
	}
	return store.LibrarySource{Kind: store.SourceGitHub, Repo: repo, Path: p, Ref: ref, Label: repo}, nil
}

// prepareSkill: POST /api/library/skills/prepare {kind: "github", repo, skillId} | {kind: "local", path}.
func (s *Server) prepareSkill(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	var in struct {
		Kind    string `json:"kind"`
		Repo    string `json:"repo"`
		SkillID string `json:"skillId"`
		Path    string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	switch in.Kind {
	case "github":
		if !skillsrc.ValidRepo(in.Repo) || !skillsrc.ValidSkillID(in.SkillID) {
			fail(w, badRequest("Invalid repository or skill id."))
			return
		}
		sha, err := s.skills.HeadCommit(r.Context(), in.Repo)
		if err != nil {
			remoteErr(w, err, "Couldn't find "+in.Repo+" on GitHub.")
			return
		}
		dir, err := s.lib.NewStaging()
		if err != nil {
			fail(w, err)
			return
		}
		src, err := s.fetchGitHub(r.Context(), in.Repo, sha, in.SkillID, dir)
		if err != nil {
			os.RemoveAll(dir)
			remoteErr(w, err, "")
			return
		}
		pr := &prepared{dir: dir, source: src}
		if fill(w, pr, in.SkillID) {
			s.storePrep(w, pr, nil)
		}
	case "local":
		// only a path from the list returned by /local: nothing else on disk is read
		home, err := s.home()
		var found *skillsrc.LocalSkill
		if err == nil && home != "" && in.Path != "" {
			want := filepath.Clean(in.Path)
			for _, ls := range skillsrc.LocalSkills(home) {
				if ls.Path == want {
					found = &ls
					break
				}
			}
		}
		if found == nil {
			fail(w, badRequest(unknownLocal))
			return
		}
		src := store.LibrarySource{Kind: found.Kind, Path: found.Path, Label: found.Label}
		if found.PluginKey != "" {
			// plugin: by key and skill name, so the update follows the plugin's versions
			src.Repo, src.Path = found.PluginKey, found.Name
		}
		pr, ok := s.copyLocal(w, home, src)
		if ok && fill(w, pr, found.Name) {
			s.storePrep(w, pr, nil)
		}
	default:
		fail(w, badRequest("kind: github or local"))
	}
}

// copyLocal copies the current folder of the local source (skillsrc.ResolveLocal) into a working folder;
// Ref = the fingerprint of the copy, Label = the current label (for plugins, the version installed now).
func (s *Server) copyLocal(w http.ResponseWriter, home string, src store.LibrarySource) (*prepared, bool) {
	from, label, err := skillsrc.ResolveLocal(home, src)
	if errors.Is(err, skillsrc.ErrNotFound) {
		writeErr(w, http.StatusNotFound, sourceGoneMsg)
		return nil, false
	} else if err != nil {
		fail(w, err)
		return nil, false
	}
	src.Label = label
	dir, err := s.lib.NewStaging()
	if err != nil {
		fail(w, err)
		return nil, false
	}
	err = skillsrc.CopyLocal(from, dir)
	if err == nil {
		src.Ref, err = skillsrc.Fingerprint(dir)
	}
	if err != nil {
		os.RemoveAll(dir)
		if errors.Is(err, fs.ErrNotExist) {
			writeErr(w, http.StatusNotFound, sourceGoneMsg)
		} else {
			remoteErr(w, err, "")
		}
		return nil, false
	}
	return &prepared{dir: dir, source: src}, true
}

// prepFile: GET /api/library/skills/prepare/{token}/file?path= — a prepared file, as text (preview).
func (s *Server) prepFile(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	pr, ok := s.preps.get(r.PathValue("token"), s.now(), false)
	if !ok {
		writeErr(w, http.StatusGone, prepGoneMsg)
		return
	}
	data, err := library.ReadFileIn(pr.dir, r.URL.Query().Get("path"))
	switch {
	case errors.Is(err, library.ErrBadPath):
		writeErr(w, http.StatusBadRequest, "bad file path")
		return
	case errors.Is(err, library.ErrTooBig):
		writeErr(w, http.StatusRequestEntityTooLarge, "file is bigger than 512 KB")
		return
	case err != nil:
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	w.Write(data)
}

// dropPrep: DELETE /api/library/skills/prepare/{token} — the window was closed.
func (s *Server) dropPrep(w http.ResponseWriter, r *http.Request) {
	s.preps.drop(r.PathValue("token"))
	w.WriteHeader(http.StatusNoContent)
}

func filePaths(files []skillsrc.FileInfo) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	return out
}

// --- install ---

// installSkill: POST /api/library/skills/install {token, name, description?, projectId?} -> 201 itemView.
// Validation and 409 happen before the token is consumed (the user may pick another name).
func (s *Server) installSkill(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	var in struct {
		Token       string `json:"token"`
		Name        string `json:"name"`
		Description string `json:"description"` // optional; defaults to the description from SKILL.md
		ProjectID   int64  `json:"projectId"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	pr, ok := s.preps.get(in.Token, s.now(), false)
	if !ok {
		writeErr(w, http.StatusGone, prepGoneMsg)
		return
	}
	if pr.itemID != 0 {
		fail(w, badRequest("This skill was prepared for an update, not an install."))
		return
	}
	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		desc = pr.description
	}
	if desc == "" {
		desc = strings.TrimSpace(in.Name)
	}
	paths := filePaths(pr.files)
	v, err := library.ValidateInput(mcp.LibraryInput{Kind: store.KindSkill, Name: in.Name, Description: desc, Files: paths}, true)
	if err != nil {
		fail(w, badRequest(err.Error()))
		return
	}
	if in.ProjectID != 0 {
		if _, err := s.st.GetProject(in.ProjectID); err != nil {
			fail(w, err)
			return
		}
	}
	conflict := func() { writeErr(w, http.StatusConflict, s.lib.NameTakenMsg(v.Kind, v.Name)) }
	if _, err := s.st.FindLibraryItem(v.Kind, v.Name); err == nil {
		conflict()
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		fail(w, err)
		return
	}
	// from here on the token is ours: a second Install on it gets 410
	if pr, ok = s.preps.get(in.Token, s.now(), true); !ok {
		writeErr(w, http.StatusGone, prepGoneMsg)
		return
	}
	defer os.RemoveAll(pr.dir)

	// same checks as for any item (paths, symlinks, limits), in a new working folder
	staging, _, _, err := s.lib.CopyStaged(store.KindSkill, pr.dir, paths)
	if err != nil {
		// the error has paths from disk: only in the log
		log.Printf("skill install: copy %s: %v", pr.dir, err)
		writeErr(w, http.StatusUnprocessableEntity, copyFailedMsg)
		return
	}
	defer os.RemoveAll(staging) // after AdoptStaged it no longer exists

	it := store.LibraryItem{Kind: v.Kind, Name: v.Name, Description: v.Description, MadeBy: "You",
		Status: store.ItemDeclined} // hidden while it is being prepared; PublishSkipTest makes it published
	if err := s.st.AddLibraryItem(&it); errors.Is(err, store.ErrConflict) {
		// another Install took the name between the check above and now: the token is already consumed (the folder is
		// deleted), so the user reopens the skill. The case is rare and does not deserve a name reservation.
		conflict()
		return
	} else if err != nil {
		fail(w, err)
		return
	}
	// as for install-mcp: the rows (versions, installs, source) go through cascade, plus the folders
	undo := func() {
		_ = s.st.DeleteLibraryItem(it.ID)
		s.lib.DiscardProposal(it.ID)
		_ = os.RemoveAll(filepath.Join(s.lib.Root, "items", strconv.FormatInt(it.ID, 10)))
	}
	if _, err := s.lib.AdoptStaged(staging, it.ID); err != nil {
		undo()
		fail(w, err)
		return
	}
	ver, err := s.lib.PublishSkipTest(it.ID, "")
	if err != nil {
		undo()
		libraryErr(w, err)
		return
	}
	src := pr.source
	src.ItemID, src.Latest = it.ID, src.Ref
	if err := s.st.SetLibrarySource(src); err != nil {
		undo()
		fail(w, err)
		return
	}
	// we just brought the source: the item page has no reason to check again within the next hour
	if err := s.st.MarkSourceChecked(it.ID, src.Ref, s.now()); err != nil {
		undo()
		fail(w, err)
		return
	}
	installs := 0
	if in.ProjectID != 0 {
		if err := s.installInProject(in.ProjectID, it.ID, ver.ID, nil); err != nil {
			undo()
			fail(w, err)
			return
		}
		installs = 1
		s.hub.Publish(in.ProjectID, "project", map[string]int64{"id": in.ProjectID})
		s.skillInstalled(in.ProjectID, it)
	}
	cur, err := s.st.GetLibraryItem(it.ID)
	if err != nil {
		fail(w, err)
		return
	}
	view, err := s.itemViewOf(cur, installs)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

// --- source and Update ---

// homeDir: the user's folder for local sources ("" if unknown: plugins by key = gone).
func (s *Server) homeDir() string {
	home, err := s.home()
	if err != nil {
		return ""
	}
	return home
}

func updateAvailable(src store.LibrarySource) bool { return src.Latest != "" && src.Latest != src.Ref }

// itemSource reads the item and its source; false = the error response is written.
func (s *Server) itemSource(w http.ResponseWriter, r *http.Request) (store.LibraryItem, store.LibrarySource, bool) {
	id, err := pathID(r)
	if err != nil {
		fail(w, err)
		return store.LibraryItem{}, store.LibrarySource{}, false
	}
	it, err := s.st.GetLibraryItem(id)
	if err != nil {
		fail(w, err)
		return it, store.LibrarySource{}, false
	}
	src, err := s.st.GetLibrarySource(id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "This item has no source.")
		return it, src, false
	} else if err != nil {
		fail(w, err)
		return it, src, false
	}
	return it, src, true
}

// checkSource: POST /api/library/items/{id}/source/check -> {source, updateAvailable, note}.
// GitHub limit: 200 response with no change (the check is postponed).
func (s *Server) checkSource(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	it, src, ok := s.itemSource(w, r)
	if !ok {
		return
	}
	note := ""
	latest, err := skillsrc.CheckSource(r.Context(), s.skills, s.homeDir(), src)
	switch {
	case err == nil:
		if err := s.st.MarkSourceChecked(it.ID, latest, s.now()); err != nil {
			fail(w, err)
			return
		}
	case errors.Is(err, skillsrc.ErrRateLimited):
		// nothing new; it is tried again at the next check
	case errors.Is(err, skillsrc.ErrNotFound):
		note = sourceGoneMsg
		if src.Kind == store.SourceGitHub {
			note = "Couldn't find the source on GitHub."
		}
		if err := s.st.MarkSourceChecked(it.ID, src.Latest, s.now()); err != nil {
			fail(w, err)
			return
		}
	default:
		remoteErr(w, err, "")
		return
	}
	cur, err := s.st.GetLibrarySource(it.ID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": cur, "updateAvailable": updateAvailable(cur), "note": note})
}

// prepareSourceUpdate: POST /api/library/items/{id}/source/prepare — brings the current source (like prepare) and
// additionally returns the differences from the item's current version.
func (s *Server) prepareSourceUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	it, src, ok := s.itemSource(w, r)
	if !ok {
		return
	}
	if it.Status != store.ItemPublished {
		writeErr(w, http.StatusConflict, notUpdatable)
		return
	}
	latest, err := skillsrc.CheckSource(r.Context(), s.skills, s.homeDir(), src)
	switch {
	case err == nil:
		if err := s.st.MarkSourceChecked(it.ID, latest, s.now()); err != nil {
			fail(w, err)
			return
		}
	case errors.Is(err, skillsrc.ErrRateLimited) && src.Latest != "":
		latest = src.Latest // the last reference seen; the archive (codeload) is not counted in the API limit
	case errors.Is(err, skillsrc.ErrNotFound) && src.Kind != store.SourceGitHub:
		writeErr(w, http.StatusNotFound, sourceGoneMsg)
		return
	default:
		remoteErr(w, err, "Couldn't find the source on GitHub.")
		return
	}

	var pr *prepared
	if src.Kind == store.SourceGitHub {
		dir, err := s.lib.NewStaging()
		if err != nil {
			fail(w, err)
			return
		}
		// the exact path saved at install: another folder with the same name does not replace it
		if err := s.skills.FetchPath(r.Context(), src.Repo, latest, src.Path, dir); err != nil {
			os.RemoveAll(dir)
			remoteErr(w, err, "")
			return
		}
		next := src
		next.Ref = latest
		pr = &prepared{dir: dir, source: next}
	} else {
		if pr, ok = s.copyLocal(w, s.homeDir(), src); !ok {
			return
		}
	}
	pr.itemID, pr.name, pr.baseRef = it.ID, it.Name, src.Ref
	if !fill(w, pr, it.Name) {
		return
	}
	oldDir := ""
	if vs, err := s.st.ListLibraryVersions(it.ID); err != nil {
		os.RemoveAll(pr.dir)
		fail(w, err)
		return
	} else if len(vs) > 0 {
		oldDir = vs[0].Dir
	}
	diff, err := skillDiff(oldDir, pr.dir)
	if err != nil {
		os.RemoveAll(pr.dir)
		fail(w, err)
		return
	}
	s.storePrep(w, pr, diff)
}

// updateFromSource: POST /api/library/items/{id}/source/update {token} -> 200 itemView with the new version.
func (s *Server) updateFromSource(w http.ResponseWriter, r *http.Request) {
	if !s.libraryOK(w) {
		return
	}
	it, src, ok := s.itemSource(w, r)
	if !ok {
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, err)
		return
	}
	pr, ok := s.preps.get(in.Token, s.now(), false)
	if !ok {
		writeErr(w, http.StatusGone, prepGoneMsg)
		return
	}
	if pr.itemID != it.ID {
		fail(w, badRequest("This update was prepared for another item."))
		return
	}
	// checks before the token is consumed: a refusal leaves the window open
	if it.Status != store.ItemPublished {
		writeErr(w, http.StatusConflict, notUpdatable)
		return
	}
	if src.Ref != pr.baseRef {
		writeErr(w, http.StatusConflict, staleMsg)
		return
	}
	if pr, ok = s.preps.get(in.Token, s.now(), true); !ok {
		writeErr(w, http.StatusGone, prepGoneMsg)
		return
	}
	defer os.RemoveAll(pr.dir)
	staging, _, _, err := s.lib.CopyStaged(store.KindSkill, pr.dir, filePaths(pr.files))
	if err != nil {
		log.Printf("skill update: copy %s: %v", pr.dir, err)
		writeErr(w, http.StatusUnprocessableEntity, copyFailedMsg)
		return
	}
	defer os.RemoveAll(staging) // after adoption it no longer exists
	// moving into the proposal and publishing under the same item lock; the new version has exactly the source's files
	// (without those deleted from the source in the meantime)
	if _, err := s.lib.PublishReplaceStaged(it.ID, staging, "Updated from "+pr.source.Label); errors.Is(err, library.ErrStatus) {
		writeErr(w, http.StatusConflict, notUpdatable)
		return
	} else if err != nil {
		libraryErr(w, err)
		return
	}
	next := pr.source
	next.ItemID, next.Latest = it.ID, next.Ref
	if err := s.st.SetLibrarySource(next); err != nil {
		fail(w, err)
		return
	}
	if err := s.st.MarkSourceChecked(it.ID, next.Ref, s.now()); err != nil {
		fail(w, err)
		return
	}
	cur, err := s.st.GetLibraryItem(it.ID)
	if err != nil {
		fail(w, err)
		return
	}
	installs, err := s.st.ListItemInstalls(it.ID)
	if err != nil {
		fail(w, err)
		return
	}
	view, err := s.itemViewOf(cur, len(installs))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// --- differences ---

// fileChange: a file that differs between the current version and the brought source. Before/After are missing for
// binary files (Binary), larger than MaxViewBytes (TooLarge) and when only the executable bit changed ("mode").
type fileChange struct {
	Path     string  `json:"path"`
	Change   string  `json:"change"` // added | removed | modified | mode
	Before   *string `json:"before,omitempty"`
	After    *string `json:"after,omitempty"`
	Binary   bool    `json:"binary,omitempty"`
	TooLarge bool    `json:"tooLarge,omitempty"`
}

// skillDiff compares the files in oldDir ("" = none) with those in newDir, sorted by path.
func skillDiff(oldDir, newDir string) ([]fileChange, error) {
	sizes := func(dir string) (map[string]int64, error) {
		out := map[string]int64{}
		if dir == "" {
			return out, nil
		}
		files, err := skillsrc.ListFiles(dir)
		for _, f := range files {
			out[f.Path] = f.Size
		}
		return out, err
	}
	before, err := sizes(oldDir)
	if err != nil {
		return nil, err
	}
	after, err := sizes(newDir)
	if err != nil {
		return nil, err
	}
	all := map[string]bool{}
	for p := range before {
		all[p] = true
	}
	for p := range after {
		all[p] = true
	}
	paths := make([]string, 0, len(all))
	for p := range all {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	out := []fileChange{}
	for _, p := range paths {
		bs, inOld := before[p]
		as, inNew := after[p]
		c := fileChange{Path: p}
		switch {
		case inOld && inNew:
			if bs == as {
				same, err := sameFile(oldDir, newDir, p)
				if err != nil {
					return nil, err
				}
				if same {
					if isExec(oldDir, p) == isExec(newDir, p) {
						continue
					}
					c.Change = "mode" // same content, different executable bit: no text
					out = append(out, c)
					continue
				}
			}
			c.Change = "modified"
		case inNew:
			c.Change = "added"
		default:
			c.Change = "removed"
		}
		if inOld {
			if err := c.attach(oldDir, p, &c.Before); err != nil {
				return nil, err
			}
		}
		if inNew {
			if err := c.attach(newDir, p, &c.After); err != nil {
				return nil, err
			}
		}
		if c.Binary || c.TooLarge {
			c.Before, c.After = nil, nil
		}
		out = append(out, c)
	}
	return out, nil
}

// attach puts the file's text in dst, or marks Binary / TooLarge.
func (c *fileChange) attach(dir, rel string, dst **string) error {
	data, err := library.ReadFileIn(dir, rel)
	if errors.Is(err, library.ErrTooBig) {
		c.TooLarge = true
		return nil
	}
	if err != nil {
		return err
	}
	head := data
	if len(head) > 8<<10 {
		head = head[:8<<10]
	}
	if bytes.IndexByte(head, 0) >= 0 || !utf8.Valid(data) {
		c.Binary = true
		return nil
	}
	s := string(data)
	*dst = &s
	return nil
}

// isExec: the file has the executable bit (the folders are ours: the preparation or a version).
func isExec(dir, rel string) bool {
	fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil && fi.Mode()&0o111 != 0
}

// sameFile compares the content (sha256) of the same file in two folders, read through os.OpenRoot.
func sameFile(a, b, rel string) (bool, error) {
	ha, err := hashIn(a, rel)
	if err != nil {
		return false, err
	}
	hb, err := hashIn(b, rel)
	if err != nil {
		return false, err
	}
	return ha == hb, nil
}

func hashIn(dir, rel string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
