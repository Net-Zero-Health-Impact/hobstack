import { projectsChanged } from "./project-cache.js";

// api makes a JSON request to the server and throws an error with the server's
// message if the response is not ok.
// The server requires Content-Type: application/json on any request that is not GET
// (even without a body), as protection against cross-site requests.
// signal (optional, AbortController) cancels the request: fetch then throws an AbortError.
// The thrown error also has status (the HTTP code) and data (the JSON body), for whoever needs them.
export async function api(path, { method = "GET", body, signal } = {}) {
  const res = await fetch(path, {
    method,
    headers: method === "GET" ? {} : { "Content-Type": "application/json" },
    body: body ? JSON.stringify(body) : undefined,
    signal,
  });
  // a change to projects (created, deleted, renamed, wizard...): the switcher asks for its list again
  if (res.ok && method !== "GET" && /^\/api\/(projects|setup)(\/|$|\?)/.test(path)) projectsChanged();
  if (res.status === 204) return null;
  // 202 may come with a body (e.g. the session at /chat) or without (e.g. /stop): without a body -> null
  const data = await res.json().catch(() => (res.status === 202 ? null : {}));
  if (!res.ok) {
    const err = new Error(data.error || res.statusText);
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return data;
}

// upload sends a FormData (files). We do not set Content-Type: the browser sets
// the boundary itself. The X-HobStack header is required by the server on multipart,
// so a foreign page cannot send uploads without a preflight.
export async function upload(path, formData) {
  const res = await fetch(path, {
    method: "POST",
    headers: { "X-HobStack": "1" },
    body: formData,
  });
  if (res.status === 204 || res.status === 202) return null;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}
