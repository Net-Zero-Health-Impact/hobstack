-- A sign-in belongs to one project or to one Claude account (scope 'account', scope_id = claude_accounts.id,
-- 0 = Default, the logged-in CLI). The table is rebuilt: the rows of 046 (one per item and project) stay as
-- 'project' connections. The OAuth scope column becomes oauth_scope, so "scope" names whose connection it is.
-- There is no FK for scope_id (it points at projects or at accounts): DeleteProject / DeleteAccount delete the rows.
CREATE TABLE mcp_oauth_new (
    item_id        INTEGER NOT NULL REFERENCES library_items(id) ON DELETE CASCADE,
    scope          TEXT NOT NULL CHECK (scope IN ('project', 'account')),
    scope_id       INTEGER NOT NULL,
    client_id      TEXT NOT NULL DEFAULT '',
    client_secret  TEXT NOT NULL DEFAULT '',
    redirect_uri   TEXT NOT NULL DEFAULT '',
    token_endpoint TEXT NOT NULL DEFAULT '',
    resource       TEXT NOT NULL DEFAULT '',
    oauth_scope    TEXT NOT NULL DEFAULT '',
    access_token   TEXT NOT NULL DEFAULT '',
    refresh_token  TEXT NOT NULL DEFAULT '',
    expires_at     TEXT,
    connected_at   TEXT,
    last_error     TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (item_id, scope, scope_id)
);
INSERT INTO mcp_oauth_new (item_id, scope, scope_id, client_id, client_secret, redirect_uri, token_endpoint, resource,
    oauth_scope, access_token, refresh_token, expires_at, connected_at, last_error)
SELECT item_id, 'project', project_id, client_id, client_secret, redirect_uri, token_endpoint, resource,
    scope, access_token, refresh_token, expires_at, connected_at, last_error
FROM mcp_oauth;
DROP TABLE mcp_oauth;
ALTER TABLE mcp_oauth_new RENAME TO mcp_oauth;
CREATE INDEX mcp_oauth_owner ON mcp_oauth(scope, scope_id);
