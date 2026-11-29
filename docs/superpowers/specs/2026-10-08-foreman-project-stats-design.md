# Foreman: project statistics (the Stats tab)

Date: 2026-10-08
Status: design approved in chat.

## Purpose

A new **Stats** tab on the project (`#/p/3/stats`, next to Tasks / Team / Files) that answers three questions over a
chosen period:

- **spend**: where the money and the tokens go (per agent, per day, the most expensive tasks);
- **team performance**: how many tasks finish, in how much time, how many are sent back, how many runs fail;
- **activity**: modified files, Bash commands, questions to the user.

Out of scope: the global page (all projects), custom dates (date picker), CSV export, live refresh through SSE,
new columns in the schema.

## Period

Buttons at the top right: **Today / 7d / 30d / All**, default **7d**. The choice is kept in localStorage
(`foreman-stats-range`, in try/catch, like `foreman-drawer`).

All limits are in local time (`time.Local`), as with recurring tasks and `ProjectActivity`:

| range | from | to | bucket |
|---|---|---|---|
| `today` | today 00:00 | now | hour |
| `7d` | 00:00 6 days ago | now | day |
| `30d` | 00:00 29 days ago | now | day |
| `all` | 00:00 on the day of the project's first task or run | now | day (week if there are more than 90 days) |

The previous period = the same window shifted back by 1 / 7 / 30 calendar days (`[from - N days, to - N days)`),
so that Today at 10:00 is compared with yesterday 00:00-10:00; for `all` there is none (no comparison on the tiles).

## What the page shows (top to bottom)

1. **Tiles**: Spend ($), Tokens, Tasks done, Median time to done, Run success rate, Questions to you. Each with the
   difference from the previous period ("+12% vs prev 7d"); without a difference when the previous period is 0 or the range is `all`.
2. **Spend over time**: bars per bucket, stacked by agent, the colors from `ui.toneOf` (the same as the avatars).
3. **Throughput**: two lines per bucket, tasks created vs finished.
4. **Agents**: a table with agent, runs, failed, cost, tokens, work time, tasks done, send-backs, files changed. Sortable
   by clicking the header (default by cost). Clicking an agent opens the agent (`#/p/3/team/<id>`).
5. **Top tasks by cost**: the first 5 tasks by the cost of the runs in the period (T-nr, title, cost, runs, status).
   Click opens the task modal (`#/p/3/tasks/<id>`).
6. **Activity**: modified files (distinct), Bash commands (and how many failed), questions asked / answered and
   the top 5 files by number of changes.

Empty (nothing in the period): a single message "No activity in this range." in place of the charts; the tiles show 0.

## Definitions

- **Run in the period**: `runs.started_at` in `[from, to)`; the project through `agents.project_id`.
- **Spend**: `SUM(cost_usd)`. **Tokens**: `SUM(MAX(tokens, 0))` (`-1` = unknown, does not count; like `ProjectUsage`).
- **Work time**: the sum of `ended_at - started_at` for finished runs.
- **Run success rate**: `done / (done + failed)`; `stopped` and `interrupted` do not count (they were stopped by the user or by
  a restart). Without finished runs: "—".
- **Task created**: `tasks.created_at` in the period.
- **Task finished**: the first `accepted` or `user_accepted` event from `task_events` in the period. Old tasks
  (from before `task_events`) with `status = done` and without such an event use `tasks.updated_at`.
  A finished task belongs to the agent `assignee_id`.
- **Time to done**: the moment of finishing minus `tasks.created_at`; the median over the tasks finished in the period.
- **Send-backs**: `sent_back` and `rejected` events in the period, on the task's `assignee_id` agent.
- **Files changed**: `task_changes` with `kind` in (`create`, `update`, `edit`), distinct `path`, `created_at` in the period.
  **Commands**: `kind = command`; failed = `ok = 0`. Per agent by `task_changes.agent_id`.
- **Questions**: `questions.created_at` in the period (asked); `status = answered` and `closed_at` in the period (answered).

Deleted agents: their runs go away with them (`ON DELETE CASCADE`), so they do not count in the total either. Their changes
(`task_changes`, `agent_id` NULL) count in the totals, but have no row in the Agents table. Accepted, without schema changes.

## Backend

### `internal/store/stats.go`

```go
type StatsTotals struct {
    CostUSD       float64 `json:"costUsd"`
    Tokens        int64   `json:"tokens"`
    TasksCreated  int     `json:"tasksCreated"`
    TasksDone     int     `json:"tasksDone"`
    MedianDoneSec int64   `json:"medianDoneSec"` // 0 = no finished task
    RunsDone      int     `json:"runsDone"`
    RunsFailed    int     `json:"runsFailed"`
    Questions     int     `json:"questions"`
    Answered      int     `json:"answered"`
    FilesChanged  int     `json:"filesChanged"`
    Commands      int     `json:"commands"`
    CommandsFailed int    `json:"commandsFailed"`
}

type StatsBucket struct {
    Start   time.Time          `json:"start"`
    CostBy  map[int64]float64  `json:"costBy"`  // agent id -> cost
    Created int                `json:"created"`
    Done    int                `json:"done"`
}

type StatsAgent struct { // a row of the Agents table
    AgentID int64; Name string; Runs, Failed int; CostUSD float64; Tokens, Seconds int64
    TasksDone, SendBacks, FilesChanged int
}

type StatsTask struct { TaskID int64; Number int; Title, Status string; CostUSD float64; Runs int }
type StatsFile struct { Path string; Changes int }

type Stats struct {
    From, To time.Time
    Bucket   string        // "hour", "day", "week"
    Totals   StatsTotals
    Prev     *StatsTotals  // nil for all
    Series   []StatsBucket // all the buckets, including the empty ones
    Agents   []StatsAgent  // the agents with activity in the period
    TopTasks []StatsTask   // max 5
    TopFiles []StatsFile   // max 5
}

func (s *Store) ProjectStats(projectID int64, from, to time.Time, bucket string) (Stats, error)
func (s *Store) ProjectStatsTotals(projectID int64, from, to time.Time) (StatsTotals, error) // the previous period
func (s *Store) ProjectFirstActivity(projectID int64) (time.Time, error) // for the all range
```

(JSON fields in camelCase, like the rest of the API.)

- Filtering by project and period in SQL (the timestamps are RFC3339 UTC, comparable as text when the limit is
  formatted with 9 fixed decimals). The rows are accumulated in Go, in a single pass: totals, series, agents and tops.
- Grouping by hours/days/weeks in Go, in `from.Location()`, not in SQLite (it would group in UTC). A helper
  `bucketIndex(t, from, bucket)` takes the clock change into account (days are counted by calendar date, not by 24h).
- The previous period: the same totals queries, without series and tops.
- A single file, small functions per section (`statsRuns`, `statsTasks`, `statsChanges`, `statsQuestions`).

### `internal/web/api_stats.go`

`GET /api/projects/{id}/stats?range=today|7d|30d|all`

- missing range = `7d`; anything else = 400 `unknown range "x"`.
- nonexistent project = 404.
- computes `from`/`to`/`bucket` according to the table above (`time.Now()` in local time) and returns `Stats` as JSON.

## UI

- `static/js/stats.js`: `statsView(root, projectId)` returns `{ cleanup }`; small SVG helpers `bars(series, ...)`
  and `lines(series, ...)` (no libraries), with the X axis labeled by bucket and a tooltip through `<title>`.
- `workspace.js`: a new tab `{ id: "stats", label: "Stats" }` in `TABS`; the tab's body is created on entering the tab and
  reloaded on every entry (no auto-refresh).
- `app.css`: `stats-*` classes using the existing tokens (slate theme; the app has a single, dark theme); the tile grid
  wraps on narrow screens.
- Numbers: `$1.23`, compact tokens (`1.2M`), durations `3h 12m`.

## Errors

- Failed fetch: a message in the page "Couldn't load stats: <err>" with a Retry button.
- Server: SQL errors arrive as 500, like in the rest of the API.

## Tests

- `internal/store/stats_test.go`: runs, tasks, events, changes and questions inside and outside the period;
  checks the totals, the previous period, the per-agent rows, the tops, the fallback on `updated_at` for tasks
  without an event, the median, `tokens = -1`, and grouping by days across local midnight (with `time.FixedZone`).
- `internal/web/stats_test.go`: default range, unknown range = 400, nonexistent project = 404, the JSON shape.
- `node --check` on `stats.js` copied as `.mjs`; a headless Chrome screenshot of the tab (normal and
  narrow width) before "done".
- `go vet ./...`, `go build -race`, cross-compile darwin/arm64 and windows.
