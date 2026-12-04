-- Data HobStack adds once per installation at startup (e.g. the Atlassian MCP server in Library). A row means it was
-- done: what the user deletes afterwards is not added again.
CREATE TABLE seeds (
	name    TEXT PRIMARY KEY,
	done_at TEXT NOT NULL
);
