# HobStack: Add skill from Claude and from skills.sh / Anthropic

Date: 2026-10-10
Status: implemented (2026-10-10).

## Goal

Today a skill gets into Library only proposed by an agent (`propose_library_item`) or written by hand. The user wants, as with
MCP: "at Add skill let us read the skills that already exist in Claude + have a provider like with MCP; maybe even Claude".

Decisions made with the user:
- Online provider: **skills.sh** (search across the whole ecosystem) with the **Anthropic** skills (`anthropics/skills`) marked
  "Official" and put first.
- Local sources ("From your Claude"): `~/.claude/skills` (Claude Code), `~/.claude/skills/synced` (claude.ai) and the skills
  from the installed Claude Code plugins. Not: `.claude/skills` from the projects' folders.
- The limit for **all** skills becomes 200 files / 10 MB (today 20 / 1 MB for any item).
- A fixed version at install + "Update available" when the source changed; Update = a new version after you see the differences.

Out of scope: whole plugins (only the skills in them), the skills in the projects' folders, publishing on
skills.sh, other registries, automatic update without confirmation.

## 1. What we know about the sources (verified on 2026-10-10)

- skills.sh: `GET https://skills.sh/api/search?q=<text>` (minimum 2 characters, otherwise 400) ->
  `{skills: [{id: "anthropics/skills/pdf", source: "anthropics/skills", skillId: "pdf", name: "pdf", installs: 208236}],
  count}` (max 100, ~1 s). No description.
- GitHub (without an account, 60 API requests / hour / IP):
  - `GET https://api.github.com/repos/<owner>/<repo>/commits?path=<path>&per_page=1` -> the last commit touching the path;
  - `GET https://api.github.com/repos/<owner>/<repo>/commits/HEAD` -> the current commit of the default branch;
  - `GET https://api.github.com/repos/anthropics/skills/contents/skills` -> the 19 official skills;
  - the archive: `https://codeload.github.com/<owner>/<repo>/tar.gz/<sha>` (does not use the API limit; anthropics/skills ~4 MB);
  - raw files: `https://raw.githubusercontent.com/<owner>/<repo>/<sha>/<path>`.
- Local:
  - `~/.claude/skills/<name>/SKILL.md` (+ other files); the `synced` folder is special (below);
  - `~/.claude/skills/synced/<account>/<name>/` + `manifest.json` (`skills: [{skillId, name, description, source,
    creatorType, updatedAt}]`);
  - plugins: `~/.claude/plugins/installed_plugins.json` -> `plugins["<name>@<marketplace>"][]{installPath, version,
    gitCommitSha}`; the skills are in `<installPath>/skills/<name>/SKILL.md`.
- Sizes: docx 61 files / 1.2 MB, pptx 57 / 1.25 MB, xlsx 53 / 1.2 MB; the rest under 20 files and 300 KB.

## 2. The screen

Library -> Skills -> "+ Add skill" (page `#/library/skill/add[?project=<id>]`; today's form stays through a link
"Add manually"):

- **Search skills.sh**: a search field (300 ms debounce, minimum 2 characters). Results: name, source (`owner/repo`, link
  to GitHub), the number of installs ("208k installs"), the label **Official** for `anthropics/skills`, Install.
  The Official results first, then the skills.sh order.
- **Official (Anthropic)**: without text in the search, the list of those in `anthropics/skills` (name + description from SKILL.md).
- **From your Claude**: a section like with MCP, with the source of each: "Claude Code", "claude.ai", "Plugin: <name>" + description
  (frontmatter `description` from SKILL.md; for claude.ai from the manifest).
- "In library" instead of Install when a skill with the same name or from the same source already exists (see §5).
- Error at skills.sh / GitHub: message + Retry; "From your Claude" stays usable.

## 3. Install

Two steps:

1. **Preparation** (click on Install): the server brings the skill into a working folder (`library/.staging-*`):
   - GitHub (from skills.sh or Official): the current commit (`commits/HEAD`), the archive `tar.gz/<sha>` read as a stream,
     keeping only the skill's folder (see below); the folder's path in the repo is remembered.
   - local: the copy of the folder.
   The response: suggested name, description (frontmatter), the list of files with size, which ones are scripts (the extensions `.py
   .sh .js .mjs .ts .rb .pl .ps1 .bat .cmd` or the executable bit), the source, the commit. The working folder is deleted after
   30 min or when the window closes.
2. **The window**: name in Library (suggested from `name` in the frontmatter / the folder name, form `[a-z0-9-]`, editable),
   the description, the list of files (scripts with the label "script"; click = preview with colored code, as in Library),
   the source ("anthropics/skills @ 1ed29a0", "claude.ai", "Plugin: superpowers 6.4.1"), the checkbox "Enable in <project>" when the page
   received `?project=`, button **Install**. For skills with scripts the button asks for confirmation: "This skill has N
   scripts that agents can run. Install it?".
3. Install creates the item `kind = skill`, `status = published`, `made_by = You`, with version 1 from the prepared folder
   (the same path as a user-made item: `WriteStaged` / `AdoptStaged` or the equivalent for a folder),
   saves the source (§5) and, if checked, installs and enables it in the project (as with MCP install).

**Finding the folder in the GitHub archive**: all the folders that contain `SKILL.md`; the choice, in order: `skills/<skillId>`,
then a folder named `<skillId>`, then one whose frontmatter has `name: <skillId>`. None -> "Couldn't find the
skill <skillId> in <owner/repo>." Several at the same preference level -> the one with the shortest path.

**Rules for files** (GitHub and local): only regular files (no symlinks, no special files), the paths go
through `checkRel` (they do not leave the folder, no `..`), no hidden `.git` folders; max 200 files / 10 MB in total; the archive is
read with a 50 MB compressed limit and stops when exceeded. Local: read through `os.OpenRoot` on the skill's folder.

## 4. Limits

`maxFiles = 200`, `maxBytes = 10 MB` for `kind = skill` (proposed by agents, written by hand or imported). Tools
and MCP stay at 20 / 1 MB. A file's preview stays at `MaxViewBytes` (512 KB).

## 5. The source and Update

New table (the next migration from main):
```
library_sources
  item_id   INTEGER PRIMARY KEY REFERENCES library_items(id) ON DELETE CASCADE
  kind      TEXT NOT NULL      -- 'github' | 'claude-code' | 'claude-ai' | 'plugin'
  repo      TEXT NOT NULL DEFAULT ''   -- owner/repo (github)
  path      TEXT NOT NULL DEFAULT ''   -- the folder's path in the repo / on disk
  ref       TEXT NOT NULL DEFAULT ''   -- the installed commit (github) or the content fingerprint (local)
  label     TEXT NOT NULL DEFAULT ''   -- "anthropics/skills", "Plugin: superpowers"
  latest    TEXT NOT NULL DEFAULT ''   -- the last reference seen at the source
  checked_at TEXT                       -- the last check
```
The local fingerprint: sha256 over (relative path + content) of the files, in order.

**Check**: once a day (the existing ticker from `team.Run` or a goroutine like for the MCP catalog) and when opening
the item's page if `checked_at` is older than 1 h:
- github: `commits?path=<path>&per_page=1` -> sha; different from `ref` -> `latest = sha`. A 403/429 (limit) response ->
  the check is postponed, with no error in the UI.
- local: the folder's current fingerprint (folder gone -> no update, note "Source no longer on this machine").
"Update available" on the item's page (and a dot on the card) when `latest != '' && latest != ref`.

**Update**: preparation as at install (from `latest`), then the window with the differences per file (added / deleted /
modified, text diff with `diffBlock`), confirmation -> a new version of the item (today's path for a new version),
`ref = latest`. The projects move to the new version as with any new version from Library.

"In library": there is a skill with the same name, or a source with the same (kind, repo, path) / (kind, path).

## 6. Server

- `GET /api/library/skills/search?q=` -> `{skills: [{id, name, source, repo, skillId, installs, official, inLibrary}]}`;
  empty q -> the Official list (1 h cache; the descriptions from SKILL.md through raw.githubusercontent.com). skills.sh / GitHub
  unavailable -> 502 `{error: "Skills search is not reachable right now. Try again in a minute."}`. 10 min cache on q.
- `GET /api/library/skills/local` -> `{skills: [{source: "Claude Code"|"claude.ai"|"Plugin: <name>", name, description,
  path, inLibrary}]}`.
- `POST /api/library/skills/prepare` `{kind: "github", repo, skillId}` | `{kind: "local", path}` -> `{token, name,
  description, files: [{path, size, script}], source}`; the local `path` must be one of those returned by `/local`
  (otherwise 400).
- `GET /api/library/skills/prepare/{token}/file?path=` -> the content of a prepared file (for preview).
- `POST /api/library/skills/install` `{token, name, projectId?}` -> 201 item | 400 | 409 name taken | 410 the preparation
  expired.
- `POST /api/library/items/{id}/source/check` -> the source's state; `POST /api/library/items/{id}/source/prepare` -> like
  prepare, plus `diff`; `POST /api/library/items/{id}/source/update {token}` -> the new version.
- The requests to skills.sh and GitHub are made by the server (GET, no credentials, 30 s timeout, `User-Agent: HobStack`),
  the browser stays on localhost. The base URLs are configurable for tests (`HOBSTACK_SKILLS_URL`,
  `HOBSTACK_GITHUB_API_URL`, `HOBSTACK_GITHUB_CODELOAD_URL`, `HOBSTACK_GITHUB_RAW_URL`, http/https only).

## 7. Safety

- A skill can contain scripts that agents run: the files and scripts are visible before install,
  the scripts ask for confirmation; the version is pinned to a commit.
- The data from skills.sh / GitHub is external: displayed through `el()`, the names go through the Library validation.
- The repo and skillId from the request: `owner/repo` with `[A-Za-z0-9._-]`, skillId with `[A-Za-z0-9._-]`, no `..`.
- From the local folders only the skill's folder is read (OpenRoot), nothing from outside; the paths received from the browser are
  accepted only if they are in the list returned by `/local`.

## 8. Tests

Without internet: skills.sh and GitHub replaced by `httptest.Server` (tar.gz archives built in the test).
- search: Official results first, `inLibrary`, 502 on error, a 1 character q -> empty list without a request, cache.
- local: the three sources from temporary files (test HOME), claude.ai manifest, plugin from `installed_plugins.json`,
  folder without SKILL.md ignored, symlink ignored.
- finding the folder in the archive (the three rules, none, several), archive with `../`, symlink, 201 files, 11 MB,
  archive over 50 MB.
- install: item published with version 1 and the source; 409; 410 after expiry; enable in the project; scripts marked.
- limits: a skill with 150 files accepted, a tool with 21 rejected.
- update: new commit -> Update available; local changed -> Update available; 403 from GitHub -> no error; update ->
  new version, `ref` changed, correct diff.
- UI: screenshots (empty instance, fake claude, test sources) at 1440 and 390: search, Official, From your Claude,
  the install window with scripts, Update available + diff.

## Stages

1. The 200 / 10 MB limit for skills + the `library_sources` table (migration) + store.
2. Package `internal/skillsrc`: skills.sh, GitHub (commit, archive, finding the folder), local sources, fingerprint.
3. Web: search, local, prepare / file / install, source and update.
4. UI: the Add skill page, the install window, Update available + diff.
5. The daily check of the sources + CLAUDE.md.
