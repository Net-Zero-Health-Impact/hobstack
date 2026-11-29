import { api } from "./api.js";

// The list of projects kept in memory (for the Cmd/Ctrl+K switcher): shown immediately and requested again only if
// something changed in the projects (any non-GET request on /api/projects... or /api/setup..., see api.js) or if it is
// over a minute old (the "need you" count and the team change even without us). The Projects page updates it when it loads.

const MAX_AGE = 60_000;

let list = null;
let at = 0;
let changed = false;
let inflight = null;

// cachedProjects: the list from memory (null = never loaded yet)
export function cachedProjects() { return list; }

// rememberProjects: a fresh list, brought by someone else (the Projects page)
export function rememberProjects(projects) {
  list = projects || [];
  at = Date.now();
  changed = false;
}

// projectsChanged: a project was created / deleted / changed; the next open fetches the list again
export function projectsChanged() { changed = true; }

export function projectsStale() { return !list || changed || Date.now() - at > MAX_AGE; }

// loadProjects: fetches the list from the server (a single request at a time)
export function loadProjects() {
  if (!inflight) {
    changed = false; // a change during the request marks it again
    inflight = api("/api/projects")
      .then((res) => { list = res || []; at = Date.now(); return list; })
      .finally(() => { inflight = null; });
  }
  return inflight;
}
