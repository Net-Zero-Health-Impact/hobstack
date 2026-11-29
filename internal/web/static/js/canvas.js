// The team canvas: SVG graph with the "You" node on top, agents as nodes, delegations
// (solid line with an arrow) and reviews (amber dotted line).
// Everything is built with svg()/el(), never with innerHTML.
import { api } from "./api.js";
import { el, svg, kindOf, toneOf, agentBody, folderOf, toast } from "./ui.js";

const NODE_W = 196, NODE_H = 72, YOU_W = 84, YOU_H = 34, TOP = 16, LEVEL = 120;
const DRAG_PX = 4; // below this threshold it is a click, not a move

// autoLayout lays out by levels (by depth in the tree) only the agents without a saved position.
function autoLayout(agents, width) {
  const byId = new Map(agents.map((a) => [a.id, a]));
  const depth = (a) => {
    let d = 0, cur = a;
    while (cur.parentId && byId.has(cur.parentId) && d < agents.length) { cur = byId.get(cur.parentId); d++; }
    return d;
  };
  const pos = new Map(), levels = [];
  for (const a of agents) {
    if (a.posX != null && a.posY != null) pos.set(a.id, { x: a.posX, y: a.posY });
    else (levels[depth(a)] ||= []).push(a);
  }
  levels.forEach((list, d) => list.forEach((a, i) => {
    const step = Math.max(NODE_W + 16, width / (list.length + 1));
    pos.set(a.id, { x: step * (i + 1) - NODE_W / 2, y: TOP + YOU_H + 50 + d * LEVEL });
  }));
  return pos;
}

const shorten = (s, n = 26) => (s.length > n ? s.slice(0, n - 3) + "..." : s);

// modelShort: "claude-opus-4-8" -> "Opus 4.8", "sonnet" -> "Sonnet"
function modelShort(id) {
  const parts = String(id || "").replace(/^claude-/, "").split("-");
  if (!parts[0]) return "";
  return [parts[0].charAt(0).toUpperCase() + parts[0].slice(1), parts.slice(1).join(".")].filter(Boolean).join(" ");
}

// onCreate(pos, link): new agent; pos is {x, y} in SVG coordinates or null ("+ Agent" button),
// link is {parentId, detached}: under an agent, linked to "You" or detached.
// onDelete(id): the x button on the node.
const UNLINKED = { parentId: null, detached: true };
export function teamCanvas({ onSelect, onEdit, onChanged, onCreate, onDelete, onAdd }) {
  let project = { agents: [] };
  let selectedId = null;
  let selectedLink = null;   // "p:<id>" or "r:<id>"
  let pendingProject = null; // project received while a drag is active
  let busy = false;          // move or link in progress
  let pos = new Map();       // id -> {x, y} (in SVG coordinates)
  // the last viewBox, per canvas size: at the same size it only grows, so a
  // move does not rescale (and does not "shift") the other nodes
  let lastView = null;       // {width, height, box: [minX, minY, maxX, maxY]}
  let youPos = { x: 0, y: TOP };
  let edges = [];            // {kind, from, to, els: [path...]}
  let nodeEls = new Map();   // id -> g.node
  let menu = null;

  const svgEl = svg("svg", { class: "team-canvas", preserveAspectRatio: "xMidYMin meet", role: "img", "aria-label": "Team graph" });
  const deleteBtn = el("button", { type: "button", class: "btn small canvas-delete", disabled: true, onclick: () => deleteLink() }, "Delete link");
  const fullBtn = el("button", { type: "button", class: "btn small canvas-full-toggle", onclick: () => setFull(!wrap.classList.contains("full")) }, "Full screen");
  const legend = (cls, label) => el("span", { class: "legend-item" },
    svg("svg", { width: 28, height: 8, "aria-hidden": "true" }, svg("line", { x1: 1, y1: 4, x2: 27, y2: 4, class: "edge " + cls })), label);
  // "+ Agent" opens the new agent page (onAdd); without it, a detached agent on the canvas
  const addBtn = el("button", { type: "button", class: "btn small primary", onclick: () => (onAdd ? onAdd() : onCreate(null, UNLINKED)) }, "+ Agent");
  const bar = el("div", { class: "canvas-bar" }, legend("delegate", "reports to"), legend("review", "reviewed by"),
    el("span", { class: "grow" }), deleteBtn, fullBtn, addBtn);
  // zoom: 1 = the whole graph fits; pan = the center's offset, in SVG units
  let zoom = 1, panX = 0, panY = 0;
  let fitBox = null; // [x, y, w, h]: the viewBox at zoom 1
  const zoomLabel = el("span", { class: "zoom-label" }, "100%");
  const zoomBtn = (label, aria, fn) => el("button", { type: "button", class: "zoom-btn", "aria-label": aria, title: aria, onclick: fn }, label);
  const zoomBar = el("div", { class: "canvas-zoom" },
    zoomBtn("\u2212", "Zoom out", () => setZoom(zoom / 1.25)), zoomLabel,
    zoomBtn("+", "Zoom in", () => setZoom(zoom * 1.25)),
    zoomBtn("Fit", "Fit the whole team", () => { panX = panY = 0; setZoom(1); }));
  // "How a task travels": the path of a task through the real team; it can be hidden (remembered)
  const travel = el("div", { class: "canvas-travel" });
  let travelHidden = false;
  try { travelHidden = localStorage.getItem("hobstack-travel") === "0"; } catch {}
  const travelToggle = el("button", { type: "button", class: "btn ghost small travel-toggle", onclick: () => setTravel(!travelHidden) });
  function setTravel(hidden) {
    travelHidden = hidden;
    try { localStorage.setItem("hobstack-travel", hidden ? "0" : "1"); } catch {}
    draw(); // and the fit: the open panel takes up space at the bottom
  }
  const wrap = el("div", { class: "canvas-wrap", tabindex: "0" }, bar, svgEl, travel, zoomBar);

  function setFull(on) {
    wrap.classList.toggle("full", on);
    fullBtn.textContent = on ? "Close" : "Full screen";
    closeMenu();
    // while the screen is large, Escape exits even without focus on the canvas (focus is lost
    // when a button is disabled or the menu closes)
    document.removeEventListener("keydown", fullEscape);
    if (on) document.addEventListener("keydown", fullEscape);
    wrap.focus();
    // the redraw comes from ResizeObserver
  }
  function fullEscape(e) {
    if (e.key !== "Escape" || wrap.contains(e.target)) return; // inside wrap its own handler takes care of it
    const t = document.activeElement;
    if (t && (t.tagName === "TEXTAREA" || (t.tagName === "INPUT" && t.type !== "button"))) return;
    if (menu) closeMenu(); else setFull(false);
  }

  // ---------- coordinates ----------
  function toSvg(e) {
    const pt = svgEl.createSVGPoint();
    pt.x = e.clientX; pt.y = e.clientY;
    return pt.matrixTransform(svgEl.getScreenCTM().inverse());
  }

  // rect: the rectangle of a node (agent or "you")
  function rect(id) {
    if (id === "you") return { x: youPos.x, y: youPos.y, w: YOU_W, h: YOU_H };
    const p = pos.get(id);
    return p && { x: p.x, y: p.y, w: NODE_W, h: NODE_H };
  }

  // ---------- lines ----------
  const vCurve = (x1, y1, x2, y2) => { const ym = (y1 + y2) / 2; return `M ${x1} ${y1} C ${x1} ${ym}, ${x2} ${ym}, ${x2} ${y2}`; };
  const hCurve = (x1, y1, x2, y2) => { const xm = (x1 + x2) / 2; return `M ${x1} ${y1} C ${xm} ${y1}, ${xm} ${y2}, ${x2} ${y2}`; };

  // BEND: how much the review curve shifts when the reviewer is also the boss,
  // so it does not cover the delegation line (which otherwise could no longer be selected)
  const BEND = 28;

  function edgePath(kind, from, to, bend) {
    const a = rect(from), b = rect(to);
    if (!a || !b) return "";
    if (kind === "delegate") {
      const dx = b.x + b.w / 2 - (a.x + a.w / 2);
      // from "You" to an agent on the side: exits on one side, above the other
      // nodes, so it does not look like it leaves from the agent under "You"
      if (from === "you" && Math.abs(dx) > NODE_W / 2) {
        const x1 = dx < 0 ? a.x : a.x + a.w, y1 = a.y + a.h / 2, x2 = b.x + b.w / 2;
        return `M ${x1} ${y1} C ${x2} ${y1}, ${x2} ${y1}, ${x2} ${b.y}`;
      }
      return vCurve(a.x + a.w / 2, a.y + a.h, b.x + b.w / 2, b.y);
    }
    // review: anchored on the sides facing each other, shifted by one if needed
    const o = bend ? BEND : 0;
    const dx = b.x + b.w / 2 - (a.x + a.w / 2), dy = b.y + b.h / 2 - (a.y + a.h / 2);
    if (Math.abs(dy) > Math.abs(dx)) {
      return dy > 0
        ? vCurve(a.x + a.w / 2 + o, a.y + a.h, b.x + b.w / 2 + o, b.y)
        : vCurve(a.x + a.w / 2 + o, a.y, b.x + b.w / 2 + o, b.y + b.h);
    }
    return dx > 0
      ? hCurve(a.x + a.w, a.y + a.h / 2 + o, b.x, b.y + b.h / 2 + o)
      : hCurve(a.x, a.y + a.h / 2 + o, b.x + b.w, b.y + b.h / 2 + o);
  }

  function redrawEdges() {
    for (const e of edges) {
      const d = edgePath(e.kind, e.from, e.to, e.bend);
      for (const p of e.els) p.setAttribute("d", d);
      if (e.x && d) {
        // the x button sits at the middle of the line
        const len = e.els[0].getTotalLength();
        const m = e.els[0].getPointAtLength(len / 2);
        e.x.setAttribute("transform", `translate(${m.x} ${m.y})`);
      }
    }
  }

  // ---------- drawing ----------
  function draw() {
    const width = wrap.clientWidth, height = svgEl.clientHeight;
    if (!width || !height) return; // not in the page yet: ResizeObserver will call us
    const agents = project.agents;
    pos = autoLayout(agents, width);
    // "You" sits above the roots (agents linked directly to the user)
    const roots = agents.filter((a) => !a.parentId && !a.detached).map((a) => pos.get(a.id)).filter(Boolean);
    youPos = roots.length
      ? { x: roots.reduce((s, p) => s + p.x + NODE_W / 2, 0) / roots.length - YOU_W / 2, y: Math.min(...roots.map((p) => p.y)) - YOU_H - 56 }
      : { x: width / 2 - YOU_W / 2, y: TOP };

    // the box of the nodes (+ 32 margin); the viewBox is at least as big as the canvas, so a small
    // graph is not enlarged, and horizontally centered on the nodes
    let bx0 = youPos.x, by0 = youPos.y, bx1 = youPos.x + YOU_W, by1 = youPos.y + YOU_H;
    for (const p of pos.values()) {
      bx0 = Math.min(bx0, p.x); by0 = Math.min(by0, p.y);
      bx1 = Math.max(bx1, p.x + NODE_W); by1 = Math.max(by1, p.y + NODE_H);
    }
    bx0 -= 32; by0 -= 32; bx1 += 32; by1 += 32;
    // at the same canvas size the box only grows, so a move does not rescale the rest
    if (lastView && lastView.width === width && lastView.height === height) {
      const [a, b, c, d] = lastView.box;
      bx0 = Math.min(bx0, a); by0 = Math.min(by0, b); bx1 = Math.max(bx1, c); by1 = Math.max(by1, d);
    }
    lastView = { width, height, box: [bx0, by0, bx1, by1] };
    // the viewBox has the canvas's proportions; a small graph is not enlarged (s >= 1), and at the bottom
    // there is room left for the "How a task travels" panel, so it does not cover nodes
    drawTravel();
    const reserve = travel.hidden || travel.classList.contains("collapsed") ? 0 : travel.offsetHeight + 24;
    const s = Math.max(1, (bx1 - bx0) / width, (by1 - by0) / Math.max(120, height - reserve));
    fitBox = [(bx0 + bx1) / 2 - (width * s) / 2, by0, width * s, height * s];
    applyView();

    const defs = svg("defs", {},
      svg("marker", { id: "arrow", viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: "auto-start-reverse" },
        svg("path", { class: "arrow", d: "M0 0 L10 5 L0 10 z" })),
      svg("marker", { id: "arrow-review", viewBox: "0 0 10 10", refX: 9, refY: 5, markerWidth: 7, markerHeight: 7, orient: "auto-start-reverse" },
        svg("path", { class: "arrow review", d: "M0 0 L10 5 L0 10 z" })),
      svg("clipPath", { id: "node-clip" }, svg("rect", { x: 0, y: 0, width: NODE_W, height: NODE_H, rx: 12 })));

    const edgeLayer = svg("g", { class: "edges" });
    edges = [];
    const ids = new Set(agents.map((a) => a.id));
    // each link: the visible line, a thick invisible line (easy to hit)
    // and an x in the middle, shown on hover or when selected
    const addEdge = (kind, from, to, link, bend = false) => {
      const visible = svg("path", { class: `edge ${kind}`, "data-link": link, "marker-end": kind === "review" ? "url(#arrow-review)" : "url(#arrow)" });
      const hit = svg("path", {
        class: "edge-hit", "data-link": link,
        onclick: (e) => { e.stopPropagation(); selectedLink = link; syncLinkSelection(); wrap.focus(); },
      });
      const x = svg("g", { class: "edge-x", role: "button", "aria-label": "Delete link" },
        svg("circle", { r: 9 }), svg("path", { d: "M -3.5 -3.5 L 3.5 3.5 M 3.5 -3.5 L -3.5 3.5" }));
      x.addEventListener("pointerdown", (e) => e.stopPropagation());
      x.addEventListener("click", (e) => { e.stopPropagation(); selectedLink = link; deleteLink(); });
      edgeLayer.append(svg("g", { class: "edge-group", "data-link": link }, visible, hit, x));
      edges.push({ kind, from, to, els: [visible, hit], x, bend });
    };
    for (const a of agents) {
      if (a.parentId && ids.has(a.parentId)) addEdge("delegate", a.parentId, a.id, "p:" + a.id);
      else if (!a.parentId && !a.detached) addEdge("delegate", "you", a.id, "p:" + a.id);
      if (a.reviewerId && ids.has(a.reviewerId)) addEdge("review", a.reviewerId, a.id, "r:" + a.id, a.reviewerId === a.parentId);
    }

    nodeEls = new Map();
    const nodeLayer = svg("g", { class: "nodes" }, youNode(), agents.map(agentNode));
    svgEl.replaceChildren(defs, edgeLayer, nodeLayer);
    redrawEdges(); // after the lines are in the page: the x's position needs getTotalLength
    if (selectedLink && !svgEl.querySelector(`.edge-hit[data-link="${selectedLink}"]`)) selectedLink = null;
    syncLinkSelection();
    syncSelection();
  }

  function youNode() {
    return svg("g", { class: "node-you", transform: `translate(${youPos.x} ${youPos.y})` },
      svg("rect", { class: "card", width: YOU_W, height: YOU_H, rx: YOU_H / 2 }),
      svg("text", { class: "you-label", x: YOU_W / 2, y: YOU_H / 2 + 5, "text-anchor": "middle" }, "You"),
      handle(YOU_W / 2, YOU_H, "you"));
  }

  function agentNode(a) {
    const p = pos.get(a.id);
    const status = (a.status || "idle").toLowerCase();
    const asks = (project.questions || []).some((q) => q.agentId === a.id);
    // the active run's task (not the agent's first In progress task)
    const workingOn = a.workingTaskId ? (project.tasks || []).find((t) => t.id === a.workingTaskId) : null;
    const [tone, ink] = toneOf(a.name, kindOf(a));
    // the status line: what the agent is doing now (or why it is idle)
    const state = a.detached ? ["detached", "asks"]
      : asks ? ["needs you", "asks"]
      : status === "working" ? [workingOn ? `working \u00b7 T-${workingOn.number}` : "working", "working"]
      : status === "queued" ? ["queued", "queued"]
      : ["idle", "idle"];
    const folder = (project.folders || []).length > 1 ? folderOf(project, a)?.name : "";
    const del = svg("g", { class: "node-x", role: "button", "aria-label": "Delete agent " + a.name, transform: `translate(${NODE_W - 2} 2)` },
      svg("circle", { r: 9 }), svg("path", { d: "M -3.5 -3.5 L 3.5 3.5 M 3.5 -3.5 L -3.5 3.5" }));
    del.addEventListener("pointerdown", (e) => e.stopPropagation()); // does not start the node's move
    del.addEventListener("click", (e) => { e.stopPropagation(); onDelete(a.id); });
    const tip = [a.createdBy ? "Added by " + (project.agents.find((x) => x.id === a.createdBy)?.name || "a lead") : "",
      a.responsibilities ? "Takes: " + a.responsibilities : ""].filter(Boolean).join("\n");
    const g = svg("g", {
      class: "node" + (a.detached ? " detached" : "") + (status === "working" ? " working" : "") + (asks ? " asks" : ""),
      "data-agent": a.id, transform: `translate(${p.x} ${p.y})`,
    },
      tip ? svg("title", {}, tip) : null,
      svg("g", { "clip-path": "url(#node-clip)" },
        svg("rect", { class: "card", width: NODE_W, height: NODE_H, rx: 12 }),
        svg("circle", { class: "avatar-c", cx: 32, cy: NODE_H / 2, r: 17, style: `fill:${tone}` }),
        svg("text", { class: "avatar-t", x: 32, y: NODE_H / 2 + 5, "text-anchor": "middle", style: `fill:${ink}` }, (a.name || "?").charAt(0).toUpperCase()),
        svg("text", { class: "name", x: 60, y: 25 }, shorten(a.name || "", 17)),
        svg("text", { class: "sub", x: 60, y: 43 }, shorten([a.role, modelShort(a.model), folder].filter(Boolean).join(" \u00b7 "), 22)),
        svg("circle", { class: "status-dot " + state[1], cx: 64, cy: 56, r: 3 }),
        svg("text", { class: "state " + state[1], x: 72, y: 60 }, state[0])),
      handle(NODE_W / 2, NODE_H, a.id), del);
    g.addEventListener("pointerdown", (e) => startMove(e, a.id, g));
    g.addEventListener("dblclick", () => onEdit(a.id));
    nodeEls.set(a.id, g);
    return g;
  }

  function handle(cx, cy, sourceId) {
    const h = svg("circle", { class: "handle", cx, cy, r: 6 });
    h.addEventListener("pointerdown", (e) => startLink(e, sourceId, h));
    return h;
  }

  // the agent's and the line's selection change in place, without rebuilding the DOM
  // (so a double-click does not lose the node under the cursor)
  function syncSelection() {
    for (const [id, g] of nodeEls) g.classList.toggle("selected", id === selectedId);
  }
  function syncLinkSelection() {
    for (const g of svgEl.querySelectorAll(".edges .edge-group")) g.classList.toggle("selected", g.dataset.link === selectedLink);
    for (const p of svgEl.querySelectorAll(".edges .edge")) p.classList.toggle("selected", p.dataset.link === selectedLink);
    deleteBtn.disabled = !selectedLink;
  }

  // ---------- move ----------
  function startMove(e, id, g) {
    if (e.button !== 0) return;
    closeMenu();
    const start = { cx: e.clientX, cy: e.clientY, p: toSvg(e), pos: { ...pos.get(id) } };
    let dragging = false;
    g.setPointerCapture(e.pointerId);

    const move = (ev) => {
      if (!dragging) {
        if (Math.hypot(ev.clientX - start.cx, ev.clientY - start.cy) < DRAG_PX) return;
        dragging = true; busy = true;
        g.classList.add("dragging");
      }
      const p = toSvg(ev);
      // stays within the current viewBox, with draw()'s margin of 24: on drop the
      // viewBox does not grow, so the rest of the canvas is not rescaled
      const vb = svgEl.viewBox.baseVal;
      const np = {
        x: Math.min(Math.max(start.pos.x + p.x - start.p.x, vb.x + 24), vb.x + vb.width - NODE_W - 24),
        y: Math.min(Math.max(start.pos.y + p.y - start.p.y, vb.y + 24), vb.y + vb.height - NODE_H - 24),
      };
      pos.set(id, np);
      g.setAttribute("transform", `translate(${np.x} ${np.y})`);
      redrawEdges();
    };
    const up = async (ev) => {
      g.removeEventListener("pointermove", move);
      g.removeEventListener("pointerup", up);
      g.removeEventListener("pointercancel", up);
      if (!dragging) {
        selectedLink = null; syncLinkSelection();
        onSelect(id);
        return;
      }
      // we save the moved node and "freeze" the automatically placed nodes: without a saved
      // position, autoLayout would redistribute them per level and they would jump without you touching them
      const toSave = project.agents
        .filter((a) => a.id === id || a.posX == null || a.posY == null)
        .map((a) => { const p = pos.get(a.id); return { id: a.id, x: Math.round(p.x), y: Math.round(p.y) }; });
      try {
        await Promise.all(toSave.map((s) => api(`/api/agents/${s.id}/position`, { method: "PUT", body: { x: s.x, y: s.y } })));
        // we keep the positions in the in-memory project too until the reloaded one arrives
        for (const proj of [project, pendingProject]) {
          for (const s of toSave) {
            const a = proj?.agents.find((ag) => ag.id === s.id);
            if (a) { a.posX = s.x; a.posY = s.y; }
          }
        }
      } catch (err) {
        toast(err.message);
      }
      busy = false;
      flush(); // we redraw: the new position, or the old one on error
    };
    g.addEventListener("pointermove", move);
    g.addEventListener("pointerup", up);
    g.addEventListener("pointercancel", up);
  }

  // ---------- linking ----------
  function startLink(e, sourceId, h) {
    if (e.button !== 0) return;
    e.stopPropagation();
    e.preventDefault();
    closeMenu();
    busy = true;
    const r = rect(sourceId);
    const x1 = r.x + r.w / 2, y1 = r.y + r.h;
    const temp = svg("path", { class: "edge temp", d: vCurve(x1, y1, x1, y1) });
    svgEl.append(temp);
    h.setPointerCapture(e.pointerId);

    const move = (ev) => { const p = toSvg(ev); temp.setAttribute("d", vCurve(x1, y1, p.x, p.y)); };
    const up = (ev) => {
      h.removeEventListener("pointermove", move);
      h.removeEventListener("pointerup", up);
      h.removeEventListener("pointercancel", up);
      temp.remove();
      const under = document.elementFromPoint(ev.clientX, ev.clientY);
      const hit = under?.closest("[data-agent]");
      const targetId = hit ? Number(hit.dataset.agent) : null;
      busy = false;
      if (ev.type === "pointerup" && targetId && targetId !== sourceId) showMenu(sourceId, targetId, ev);
      else if (ev.type === "pointerup" && under === svgEl) {
        // dropped on empty space: new agent under the source (from "You": without a boss), centered where you dropped
        const p = toSvg(ev);
        flush();
        onCreate({ x: Math.round(p.x - NODE_W / 2), y: Math.round(p.y) },
          { parentId: sourceId === "you" ? null : sourceId, detached: false });
      } else flush();
    };
    h.addEventListener("pointermove", move);
    h.addEventListener("pointerup", up);
    h.addEventListener("pointercancel", up);
  }

  const agentById = (id) => project.agents.find((a) => a.id === id);

  function showMenu(sourceId, targetId, e) {
    const target = agentById(targetId);
    if (!target) return;
    const w = wrap.getBoundingClientRect();
    menu = el("div", { class: "link-menu", style: `left:${Math.round(e.clientX - w.left)}px; top:${Math.round(e.clientY - w.top)}px` },
      el("button", { type: "button", "data-kind": "delegate", onclick: () => choose({ parentId: sourceId === "you" ? null : sourceId, detached: false }) }, "Delegate to " + target.name),
      sourceId !== "you" && el("button", { type: "button", "data-kind": "review", onclick: () => choose({ reviewerId: sourceId }) }, "Review work of " + target.name),
      el("button", { type: "button", "data-kind": "cancel", onclick: closeMenu }, "Cancel"));
    wrap.append(menu);
    // within the canvas bounds (once it has dimensions)
    const left = Math.max(0, Math.min(e.clientX - w.left, w.width - menu.offsetWidth - 4));
    const top = Math.max(0, Math.min(e.clientY - w.top, w.height - menu.offsetHeight - 4));
    menu.style.left = Math.round(left) + "px";
    menu.style.top = Math.round(top) + "px";
    // a click outside the menu closes it (after the current event has finished)
    setTimeout(() => document.addEventListener("pointerdown", outside, true), 0);
    async function choose(patch) {
      closeMenu();
      await saveLinks(target, patch);
    }
  }
  const outside = (e) => { if (menu && !menu.contains(e.target)) closeMenu(); };
  function closeMenu() {
    document.removeEventListener("pointerdown", outside, true);
    if (!menu) return;
    menu.remove();
    menu = null;
    wrap.focus();
    flush();
  }

  // saveLinks: the same path for the menu and for deletion
  async function saveLinks(target, patch) {
    try {
      await api(`/api/agents/${target.id}`, { method: "PUT", body: agentBody(target, patch) });
    } catch (err) {
      toast(err.message); // e.g. "the link would create a cycle"
    }
    await onChanged(); // also on error: we redraw the real state
  }

  function deleteLink() {
    if (!selectedLink) return;
    const [kind, idText] = selectedLink.split(":");
    const agent = agentById(Number(idText));
    selectedLink = null;
    syncLinkSelection();
    wrap.focus(); // the button gets disabled: keep the focus on the canvas
    if (!agent) return;
    // without a boss, the agent stays detached (it does not automatically become a lead under "You")
    saveLinks(agent, kind === "p" ? UNLINKED : { reviewerId: null });
  }

  // ---------- zoom and pan ----------
  function applyView() {
    if (!fitBox) return;
    const [x, y, w, h] = fitBox;
    const vw = w / zoom, vh = h / zoom;
    // at zoom 1 the graph sits at the top (as before); closer, the center + the offset
    const cx = x + w / 2 + panX, cy = zoom === 1 ? y + vh / 2 + panY : y + h / 2 + panY;
    svgEl.setAttribute("viewBox", `${cx - vw / 2} ${cy - vh / 2} ${vw} ${vh}`);
    zoomLabel.textContent = Math.round(zoom * 100) + "%";
  }
  function setZoom(z) {
    zoom = Math.min(4, Math.max(0.4, z));
    if (Math.abs(zoom - 1) < 0.01) zoom = 1;
    closeMenu();
    applyView();
  }
  // drag on empty space = pan; a click without movement stays a click (deselect, double-click)
  svgEl.addEventListener("pointerdown", (e) => {
    if (e.target !== svgEl || e.button !== 0 || busy) return;
    const start = { x: e.clientX, y: e.clientY, panX, panY };
    const scale = svgEl.viewBox.baseVal.width / (svgEl.clientWidth || 1);
    let moved = false;
    const move = (ev) => {
      const dx = ev.clientX - start.x, dy = ev.clientY - start.y;
      if (!moved && Math.hypot(dx, dy) < DRAG_PX) return;
      moved = true;
      svgEl.classList.add("panning");
      panX = start.panX - dx * scale;
      panY = start.panY - dy * scale;
      applyView();
    };
    const up = () => {
      svgEl.removeEventListener("pointermove", move);
      svgEl.removeEventListener("pointerup", up);
      svgEl.removeEventListener("pointercancel", up);
      svgEl.classList.remove("panning");
    };
    svgEl.setPointerCapture(e.pointerId);
    svgEl.addEventListener("pointermove", move);
    svgEl.addEventListener("pointerup", up);
    svgEl.addEventListener("pointercancel", up);
  });
  // Ctrl/Cmd + wheel = zoom (the plain wheel stays page scrolling)
  svgEl.addEventListener("wheel", (e) => {
    if (!e.ctrlKey && !e.metaKey) return;
    e.preventDefault();
    setZoom(zoom * (e.deltaY < 0 ? 1.1 : 1 / 1.1));
  }, { passive: false });

  // drawTravel: You -> goal -> root -> task -> an agent -> done -> its reviewer -> root -> Done
  function drawTravel() {
    const agents = project.agents || [];
    const byId = new Map(agents.map((a) => [a.id, a]));
    const roots = agents.filter((a) => !a.parentId && !a.detached);
    const root = roots[0];
    const worker = agents.find((a) => a.parentId && byId.get(a.parentId)?.id === root?.id && a.reviewerId) ||
      agents.find((a) => a.parentId === root?.id);
    if (!root || !worker || travelHidden) {
      travel.hidden = !root || !worker;
      travelToggle.textContent = "How a task travels";
      travel.replaceChildren(travelToggle);
      travel.classList.add("collapsed");
      return;
    }
    travel.hidden = false;
    travel.classList.remove("collapsed");
    const chip = (a) => el("span", { class: "travel-chip" }, el("span", { class: "dot", style: `background:${toneOf(a.name, kindOf(a))[0]}` }), a.name);
    const step = (t, cls = "") => el("span", { class: "travel-step " + cls }, t);
    const reviewer = byId.get(worker.reviewerId);
    travelToggle.textContent = "\u00d7";
    travelToggle.setAttribute("aria-label", "Hide");
    travel.replaceChildren(
      el("div", { class: "travel-head" }, el("strong", {}, "How a task travels"), travelToggle),
      el("div", { class: "travel-path" },
        el("span", { class: "travel-chip" }, "You"), step("\u2192 goal \u2192"), chip(root), step("\u2192 task \u2192"), chip(worker), step("\u2192 done \u2192"),
        reviewer ? [chip(reviewer), step("approves \u2192", "ok")] : null,
        chip(root), step("accepts \u2192 Done")),
      el("p", {}, `${reviewer ? "Rejected reviews go back to the assignee with notes. " : ""}Questions go up the solid line; only ${roots.map((a) => a.name).join(", ")} ${roots.length === 1 ? "talks" : "talk"} to you.`),
      el("p", { class: "travel-tip" }, "Drag \u25CF onto an agent to link it, or onto empty space for a new agent under it \u00b7 double-click empty space = detached agent \u00b7 drag empty space to move around."));
  }

  // ---------- events on the canvas ----------
  svgEl.addEventListener("click", (e) => {
    if (e.target === svgEl) { selectedLink = null; syncLinkSelection(); }
  });
  // double-click on empty space: new agent centered at that point
  svgEl.addEventListener("dblclick", (e) => {
    if (e.target !== svgEl) return;
    const p = toSvg(e);
    onCreate({ x: Math.round(p.x - NODE_W / 2), y: Math.round(p.y - NODE_H / 2) }, UNLINKED);
  });
  wrap.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      if (menu) closeMenu();
      else if (wrap.classList.contains("full")) setFull(false);
    } else if ((e.key === "Delete" || e.key === "Backspace") && selectedLink) {
      e.preventDefault();
      deleteLink();
    }
  });

  // flush draws the project held while a drag was active
  function flush() {
    if (busy) return;
    if (pendingProject) { project = pendingProject; pendingProject = null; }
    draw();
  }

  const observer = new ResizeObserver(() => { if (!busy) draw(); });
  observer.observe(wrap);

  return {
    el: wrap,
    render(next, selected) {
      selectedId = selected;
      if (busy || menu) { pendingProject = next; syncSelection(); return; }
      // same data, other selection: we only update the classes
      if (next === project && nodeEls.size) { syncSelection(); return; }
      project = next;
      draw();
    },
    destroy() {
      observer.disconnect();
      document.removeEventListener("keydown", fullEscape);
      document.removeEventListener("pointerdown", outside, true);
      menu?.remove();
    },
  };
}
