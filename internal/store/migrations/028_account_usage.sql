-- The Claude account's limits (the 5-hour window and the weekly one), from a run's last rate_limit_event.
-- One row per account; account_id 0 = Default (the logged-in CLI). No foreign key: Default is not in claude_accounts.
CREATE TABLE account_usage (
  account_id        INTEGER PRIMARY KEY,
  status            TEXT NOT NULL DEFAULT '',   -- allowed, allowed_warning, rejected
  five_hour_used    REAL NOT NULL DEFAULT 0,    -- 0..1
  five_hour_resets  TEXT,                       -- RFC3339 UTC; NULL = unknown
  seven_day_used    REAL NOT NULL DEFAULT 0,
  seven_day_resets  TEXT,
  updated_at        TEXT NOT NULL
);
