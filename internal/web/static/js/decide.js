import { el } from "./ui.js";

// Quick reasons for Send back: a click adds the text to the "Anything to add?" field.
export const QUICK_REASONS = ["Missing tests", "Doesn't match the mockup", "Needs more work", "Wrong approach"];

// The maximum length of the "Other" answer (the same limit as on the server).
const MAX_OTHER = 300;

// collectAnswers: the answers to send, only for the unanswered questions.
// state: Map id -> { choices: [], other: "" } (what the user chose on the page).
// Choices keep the options' order, unknown ones are ignored, with multi: false one is kept;
// questions without choices and without other are left out (they stay open).
export function collectAnswers(decisions, state) {
  const out = [];
  for (const d of decisions || []) {
    if (d.answeredAt) continue;
    const s = state.get(d.id);
    if (!s) continue;
    let choices = (d.options || []).filter((o) => (s.choices || []).includes(o));
    if (!d.multi) choices = choices.slice(0, 1);
    const other = (s.other || "").trim();
    if (!choices.length && !other) continue;
    out.push({ id: d.id, choices, other });
  }
  return out;
}

// appendReason: adds the reason at the end of the text, on a new line.
export function appendReason(text, reason) {
  const base = (text || "").replace(/\s+$/, "");
  return base ? `${base}\n${reason}` : reason;
}

// decideBox: the Decide section (the unanswered questions, with radio / checkbox options and "Other...")
// and the action area (note, quick reasons, Accept / Send back).
// - decisions: data.decisions from GET /api/tasks/{id}; those already answered are not shown.
// - onSubmit(action, feedback, answers) -> Promise<bool>; action = "accept" | "send_back".
// - hint: the text above the buttons ("You decide this task.").
// - note: the note's initial text (kept when the box is rebuilt).
// - ask: optional { name, onAsk(text) -> Promise<bool> }: the "Ask <name>" button sends the note as a question
//   only to the assignee (a comment), without Send back: the task stays at the decision and the reviewer is not woken.
// Choices stay on the page until Accept / Send back (they are not saved on every click).
// Returns { el, actions, answers(), note(), dirty() }; el is null when there are no open questions.
export function decideBox({ decisions, onSubmit, hint = "", note = "", ask = null }) {
  const open = (decisions || []).filter((d) => !d.answeredAt);
  const state = new Map(); // id -> { choices, other }
  const get = (id) => {
    if (!state.has(id)) state.set(id, { choices: [], other: "" });
    return state.get(id);
  };

  const questions = open.map((d, i) => {
    const name = `decide-${d.id}`;
    const opts = (d.options || []).map((o) => {
      const input = el("input", { type: d.multi ? "checkbox" : "radio", name, value: o, onchange: () => {
        const s = get(d.id);
        if (!d.multi) s.choices = input.checked ? [o] : [];
        else if (input.checked) s.choices = [...s.choices.filter((c) => c !== o), o];
        else s.choices = s.choices.filter((c) => c !== o);
      } });
      return el("label", { class: "decide-opt" }, input, el("span", {}, o));
    });
    const other = el("input", { type: "text", class: "decide-other", maxlength: MAX_OTHER, placeholder: "Other...",
      "aria-label": `Other answer to question ${i + 1}`, oninput: () => { get(d.id).other = other.value; } });
    return el("fieldset", { class: "decide-q" },
      el("legend", {}, el("span", { class: "decide-num" }, `${i + 1}`), el("span", {}, d.question)),
      el("div", { class: "decide-meta" }, d.askedBy ? `Asked by ${d.askedBy}` : "",
        d.multi ? el("span", { class: "decide-multi" }, "Pick any") : null),
      el("div", { class: "decide-opts" }, opts), other);
  });
  const box = open.length ? el("section", { class: "decide" },
    el("div", { class: "decide-head" }, el("span", { class: "dot", style: "background:var(--amber)" }),
      el("strong", {}, "Decide"),
      el("span", { class: "hint" }, `${open.length === 1 ? "1 question" : `${open.length} questions`} waiting for your answer. Your answers go out with Accept or Send back.`)),
    questions) : null;

  // action area
  const noteInput = el("textarea", { rows: 2, class: "decide-note", placeholder: "Anything to add?", "aria-label": "Anything to add?" });
  noteInput.value = note;
  const reasons = QUICK_REASONS.map((r) => el("button", { type: "button", class: "btn small ghost decide-reason", onclick: () => {
    noteInput.value = appendReason(noteInput.value, r);
    noteInput.focus();
  } }, r));
  const accept = el("button", { type: "button", class: "btn primary decide-btn" }, "Accept");
  const back = el("button", { type: "button", class: "btn decide-btn" }, "Send back");
  const submit = (action) => async () => {
    const feedback = noteInput.value.trim();
    const answers = collectAnswers(open, state);
    // Send back with nothing to say: the caller gives the message; here only focus on the field
    if (action === "send_back" && !feedback && !answers.length) noteInput.focus();
    accept.disabled = back.disabled = true;
    const ok = await onSubmit(action, feedback, answers);
    accept.disabled = back.disabled = false;
    if (ok) noteInput.value = "";
  };
  accept.addEventListener("click", submit("accept"));
  back.addEventListener("click", submit("send_back"));
  const askBtn = ask ? el("button", { type: "button", class: "btn ghost decide-btn", title: `Only ${ask.name} gets it; the task stays with you` }, `Ask ${ask.name}`) : null;
  if (askBtn) askBtn.addEventListener("click", async () => {
    const text = noteInput.value.trim();
    if (!text) { noteInput.focus(); return; }
    accept.disabled = back.disabled = askBtn.disabled = true;
    const ok = await ask.onAsk(text);
    accept.disabled = back.disabled = askBtn.disabled = false;
    if (ok) noteInput.value = "";
  });
  const actions = el("div", { class: "decide-zone" },
    hint ? el("p", { class: "hint" }, hint) : null,
    noteInput,
    el("div", { class: "decide-reasons", role: "group", "aria-label": "Quick reasons to send back" }, reasons),
    el("div", { class: "decide-buttons" }, accept, back, askBtn));

  return {
    el: box,
    actions,
    answers: () => collectAnswers(open, state),
    note: () => noteInput.value,
    // dirty: something unsent (note or choices) -> confirmation on close
    dirty: () => !!noteInput.value.trim() || collectAnswers(open, state).length > 0,
  };
}

// todoCopy: the texts of the "Left for you" box depending on what it contains (values, steps or both).
// The user writes the values (in the decision note when he decides, otherwise in comments);
// he does the steps and ticks them. mine: the user decides the task; archived: deleted task.
export function todoCopy(list, who, { mine = false, archived = false } = {}) {
  const steps = list.some((x) => x.kind === "step");
  const values = list.some((x) => x.kind !== "step");
  let title = "Left for you", head = `${who} finished the work but needs these from you.`;
  let foot = mine ? "Add them in the note below; they go out with Accept or Send back."
    : `Answer in the comments below. ${who} updates the work and ticks them off.`;
  if (steps && !values) {
    title = "Your steps";
    head = `${who} needs you to do these.`;
    foot = "Tick them as you go.";
  } else if (steps) {
    title = "Left for you · steps";
    head = `${who} needs these from you.`;
    foot = mine ? "Add the values in the note below (they go out with Accept or Send back); tick the steps as you go."
      : "Answer the values in the comments below; tick the steps as you go.";
  }
  if (archived) foot = "Restore the task to answer these.";
  return { title, head, foot };
}
