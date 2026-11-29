-- Claude accounts (subscription, CLAUDE_CODE_OAUTH_TOKEN from `claude setup-token`) chosen per project.
-- projects.account_id NULL = Default: the CLI logged in on the machine.
CREATE TABLE claude_accounts (
  id          INTEGER PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE COLLATE NOCASE,
  token       TEXT NOT NULL,
  created_at  TEXT NOT NULL,
  checked_at  TEXT NOT NULL DEFAULT '',  -- last successful check; '' = never
  last_error  TEXT NOT NULL DEFAULT ''   -- last authentication error; '' = works
);
ALTER TABLE projects ADD COLUMN account_id INTEGER REFERENCES claude_accounts(id);
