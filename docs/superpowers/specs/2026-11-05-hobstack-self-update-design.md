# HobStack: versions, GitHub releases and in-app update

Date: 2026-11-05
Status: requested by the user: "the update should be based on the version tag. we start from 1.0.0,
and when a new version appears, when you enter hobstack a modal with the version should show up", plus the build on GitHub so
it can be downloaded easily. Replaces the first variant (git pull + go build from the source folder).

## Versions

- Semver tags `vX.Y.Z`, the first one `v1.0.0`. `config.Version` is set at build time with
  `-ldflags "-X hobstack/internal/config.Version=1.0.0"`; a plain `go build` is "dev".
- `scripts/build.sh` (local): the version from `git describe --tags --always --dirty` (e.g. 1.0.0-3-g657c1cf).
- `hobstack version` prints the version (the update also uses it as a probe on the downloaded binary).
- The comparison (selfupdate.Newer): numeric X.Y.Z; a release with a suffix (rc) is not offered; at the same number,
  the release is newer only compared to a pre-release, not compared to a build made after the tag (the git describe suffix).

## Release on GitHub

- `.github/workflows/release.yml` on the push of a `v*` tag: vet, tests, `scripts/build-release.sh`, `gh release create`.
- Archives: `hobstack_<ver>_<os>_<arch>.tar.gz` (darwin arm64/amd64, linux amd64/arm64) and `.zip` on windows/amd64,
  with the binary, README and LICENSE at the root; `checksums.txt` (sha256). CGO_ENABLED=0, -trimpath, -s -w.
- The notes: the message of the annotated tag; otherwise the commits since the previous tag; for the first one "First release of HobStack."

## In-app update (internal/selfupdate)

- Check: 5 s after startup and every hour, `GET api.github.com/repos/vladutt/hobstack/releases/latest`
  (config.UpdateRepo; HOBSTACK_UPDATE_URL for tests). 404 = no release.
- It can be installed if the release has the platform's archive and checksums.txt, and the binary's folder is writable.
- Steps: checksums.txt, the archive (max 300 MB) verified with sha256, the binary extracted from the archive into `<exe>.new`, the probe
  `<exe>.new version` (20 s) must answer exactly the version, then `<exe>` -> `<exe>.prev` and `.new` -> `<exe>`.
  Any error before the replacement leaves everything unchanged.
- Then as before: team.Hold (no new runs start) until no run is running anymore, a VACUUM INTO copy in
  ~/.hobstack/backups (last 3; if it fails, it does not restart), restart through selfupdate.Reexec with --no-open.
  "Cancel restart" leaves the version installed for the next start ("Restart now" no longer downloads it).
- "dev" build: it does not offer on its own, but Settings > Version has "Install vX.Y.Z".

## UI (update.js)

- A modal on entry (once per page) when a new version exists: "HobStack vX.Y.Z is available", the current version,
  the date, the notes (Markdown), a link to the release; Update and restart / Later (until the next session, sessionStorage) /
  Skip this version (localStorage). During the update it shows the step and the agents being waited for.
- Top bar badge: "vX.Y.Z available", the step, "Waiting for N agents", "Update failed", "Restart to update".
- Settings > Version: the version, the latest release, Check now, Release notes.
- After the restart the page reloads on its own and shows "HobStack updated to vX.Y.Z".

## Out of scope

Binary signing (macOS notarization), rollback from the UI to `.prev`, beta channels.
