import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { run, chips, cmdBox, publishItem, keepItem, ago } from "./library.js";
import { signInButton, disconnect } from "./mcp-signin.js";

// The Library cards outside the Library pages: the proposals in "Needs you", the
// "Share to ... library?" card in the chat and the project's Instructions > Library section.
// The text comes from agents: only through el() / textContent.

const KIND = { tool: "Tool", skill: "Skill", mcp: "MCP" };
const statsCache = new Map(); // proposal id -> { files, lines }, so we do not reread the files on every redraw
const kindLabel = (it) => KIND[it.kind] || it.kind;

// publish: confirmation with the command (local server), errors and "Publish without test" are in publishItem
const publish = publishItem;

// needsProposalBox: a proposal's card in the "Needs you" strip
export function libraryProposalBox(it, { onDone }) {
  const pub = el("button", { type: "button", class: "btn small primary" }, "Publish");
  pub.addEventListener("click", () => publish(it, pub, onDone));
  return el("div", { class: "question library-prop" },
    el("div", { class: "question-head" }, el("strong", {}, `Library · ${kindLabel(it).toUpperCase()}`),
      it.madeBy ? el("span", {}, `by ${it.madeBy}`) : null),
    el("p", { class: "question-text" }, el("code", { class: "lib-name" }, it.name)),
    it.description ? el("p", { class: "question-text hint" }, it.description) : null,
    cmdBox(it),
    el("div", { class: "actions" },
      el("a", { class: "btn small", href: `#/library/item/${it.id}?tab=code` }, "Review"),
      el("span", { class: "grow" }), pub));
}

// librarySharePrompt: the "Share to Tool library?" card in the chat (mockup 13)
export function librarySharePrompt(it, { onDone }) {
  const stats = el("span", { class: "share-stats" });
  // the proposal's files have no line count in the API: we count them from the content (max 20 files);
  // if any cannot be read, we show only the number of files (we do not underestimate silently)
  const showStats = (st) => {
    stats.textContent = `${st.files} ${st.files === 1 ? "file" : "files"}` + (st.lines != null ? ` \u00b7 ${st.lines} lines` : "");
  };
  if (statsCache.has(it.id)) showStats(statsCache.get(it.id));
  else api(`/api/library/${it.id}`).then(async (d) => {
    const files = d.files || [];
    const st = { files: files.length, lines: null };
    showStats(st);
    if (files.length > 20) return;
    const texts = await Promise.all(files.map(async (f) => {
      const res = await fetch(`/api/library/${it.id}/files/${f.name.split("/").map(encodeURIComponent).join("/")}`);
      return res.ok ? res.text() : null;
    }));
    if (texts.some((t) => t === null)) return;
    st.lines = texts.reduce((n, t) => n + (t ? t.replace(/\n$/, "").split("\n").length : 0), 0);
    statsCache.set(it.id, st);
    showStats(st);
  }).catch(() => {});
  const pub = el("button", { type: "button", class: "btn primary" }, "Publish");
  pub.addEventListener("click", () => publish(it, pub, onDone));
  const keep = el("button", { type: "button", class: "btn ghost keep" }, "Keep in this project");
  keep.addEventListener("click", () => keepItem(it, keep, onDone));
  const hasSecrets = (it.secrets || []).length > 0;
  return el("div", { class: "share-card" },
    el("div", { class: "share-title" }, el("span", { class: "dot-amber" }), `Share to ${kindLabel(it)} library?`),
    el("div", { class: "share-main" },
      el("code", { class: "lib-name" }, it.name),
      el("span", { class: "label-tag" }, it.kind === "tool" ? "script" : it.kind),
      el("span", { class: "grow" }), stats),
    cmdBox(it),
    (it.needs || []).length || hasSecrets ? el("div", { class: "chips" }, chips(it)) : null,
    hasSecrets ? el("p", { class: "share-note" }, "Secrets stay in each project. Each project provides its own value when it installs it.") : null,
    el("div", { class: "share-actions" }, pub,
      el("a", { class: "btn ghost", href: `#/library/item/${it.id}?tab=code` }, "Review code"),
      el("span", { class: "grow" }), keep));
}

// The Skills / MCP servers / Tools tabs in Instructions: the title, the Add button and the text when the list is empty
const INSTALL_TABS = {
  skill: { title: "Skills", hint: " \u00b7 skills the agents can use in this project", add: ["Add skill", "skill"],
    empty: "No skills yet. Add one, or publish one from the Library." },
  mcp: { title: "MCP servers", hint: " \u00b7 servers the agents can call in this project", add: ["Add MCP server", "mcp"],
    empty: "No MCP servers yet. Add one from the registry or from your Claude." },
  tool: { title: "Tools", hint: " \u00b7 scripts the agents run in this project", add: null,
    empty: "No tools yet. Agents propose tools; published ones show up here." },
};

// signKey: what the row's sign-in part shows (r.oauth is the project's effective state, its own sign-in or its
// Claude account's); the focus check redraws a row only when it changed
const signKey = (r) => r.oauth
  ? JSON.stringify([r.installed, r.oauth.needed, r.oauth.connected, r.oauth.via, r.oauth.connectedAt, r.oauth.lastError]) : "";

// libraryInstalls: a tab in Instructions (Skills, MCP servers or Tools), only the items of type kind.
// It saves immediately on every change; the values of the secrets are never shown (the API does not
// return them, only "set"). onRows(rows) receives the whole list after each read (the numbers on the tabs).
export function libraryInstalls(projectId, kind, onRows) {
  const meta = INSTALL_TABS[kind];
  const list = el("div", { class: "lib-installs" });
  const nodes = new Map(); // item id -> the row's node
  const queues = new Map(); // item id -> queue of PUTs (only one PUT per row at a time)
  const shown = new Map(); // item id -> signKey of the row as drawn ("" = no sign-in part)
  let windows = false; // tools with secrets do not work on Windows (sh wrapper)

  // put: saves a row and redraws ONLY that row; the other rows (with half-written secrets) stay untouched
  // sub = "" (install, secrets) or "/always" (Always load in the project)
  function put(r, body, okMsg, sub = "") {
    const id = r.item.id;
    const next = (queues.get(id) || Promise.resolve()).then(async () => {
      try {
        await api(`/api/projects/${projectId}/library/${id}${sub}`, { method: "PUT", body });
        if (okMsg) toast(okMsg, "ok");
      } catch (err) { toast(err.message); }
      await redraw(id);
    });
    queues.set(id, next);
    return next;
  }

  // redraw: re-reads the list and redraws ONLY the row of item id
  async function redraw(id) {
    try {
      const all = await api(`/api/projects/${projectId}/library`);
      onRows?.(all);
      const fresh = all.find((x) => x.item.id === id);
      const old = nodes.get(id);
      if (fresh && old) { const n = row(fresh); nodes.set(id, n); old.replaceWith(n); }
    } catch (err) { toast(err.message); }
  }

  // signIn: the sign-in part of a turned-on remote MCP server: where this project's connection comes from
  // (its own sign-in or its Claude account's) with Reconnect / Disconnect, or Connect when it has none.
  // The same connections as on the Library item page, seen from this project.
  function signIn(r) {
    const it = r.item;
    const o = r.oauth;
    if (!r.installed || !o) return null;
    // a server that never asked for a sign-in and has a key instead (AUTH_TOKEN): nothing to show
    if (!o.needed && !o.connected && (it.secrets || []).includes("AUTH_TOKEN")) return null;
    const account = o.accountName || "this Claude account";
    const since = o.connectedAt ? ` \u00b7 since ${ago(o.connectedAt)}` : "";
    const title = o.connectedAt ? new Date(o.connectedAt).toLocaleString("en-GB") : "";
    const off = (scope, what) => {
      const b = el("button", { type: "button", class: "btn small ghost danger" }, "Disconnect");
      b.addEventListener("click", async () => {
        if (!confirm(`Disconnect ${it.name} ${what}? Agents that use this sign-in lose the server's tools until you connect it again.`)) return;
        b.disabled = true;
        try {
          await disconnect(projectId, it.id, scope);
          toast(`${it.name} disconnected ${what}`, "ok");
        } catch (err) { toast(err.message); b.disabled = false; return; }
        redraw(it.id);
      });
      return b;
    };
    if (o.connected && o.via === "project") {
      return [el("span", { class: "lib-signin-state", title }, el("span", { class: "dot-teal" }), `Connected \u00b7 own sign-in${since}`),
        signInButton("Reconnect", "btn small", projectId, it.id, it.name, { scope: "project" }),
        off("project", "in this project")];
    }
    if (o.connected) {
      return [el("span", { class: "lib-signin-state", title }, el("span", { class: "dot-teal" }), `Connected via ${account}${since}`),
        signInButton("Reconnect", "btn small", projectId, it.id, it.name, { scope: "account" }),
        signInButton("Use own sign-in", "btn small ghost", projectId, it.id, it.name, { scope: "project" }),
        off("account", `for all projects on ${account}`)];
    }
    const err = o.lastError ? el("span", { class: "hint lib-signin-error", title: o.lastError }, o.lastError) : null;
    if (o.needed) {
      // agents run without this server until Connect
      return [el("span", { class: "label-tag warn", title: "Agents in this project run without this server until you connect it" }, "Sign in needed"),
        signInButton("Connect", "btn small primary", projectId, it.id, it.name, { accountName: o.accountName }), err];
    }
    // the server did not ask for a sign-in when it was added: only offer to try, in case its agents report one is needed
    return [el("span", { class: "lib-signin-state" }, el("span", { class: "dot-muted" }), "No sign-in"),
      signInButton("Try sign-in", "btn small", projectId, it.id, it.name, { accountName: o.accountName }), err];
  }

  function row(r) {
    const it = r.item;
    shown.set(it.id, signKey(r));
    const on = el("input", { type: "checkbox", checked: r.installed });
    on.addEventListener("change", () => put(r, { installed: on.checked }));
    const head = el("label", { class: "check toggle-row" }, on,
      el("span", { class: "grow" },
        el("strong", { class: "lib-name" }, it.name),
        it.isDefault ? [" ", el("span", { class: "label-tag default", title: "On in every project unless turned off here" }, "Default")] : null,
        el("span", { class: "hint" }, it.description || "")));
    const meta = el("div", { class: "lib-install-meta" },
      signIn(r),
      r.installed && r.version ? el("span", { class: "hint" }, r.fromDefault ? `Latest ${r.version}` : `Pinned ${r.version}`) : null,
      r.installed && it.kind === "skill" ? alwaysToggle(r) : null,
      r.installed && r.updateAvailable ? el("button", { type: "button", class: "btn small",
        onclick: () => put(r, { installed: true, upgrade: true }) }, `Update to ${it.version?.version || "latest"}`) : null);
    const secrets = r.installed ? (r.secrets || []).map((s) => {
      const input = el("input", { type: "password", autocomplete: "new-password",
        placeholder: s.set ? "set \u00b7 type to replace" : s.global ? "type to override" : "not set",
        "aria-label": s.name });
      const save = () => { if (input.value) put(r, { installed: true, secrets: { [s.name]: input.value } }, `${s.name} saved`); };
      input.addEventListener("change", save);
      // Enter must not submit the project form: it only saves the secret
      input.addEventListener("keydown", (e) => {
        if (e.key !== "Enter") return;
        e.preventDefault();
        save();
      });
      return el("div", { class: "lib-secret" },
        el("span", { class: "lib-secret-name" }, s.name),
        el("span", { class: "lib-secret-state" + (s.set || s.global ? " set" : "") }, s.set ? "set" : s.global ? "global" : "missing"),
        input,
        s.set ? el("a", { href: "#", class: "hint", onclick: (e) => {
          e.preventDefault();
          if (confirm(`Remove the saved value for ${s.name}?`)) put(r, { installed: true, clear: [s.name] });
        } }, "Clear") : null);
    }) : [];
    const winNote = windows && it.kind === "tool" && (it.secrets || []).length
      ? el("p", { class: "hint" }, "Tools with secrets are off on Windows.") : null;
    return el("div", { class: "lib-install" }, head, meta, winNote, ...secrets);
  }

  // alwaysToggle: "Always load" on a turned-on skill; without its own choice the project follows the skill's global flag
  function alwaysToggle(r) {
    const box = el("input", { type: "checkbox", checked: !!r.alwaysLoad });
    box.addEventListener("change", () => put(r, { on: box.checked },
      box.checked ? `${r.item.name} loads on every run` : `${r.item.name} loads only when it fits`, "/always"));
    return el("span", { class: "lib-always" },
      el("label", { class: "check", title: "Agents load this skill at the start of every run, not only when its description fits" },
        box, el("span", {}, "Always load")),
      !r.alwaysOwn && r.item.alwaysLoad ? el("span", { class: "label-tag", title: "Set on the skill for every project" }, "global") : null,
      r.alwaysOwn ? el("a", { href: "#", class: "hint", title: "Follow the skill's global setting",
        onclick: (e) => { e.preventDefault(); put(r, { on: null }, null, "/always"); } }, "Reset") : null);
  }

  // the sign-in happens in the browser and this page has no SSE stream: when the window gets the focus
  // back, the rows whose sign-in state changed are redrawn (the others keep their half-typed secrets)
  const onFocus = async () => {
    if (!list.isConnected) { window.removeEventListener("focus", onFocus); return; }
    if (![...nodes.keys()].some((id) => shown.get(id))) return; // no remote MCP server on the list
    let all;
    try { all = await api(`/api/projects/${projectId}/library`); } catch { return; }
    for (const fresh of all) {
      const old = nodes.get(fresh.item.id);
      if (!old || shown.get(fresh.item.id) === signKey(fresh)) continue;
      const n = row(fresh);
      nodes.set(fresh.item.id, n);
      old.replaceWith(n);
    }
  };
  window.addEventListener("focus", onFocus);

  async function load() {
    let rows;
    try { rows = await api(`/api/projects/${projectId}/library`); }
    catch (err) { list.replaceChildren(el("p", { class: "hint" }, err.message)); return; }
    onRows?.(rows);
    // the turned-on ones first (stable sort: otherwise the server's order); on toggle the row stays in place,
    // the order is rebuilt only on the next load, so the list does not jump under the cursor
    rows = rows.filter((r) => r.item.kind === kind).sort((a, b) => Number(b.installed) - Number(a.installed));
    nodes.clear();
    list.replaceChildren(...(rows.length ? rows.map((r) => { const n = row(r); nodes.set(r.item.id, n); return n; })
      : [el("p", { class: "hint" }, meta.empty)]));
  }
  api("/api/info").catch(() => ({})).then((i) => { windows = i.os === "windows"; load(); });
  return el("section", { class: "section" },
    el("div", { class: "section-head" },
      el("h2", {}, meta.title, el("span", { class: "hint" }, meta.hint)),
      // Install directly in the project (the Add skill / Add MCP server pages receive the project)
      meta.add ? el("a", { class: "btn small", href: `#/library/${meta.add[1]}/add?project=${projectId}` }, meta.add[0]) : null),
    el("p", { class: "hint" }, "Changes save immediately and apply on each agent's next run. Secrets are stored on this machine and never shown again."),
    list);
}
