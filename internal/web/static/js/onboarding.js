// onboarding.js: the intro shown on the first start (a few steps in a modal, skippable) and the tip card shown
// the first time each page is opened ("Got it" hides it for good). Settings > App "Show tips again" resets both.
// The texts live here, next to their page keys (onboarding-logic.js pageKey), so they are easy to edit.
import { el } from "./ui.js";
import { pageKey, parseSeen, withSeen } from "./onboarding-logic.js";

const INTRO_KEY = "hobstack-intro-done"; // "1" once the intro was closed
const SEEN_KEY = "hobstack-tips-seen";   // JSON list of the page keys whose tip was closed

const mod = /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘" : "Ctrl+";

const INTRO = [
  { title: "Welcome to HobStack",
    text: ["HobStack runs a team of Claude Code agents on your own code, on this machine.",
      "You give the work; the agents plan it, write it, check it and report back. You decide what is done."] },
  { title: "A project is folders and a team",
    text: ["Each project points at one or more folders. Each agent works in its own folder and can read the others.",
      "The team is a tree: the lead at the top talks to you and splits the work between the agents under it."] },
  { title: "The board",
    text: ["Every piece of work is a task: Queued, In progress, Review, Done.",
      "Write a task with + Task, or just tell the lead in chat what you want. Click a task to see its history, files and changes."] },
  { title: "Needs you",
    text: ["When an agent has a question, needs an approval or is stuck, it shows up in Needs you, the first column on the board.",
      "That is the one place to check. HobStack can also send a system notification."] },
  { title: "Moving around",
    text: [`${mod}K jumps to any project or task, or sends a message to the lead when nothing matches.`,
      "Each project you open gets a tab at the top. Instructions holds the project's brief, folders and settings."] },
];

const TIPS = {
  projects: ["Your projects", "Each row is a project with its team. Set up a new one with AI: it reads your folder and proposes the team. The dot shows which projects are working; the amber number, what needs you."],
  new: ["New project", "Pick the folders and write a short brief. You can add agents after, or let AI propose the team from the folder instead."],
  setup: ["Set up with AI", "An analyst reads the folder (read-only) and proposes the project, its context and the team. Change anything before you create it; the HobStack panel changes the proposal on request."],
  "project-edit": ["Instructions", "The brief and the folders every agent sees, how the team works (autonomy, sessions), linked projects, command rules and what this project takes from the Library. Save sends all the form tabs."],
  "new-agent": ["New agent", "Describe the role and AI drafts the rest. The lead decides what goes to this agent; its tools decide what it may do (write files, run commands, install packages)."],
  tasks: ["The board", "Tasks move from Queued to Done by themselves. Needs you, on the left, is where agents wait for you. Drag a card to move it; click it for the whole story."],
  team: ["The team", "The lead at the top talks to you and splits the work. Drag between agents to change who reports to whom; click an agent for its chat and settings."],
  files: ["Files", "Files you keep for the whole project; every agent can read them. Task deliverables stay on their task, in its Files tab."],
  memory: ["Memory", "Facts and decisions the agents saved, so a new session does not start from zero. Lock an entry to stop agents from changing it."],
  map: ["Map", "Diagrams of how the project works, drawn by AI from the code. Click a box with a file to open the code; Refresh when the code has moved on."],
  brainstorm: ["Brainstorm", "Ask a question and each agent answers with an idea, a wild one or a question back. Combine two ideas, then send the one you pick to the lead."],
  stats: ["Stats", "What the team spent, how long tasks take, how often work is sent back, and how much of your Claude limit is left."],
  library: ["Library", "Tools, skills and MCP servers you reuse across projects. Turn them on per project in its Instructions, or make one a default for all."],
  "library-item": ["Library item", "Its versions, where it is used and its keys. A published version is fixed; a new one goes to the projects that take the latest."],
  settings: ["Settings", "Pick a section on the left: how the app starts and looks, notifications, the Claude accounts your projects run on, command rules for all projects and updates."],
};

function read(key) { try { return localStorage.getItem(key); } catch { return "1"; } }
function write(key, value) { try { localStorage.setItem(key, value); } catch { /* no storage */ } }

function introDone() { return read(INTRO_KEY) === "1"; }
function seen() {
  const raw = read(SEEN_KEY);
  return raw === "1" ? null : parseSeen(raw); // null = no storage: everything counts as seen
}

// placeTip: the tip card of the page at hash, at the top of the page in box (the route's container).
// Removes the card of the previous page (a project's sections change without a new box).
export function placeTip(box, hash) {
  if (!box) return;
  for (const old of box.querySelectorAll(".page-tip")) old.remove();
  if (!introDone() || document.querySelector(".intro-overlay")) return;
  const key = pageKey(hash);
  const list = seen();
  if (!key || !TIPS[key] || !list || list.includes(key)) return;
  // inside the page's own container; the Library list redraws its .page (and the item page is a grid), so there
  // the card goes just before it
  const inside = box.querySelector(".ws-main") || box.querySelector(".page:not(.lib-page), .settings-page");
  const before = inside ? null : box.querySelector(".lib-page, .lib-item");
  if (!inside && !before) return;
  const [title, text] = TIPS[key];
  const card = el("section", { class: "page-tip", role: "note" },
    el("div", { class: "page-tip-text" }, el("strong", {}, title), el("p", {}, text)),
    el("button", { type: "button", class: "btn small", onclick: () => {
      write(SEEN_KEY, JSON.stringify(withSeen(seen() || [], key)));
      card.remove();
    } }, "Got it"));
  if (inside) inside.prepend(card);
  else { card.classList.add("outside"); before.before(card); }
}

function currentBox() { return document.getElementById("view")?.lastElementChild || null; }

// maybeShowIntro: the intro on the Projects page, once, never over the Claude setup page or the update window.
export function maybeShowIntro() {
  if (introDone() || !/^#?\/?$/.test(location.hash || "#/")) return;
  if (document.querySelector(".cs-overlay, .upd-overlay")) return; // also an intro already open (.upd-overlay.intro-overlay)
  let step = 0;
  const box = el("div", { class: "upd-box intro-card", role: "dialog", "aria-modal": "true", "aria-label": "Welcome to HobStack" });
  const overlay = el("div", { class: "upd-overlay intro-overlay", onclick: (e) => { if (e.target === overlay) close(); } }, box);
  const onKey = (e) => {
    if (e.target?.closest?.(".omni")) return;
    if (e.key === "Escape") { e.stopPropagation(); close(); }
    else if (e.key === "ArrowRight" && step < INTRO.length - 1) { step++; draw(); }
    else if (e.key === "ArrowLeft" && step > 0) { step--; draw(); }
  };
  // the page changed under the intro (a tab shortcut, the ⌘K field): it goes away and comes back on the next #/
  const onHash = () => { if (!/^#?\/?$/.test(location.hash || "#/")) { detach(); overlay.remove(); } };
  function detach() {
    document.removeEventListener("keydown", onKey, true);
    window.removeEventListener("hashchange", onHash);
  }
  function close(then) {
    write(INTRO_KEY, "1");
    detach();
    overlay.remove();
    if (then) location.hash = then;
    else placeTip(currentBox(), location.hash);
  }
  function draw() {
    const s = INTRO[step];
    const last = step === INTRO.length - 1;
    box.replaceChildren(
      el("div", { class: "upd-head" }, el("h2", {}, s.title),
        el("button", { type: "button", class: "btn small ghost", onclick: () => close() }, last ? "Close" : "Skip")),
      ...s.text.map((t) => el("p", {}, t)),
      el("div", { class: "intro-foot" },
        el("div", { class: "intro-dots", "aria-label": `Step ${step + 1} of ${INTRO.length}` },
          INTRO.map((_, i) => el("span", { class: i === step ? "on" : "" }))),
        el("div", { class: "upd-actions" },
          step > 0 && el("button", { type: "button", class: "btn small", onclick: () => { step--; draw(); } }, "Back"),
          last
            ? [el("button", { type: "button", class: "btn small", onclick: () => close() }, "I'll look around"),
              el("button", { type: "button", class: "btn small primary", onclick: () => close("#/setup") }, "Set up a project with AI")]
            : el("button", { type: "button", class: "btn small primary", onclick: () => { step++; draw(); } }, "Next"))));
    box.querySelector(".btn.primary")?.focus();
  }
  document.addEventListener("keydown", onKey, true);
  window.addEventListener("hashchange", onHash);
  document.body.append(overlay);
  draw();
}

// resetOnboarding: Settings > App "Show tips again".
export function resetOnboarding() {
  try { localStorage.removeItem(INTRO_KEY); localStorage.removeItem(SEEN_KEY); } catch { /* no storage */ }
}
