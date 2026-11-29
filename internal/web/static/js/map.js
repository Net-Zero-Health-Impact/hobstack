// The Map tab of a project: named Mermaid diagrams of how the project works, drawn on request by the
// cartographer (a read-only Claude run, internal/cartograph). Each diagram shows how many tasks finished
// since it was drawn, so the user knows when to trust it.
// Spec: docs/superpowers/specs/2026-11-29-hobstack-project-map-design.md
// Mermaid 11.17.2 (MIT) is vendored in static/vendor/mermaid and loaded only when the tab is opened.
import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { renderMarkdown } from "./md.js";

const STALE_AMBER = 5; // tasks finished since the diagram was drawn: from here the mark is amber

function ago(iso) {
  if (!iso) return "";
  const mins = Math.max(0, (Date.now() - new Date(iso).getTime()) / 60000);
  if (mins < 1) return "just now";
  if (mins < 60) return `${Math.floor(mins)} min ago`;
  if (mins < 60 * 24) return `${Math.floor(mins / 60)} h ago`;
  const days = Math.floor(mins / (60 * 24));
  return days === 1 ? "yesterday" : `${days} days ago`;
}

// loadOnce: the Mermaid script and the tab's stylesheet, added to the page the first time the tab opens
let mermaidReady = null;
function loadMermaid() {
  if (!document.querySelector('link[data-map-css]')) {
    document.head.append(el("link", { rel: "stylesheet", href: "map.css", "data-map-css": "" }));
  }
  if (mermaidReady) return mermaidReady;
  mermaidReady = new Promise((resolve, reject) => {
    const s = el("script", { src: "vendor/mermaid/mermaid.min.js" });
    s.onload = () => {
      const css = getComputedStyle(document.documentElement);
      const v = (name) => css.getPropertyValue(name).trim();
      window.mermaid.initialize({
        startOnLoad: false,
        securityLevel: "strict", // no HTML in labels, no click directives: HobStack adds the node clicks itself
        theme: "base",
        fontFamily: v("--sans"),
        themeVariables: {
          darkMode: true, background: v("--col"),
          primaryColor: v("--card"), primaryTextColor: v("--text"), primaryBorderColor: v("--line-2"),
          secondaryColor: v("--card-hi"), tertiaryColor: v("--deep"),
          lineColor: v("--muted"), textColor: v("--soft"),
          clusterBkg: v("--deep"), clusterBorder: v("--line-2"),
          actorBkg: v("--card"), actorBorder: v("--line-2"), actorTextColor: v("--text"), actorLineColor: v("--muted"),
          signalColor: v("--soft"), signalTextColor: v("--soft"), noteBkgColor: v("--amber-bg"), noteTextColor: v("--text"),
          noteBorderColor: v("--amber-line"), edgeLabelBackground: v("--col"),
        },
      });
      resolve(window.mermaid);
    };
    s.onerror = () => { mermaidReady = null; reject(new Error("Could not load Mermaid")); };
    document.head.append(s);
  });
  return mermaidReady;
}

let renderSeq = 0;

// mapView(projectId, { onCode }): { el, enter(key), refresh(), destroy() }
// onCode({ project?, folder, path, line }) opens the code explorer (project = a linked project's id).
export function mapView(projectId, { onCode }) {
  const state = { data: null, key: null, active: false, models: [], drawOpen: false, full: false, view: { x: 0, y: 0, k: 1, moved: false } };
  let paintSeq = 0;

  const root = el("section", { class: "tab-body map-body" });

  async function load() {
    try {
      state.data = await api(`/api/projects/${projectId}/map`);
    } catch (err) {
      toast(err.message);
      return;
    }
    if (!state.models.length) {
      try {
        const info = await api("/api/info");
        state.models = (info.models || []).filter((m) => m.group === "latest");
      } catch { /* the select falls back to the current model */ }
    }
    paint();
  }

  const diagrams = () => state.data?.diagrams || [];
  const current = () => diagrams().find((d) => d.key === state.key) || diagrams()[0] || null;

  function setKey(key) {
    state.key = key;
    state.view = { x: 0, y: 0, k: 1, moved: false };
    const want = key ? `#/p/${projectId}/map/${encodeURIComponent(key)}` : `#/p/${projectId}/map`;
    if (location.hash !== want) history.replaceState(null, "", want);
    paint();
  }

  async function start(body) {
    try {
      await api(`/api/projects/${projectId}/map`, { method: "POST", body: { model: modelSelect.value, ...body } });
      state.drawOpen = false;
      await load();
      return true;
    } catch (err) { toast(err.message); return false; }
  }

  async function stop() {
    try { await api(`/api/projects/${projectId}/map/stop`, { method: "POST" }); } catch (err) { toast(err.message); }
  }

  async function remove(d) {
    if (!confirm(`Delete the diagram "${d.title}"?`)) return;
    try {
      await api(`/api/projects/${projectId}/map/diagrams/${encodeURIComponent(d.key)}`, { method: "DELETE" });
      if (state.key === d.key) state.key = null;
      await load();
    } catch (err) { toast(err.message); }
  }

  const modelSelect = el("select", { class: "map-model", "aria-label": "Model" });
  // The "draw something specific" field on the empty page: made once, so a repaint (SSE) keeps the text and the focus.
  const askInput = el("textarea", { class: "map-ask-input", rows: 2, maxlength: 1000,
    placeholder: "e.g. How does checkout work, from the cart to the payment?" });
  const askGo = () => {
    const ask = askInput.value.trim();
    if (!ask) { askInput.focus(); return; }
    start({ mode: "ask", ask }).then((ok) => { if (ok) askInput.value = ""; });
  };
  askInput.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); askGo(); }
  });
  function fillModels() {
    const chosen = state.data?.map?.model || "sonnet";
    const list = state.models.length ? state.models : [{ id: chosen, label: chosen }];
    if (!list.some((m) => m.id === chosen)) list.push({ id: chosen, label: chosen });
    modelSelect.replaceChildren(...list.map((m) => el("option", { value: m.id }, m.label)));
    modelSelect.value = chosen;
  }

  function staleMark(d) {
    const n = state.data?.stale?.[d.key] || 0;
    // a full map confirms the diagrams it kept: the date is the newer of the two (as on the server)
    const drawn = state.data?.map?.drawnAt;
    const at = drawn && new Date(drawn) > new Date(d.updatedAt) ? drawn : d.updatedAt;
    return el("span", { class: "map-stale" + (n >= STALE_AMBER ? " amber" : "") },
      `Drawn ${ago(at)} · ${n === 0 ? "no tasks finished since" : `${n} task${n === 1 ? "" : "s"} finished since`}`);
  }

  function statusRow() {
    const st = state.data?.status;
    const m = state.data?.map;
    if (st?.running) {
      const what = { full: "Drawing the map", one: "Redrawing a diagram", ask: "Drawing", fix: "Fixing a diagram" }[st.mode] || "Drawing";
      return el("div", { class: "map-status running", role: "status" },
        el("span", { class: "map-spinner", "aria-hidden": "true" }),
        `${what}… reading the code (started ${ago(st.startedAt)}). The diagrams appear here as they are saved.`,
        el("span", { class: "grow" }),
        el("button", { type: "button", class: "btn small ghost", onclick: stop }, "Stop"));
    }
    if (m?.lastError) {
      return el("div", { class: "map-status error", role: "status" }, m.lastError, el("span", { class: "grow" }),
        el("button", { type: "button", class: "btn small ghost", onclick: () => start({ mode: "full" }) }, "Retry"));
    }
    return null;
  }

  function drawRow() {
    if (!state.drawOpen) return null;
    const input = el("input", { type: "text", maxlength: 1000, placeholder: "What should I draw? e.g. How does checkout work, from the cart to the payment?" });
    const go = () => { const ask = input.value.trim(); if (ask) start({ mode: "ask", ask }); };
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") { e.preventDefault(); go(); }
      if (e.key === "Escape") { state.drawOpen = false; paint(); }
    });
    queueMicrotask(() => input.focus());
    return el("div", { class: "map-draw" }, input,
      el("button", { type: "button", class: "btn small primary", onclick: go }, "Draw"),
      el("button", { type: "button", class: "btn small ghost", onclick: () => { state.drawOpen = false; paint(); } }, "Cancel"));
  }

  function paint() {
    if (!state.active || !state.data) return;
    fillModels();
    const running = !!state.data.status?.running;
    const available = state.data.available !== false;
    const list = diagrams();
    const hasFull = !!state.data.map?.drawnAt;
    const cost = state.data.map?.costUsd > 0 ? el("span", { class: "map-cost", title: "The last map run" }, `$${state.data.map.costUsd.toFixed(2)}`) : null;
    const toolbar = el("div", { class: "map-toolbar" },
      el("h2", {}, "Map"),
      el("span", { class: "grow" }),
      cost,
      list.length ? modelSelect : null,
      list.length ? el("button", { type: "button", class: "btn small ghost", disabled: running || !available, onclick: () => { state.drawOpen = !state.drawOpen; paint(); } }, "+ Draw…") : null,
      list.length ? el("button", { type: "button", class: "btn small" + (hasFull ? "" : " primary"), disabled: running || !available,
        title: hasFull ? "Redraw the whole map from the code" : "Draw the overview, the main flows and the links",
        onclick: () => start({ mode: "full" }) }, hasFull ? "Refresh" : "Generate full map") : null);

    if (!list.length) {
      root.replaceChildren(toolbar, statusRow() || "", el("div", { class: "map-empty" },
        el("h3", {}, "No map yet"),
        el("p", {}, "An AI reads this project's code (and the linked projects') and draws how it works: the main parts, the important flows and how it talks to other projects. It only reads; nothing is changed."),
        el("p", { class: "hint" }, "It runs separately from the team, also when the team is stopped. It takes a few minutes and is billed to the project's Claude account."),
        el("div", { class: "map-empty-actions" },
          modelSelect,
          el("button", { type: "button", class: "btn primary", disabled: running || !available, onclick: () => start({ mode: "full" }) }, "Generate map")),
        el("div", { class: "map-empty-or" }, "or draw only what you need"),
        el("label", { class: "map-ask" },
          el("span", { class: "map-ask-label" }, "What should it draw?"),
          askInput),
        el("div", { class: "map-empty-actions" },
          el("span", { class: "hint" }, "One diagram that answers it · Enter to draw, Shift+Enter for a new line"),
          el("span", { class: "grow" }),
          el("button", { type: "button", class: "btn", disabled: running || !available, onclick: askGo }, "Draw"))));
      askInput.disabled = running || !available;
      return;
    }

    const d = current();
    const items = list.map((x) => {
      const n = state.data.stale?.[x.key] || 0;
      return el("button", { type: "button", class: "map-item" + (x === d ? " active" : ""), onclick: () => setKey(x.key), title: x.title },
        el("span", { class: "map-item-title" }, x.title),
        n >= STALE_AMBER ? el("span", { class: "map-dot", title: `${n} tasks finished since it was drawn` }) : null);
    });
    const viewer = el("div", { class: "map-viewer" });
    root.replaceChildren(toolbar, statusRow() || "", drawRow() || "",
      el("div", { class: "map-layout" }, el("nav", { class: "map-list", "aria-label": "Diagrams" }, items), viewer));
    paintDiagram(viewer, d, running, available);
  }

  async function paintDiagram(viewer, d, running, available) {
    const seq = ++paintSeq;
    const canvas = el("div", { class: "map-canvas" }, el("div", { class: "map-loading hint" }, "Drawing…"));
    const notes = d.notes ? el("div", { class: "map-notes" }, renderMarkdown(d.notes)) : null;
    const copyBtn = el("button", { type: "button", class: "btn small ghost", onclick: () => copy(d.mermaid, "Mermaid source copied") }, "Copy Mermaid");
    const svgBtn = el("button", { type: "button", class: "btn small ghost", disabled: true }, window.hobstackApp ? "Copy SVG" : "Download SVG");
    const fullBtn = el("button", {
      type: "button", class: "btn small ghost", title: "Full screen (Esc to exit)",
      onclick: () => setFull(viewer, !state.full),
    });
    viewer.replaceChildren(
      el("div", { class: "map-head" },
        el("h3", {}, d.title), staleMark(d), el("span", { class: "grow" }),
        el("button", { type: "button", class: "btn small ghost", title: "Fit to the window", onclick: () => fitView(canvas) }, "Fit"),
        fullBtn, copyBtn, svgBtn,
        el("button", { type: "button", class: "btn small ghost", disabled: running || !available, onclick: () => start({ mode: "one", key: d.key }) }, "Refresh this"),
        el("button", { type: "button", class: "btn small ghost danger", title: "Delete this diagram", "aria-label": "Delete this diagram", onclick: () => remove(d) }, "Delete")),
      canvas, notes || "");
    setFull(viewer, state.full); // a repaint (refresh, another diagram) keeps full screen

    let mermaid;
    try { mermaid = await loadMermaid(); } catch (err) { canvas.replaceChildren(el("p", { class: "map-error" }, err.message)); return; }
    const id = `hsmap-${++renderSeq}`;
    let out;
    try {
      out = await mermaid.render(id, d.mermaid);
    } catch (err) {
      document.getElementById("d" + id)?.remove(); // Mermaid leaves its temporary container in the page on error
      document.getElementById(id)?.remove();
      if (seq !== paintSeq) return;
      const msg = String(err?.message || err);
      canvas.replaceChildren(el("div", { class: "map-broken" },
        el("p", {}, el("strong", {}, "This diagram does not render."), " Mermaid says:"),
        el("pre", { class: "map-error" }, msg),
        el("details", {}, el("summary", {}, "Source"), el("pre", {}, d.mermaid)),
        el("button", { type: "button", class: "btn small primary", disabled: running || !available,
          onclick: () => start({ mode: "fix", key: d.key, error: msg.slice(0, 2000) }) }, "Fix with AI")));
      return;
    }
    if (seq !== paintSeq) return;
    const stage = el("div", { class: "map-stage" });
    stage.innerHTML = out.svg; // the SVG comes from Mermaid with securityLevel strict (labels are escaped)
    const svgEl = stage.querySelector("svg");
    if (svgEl) svgEl.style.height = "auto"; // Mermaid sets max-width to the natural size: small diagrams stay small
    canvas.replaceChildren(stage);
    linkNodes(stage, d);
    attachPanZoom(canvas);
    // fitted until the user zooms or pans; then their view stays across repaints (SSE refreshes)
    if (!state.view.moved) fitView(canvas, !state.full); else applyView(canvas);
    svgBtn.disabled = false;
    svgBtn.onclick = () => saveSVG(d, out.svg);
  }

  // linkNodes: the nodes with a file (d.nodes) open the code explorer. Mermaid's node elements have ids like
  // "<renderId>-flowchart-<nodeId>-<n>" (flowchart) or are actors named after the id (sequence diagrams).
  function linkNodes(stage, d) {
    const byId = new Map((d.nodes || []).map((n) => [n.id, n]));
    if (!byId.size) return;
    const folders = new Map((state.data.folders || []).map((f) => [f.id, f]));
    const bind = (node, elm) => {
      const f = folders.get(node.folder);
      if (!f) return;
      elm.classList.add("map-link");
      elm.setAttribute("tabindex", "0");
      elm.setAttribute("role", "button");
      elm.setAttribute("aria-label", `Open ${node.path}`);
      const title = document.createElementNS("http://www.w3.org/2000/svg", "title");
      title.textContent = `${f.projectId !== projectId ? f.project + " / " : ""}${node.path}${node.line ? ":" + node.line : ""}`;
      elm.prepend(title);
      const open = (e) => {
        e.stopPropagation();
        onCode({ project: f.projectId !== projectId ? f.projectId : undefined, folder: node.folder, path: node.path, line: node.line || undefined });
      };
      elm.addEventListener("click", open);
      elm.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); open(e); } });
    };
    for (const g of stage.querySelectorAll("g.node")) {
      const m = /flowchart-(.+)-\d+$/.exec(g.id || "");
      const node = m && byId.get(m[1]);
      if (node) bind(node, g);
    }
    for (const a of stage.querySelectorAll("[name]")) { // sequence diagram actors
      const node = byId.get(a.getAttribute("name"));
      if (node && a.closest("g")) bind(node, a.closest("g"));
    }
  }

  // setFull: the viewer (title bar + canvas) over the whole page; Esc exits. The notes stay hidden meanwhile.
  function setFull(viewer, on) {
    state.full = !!on;
    viewer.classList.toggle("full", state.full);
    const btn = viewer.querySelector(".map-head button[title^='Full screen']");
    if (btn) btn.textContent = state.full ? "Exit full screen" : "Full screen";
    document.removeEventListener("keydown", onFullKey, true);
    if (state.full) document.addEventListener("keydown", onFullKey, true);
    const canvas = viewer.querySelector(".map-canvas");
    if (canvas?.querySelector(".map-stage svg")) fitView(canvas, !state.full); // the diagram fills the new size
  }

  // fitView: scales the diagram so it fills the canvas (max 3x) and centers it. growOnly (the automatic fit on open):
  // small diagrams get bigger, a large one keeps its size (scale 1, readable, panned with the mouse) instead of shrinking
  function fitView(canvas, growOnly = false) {
    const stage = canvas.querySelector(".map-stage");
    const svgEl = stage?.querySelector("svg");
    if (!svgEl) return;
    stage.style.transform = "none"; // measure at scale 1, in the stage's coordinates
    const c = canvas.getBoundingClientRect();
    const r = svgEl.getBoundingClientRect();
    if (!r.width || !r.height || !c.width || !c.height) { applyView(canvas); return; }
    const pad = 24;
    const k = Math.max(0.25, Math.min(3, (c.width - 2 * pad) / r.width, (c.height - 2 * pad) / r.height));
    if (growOnly && k < 1) { state.view = { x: 0, y: 0, k: 1, moved: false }; applyView(canvas); return; }
    const cx = r.left - c.left + r.width / 2, cy = r.top - c.top + r.height / 2;
    state.view = { k, x: c.width / 2 - k * cx, y: c.height / 2 - k * cy, moved: false };
    applyView(canvas);
  }

  function onFullKey(e) {
    // a modal over the map (code explorer from a node, switcher) closes first
    if (e.key !== "Escape" || document.querySelector(".modal-overlay, .omni-list:not([hidden])")) return;
    if (/^(INPUT|TEXTAREA)$/.test(e.target.tagName)) return;
    e.preventDefault();
    e.stopPropagation();
    const viewer = root.querySelector(".map-viewer");
    if (viewer) setFull(viewer, false); else { state.full = false; document.removeEventListener("keydown", onFullKey, true); }
  }

  function applyView(canvas) {
    const stage = canvas.querySelector(".map-stage");
    if (stage) stage.style.transform = `translate(${state.view.x}px, ${state.view.y}px) scale(${state.view.k})`;
  }

  // attachPanZoom: wheel zooms around the pointer, dragging the background moves the diagram
  function attachPanZoom(canvas) {
    canvas.addEventListener("wheel", (e) => {
      e.preventDefault();
      const r = canvas.getBoundingClientRect();
      const px = e.clientX - r.left, py = e.clientY - r.top;
      const k = Math.min(4, Math.max(0.25, state.view.k * Math.exp(-e.deltaY * 0.0015)));
      const f = k / state.view.k;
      state.view = { k, x: px - (px - state.view.x) * f, y: py - (py - state.view.y) * f, moved: true };
      applyView(canvas);
    }, { passive: false });
    let drag = null;
    canvas.addEventListener("pointerdown", (e) => {
      if (e.button !== 0 || e.target.closest(".map-link")) return;
      drag = { x: e.clientX - state.view.x, y: e.clientY - state.view.y };
      canvas.setPointerCapture(e.pointerId);
      canvas.classList.add("dragging");
    });
    canvas.addEventListener("pointermove", (e) => {
      if (!drag) return;
      state.view = { ...state.view, x: e.clientX - drag.x, y: e.clientY - drag.y, moved: true };
      applyView(canvas);
    });
    const end = () => { drag = null; canvas.classList.remove("dragging"); };
    canvas.addEventListener("pointerup", end);
    canvas.addEventListener("pointercancel", end);
  }

  async function copy(text, done) {
    try { await navigator.clipboard.writeText(text); toast(done, "ok"); } catch { toast("Could not copy to the clipboard"); }
  }

  // saveSVG: a download in the browser; the app's own window has no downloads for blob links, so it copies the SVG
  function saveSVG(d, svgText) {
    if (window.hobstackApp) { copy(svgText, "SVG copied"); return; }
    const url = URL.createObjectURL(new Blob([svgText], { type: "image/svg+xml" }));
    const a = el("a", { href: url, download: `${d.key}.svg` });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  return {
    el: root,
    enter(key) {
      state.active = true;
      if (key) state.key = key;
      loadMermaid().catch(() => {}); // starts loading while the data comes
      load();
    },
    refresh() { if (state.active) load(); },
    destroy() {
      state.active = false;
      state.full = false; // full screen does not stay over another tab
      document.removeEventListener("keydown", onFullKey, true);
      root.querySelector(".map-viewer")?.classList.remove("full");
    },
  };
}
