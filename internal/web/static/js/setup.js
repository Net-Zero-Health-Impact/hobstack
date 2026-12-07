import { api } from "./api.js";
import { el, field, toast, TOOLS, topbar, effortSelect } from "./ui.js";
import { liveRenderer } from "./live.js";
import { hobstackChat } from "./hobstack-chat.js";
import { loadCategories, categoryInput } from "./category.js";

// The "New project with AI" wizard: 1) folder + description, 2) live analysis,
// 3) the editable proposal, then "Create project".
// The analysis runs on the server: the page can be closed, and #/setup/<id>
// reopens it at the step it reached (the card in Projects leads here).
//
// Folder mode: target = { projectId, folderId } (route #/setup/folder/<p>/<f>,
// or a session that has projectId). The AI reads a folder of an
// existing project and proposes new agents; the existing team does not change.
export async function setupView(root, id, target = null) {
  const info = await api("/api/info");
  let accounts = [];
  try { accounts = await api("/api/accounts"); } catch { /* Default only */ }
  const categories = await loadCategories();
  const form = { workdirs: [""], description: "", model: "sonnet", accountId: 0, category: "" };
  let session = null;   // {id, runId}
  let stream = null;    // the analysis EventSource
  let closed = false;
  // step 3: the HobStack panel lives across rebuilds of the form
  let chat = null;           // hobstackChat instance (null outside step 3)
  let collectCurrent = null; // collectProposal() of the form shown now
  let reviewMain = null;     // main column of step 3 (locked while HobStack works)
  let reviewFm = null;       // the folder section (folder mode) of the form shown
  let formBusy = false;
  const cleanup = () => { closed = true; closeStream(); dropChat(); };

  // the session is loaded before the header: from it we learn whether this is folder mode
  let loadErr = null;
  if (id) {
    try { session = await api(`/api/setup/${id}`); } catch (err) { loadErr = err; }
    if (session?.projectId) target = { projectId: session.projectId, folderId: session.folderId };
  }

  // folder mode: the project (for the existing team) and the analyzed folder
  let project = null, folder = null;
  if (target) {
    try { project = await api(`/api/projects/${target.projectId}`); } catch { /* handled below */ }
    folder = (project?.folders || []).find((f) => f.id === target.folderId) || null;
    if (!folder) {
      toast("The folder no longer exists.");
      location.hash = "#/";
      return cleanup;
    }
  }

  const body = el("div", { class: "wizard" });
  const title = target ? `Set up agents for ${folder.name}` : "New project with AI";
  root.append(
    topbar([["Projects", "#/"], ...(target ? [[project.name, `#/p/${project.id}`]] : []), [title, null]]),
    el("div", { class: "page" },
      el("header", { class: "page-head" },
        el("div", {},
          el("h1", {}, title),
          el("p", { class: "muted" }, target
            ? "An AI reads this folder and proposes agents for it. Your existing team is not changed."
            : "Pick a folder (or describe the project); an AI reads it and proposes the project and the team. You decide what to keep."))),
      body));

  // modelSelect: the recommended models for the analysis
  const modelSelect = () => el("select", { value: form.model },
    (info.models || []).filter((m) => m.group === "latest").map((m) => el("option", { value: m.id }, m.label)));

  // ---------- step 1 ----------
  function stepChoose() {
    if (target) { stepChooseFolder(); return; }
    // folder list: a row with input, "Browse..." and a delete button
    const folderBox = el("div", { class: "folder-rows" });
    const inputs = [];
    const addFolder = (value = "") => {
      const input = el("input", { type: "text", value, placeholder: inputs.length ? "e.g. ~/code/probe-landing" : "e.g. ~/code/shop (optional)" });
      const pick = info.canPickFolder && el("button", { type: "button", class: "btn", onclick: async () => {
        try { const r = await api("/api/pick-folder", { method: "POST" }); if (r?.path) input.value = r.path; } catch (err) { toast(err.message); }
      } }, "Browse...");
      const row = el("div", { class: "input-row" }, input, pick);
      const del = el("button", { type: "button", class: "btn", "aria-label": "Remove folder", onclick: () => {
        inputs.splice(inputs.indexOf(input), 1); row.remove(); syncDel();
      } }, "\u00d7");
      row.append(del);
      input.del = del;
      inputs.push(input);
      folderBox.append(row);
      syncDel();
    };
    const syncDel = () => inputs.forEach((i) => { i.del.hidden = inputs.length === 1; });
    (form.workdirs.length ? form.workdirs : [""]).forEach((v) => addFolder(v));
    const description = el("textarea", { value: form.description, rows: 5, maxlength: 4000,
      placeholder: "What do you want to do? e.g. refactor checkout and add payment tests. Required if you do not pick a folder." });
    const model = modelSelect();
    // the account the analysis runs on; it becomes the created project's account
    const account = accounts.length ? el("select", { value: String(form.accountId) },
      el("option", { value: "0" }, "Default · the logged-in CLI"),
      accounts.map((a) => el("option", { value: String(a.id) }, a.name))) : null;
    const go = el("button", { type: "submit", class: "btn primary" }, "Analyze");
    body.replaceChildren(el("form", { class: "section wizard-step", onsubmit: start },
      el("h2", {}, "1. What to analyze"),
      el("div", { class: "field" },
        el("span", { class: "label" }, "Project folders"),
        folderBox,
        el("div", { class: "actions" }, el("button", { type: "button", class: "btn small", onclick: () => addFolder() }, "+ Add folder")),
        el("span", { class: "hint" }, "The folders are not modified: the AI only reads. Several folders = one project with several parts (e.g. client + landing page). Empty = new project; the folder is created at the end.")),
      field("What do you want to do?", description),
      field("Model for the analysis", model, "Sonnet is a good balance; Haiku is faster."),
      account && field("Claude account", account, "The analysis and the new project's agents run on this account."),
      el("div", { class: "actions" }, go)));

    async function start(e) {
      e.preventDefault();
      Object.assign(form, { workdirs: inputs.map((i) => i.value.trim()).filter(Boolean), description: description.value.trim(), model: model.value, accountId: Number(account?.value || 0) });
      go.disabled = true;
      try {
        await begin();
      } catch (err) {
        toast(err.message);
        go.disabled = false;
      }
    }
  }

  // step 1 in folder mode: the folder is already chosen, the description and the model remain
  function stepChooseFolder() {
    const description = el("textarea", { value: form.description, rows: 5, maxlength: 4000,
      placeholder: "e.g. build and maintain the landing page. Optional." });
    const model = modelSelect();
    const go = el("button", { type: "submit", class: "btn primary" }, "Analyze");
    body.replaceChildren(el("form", { class: "section wizard-step", onsubmit: start },
      el("h2", {}, "1. What to analyze"),
      field("What should these agents do?", description),
      field("Model for the analysis", model, "Sonnet is a good balance; Haiku is faster."),
      el("div", { class: "actions" }, go)));

    async function start(e) {
      e.preventDefault();
      Object.assign(form, { description: description.value.trim(), model: model.value });
      go.disabled = true;
      try {
        await begin();
      } catch (err) {
        toast(err.message);
        go.disabled = false;
      }
    }
  }

  // back: back to step 1; the session stays in Projects until you hide it
  function back() {
    dropChat();
    history.replaceState(null, "", target ? `#/setup/folder/${target.projectId}/${target.folderId}` : "#/setup");
    stepChoose();
  }

  // begin starts a new analysis with the form data. The address becomes
  // #/setup/<id> (without hashchange), so a refresh does not lose the analysis.
  async function begin() {
    dropChat(); // new session: new conversation
    session = target
      ? await api(`/api/projects/${target.projectId}/folders/${target.folderId}/setup`, { method: "POST", body: { description: form.description, model: form.model } })
      : await api("/api/setup", { method: "POST", body: form });
    history.replaceState(null, "", `#/setup/${session.id}`);
    stepAnalyze();
  }

  // ---------- step 2 ----------
  function stepAnalyze() {
    const box = el("div", { class: "live wizard-live" }, el("div", { class: "live-head" }, "The AI is reading the project..."));
    const stopBtn = el("button", { type: "button", class: "btn", onclick: () => api(`/api/setup/${session.id}/stop`, { method: "POST" }).catch((e) => toast(e.message)) }, "Stop");
    body.replaceChildren(el("section", { class: "section wizard-step" },
      el("h2", {}, "2. Analysis"),
      el("p", { class: "hint" }, "You can leave this page: the analysis keeps running and shows up in Projects when it is done."),
      box, el("div", { class: "actions" }, stopBtn)));
    const render = liveRenderer(box);
    stream = new EventSource(`/api/runs/${session.runId}/events`);
    stream.onmessage = (msg) => {
      let ev;
      try { ev = JSON.parse(msg.data); } catch { return; }
      if (ev.type === "app_done") { closeStream(); checkResult(); return; }
      render(ev);
      box.scrollTop = box.scrollHeight;
    };
    stream.onerror = () => { if (stream?.readyState === EventSource.CLOSED) { closeStream(); checkResult(); } };
  }

  function closeStream() { stream?.close(); stream = null; }

  // checkResult: the server's finish() can come right after app_done
  async function checkResult(tries = 0) {
    if (closed) return;
    let s;
    try { s = await api(`/api/setup/${session.id}`); } catch (err) { toast(err.message); stepChoose(); return; }
    if (s.status === "running" && tries < 20) { setTimeout(() => checkResult(tries + 1), 250); return; }
    if (s.status === "ready") { session = s; stepReview(s.proposal); return; }
    stepFailed(s);
  }

  function stepFailed(s) {
    body.replaceChildren(el("section", { class: "section wizard-step" },
      el("h2", {}, s.status === "stopped" ? "Analysis stopped" : "Analysis failed"),
      s.error && el("p", { class: "err" }, s.error),
      el("div", { class: "actions" },
        el("button", { type: "button", class: "btn", onclick: back }, "Back"),
        el("button", { type: "button", class: "btn primary", onclick: async () => {
          const old = session.id;
          try {
            await begin();
            api(`/api/setup/${old}`, { method: "DELETE" }).catch(() => {}); // the old card is no longer needed
          } catch (err) { toast(err.message); }
        } }, "Retry"))));
  }

  // ---------- step 3 ----------
  function stepReview(p) {
    const name = el("input", { type: "text", value: p.name, maxlength: 80 });
    const goal = el("textarea", { value: p.goal, rows: 3 });
    const context = el("textarea", { value: p.context, rows: 8 });
    // the category does not come from the analyst; form.category keeps it across rebuilds of step 3
    const category = categoryInput(form.category, categories, (v) => { form.category = v; });
    const tree = el("pre", { class: "wizard-tree" });
    // folder mode: the own sections (the folder, its context) and the existing team
    const fm = target ? reviewFolderSection(p) : null;
    // the names of the existing agents (lowercase -> written name), possible bosses/reviewers
    const existing = new Map(target ? (project.agents || []).map((a) => [a.name.toLowerCase(), a.name]) : []);
    // folders: the editable fields of each proposed folder (in folder mode they do not
    // exist: the new agents all work in the analyzed folder)
    const folders = target ? [] : (p.folders || []).map((f) => ({
      path: f.path,
      name: el("input", { type: "text", value: f.name, maxlength: 40 }),
      context: el("textarea", { value: f.context || "", rows: 3 }),
    }));
    const many = folders.length > 1;
    const folderIndex = (name) => Math.max(0, (p.folders || []).findIndex((f) => f.name.toLowerCase() === (name || "").toLowerCase()));
    // one row per proposed agent, with references to the inputs
    const rows = p.agents.map((a) => {
      const r = {
        include: el("input", { type: "checkbox", checked: true }),
        name: el("input", { type: "text", value: a.name, maxlength: 40 }),
        role: el("input", { type: "text", value: a.role, maxlength: 80 }),
        model: el("select", { value: a.model }, (info.models || []).map((m) => el("option", { value: m.id }, m.label))),
        effort: effortSelect(info.efforts, a.effort),
        resp: el("textarea", { value: a.responsibilities, rows: 2 }),
        // null (not false) with a single folder: r.folder?.x only guards null/undefined
        folder: many ? el("select", { value: String(folderIndex(a.folder)) },
          folders.map((f, i) => el("option", { value: i }, f.name.value))) : null,
        parent: el("select", {}), reviewer: el("select", {}),
        parentName: a.reportsTo || "", reviewerName: a.reviewedBy || "",
        oldName: a.name, // the name before a rename (for the others' links)
        background: el("textarea", { value: a.background || "", rows: 4 }),
        instructions: el("textarea", { value: a.instructions || "", rows: 4 }),
        doneDef: el("textarea", { value: a.doneDef || "", rows: 3 }),
        tools: TOOLS.map((t) => ({ id: t.id, box: el("input", { type: "checkbox", checked: (a.tools || []).includes(t.id) }), label: t.label })),
      };
      r.el = el("div", { class: "wizard-agent" },
        el("label", { class: "check wizard-include" }, r.include, el("strong", {}, "Include")),
        el("div", { class: "row" }, field("Name", r.name), field("Role", r.role)),
        el("div", { class: "row" }, field("Model", r.model), field("Effort", r.effort)),
        field("Takes", r.resp),
        el("div", { class: "row" }, field("Reports to", r.parent), field("Reviewed by", r.reviewer)),
        r.folder && el("div", { class: "row" }, field("Folder", r.folder)),
        el("div", { class: "field" }, el("span", { class: "label" }, "Tools"),
          el("div", { class: "wizard-tools" }, r.tools.map((t) => el("label", { class: "check" }, t.box, t.label)))),
        el("details", {}, el("summary", {}, "Prompt"),
          field("Background", r.background), field("Instructions", r.instructions), field("Definition of done", r.doneDef)));
      return r;
    });

    // the boss/reviewer selects contain only the included agents; an agent that is removed
    // sends its children to its boss (as on delete), and the reviewer becomes nobody
    // parentName/reviewerName: the desired links (from the proposal, selects, renames).
    // effParent/effReviewer: the effective links, computed here from the desired ones and from
    // the ticks. An unticked agent sends its children to its boss, and those it reviewed
    // are left without a reviewer; on re-tick everything comes back, since the desired ones do not change.
    function sync() {
      const included = rows.filter((r) => r.include.checked);
      const byName = new Map(rows.map((r) => [r.name.value.trim().toLowerCase(), r]));
      for (const r of rows) {
        r.el.classList.toggle("excluded", !r.include.checked);
        // we climb over the unticked new agents; want = the name we reached. If it is not
        // a new agent, it may be one from the existing team (folder mode).
        let want = r.parentName;
        let boss = byName.get(want.toLowerCase());
        for (let i = 0; boss && !boss.include.checked && i < rows.length; i++) {
          want = boss.parentName;
          boss = byName.get(want.toLowerCase());
        }
        const rev = byName.get(r.reviewerName.toLowerCase());
        r.effParent = boss ? (boss !== r && boss.include.checked ? boss.name.value.trim() : "")
          : existing.get(want.toLowerCase()) || "";
        r.effReviewer = rev ? (rev !== r && rev.include.checked ? rev.name.value.trim() : "")
          : existing.get(r.reviewerName.toLowerCase()) || "";
        // options: the included new agents, then (folder mode) the "Existing team" group
        const opts = (first) => [el("option", { value: "" }, first),
          ...included.filter((o) => o !== r).map((o) => el("option", { value: o.name.value.trim() }, o.name.value.trim())),
          ...(existing.size ? [el("optgroup", { label: "Existing team" },
            [...existing.values()].map((n) => el("option", { value: n }, n)))] : [])];
        r.parent.replaceChildren(...opts("You"));
        r.parent.value = r.effParent;
        r.reviewer.replaceChildren(...opts("nobody"));
        r.reviewer.value = r.effReviewer;
      }
      drawTree(included);
    }
    function drawTree(included) {
      const lines = ["You"];
      const seen = new Set(); // guard: two agents with the same name would make a loop
      // the children of parent: the included agents with that effective boss ("" = the roots, under You)
      const walk = (parent, depth) => {
        for (const r of included.filter((x) => x.effParent.toLowerCase() === parent.toLowerCase())) {
          if (seen.has(r)) continue;
          seen.add(r);
          lines.push("  ".repeat(depth) + "\u2514 " + r.name.value.trim() + (r.role.value ? " \u00b7 " + r.role.value : "") +
            (many ? "  [" + folders[Number(r.folder.value)].name.value.trim() + "]" : "") +
            (r.effReviewer ? "  (reviewed by " + r.effReviewer + ")" : ""));
          walk(r.name.value.trim(), depth + 1);
        }
      };
      walk("", 1);
      // folder mode: the new agents that report to an existing agent, under it
      const bosses = new Set(included.map((r) => r.effParent).filter((n) => existing.has(n.toLowerCase())));
      for (const b of bosses) {
        lines.push("  \u2514 " + b + "  (existing)");
        walk(b, 2);
      }
      tree.textContent = lines.join("\n");
    }
    for (const r of rows) {
      r.include.addEventListener("change", sync);
      r.parent.addEventListener("change", () => { r.parentName = r.parent.value; sync(); });
      r.reviewer.addEventListener("change", () => { r.reviewerName = r.reviewer.value; sync(); });
      r.name.addEventListener("change", () => {
        // a rename keeps the others' links to this agent. An empty name
        // is not a rename: otherwise "" would match all roots and all those without a reviewer.
        const old = r.oldName, now = r.name.value.trim();
        if (!now) { sync(); return; }
        if (old && old !== now) {
          for (const o of rows) {
            if (o.parentName.toLowerCase() === old.toLowerCase()) o.parentName = now;
            if (o.reviewerName.toLowerCase() === old.toLowerCase()) o.reviewerName = now;
          }
        }
        r.oldName = now;
        sync();
      });
      r.role.addEventListener("input", () => drawTree(rows.filter((x) => x.include.checked)));
      r.folder?.addEventListener("change", () => drawTree(rows.filter((x) => x.include.checked)));
    }
    // a folder's name changes: the labels in the agents' selects follow it
    folders.forEach((f, i) => f.name.addEventListener("input", () => {
      for (const r of rows) if (r.folder) r.folder.options[i].textContent = f.name.value;
      drawTree(rows.filter((x) => x.include.checked));
    }));

    const createBtn = el("button", { type: "button", class: "btn primary", onclick: create }, target ? "Add agents" : "Create project");
    const folderEls = folders.map((f) => el("div", { class: "folder-row" },
      el("div", { class: "row" }, field("Name", f.name), el("div", { class: "field" }, el("span", { class: "label" }, "Path"), el("code", {}, f.path || "new folder"))),
      field("Context for this folder", f.context)));
    // two columns: the proposal (with the final buttons) and the HobStack panel
    const main = el("div", { class: "wizard-review wizard-main" },
      fm ? fm.sections : null,
      fm ? null : el("section", { class: "section" },
        el("h2", {}, "3. Proposal"),
        field("Name", name), field("Category \u00b7 groups projects in the list", category.el), field("Goal", goal), field("Shared context", context),
        p.rationale && el("div", { class: "field" }, el("span", { class: "label" }, "Why this team"), el("p", { class: "muted" }, p.rationale))),
      folders.length > 0 && el("section", { class: "section" },
        el("h2", {}, many ? "Folders" : "Folder"),
        folderEls),
      el("section", { class: "section" },
        el("div", { class: "section-head" }, el("h2", {}, "Team"), el("span", { class: "hint" }, "Uncheck what you do not want; you can also adjust the links on the canvas after creation.")),
        tree, rows.map((r) => r.el)),
      el("div", { class: "actions wizard-actions" },
        el("button", { type: "button", class: "btn", onclick: back }, "Back"),
        el("span", { class: "grow" }), createBtn));
    const side = el("aside", { class: "wizard-side" });
    body.replaceChildren(el("div", { class: "wizard-review-cols" }, main, side));
    sync();

    collectCurrent = collectProposal;
    reviewMain = main;
    reviewFm = fm;
    main.inert = formBusy;
    // the panel is created only once; on rebuild it is only moved into the new column
    if (!chat) {
      chat = hobstackChat({ session, appName: info.name, folderMode: Boolean(target),
        collect: () => collectCurrent(), onChanged: rebuild, onBusy: setFormBusy });
    }
    side.append(chat.el);

    // the folder's effective name, as in the backend: the written name, otherwise the last
    // path segment, otherwise "Main". The same name works for the folder and the agents.
    function folderName(f) {
      const typed = f.name.value.trim();
      if (typed) return typed;
      const last = (f.path || "").split(/[\\/]/).filter(Boolean).pop();
      return last || "Main";
    }

    // collectProposal: the current proposal from the form. Used by Create / Add agents
    // and the chat with HobStack (which also receives the manual edits).
    function collectProposal() {
      const agents = rows.filter((r) => r.include.checked).map((r) => ({
        name: r.name.value.trim(), role: r.role.value.trim(), model: r.model.value, effort: r.effort.value,
        responsibilities: r.resp.value, reportsTo: r.effParent, reviewedBy: r.effReviewer,
        background: r.background.value, instructions: r.instructions.value, doneDef: r.doneDef.value,
        tools: r.tools.filter((t) => t.box.checked).map((t) => t.id),
        folder: r.folder ? folderName(folders[Number(r.folder.value)]) : "",
      }));
      if (fm) {
        // folder mode: the existing project, only the analyzed folder, with the context from the form
        return { name: project.name, goal: "", context: "", rationale: p.rationale || "",
          folders: [{ path: folder.path, name: folder.name, context: fm.ctxArea.value }], agents };
      }
      return { name: name.value, goal: goal.value, context: context.value, rationale: p.rationale || "",
        folders: folders.map((f) => ({ path: f.path, name: folderName(f), context: f.context.value })), agents };
    }

    async function create() {
      const proposal = collectProposal();
      createBtn.disabled = true;
      try {
        if (fm) { await createInFolder(proposal, fm); return; }
        const proj = await api("/api/projects/setup", { method: "POST", body: {
          setupId: session?.id, workdir: form.workdirs[0] || "", proposal, accountId: form.accountId || 0,
          category: category.input.value.trim(),
        } });
        location.hash = `#/p/${proj.id}/team`;
      } catch (err) {
        toast(err.message);
        createBtn.disabled = false;
      }
    }

    // to highlight the changes after a rebuild (see rebuild)
    return { rows, folderEls: fm ? [fm.row] : folderEls, fm };
  }

  // reviewFolderSection: in folder mode, the sections above the team:
  // the motivation (if any) and the analyzed folder, with the proposed context.
  function reviewFolderSection(p) {
    const ctxArea = el("textarea", { value: p.folders?.[0]?.context || "", rows: 6 });
    const hasCtx = Boolean((folder.context || "").trim());
    // a folder without context gets it by default; one with context keeps it
    const updateCtx = el("input", { type: "checkbox", checked: !hasCtx });
    // editing the context ticks the option by itself, otherwise the changes would be lost
    ctxArea.addEventListener("input", () => { updateCtx.checked = true; }, { once: true });
    const row = el("div", { class: "folder-row" },
      el("div", { class: "row" },
        el("div", { class: "field" }, el("span", { class: "label" }, "Name"), el("strong", {}, folder.name)),
        el("div", { class: "field" }, el("span", { class: "label" }, "Path"), el("code", {}, folder.path))),
      field("Context for this folder", ctxArea),
      el("label", { class: "check" }, updateCtx, "Update folder context"),
      hasCtx ? el("span", { class: "hint" }, "Current context is kept unless you tick this.") : null);
    const sections = [
      p.rationale ? el("section", { class: "section" },
        el("h2", {}, "3. Proposal"),
        el("div", { class: "field" }, el("span", { class: "label" }, "Why these agents"), el("p", { class: "muted" }, p.rationale))) : null,
      el("section", { class: "section" },
        el("h2", {}, "Folder"),
        row),
    ];
    return { sections, ctxArea, updateCtx, row };
  }

  // setFormBusy locks the main column while HobStack works (inert: no click,
  // no focus, no typing), so edits are not lost on rebuild.
  function setFormBusy(on) {
    formBusy = on;
    if (reviewMain) reviewMain.inert = on;
  }

  // dropChat closes the HobStack panel (leaving step 3 or a new session)
  function dropChat() {
    chat?.destroy();
    chat = null;
    collectCurrent = null;
    reviewMain = null;
    reviewFm = null;
    formBusy = false;
  }

  // rebuild remakes the form from the new proposal (HobStack changed it or Undo),
  // keeping the chat panel, and highlights the new or changed agents for a few seconds.
  function rebuild(s) {
    const before = collectCurrent ? collectCurrent() : null;
    const prevUpdateCtx = reviewFm ? reviewFm.updateCtx.checked : false;
    session = s;
    const view = stepReview(s.proposal);
    if (!before) return;
    const after = collectCurrent();
    // agents by name (lowercase) -> serialized fields. Both sides go through
    // collectProposal, so the links and folders are normalized the same way.
    const old = new Map(before.agents.map((a) => [a.name.toLowerCase(), agentKey(a)]));
    const changed = [];
    // after the rebuild all agents are ticked: after.agents[i] corresponds to rows[i]
    after.agents.forEach((a, i) => {
      if (old.get(a.name.toLowerCase()) !== agentKey(a)) changed.push(view.rows[i].el);
    });
    after.folders.forEach((f, i) => {
      const b = before.folders[i];
      if (view.folderEls[i] && (!b || b.name !== f.name || b.context !== f.context)) changed.push(view.folderEls[i]);
    });
    if (view.fm) {
      // the context changed by HobStack (on request) is applied; the user's tick stays
      const ctxChanged = (before.folders[0]?.context || "") !== (after.folders[0]?.context || "");
      view.fm.updateCtx.checked = view.fm.updateCtx.checked || Boolean(prevUpdateCtx) || ctxChanged;
    }
    if (!changed.length) return;
    changed.forEach((e) => e.classList.add("changed"));
    setTimeout(() => changed.forEach((e) => e.classList.remove("changed")), 4000);
    changed[0].scrollIntoView({ behavior: "smooth", block: "center" });
  }

  // createInFolder: adds the new agents to the existing project, in the analyzed folder
  async function createInFolder(proposal, fm) {
    await api(`/api/projects/${project.id}/agents/setup`, { method: "POST", body: {
      setupId: session?.id, folderId: folder.id, updateContext: fm.updateCtx.checked, proposal,
    } });
    location.hash = `#/p/${project.id}/team`;
  }

  if (id) {
    if (loadErr) {
      toast(loadErr.message);
      history.replaceState(null, "", "#/setup");
      stepChoose();
      return cleanup;
    }
    Object.assign(form, { workdirs: session.workdirs || [], description: session.description, model: session.model || form.model, accountId: session.accountId || 0 });
    if (session.status === "running") stepAnalyze();
    else if (session.status === "ready") stepReview(session.proposal);
    else stepFailed(session);
  } else {
    stepChoose();
  }
  return cleanup;
}

// agentKey: an agent's fields from the proposal, serialized for comparison
function agentKey(a) {
  return JSON.stringify([a.role, a.model, a.responsibilities, (a.reportsTo || "").toLowerCase(),
    (a.reviewedBy || "").toLowerCase(), a.background, a.instructions, a.doneDef,
    [...(a.tools || [])].sort(), (a.folder || "").toLowerCase()]);
}
