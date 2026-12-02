import { api } from "./api.js";
import { el, toast } from "./ui.js";

// Sign-in (OAuth) for remote MCP servers from Library. A sign-in belongs either to one project or to one
// Claude account (then every project on that account without a sign-in of its own uses it). The routes go
// through a project: scope "account" means that project's account. The Connect button on the "needs you to
// sign in" card, in Instructions > MCP servers and on the Library item page all go through here.
// The server never sends a token to the page: only the sign-in address and the connection state.

const oauthPath = (projectId, itemId) => `/api/projects/${projectId}/library/${itemId}/oauth`;

// startSignIn: asks HobStack for the sign-in address of the connection (scope "account" or "project") and
// opens it. In the app window the shim sends window.open to the system browser; in a browser it is a new tab.
// The page learns the result later (SSE "mcp_auth" on project pages, window focus on the Library item page).
export async function startSignIn(projectId, itemId, name, scope) {
  const { url } = await api(`${oauthPath(projectId, itemId)}/start`, { method: "POST", body: { scope } });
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
  // "Copy link": to finish the sign-in in another browser or profile (e.g. the one logged in to the right
  // account). The link works once, for 10 minutes, and only on this computer (it comes back to 127.0.0.1).
  toast(`Sign in to ${name} in your browser, then come back here.`, "ok",
    { label: "Copy link", onClick: () => copySignInLink(url) });
}

// copySignInLink puts the sign-in address in the clipboard; if that is refused, it shows it to copy by hand.
async function copySignInLink(url) {
  try {
    await navigator.clipboard.writeText(url);
    toast("Sign-in link copied. Open it in any browser on this computer within 10 minutes.", "ok");
  } catch {
    toast(url, "ok");
  }
}

// disconnect: signs out one connection: the project's own (scope "project") or its account's ("account").
// It returns the project's new state ({needed, connected, via, accountName, connectedAt, lastError}).
export function disconnect(projectId, itemId, scope) {
  return api(`${oauthPath(projectId, itemId)}?scope=${encodeURIComponent(scope)}`, { method: "DELETE" });
}

// runButton: a button that starts the sign-in with a fixed scope and is disabled while the request runs
function runButton(label, cls, projectId, itemId, name, scope) {
  const b = el("button", { type: "button", class: cls }, label);
  b.addEventListener("click", async () => {
    b.disabled = true;
    try { await startSignIn(projectId, itemId, name, scope); }
    catch (err) { toast(err.message); }
    finally { b.disabled = false; }
  });
  return b;
}

// signInButton: Connect for a project. With opts.scope it signs that connection in directly; without it,
// it asks where: "For all projects on <account>" (first, the default) or "Only this project".
export function signInButton(label, cls, projectId, itemId, name, { scope, accountName } = {}) {
  if (scope) return runButton(label, cls, projectId, itemId, name, scope);
  const account = accountName || "this Claude account";
  const menu = el("details", { class: "menu signin-menu" });
  const choice = (scope, title, hint, primary) => {
    const b = el("button", { type: "button", class: `signin-choice${primary ? " primary" : ""}` },
      el("span", { class: "signin-choice-title" }, title), el("span", { class: "signin-choice-hint" }, hint));
    b.addEventListener("click", async () => {
      menu.open = false;
      summary.classList.add("busy");
      try { await startSignIn(projectId, itemId, name, scope); }
      catch (err) { toast(err.message); }
      finally { summary.classList.remove("busy"); }
    });
    return b;
  };
  const summary = el("summary", { class: cls }, label);
  menu.append(summary, el("div", { class: "menu-panel signin-panel" },
    el("div", { class: "menu-label" }, `Connect ${name} for`),
    choice("account", `All projects on ${account}`, "Projects with a sign-in of their own keep it.", true),
    choice("project", "Only this project", "Other projects are not affected.", false)));
  // the panel opens toward the side with room: under the button's right edge, or its left edge when there
  // is no room on the left (a narrow column such as Needs you)
  menu.addEventListener("toggle", () => {
    if (!menu.open) return;
    const panel = menu.querySelector(".signin-panel");
    const r = summary.getBoundingClientRect();
    const fromLeft = r.right - panel.offsetWidth < 8;
    panel.style.left = fromLeft ? "0" : "";
    panel.style.right = fromLeft ? "auto" : "";
  });
  // a click outside closes it; the listener goes away with the button
  const outside = (e) => {
    if (!menu.isConnected) { document.removeEventListener("pointerdown", outside); return; }
    if (!menu.contains(e.target)) menu.open = false;
  };
  document.addEventListener("pointerdown", outside);
  return menu;
}
