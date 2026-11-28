// Package library tine elementele refolosibile (tool-uri, skill-uri, servere MCP):
// copiaza propunerile agentilor, publica versiuni read-only si construieste
// pluginul Claude Code al fiecarui proiect.
package library

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hobstack/internal/store"
)

// Limits: cate fisiere si cati octeti (in total) are voie sa aiba un element de tipul dat.
// Un skill poate avea multe fisiere (referinte, exemple); tool-urile si serverele MCP raman mici.
func Limits(kind string) (files int, bytes int64) {
	if kind == store.KindSkill {
		return 200, 10 << 20
	}
	return 20, 1 << 20
}

// Lib lucreaza pe disc in Root (~/.hobstack/library) si in store.
type Lib struct {
	Root string
	St   *store.Store

	mu       sync.Mutex            // protejeaza harta de mai jos
	buildMus map[int64]*sync.Mutex // un build pe proiect
	itemMus  map[int64]*sync.Mutex // o publicare pe item

	keyMu sync.Mutex
	key   []byte // cheia HMAC pentru hash-ul build-urilor (Root/.hashkey), citita la prima folosire
}

func New(root string, st *store.Store) *Lib {
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	l := &Lib{Root: root, St: st, buildMus: map[int64]*sync.Mutex{}, itemMus: map[int64]*sync.Mutex{}}
	l.sweepRunFiles()
	l.sweepStaging()
	return l
}

// RunDir e folderul fisierelor --mcp-config ale run-urilor (0700): contin secrete.
func (l *Lib) RunDir() string { return filepath.Join(l.Root, "run") }

// WriteMCPConfig scrie configuratia MCP a unui run intr-un fisier 0600 si intoarce calea.
// Secretele nu trebuie sa apara in linia de comanda (se vad cu ps).
func (l *Lib) WriteMCPConfig(runID, cfg string) (string, error) {
	dir := l.RunDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, runID+".mcp.json")
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// RemoveMCPConfig sterge fisierul unui run (apelat cand run-ul se termina).
func (l *Lib) RemoveMCPConfig(runID string) {
	os.Remove(filepath.Join(l.RunDir(), runID+".mcp.json"))
}

// sweepRunFiles sterge TOATE fisierele din run/ la pornire: niciun run de dinainte de restart nu le mai poate folosi.
func (l *Lib) sweepRunFiles() {
	entries, err := os.ReadDir(l.RunDir())
	if err != nil {
		return
	}
	for _, e := range entries {
		os.RemoveAll(filepath.Join(l.RunDir(), e.Name()))
	}
}

// safeName: numele elementelor ajung in cai de pe disc, deci fara separatori sau "..".
// Aceeasi regula ca numele globale (fara '.' sau '_').
var safeName = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)

// envName: numele unui secret devine variabila de mediu.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// CopyProposal copiaza fisierele din folderul agentului in Root/proposals/<item-id>/.
// Fiecare cale trebuie sa fie relativa si sa ramana in srcDir: fara "..", fara cai absolute,
// fara symlink-uri (nici pe parcurs), fara foldere, cu limitele tipului (vezi Limits).
func (l *Lib) CopyProposal(itemID int64, srcDir string, files []string) (dir string, nfiles, lines int, err error) {
	kind := store.KindTool // tipul decide limitele; un item negasit primeste limitele stricte
	if it, err := l.St.GetLibraryItem(itemID); err == nil {
		kind = it.Kind
	}
	staging, nfiles, lines, err := l.CopyStaged(kind, srcDir, files)
	if err != nil {
		return "", 0, 0, err
	}
	defer os.RemoveAll(staging) // dupa rename nu mai exista
	dir = filepath.Join(l.Root, "proposals", strconv.FormatInt(itemID, 10))
	if err := os.RemoveAll(dir); err != nil {
		return "", 0, 0, err
	}
	if err := os.Rename(staging, dir); err != nil {
		return "", 0, 0, err
	}
	return dir, nfiles, lines, nil
}

// AdoptStaged muta un folder din CopyStaged la locul propunerii itemului (inlocuind un folder orfan).
func (l *Lib) AdoptStaged(staging string, itemID int64) (string, error) {
	dir := filepath.Join(l.Root, "proposals", strconv.FormatInt(itemID, 10))
	// id-urile se pot refolosi dupa un delete (fara AUTOINCREMENT): un folder vechi cu acest id e orfan
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.Rename(staging, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// NewStaging creeaza un folder gol de lucru (Root/proposals/.staging-*), pentru propuneri fara fisiere.
func (l *Lib) NewStaging() (string, error) {
	base := filepath.Join(l.Root, "proposals")
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(base, ".staging-")
}

// sweepStaging sterge folderele .staging-* ramase de peste 24h (crash).
func (l *Lib) sweepStaging() {
	base := filepath.Join(l.Root, "proposals")
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && strings.HasPrefix(e.Name(), ".staging-") && time.Since(fi.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(base, e.Name()))
		}
	}
}

// CopyStaged face aceleasi verificari ca CopyProposal, dar scrie intr-un folder de lucru (.staging-*),
// fara element in baza. Chemati AdoptStaged ca sa-l faceti propunerea unui item, sau stergeti-l.
func (l *Lib) CopyStaged(kind, srcDir string, files []string) (staging string, nfiles, lines int, err error) {
	if len(files) == 0 {
		return "", 0, 0, errors.New("no files to copy")
	}
	maxFiles, maxBytes := Limits(kind)
	if len(files) > maxFiles {
		return "", 0, 0, fmt.Errorf("too many files (max %d)", maxFiles)
	}
	// srcDir se rezolva o singura data; tot ce citim trebuie sa ramana sub el
	base, err := filepath.EvalSymlinks(srcDir)
	if err != nil {
		return "", 0, 0, fmt.Errorf("source folder: %w", err)
	}
	root, err := os.OpenRoot(base) // deschiderile prin root nu pot iesi din base, nici printr-un symlink schimbat intre timp
	if err != nil {
		return "", 0, 0, fmt.Errorf("source folder: %w", err)
	}
	defer root.Close()
	type file struct {
		rel  string
		data []byte
		mode fs.FileMode
	}
	var list []file
	seen := map[string]bool{}
	total := int64(0)
	for _, raw := range files {
		rel, err := checkRel(raw)
		if err != nil {
			return "", 0, 0, err
		}
		if seen[rel] {
			return "", 0, 0, fmt.Errorf("duplicate file %q", raw)
		}
		seen[rel] = true
		fi, err := lstatPath(base, rel)
		if err != nil {
			return "", 0, 0, fmt.Errorf("%q: %w", raw, err)
		}
		if hardLinked(fi) {
			return "", 0, 0, fmt.Errorf("%q: hard links are not allowed", raw)
		}
		// bugetul se socoteste pe octetii cititi de fapt, nu pe dimensiunea de la Lstat
		data, err := readFile(root, rel, fi, maxBytes-total)
		if err != nil {
			return "", 0, 0, fmt.Errorf("%q: %w", raw, err)
		}
		total += int64(len(data))
		mode := fs.FileMode(0o644)
		if fi.Mode()&0o111 != 0 {
			mode = 0o755
		}
		list = append(list, file{rel, data, mode})
		lines += countLines(data)
	}

	tmp, err := l.NewStaging()
	if err != nil {
		return "", 0, 0, err
	}
	for _, f := range list {
		dst := filepath.Join(tmp, f.rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			os.RemoveAll(tmp)
			return "", 0, 0, err
		}
		if err := os.WriteFile(dst, f.data, f.mode); err != nil {
			os.RemoveAll(tmp)
			return "", 0, 0, err
		}
		_ = os.Chmod(dst, f.mode) // umask-ul nu trebuie sa ne scoata bitul de executie
	}
	return tmp, len(list), lines, nil
}

// checkRel valideaza o cale relativa si o intoarce curatata.
func checkRel(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("bad path %q", raw)
	}
	if filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) || filepath.VolumeName(raw) != "" {
		return "", fmt.Errorf("absolute path %q is not allowed", raw)
	}
	rel := filepath.Clean(raw)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q leaves the folder", raw)
	}
	return rel, nil
}

// lstatPath verifica fiecare componenta a caii (nu doar ultima): niciun symlink,
// parintii sunt foldere, iar fisierul e regular.
func lstatPath(base, rel string) (fs.FileInfo, error) {
	cur := base
	parts := strings.Split(rel, string(filepath.Separator))
	for i, p := range parts {
		cur = filepath.Join(cur, p)
		fi, err := os.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return nil, errors.New("symlinks are not allowed")
		}
		if i < len(parts)-1 {
			if !fi.IsDir() {
				return nil, errors.New("parent is not a folder")
			}
			continue
		}
		if !fi.Mode().IsRegular() {
			return nil, errors.New("not a regular file")
		}
		return fi, nil
	}
	return nil, errors.New("empty path")
}

// readFile deschide fisierul prin root, cere sa fie acelasi fisier vazut de Lstat si il citeste
// cel mult budget octeti (cu unul in plus, ca sa stim ca s-a depasit).
func readFile(root *os.Root, rel string, lst fs.FileInfo, budget int64) ([]byte, error) {
	// O_NONBLOCK: un FIFO pus in locul fisierului nu ne blocheaza la open
	f, err := root.OpenFile(rel, os.O_RDONLY|oNonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(lst, fi) || hardLinked(fi) {
		return nil, errors.New("file changed or is not a plain file")
	}
	data, err := io.ReadAll(io.LimitReader(f, budget+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > budget {
		return nil, errors.New("files are bigger than the size limit in total")
	}
	return data, nil
}

func countLines(data []byte) int {
	n := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// Publish face din propunere (peste versiunea curenta, daca exista) o versiune read-only,
// o marcheaza publicata si o instaleaza in proiectul sursa.
func (l *Lib) Publish(itemID int64, note string) (store.LibraryVersion, error) {
	return l.publish(itemID, note, false, false, false)
}

// PublishSkipTest ca Publish, dar fara testul serverului MCP local (ToolNames ramane gol). Pentru elementele
// facute de utilizator si pentru "Publish without test", dupa confirmarea comenzii.
func (l *Lib) PublishSkipTest(itemID int64, note string) (store.LibraryVersion, error) {
	return l.publish(itemID, note, false, true, false)
}

// PublishReplace ca PublishSkipTest, dar versiunea noua are doar fisierele propunerii: cele din versiunea
// precedenta nu se mai copiaza dedesubt. Pentru Update-ul unui skill din sursa lui (fisierele sterse la
// sursa dispar si din versiunea noua).
func (l *Lib) PublishReplace(itemID int64, note string) (store.LibraryVersion, error) {
	return l.publish(itemID, note, false, true, true)
}

// probeTimeout: cat asteptam un server MCP local sa raspunda la publicare (un `npx` poate descarca pachetul).
var probeTimeout = 30 * time.Second

// ErrStatus: elementul nu e in starea potrivita pentru actiune (verificat sub lock-ul item-ului).
var ErrStatus = errors.New("the item is not in a state that allows this")

// KeepInSource ("Keep in <project>"): ia un instantaneu al propunerii ca versiune, o instaleaza in proiectul sursa
// si pune direct starea declined. Elementul nu e niciodata published (published_at ramane NULL), deci niciun alt
// proiect nu il poate instala. Doar pentru propuneri cu proiect sursa.
func (l *Lib) KeepInSource(itemID int64, note string, skipTest bool) (store.LibraryVersion, error) {
	return l.publish(itemID, note, true, skipTest, false)
}

// Decline respinge de tot o propunere (fara "Keep"): sterge fisierele si pune starea declined, sub lock-ul item-ului.
func (l *Lib) Decline(itemID int64) error {
	mu := l.lockFor(l.itemMus, itemID)
	mu.Lock()
	defer mu.Unlock()
	it, err := l.St.GetLibraryItem(itemID)
	if err != nil {
		return err
	}
	if it.Status != store.ItemProposed {
		return ErrStatus
	}
	l.DiscardProposal(itemID)
	return l.St.SetLibraryStatus(itemID, store.ItemDeclined)
}

// replace: versiunea noua nu porneste de la fisierele versiunii precedente (vezi PublishReplace).
func (l *Lib) publish(itemID int64, note string, keep, skipTest, replace bool) (store.LibraryVersion, error) {
	// o singura publicare pe item: altfel doua apeluri ar alege aceeasi versiune
	mu := l.lockFor(l.itemMus, itemID)
	mu.Lock()
	defer mu.Unlock()
	return l.publishLocked(itemID, note, keep, skipTest, replace)
}

// PublishReplaceStaged: Update-ul unui skill publicat din sursa lui. Sub lock-ul item-ului muta folderul de lucru
// (din CopyStaged) la locul propunerii si publica cu PublishReplace: doua update-uri concurente nu-si amesteca
// fisierele si nu-si iau unul altuia propunerea. Elementul trebuie sa fie published (altfel ErrStatus, fara
// nimic schimbat). La eroare propunerea se sterge; staging-ul ramane al apelantului.
func (l *Lib) PublishReplaceStaged(itemID int64, staging, note string) (store.LibraryVersion, error) {
	mu := l.lockFor(l.itemMus, itemID)
	mu.Lock()
	defer mu.Unlock()
	it, err := l.St.GetLibraryItem(itemID)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	if it.Status != store.ItemPublished {
		return store.LibraryVersion{}, ErrStatus
	}
	if _, err := l.AdoptStaged(staging, itemID); err != nil {
		return store.LibraryVersion{}, err
	}
	v, err := l.publishLocked(itemID, note, false, true, true)
	if err != nil {
		l.DiscardProposal(itemID)
	}
	return v, err
}

// publishLocked: corpul lui publish; apelantul tine lock-ul item-ului.
func (l *Lib) publishLocked(itemID int64, note string, keep, skipTest, replace bool) (store.LibraryVersion, error) {
	it, err := l.St.GetLibraryItem(itemID)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	// starea se verifica aici, sub lock: intre verificarea din API si lock putea aparea alta actiune
	if keep && (it.Status != store.ItemProposed || it.SourceProjectID == 0) {
		return store.LibraryVersion{}, ErrStatus
	}
	if !keep && it.Status != store.ItemProposed && it.Status != store.ItemPublished && !(it.Status == store.ItemDeclined && it.SourceProjectID == 0) { // ultimul: elementul unui utilizator, ascuns cat se creeaza
		return store.LibraryVersion{}, ErrStatus
	}
	if !safeName.MatchString(it.Name) {
		return store.LibraryVersion{}, fmt.Errorf("bad item name %q", it.Name)
	}
	prop := filepath.Join(l.Root, "proposals", strconv.FormatInt(itemID, 10))
	if fi, err := os.Stat(prop); err != nil || !fi.IsDir() {
		return store.LibraryVersion{}, UserError{"nothing to publish: no proposal files"}
	}
	// un server MCP local se testeaza aici, la actiunea utilizatorului (nu la propunerea agentului,
	// care ar rula o comanda aleasa de agent in afara permisiunilor lui). Fara secrete.
	// skipTest: utilizatorul a ales sa publice fara test (sau a facut el elementul)
	if it.Kind == store.KindMCP && it.Transport == "local" && !skipTest {
		args := make([]string, len(it.Args))
		for i, a := range it.Args {
			args[i] = strings.ReplaceAll(a, "${DIR}", prop)
		}
		names, err := ProbeMCPIn(prop, it.Command, args, nil, probeTimeout)
		if err != nil {
			msg := strings.TrimSpace(err.Error())
			if r := []rune(msg); len(r) > 300 {
				msg = string(r[:300]) + "..."
			}
			return store.LibraryVersion{}, UserError{"The server did not answer tools/list: " + msg}
		}
		if err := l.St.SetLibraryToolNames(itemID, names); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	versions, err := l.St.ListLibraryVersions(itemID)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	next := "1.0"
	var prev string
	if len(versions) > 0 {
		next = nextVersion(versions[0].Version)
		prev = versions[0].Dir
	}
	itemDir := filepath.Join(l.Root, "items", strconv.FormatInt(itemID, 10))
	dest := filepath.Join(itemDir, next)
	if err := os.MkdirAll(itemDir, 0o755); err != nil {
		return store.LibraryVersion{}, err
	}
	sweepTmp(itemDir)
	if _, err := os.Lstat(dest); err == nil {
		// next vine din ultimul rand din baza, iar noi tinem lock-ul item-ului: un dest fara rand in baza e orfan
		// (crash intre rename si AddLibraryVersion). Unul cu rand in baza nu se atinge.
		for _, v := range versions {
			if v.Dir == dest {
				return store.LibraryVersion{}, fmt.Errorf("version folder %s already exists", dest)
			}
		}
		if err := os.RemoveAll(dest); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	// se construieste intr-un folder temporar si se muta la locul lui abia la sfarsit
	tmp, err := os.MkdirTemp(itemDir, next+".tmp-")
	if err != nil {
		return store.LibraryVersion{}, err
	}
	defer os.RemoveAll(tmp) // dupa rename nu mai exista
	if prev != "" && dirExists(prev) && !replace {
		if err := copyTree(prev, tmp); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	if err := copyTree(prop, tmp); err != nil {
		return store.LibraryVersion{}, err
	}
	nfiles, lines, err := freeze(tmp)
	if err != nil {
		return store.LibraryVersion{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return store.LibraryVersion{}, err
	}
	v := store.LibraryVersion{ItemID: itemID, Version: next, Dir: dest, Files: nfiles, Lines: lines, Note: note}
	if err := l.St.AddLibraryVersion(&v); err != nil {
		os.RemoveAll(dest) // tocmai l-am creat noi, sub lock
		return store.LibraryVersion{}, err
	}
	if keep {
		// intai instalarea, apoi declined: la o eroare elementul ramane propus (nu published)
		if err := l.St.Install(it.SourceProjectID, itemID, v.ID); err != nil {
			return store.LibraryVersion{}, err
		}
		if err := l.St.SetLibraryStatus(itemID, store.ItemDeclined); err != nil {
			return store.LibraryVersion{}, err
		}
		_ = os.RemoveAll(prop)
		return v, nil
	}
	if err := l.St.SetLibraryStatus(itemID, store.ItemPublished); err != nil {
		return store.LibraryVersion{}, err
	}
	if it.SourceProjectID != 0 {
		if err := l.St.Install(it.SourceProjectID, itemID, v.ID); err != nil {
			return store.LibraryVersion{}, err
		}
	}
	_ = os.RemoveAll(prop)
	return v, nil
}

// sweepTmp sterge folderele temporare de publicare ramase de peste 24h (crash).
func sweepTmp(itemDir string) {
	entries, _ := os.ReadDir(itemDir)
	for _, e := range entries {
		if !strings.Contains(e.Name(), ".tmp-") {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(itemDir, e.Name()))
		}
	}
}

// nextVersion: "1.0" -> "1.1".
func nextVersion(v string) string {
	major, minor, ok := strings.Cut(v, ".")
	m, err := strconv.Atoi(minor)
	if !ok || err != nil {
		return v + ".1"
	}
	return major + "." + strconv.Itoa(m+1)
}

// copyTree copiaza fisierele regulare din src in dst (foldere create la nevoie), pastrand bitul de executie.
// Symlink-urile si fisierele ciudate sunt ignorate.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o644)
		if fi.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return err
		}
		return os.Chmod(target, mode)
	})
}

// freeze pune fisierele read-only (0o444, scripturile 0o555) si numara fisierele si liniile.
func freeze(dir string) (nfiles, lines int, err error) {
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o444)
		if fi.Mode()&0o111 != 0 {
			mode = 0o555
		}
		if err := os.Chmod(path, mode); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		nfiles++
		lines += countLines(data)
		return nil
	})
	return
}

// BuildRoot: folderul cu build-urile pluginurilor (build/<proiect>-<hash>/).
func (l *Lib) BuildRoot() string { return filepath.Join(l.Root, "build") }

// Build e ce primeste un run: pluginul proiectului si ce se adauga pe linia de comanda si in tura.
type Build struct {
	PluginDir  string           // "" daca proiectul nu are skill-uri / tool-uri instalate
	MCPServers map[string]any   // intra in mcpServers din --mcp-config
	Allow      []string         // "mcp__<server>" pentru serverele active
	TurnLines  []string         // text pentru agent (fara valori de secrete)
	ToolPaths  map[string]int64 // calea comenzii -> item (pentru "Recent use")
	Skills     []SkillInfo      // skill-urile puse in plugin, sortate dupa nume (lista "/" din chat)
}

// SkillInfo: un skill pornit in proiect, cum il vede utilizatorul in lista din chat.
type SkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (l *Lib) projectMu(id int64) *sync.Mutex { return l.lockFor(l.buildMus, id) }

func (l *Lib) lockFor(set map[int64]*sync.Mutex, id int64) *sync.Mutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := set[id]
	if m == nil {
		m = &sync.Mutex{}
		set[id] = m
	}
	return m
}

// Build reface pluginul proiectului in Root/build/<id>: scrie intr-un folder temporar si apoi il muta
// la locul lui, cu un mutex per proiect ca doua build-uri sa nu se calce.
func (l *Lib) Build(projectID int64) (Build, error) {
	mu := l.projectMu(projectID)
	mu.Lock()
	defer mu.Unlock()

	out := Build{MCPServers: map[string]any{}, ToolPaths: map[string]int64{}}
	installs, err := l.St.EffectiveInstalls(projectID) // cu elementele default
	if err != nil {
		return out, err
	}
	buildRoot := filepath.Join(l.Root, "build")
	if err := os.MkdirAll(buildRoot, 0o755); err != nil {
		return out, err
	}
	pid := strconv.FormatInt(projectID, 10)
	hash, err := l.inputsHash(projectID, installs)
	if err != nil {
		return out, err
	}
	// folderul are in nume hash-ul intrarilor: un build identic il refoloseste, unul diferit scrie alt folder,
	// iar un folder care poate fi inca folosit de un run (--plugin-dir) nu se modifica si nu se sterge niciodata
	final := filepath.Join(buildRoot, pid+"-"+hash)
	// hash identic: folderul exista deja, deci nu mai copiem nimic (doar calculam serverele, liniile si caile)
	hit := dirExists(final)
	if hit {
		// folosit din nou: cleanOld se uita la mtime, deci un folder refolosit zile in sir nu trebuie sa para vechi
		now := time.Now()
		_ = os.Chtimes(final, now, now)
	}
	tmp := ""
	if !hit {
		tmp, err = os.MkdirTemp(buildRoot, pid+".tmp-")
		if err != nil {
			return out, err
		}
		defer os.RemoveAll(tmp) // dupa rename nu mai exista
	}

	overrides, err := l.St.AlwaysLoadOverrides(projectID)
	if err != nil {
		return out, err
	}
	var toolLines, always []string
	pluginItems := 0
	for _, in := range installs {
		if !in.Enabled {
			continue
		}
		it, err := l.St.GetLibraryItem(in.ItemID)
		if err != nil {
			log.Printf("library: item %d: %v", in.ItemID, err)
			continue
		}
		ver, ok, err := l.versionOf(it.ID, in.VersionID)
		if err != nil {
			return out, err
		}
		if !ok {
			log.Printf("library: install of item %d points to version %d, which is not one of its versions", it.ID, in.VersionID)
			continue
		}
		if !safeName.MatchString(it.Name) {
			log.Printf("library: skipping item with unsafe name %q", it.Name)
			continue
		}
		secrets, err := l.St.EffectiveSecrets(projectID, it.ID)
		if err != nil {
			return out, err
		}
		switch it.Kind {
		case store.KindSkill:
			if !dirExists(ver.Dir) {
				log.Printf("library: version dir %s is missing, skipping %s", ver.Dir, it.Name)
				continue
			}
			if !hit {
				if err := copyTree(ver.Dir, filepath.Join(tmp, "skills", it.Name)); err != nil {
					return out, err
				}
			}
			pluginItems++
			out.Skills = append(out.Skills, SkillInfo{Name: it.Name, Description: it.Description})
			if store.AlwaysLoadIn(it, overrides) {
				always = append(always, PluginName+":"+it.Name)
			}
		case store.KindTool:
			if !dirExists(ver.Dir) {
				log.Printf("library: version dir %s is missing, skipping %s", ver.Dir, it.Name)
				continue
			}
			line, path, err := l.buildTool(tmp, final, hit, it, ver.Dir, secrets)
			if err != nil {
				return out, err
			}
			if path == "" {
				out.TurnLines = append(out.TurnLines, line)
				continue
			}
			out.ToolPaths[path] = it.ID
			toolLines = append(toolLines, line)
			pluginItems++
		case store.KindMCP:
			if miss := missingSecret(it.Secrets, secrets); miss != "" {
				out.TurnLines = append(out.TurnLines, fmt.Sprintf("Library server %s is off: missing secret %s. Ask the user to add it in the project's Library settings.", it.Name, miss))
				continue
			}
			out.MCPServers[it.Name] = mcpServer(it, ver.Dir, secrets)
			out.Allow = append(out.Allow, "mcp__"+it.Name)
		}
	}
	if len(toolLines) > 0 {
		out.TurnLines = append(append([]string{"Library tools (run them with Bash):"}, toolLines...), out.TurnLines...)
	}
	if len(always) > 0 {
		out.TurnLines = append([]string{AlwaysLoadLine(always)}, out.TurnLines...)
	}
	sort.Slice(out.Skills, func(i, j int) bool { return out.Skills[i].Name < out.Skills[j].Name })

	l.cleanOld(buildRoot, pid, final)
	if pluginItems == 0 {
		return out, nil
	}
	if hit {
		out.PluginDir = final // acelasi continut ca la build-ul anterior
		return out, nil
	}
	manifest, _ := json.Marshal(map[string]string{"name": PluginName, "version": "1",
		"description": "HobStack library for project " + pid})
	if err := os.MkdirAll(filepath.Join(tmp, ".claude-plugin"), 0o755); err != nil {
		return out, err
	}
	if err := os.WriteFile(filepath.Join(tmp, ".claude-plugin", "plugin.json"), manifest, 0o644); err != nil {
		return out, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return out, err
	}
	l.cleanOld(buildRoot, pid, final)
	out.PluginDir = final
	return out, nil
}

// PluginName: numele pluginului proiectului; skill-urile lui se cheama "<PluginName>:<skill>".
const PluginName = "hobstack-library"

// AlwaysLoadLine: cererea din tura pentru skill-urile incarcate mereu. Intr-o sesiune reluata skill-ul e deja
// in context, deci nu se incarca a doua oara (ar costa tokeni la fiecare tura).
func AlwaysLoadLine(skills []string) string {
	return "Always-on skills: before anything else, load each of these with the Skill tool, unless it is already loaded in this conversation, and follow it: " +
		strings.Join(skills, ", ") + "."
}

// RequestedLine: cererea din tura pentru skill-urile chemate de utilizator cu "/<nume>" la inceputul mesajului.
// skills sunt numele complete ("hobstack-library:x").
func RequestedLine(skills []string) string {
	return "The user asked for these skills in their message: " + strings.Join(skills, ", ") +
		". Load each with the Skill tool, unless it is already loaded in this conversation, and follow it for that message."
}

// inputsHash: hash peste tot ce influenteaza continutul pluginului (instalari, versiuni, secrete, sistem).
func (l *Lib) inputsHash(projectID int64, installs []store.LibraryInstall) (string, error) {
	key, err := l.hashKey()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "format=3 os=%s\n", runtime.GOOS)
	for _, in := range installs { // EffectiveInstalls vine sortat dupa item
		fmt.Fprintf(h, "install %d %d %v\n", in.ItemID, in.VersionID, in.Enabled)
		if !in.Enabled {
			continue
		}
		it, err := l.St.GetLibraryItem(in.ItemID)
		if err != nil {
			continue
		}
		ver, _, err := l.versionOf(it.ID, in.VersionID)
		if err != nil {
			return "", err
		}
		secrets, err := l.St.EffectiveSecrets(projectID, it.ID)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "item %s %s %q %q present=%v\n", it.Kind, it.Name, it.Entry, it.Secrets, dirExists(ver.Dir))
		keys := make([]string, 0, len(secrets))
		for k := range secrets {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		// numele hash-ului ajunge in calea folderului, vizibila agentilor: valorile intra doar printr-un HMAC cu cheie secreta
		mac := hmac.New(sha256.New, key)
		for _, k := range keys {
			fmt.Fprintf(mac, "secret %q=%q\n", k, secrets[k])
		}
		fmt.Fprintf(h, "secrets %v %x\n", keys, mac.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// hashKey: cheia HMAC (32 de octeti) din Root/.hashkey (0600); se creeaza la prima folosire.
func (l *Lib) hashKey() ([]byte, error) {
	l.keyMu.Lock()
	defer l.keyMu.Unlock()
	if l.key != nil {
		return l.key, nil
	}
	path := filepath.Join(l.Root, ".hashkey")
	if b, err := os.ReadFile(path); err == nil && len(b) == 32 {
		l.key = b
		return b, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(l.Root, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	l.key = b
	return b, nil
}

// RemoveProjectBuilds sterge build-urile proiectului (cu wrapper-ele de secrete); la stergerea proiectului.
func (l *Lib) RemoveProjectBuilds(projectID int64) {
	mu := l.projectMu(projectID)
	mu.Lock()
	defer mu.Unlock()
	buildRoot := filepath.Join(l.Root, "build")
	pid := strconv.FormatInt(projectID, 10)
	entries, _ := os.ReadDir(buildRoot)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), pid+"-") || strings.HasPrefix(e.Name(), pid+".tmp-") {
			os.RemoveAll(filepath.Join(buildRoot, e.Name()))
		}
	}
}

// NameTakenMsg descrie elementul care ocupa deja (kind, name): starea lui si proiectul sursa. Un element
// respins sau pastrat ramane invizibil in Library, dar isi tine numele.
func (l *Lib) NameTakenMsg(kind, name string) string {
	it, err := l.St.FindLibraryItem(kind, name)
	if err != nil {
		return fmt.Sprintf("the library already has a %s named %q", kind, name)
	}
	where := "the library"
	if it.SourceProjectID != 0 && it.Status != store.ItemPublished {
		if p, err := l.St.GetProject(it.SourceProjectID); err == nil {
			where = p.Name
		}
	}
	return fmt.Sprintf("a %s %s named %q already exists in %s", it.Status, kind, name, where)
}

// cleanOld sterge build-urile mai vechi ale proiectului (au wrapper-e cu secrete), dar doar cele
// nemodificate de peste 24h, ca sa nu atingem un folder pe care il foloseste inca un run.
func (l *Lib) cleanOld(buildRoot, pid, keep string) {
	entries, err := os.ReadDir(buildRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, pid+"-") && !strings.HasPrefix(name, pid+".tmp-") {
			continue
		}
		path := filepath.Join(buildRoot, name)
		if path == keep {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
			os.RemoveAll(path)
		}
	}
}

// versionOf cauta versiunea printre cele ale item-ului (instalarea nu e validata de store).
func (l *Lib) versionOf(itemID, versionID int64) (store.LibraryVersion, bool, error) {
	vs, err := l.St.ListLibraryVersions(itemID)
	if err != nil {
		return store.LibraryVersion{}, false, err
	}
	for _, v := range vs {
		if v.ID == versionID {
			return v, true, nil
		}
	}
	return store.LibraryVersion{}, false, nil
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// missingSecret intoarce primul secret declarat care nu are valoare ("" daca sunt toate).
func missingSecret(declared []string, have map[string]string) string {
	for _, s := range declared {
		if have[s] == "" {
			return s
		}
	}
	return ""
}

// buildTool copiaza tool-ul in bin/<name>/ si intoarce linia pentru agent si calea comenzii.
// ATENTIE: wrapper-ul cu secrete (0o700) poate fi citit de orice proces al aceluiasi utilizator, deci si de agenti;
// e acceptat in spec (secretele nu apar totusi in prompt, in TurnLines sau in baza de date a agentilor).
// Daca tool-ul nu poate rula, calea e "" si linia explica de ce.
func (l *Lib) buildTool(tmp, final string, hit bool, it store.LibraryItem, verDir string, secrets map[string]string) (line, path string, err error) {
	entry, err := checkRel(it.Entry)
	if err != nil {
		log.Printf("library: tool %s has a bad entry %q: %v", it.Name, it.Entry, err)
		return fmt.Sprintf("Library tool %s is off: it has no valid entry file.", it.Name), "", nil
	}
	if miss := missingSecret(it.Secrets, secrets); miss != "" {
		return fmt.Sprintf("Library tool %s is off: missing secret %s. Ask the user to add it in the project's Library settings.", it.Name, miss), "", nil
	}
	if len(it.Secrets) > 0 && runtime.GOOS == "windows" {
		return fmt.Sprintf("Library tool %s is off: secrets are not supported on Windows.", it.Name), "", nil
	}
	if fi, err := os.Stat(filepath.Join(verDir, entry)); err != nil || !fi.Mode().IsRegular() {
		return fmt.Sprintf("Library tool %s is off: its entry file %s is missing.", it.Name, entry), "", nil
	}
	dst := filepath.Join(tmp, "bin", it.Name)
	if !hit {
		if err := copyTree(verDir, dst); err != nil {
			return "", "", err
		}
		if err := os.Chmod(filepath.Join(dst, entry), 0o755); err != nil {
			return "", "", err
		}
	}
	cmdPath := filepath.Join(final, "bin", it.Name, entry)
	if len(it.Secrets) > 0 {
		var sb strings.Builder
		sb.WriteString("#!/bin/sh\n")
		for _, name := range it.Secrets {
			if !envName.MatchString(name) {
				return fmt.Sprintf("Library tool %s is off: bad secret name.", it.Name), "", nil
			}
			sb.WriteString("export " + name + "=" + shQuote(secrets[name]) + "\n")
		}
		sb.WriteString("exec \"$(dirname \"$0\")/\"" + shQuote(entry) + " \"$@\"\n")
		if !hit {
			run := filepath.Join(dst, "run")
			if err := os.WriteFile(run, []byte(sb.String()), 0o700); err != nil {
				return "", "", err
			}
			if err := os.Chmod(run, 0o700); err != nil {
				return "", "", err
			}
		}
		cmdPath = filepath.Join(final, "bin", it.Name, "run")
	}
	return fmt.Sprintf("- %s: %s — run: %s", it.Name, it.Description, cmdPath), cmdPath, nil
}

// shQuote pune valoarea intre '...', cu ' scapat ca '\”.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func mcpServer(it store.LibraryItem, verDir string, secrets map[string]string) map[string]any {
	if it.Transport == "remote" {
		srv := map[string]any{"type": "http", "url": it.URL}
		if tok := secrets["AUTH_TOKEN"]; tok != "" {
			srv["headers"] = map[string]string{"Authorization": "Bearer " + tok}
		}
		return srv
	}
	args := make([]string, len(it.Args))
	for i, a := range it.Args {
		args[i] = strings.ReplaceAll(a, "${DIR}", verDir)
	}
	env := map[string]string{}
	for _, name := range it.Secrets {
		env[name] = secrets[name]
	}
	return map[string]any{"command": it.Command, "args": args, "env": env}
}
