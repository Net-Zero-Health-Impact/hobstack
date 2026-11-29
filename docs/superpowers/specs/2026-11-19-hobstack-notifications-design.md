# System notifications

## Why
The user lets the teams work and does something else. They want to find out, without looking at the board:
1. when the work on a project that had work to do is finished;
2. when something shows up in "Needs you" (a question, an access request, a blocked task...).

## Goals / non-goals
- Goal: a system notification (macOS, Windows, Linux) for the two moments, with a click leading to the project.
- Non-goal: a notification for every finished task; chosen sounds; notifications on the phone.
- Anti-goal: spam. If one notification comes at every pause between two agents, or three notifications for the same
  moment, the user turns it off and the feature is dead.

## Approaches
1. **The server decides and sends (chosen).** In Go, an observer on projects watches the "working -> stopped" transition and
   the appearance of new items in Needs you; it sends the system's native notification. Works with the window hidden, with
   no tab open.
2. The page sends (the browser's Notification API). Rejected: the window is usually hidden, the tab may be missing, and
   WKWebView has no Notification API.
3. Only a badge / number on the Dock / tray icon. Rejected: it doesn't draw attention when the user is in another app.

## Behavior
**Work finished.** A project is "stopped" when it has no active run and no task that an agent can take
(Queued not stopped, In progress without a run that isn't waiting for an answer / approval / sub-tasks). The state must hold for
**60 s** (a pause between two agents doesn't count); any new run in the window cancels it. It notifies only if since the
last notification of this kind at least one run on a task has run (a chat message alone doesn't make a notification).
- Title: "<Project> finished"; text: "N tasks done" (finished since the last notification) and, if applicable,
  "· M need you".
- If the project stopped and has items in Needs you, the title is "<Project> is waiting for you".

**Needs you.** A new item in Needs you (same categories as the "need you" count in the UI: questions, blocked
tasks, requests for access, for agents, for work between projects, for MCP servers, Library proposals, "To fill in", the failed
Claude account) gives a notification. New items that appear within **10 s** on the same project are gathered into a single one.
- One item: title "<Project> needs you", text = the card's short line (e.g. "Atlas asks: Which payment
  provider?", "Atlas wanted the skill "claude-api"").
- Several: "<Project> needs you", "3 new items".
- An item doesn't give a notification twice (by id; a number that grows on the same card doesn't count).
- When an "is waiting for you" notification would come within 10 s after a "needs you" one for the same items, only the
  "needs you" one remains (not two for the same moment).

**No notification when you're already looking.** If HobStack's own window is in front (focused) on that project, nothing is sent.
In the browser we don't know for sure; it is sent.

**Click** on the notification: opens the HobStack window (or the browser, per the "Open HobStack in" preference) on the project.

**Settings.**
- Global, in Settings (App section, on by default, in <date>/app.json like the window preferences):
  "Notify me when a project finishes" and "Notify me when something needs me". Off = no notification of that kind.
- Per project, in the project form (Edit): "Notifications" on / off (a new column on projects, on by
  default, migration). Off = the project gives no kind of notification; the global settings stay as they are.

## On each system
- macOS: UNUserNotificationCenter when running from HobStack.app (it has app.hobstack; the first time macOS asks for
  permission). The binary started directly (local build, tar.gz): `osascript display notification` as a fallback, without a click.
- Windows: balloon / toast from the icon next to the clock (Shell_NotifyIconW, NIF_INFO); click on the balloon = open.
- Linux: `notify-send` if it exists (click: `--action` where supported, otherwise none); missing = nothing, no error.

## Left to the builder
Where exactly the observer sits (probably next to team / the hub events), how "N tasks done" is counted, the exact text
of the short line per card type, the tests (state and gathering logic tested without the system, with a fake sender).
