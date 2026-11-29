package skillsrc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"time"

	"hobstack/internal/store"
)

// CheckSource returns the current reference of an item's source: for github the latest commit touching
// the skill's folder (repo root: the HEAD commit), for local sources the current folder's fingerprint
// (for plugins the folder of the currently installed version, see ResolveLocal; home = the user's folder).
// Used by POST /api/library/items/{id}/source/check and by the daily check.
//
// GitHub: if at install GitHub rate-limited the commits?path=&sha= request, the saved ref is the repo's HEAD
// from then, not the commit on the path. When the latest commit on the path differs from the ref, we ask once more which is the
// latest commit on the path up to the ref: if it is the same, the content did not change and we return the ref (no
// false update). The ref is not rewritten (no extra state); the extra request appears only when ref != the latest commit.
//
// Errors: ErrRateLimited = "nothing new, try later" (no error in the UI); ErrNotFound = the source no longer
// exists (local: "Source no longer on this machine."); ErrUnavailable = GitHub does not respond.
func CheckSource(ctx context.Context, r *Remote, home string, src store.LibrarySource) (string, error) {
	switch src.Kind {
	case store.SourceGitHub:
		if src.Path == "" {
			return r.HeadCommit(ctx, src.Repo)
		}
		latest, err := r.PathCommit(ctx, src.Repo, src.Path)
		if err != nil || latest == src.Ref || !shaRe.MatchString(src.Ref) {
			return latest, err
		}
		at, err := r.PathCommitAt(ctx, src.Repo, src.Path, src.Ref)
		switch {
		case errors.Is(err, ErrNotFound):
			return latest, nil // the ref is no longer in history: what is there now is new
		case err != nil:
			return "", err
		case at == latest:
			return src.Ref, nil
		}
		return latest, nil
	case store.SourceClaudeCode, store.SourceClaudeAI, store.SourcePlugin:
		dir, _, err := ResolveLocal(home, src)
		if err != nil {
			return "", err
		}
		fp, err := Fingerprint(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return "", errorf(ErrNotFound, "Source no longer on this machine.")
		}
		return fp, err
	}
	return "", fmt.Errorf("unknown source kind %q", src.Kind)
}

// sourceRecheck: how long a checked source is not checked again (the daily check).
const sourceRecheck = 24 * time.Hour

// CheckSources checks (home: as in CheckSource) the sources of the Library items not checked for over 24 h and
// saves the current reference (latest). Same rules as POST .../source/check:
//   - ErrRateLimited: nothing new; the loop stops without marking the rest (next attempt, in an hour);
//   - ErrNotFound: the source disappeared; it is marked checked with latest unchanged (not retried today);
//   - other errors (GitHub does not respond): logged, the source stays unmarked and we continue with the next one.
func CheckSources(ctx context.Context, st *store.Store, r *Remote, home string, now time.Time) error {
	list, err := st.ListLibrarySources()
	if err != nil {
		return err
	}
	for _, src := range list {
		if err := ctx.Err(); err != nil {
			return err
		}
		if src.CheckedAt != nil && now.Sub(*src.CheckedAt) < sourceRecheck {
			continue
		}
		latest, err := CheckSource(ctx, r, home, src)
		switch {
		case err == nil:
			if err := st.MarkSourceChecked(src.ItemID, latest, now); err != nil {
				return err
			}
		case errors.Is(err, ErrRateLimited):
			return nil
		case errors.Is(err, ErrNotFound):
			if err := st.MarkSourceChecked(src.ItemID, src.Latest, now); err != nil {
				return err
			}
		default:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Printf("skill sources: item %d: %v", src.ItemID, err)
		}
	}
	return nil
}
