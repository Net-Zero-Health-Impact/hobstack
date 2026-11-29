import { api } from "./api.js";
import { el, toast } from "./ui.js";
import { liveRenderer } from "./live.js";

// hobstackChat: the chat panel with HobStack at step 3 of the wizard.
// The user asks for changes; HobStack (the analyst, resumed with --resume) updates
// the proposal in the session directly, and setup.js rebuilds the form through onChanged.
//
//   session    the setup session (id, chat, busy, chatRunId, version)
//   appName    the app's name from /api/info ("HobStack")
//   folderMode true in "Set up agents with AI" (new agents only)
//   collect()  the current proposal from the form (the same as for Create / Add agents)
//   onChanged(session)  called when the proposal's version grew or after Undo
//   onBusy(bool)        called when HobStack starts / finishes (setup.js locks the form)
//
// Returns { el, destroy() }. The element can be moved to another
// part of the page (setup.js moves it when rebuilding the form): the conversation and
// the stream in progress stay, because the instance is the same.
export function hobstackChat({ session, appName, folderMode, collect, onChanged, onBusy = () => {} }) {
  const name = capitalize(appName || "HobStack");
  const id = session.id;
  let version = session.version || 0; // the last version of the proposal seen by the page
  let chat = session.chat || [];
  let undoable = false;  // HobStack's last answer changed the proposal
  let busy = false;
  let stream = null;     // the EventSource of the chat run
  let live = null;       // the live box "<Name> is working..."
  let destroyed = false;

  const intro = "I proposed this team. Tell me what to change: add or remove agents, rename them, rewrite instructions or context." +
    (folderMode ? " I only add new agents here; your existing team stays as it is." : "");
  const thread = el("div", { class: "fc-thread" });
  const input = el("textarea", { rows: 2, maxlength: 4000, placeholder: `Ask ${name} for a change...` });
  const sendBtn = el("button", { type: "submit", class: "btn primary" }, "Send");
  // Enter sends, Shift+Enter makes a new line (isComposing: IME keyboards)
  input.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(); }
  });
  const root = el("div", { class: "hobstack-chat" },
    el("div", { class: "fc-head" }, name),
    thread,
    el("form", { onsubmit: (e) => { e.preventDefault(); send(); } }, input, sendBtn));

  // draw redraws the conversation from `chat`; the live box (if there is one) stays at the end
  function draw() {
    const msgs = chat.map((m, i) => {
      const role = m.role === "user" || m.role === "hobstack" ? m.role : "event";
      const undo = undoable && i === chat.length - 1 && !busy
        ? el("div", { class: "fc-undo" }, el("button", { type: "button", class: "btn small", onclick: undoLast }, "Undo"))
        : null;
      return el("div", { class: `fc-msg ${role}` }, m.text, undo);
    });
    thread.replaceChildren(el("div", { class: "fc-msg hobstack" }, intro), ...msgs, ...(live ? [live] : []));
    thread.scrollTop = thread.scrollHeight;
  }

  function setBusy(on) {
    busy = on;
    input.disabled = on;
    sendBtn.disabled = on;
    onBusy(on);
  }

  async function send() {
    const message = input.value.trim();
    if (!message || busy) return;
    setBusy(true);
    let s;
    try {
      s = await api(`/api/setup/${id}/chat`, { method: "POST", body: { message, proposal: collect() } });
      if (!s) s = await api(`/api/setup/${id}`); // guard: response without a body
    } catch (err) {
      toast(err.message);
      // the server may have got to add the message and a "failed" event: we rebuild the conversation
      try { chat = (await api(`/api/setup/${id}`))?.chat || chat; } catch { /* stays as it was */ }
      draw();
      setBusy(false);
      return; // the text stays in the field, it can be resent
    }
    input.value = "";
    undoable = false;
    chat = s.chat || chat;
    if (s.busy && s.chatRunId) follow(s.chatRunId);
    else finish();
  }

  // follow shows the chat run's live activity, until app_done
  function follow(runId) {
    closeStream();
    const stopBtn = el("button", { type: "button", class: "btn small", onclick: () => {
      api(`/api/setup/${id}/stop`, { method: "POST" }).catch((err) => toast(err.message));
    } }, "Stop");
    live = el("div", { class: "live fc-live" },
      el("div", { class: "live-head" }, `${name} is working...`, " ", stopBtn));
    const render = liveRenderer(live);
    draw();
    stream = new EventSource(`/api/runs/${runId}/events`);
    stream.onmessage = (msg) => {
      let ev;
      try { ev = JSON.parse(msg.data); } catch { return; }
      if (ev.type === "app_done") { closeStream(); finish(); return; }
      render(ev);
      thread.scrollTop = thread.scrollHeight;
    };
    stream.onerror = () => { if (stream?.readyState === EventSource.CLOSED) { closeStream(); finish(); } };
  }

  function closeStream() { stream?.close(); stream = null; }

  // finish: like checkResult from setup.js, the server's end can come right after app_done
  async function finish(tries = 0) {
    if (destroyed) return;
    let s;
    try { s = await api(`/api/setup/${id}`); } catch (err) {
      toast(err.message);
      live = null;
      draw();
      setBusy(false);
      return;
    }
    if (destroyed) return;
    if (s.busy && tries < 20) { setTimeout(() => finish(tries + 1), 250); return; }
    if (s.busy && s.chatRunId) { follow(s.chatRunId); return; } // still working: the stream broke, we resume it
    live = null;
    chat = s.chat || chat;
    busy = false; // Undo appears in draw only when it is not working
    if (s.version > version) {
      version = s.version;
      undoable = true;
      onChanged(s); // the form is rebuilt; the panel is moved to the new column
    }
    draw();
    setBusy(false);
    input.focus();
  }

  async function undoLast() {
    if (busy) return;
    setBusy(true);
    try {
      const s = await api(`/api/setup/${id}/undo`, { method: "POST" });
      version = s.version;
      chat = s.chat || chat;
      undoable = false;
      onChanged(s);
    } catch (err) {
      toast(err.message);
    }
    draw();
    setBusy(false);
  }

  draw();
  // when the page is reopened: a chat run in progress resumes live
  if (session.busy && session.chatRunId) {
    setBusy(true);
    follow(session.chatRunId);
  }

  return {
    el: root,
    destroy() { destroyed = true; closeStream(); root.remove(); },
  };
}

function capitalize(s) {
  return s.charAt(0).toUpperCase() + s.slice(1);
}
