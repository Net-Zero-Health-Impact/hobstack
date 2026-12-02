import { api } from "./api.js";
import { el, toast } from "./ui.js";

// Sign-in (OAuth) for remote MCP servers from Library. Each project has its own connection (it can use
// another account), so every call names the project: the Connect button on the "needs you to sign in"
// card, in Instructions > MCP servers and on the Library item page (one row per project) all go through here.
// The server never sends a token to the page: only the sign-in address and the connection state.

const oauthPath = (projectId, itemId) => `/api/projects/${projectId}/library/${itemId}/oauth`;

// startSignIn: asks HobStack for the sign-in address of the project's connection and opens it. In the
// app window the shim sends window.open to the system browser; in a browser it is a new tab. The page
// learns the result later (SSE "mcp_auth" on project pages, window focus on the Library item page).
export async function startSignIn(projectId, itemId, name) {
  const { url } = await api(`${oauthPath(projectId, itemId)}/start`, { method: "POST" });
  const w = window.open(url, "_blank");
  if (w) {
    try { w.opener = null; } catch { /* another origin: nothing to clear */ }
  }
  // the request may take a while (discovery, registration): a browser can block the late window.open
  if (!w && !window.hobstackApp) {
    toast(`Your browser blocked the sign-in page for ${name}.`, "error",
      { label: "Open it", onClick: () => window.open(url, "_blank") });
    return;
  }
  toast(`Sign in to ${name} in your browser, then come back here.`, "ok");
}

// disconnect: signs the project out of the server (the other projects keep theirs).
// It returns the project's new state ({needed, connected, connectedAt, lastError}).
export function disconnect(projectId, itemId) {
  return api(oauthPath(projectId, itemId), { method: "DELETE" });
}

// signInButton: a button that runs startSignIn for the project and is disabled while the request runs
export function signInButton(label, cls, projectId, itemId, name) {
  const b = el("button", { type: "button", class: cls }, label);
  b.addEventListener("click", async () => {
    b.disabled = true;
    try { await startSignIn(projectId, itemId, name); }
    catch (err) { toast(err.message); }
    finally { b.disabled = false; }
  });
  return b;
}
