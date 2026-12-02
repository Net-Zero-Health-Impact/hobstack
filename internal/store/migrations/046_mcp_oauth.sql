-- OAuth sign-in for remote MCP servers: the item's auth mode and the stored connection.
ALTER TABLE library_items ADD COLUMN auth TEXT NOT NULL DEFAULT '';

CREATE TABLE mcp_oauth (
    item_id        INTEGER PRIMARY KEY REFERENCES library_items(id) ON DELETE CASCADE,
    client_id      TEXT NOT NULL DEFAULT '',
    client_secret  TEXT NOT NULL DEFAULT '',
    redirect_uri   TEXT NOT NULL DEFAULT '',
    token_endpoint TEXT NOT NULL DEFAULT '',
    resource       TEXT NOT NULL DEFAULT '',
    scope          TEXT NOT NULL DEFAULT '',
    access_token   TEXT NOT NULL DEFAULT '',
    refresh_token  TEXT NOT NULL DEFAULT '',
    expires_at     TEXT,
    connected_at   TEXT,
    last_error     TEXT NOT NULL DEFAULT ''
);
