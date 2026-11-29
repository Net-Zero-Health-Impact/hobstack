-- replies to the ask_user questions (answer or dismiss): user messages
-- that do not count as a chat request (they give no add_agent right, nor the "requested" step)
ALTER TABLE messages ADD COLUMN reply INTEGER NOT NULL DEFAULT 0;
