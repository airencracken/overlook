-- Version 5 adds requests to join. SQLite cannot change a CHECK constraint or
-- add a primary key in place, so both account tables are rebuilt. The ids of
-- existing web accounts are their old rowids, which keeps them stable from now
-- on: a plain rowid may change when SQLite vacuums the table.
CREATE TABLE registration_policy_join (
    id INTEGER PRIMARY KEY CHECK(id=1),
    mode TEXT NOT NULL CHECK(mode IN ('invite','open','requests','closed')),
    -- The admin's limits on requests to join.
    join_waiting INTEGER NOT NULL DEFAULT 50 CHECK(join_waiting BETWEEN 1 AND 1000),
    join_per_hour INTEGER NOT NULL DEFAULT 5 CHECK(join_per_hour BETWEEN 1 AND 60),
    -- Signs the waiting page's tickets, so they survive a restart.
    join_secret BLOB NOT NULL DEFAULT (randomblob(32)) CHECK(length(join_secret)=32)
);
INSERT INTO registration_policy_join (id,mode) SELECT id,mode FROM registration_policy;
DROP TABLE registration_policy;
ALTER TABLE registration_policy_join RENAME TO registration_policy;

CREATE TABLE registered_accounts_join (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    account_key TEXT NOT NULL UNIQUE,
    password_hash BLOB NOT NULL CHECK(length(password_hash)=60),
    -- The nonce marks a pending account: set on request, cleared on approval.
    join_nonce TEXT CHECK(join_nonce IS NULL OR (length(join_nonce)=32 AND join_nonce NOT GLOB '*[^0-9a-f]*')),
    -- The request itself, kept after approval as the record of how the account
    -- joined. NULL or empty for an account that did not join by request.
    join_requested_at INTEGER,
    join_message TEXT NOT NULL DEFAULT '' CHECK(length(join_message) <= 500),
    join_via TEXT NOT NULL DEFAULT '',
    -- Set on approval: when, and the account key of the admin who approved.
    -- The admin is always an account in OVERLOOK_USERS_FILE, which has no row
    -- here, so this names the key rather than referencing a row.
    join_approved_at INTEGER,
    join_approved_by TEXT,
    CHECK(join_nonce IS NULL OR join_requested_at IS NOT NULL)
);
INSERT INTO registered_accounts_join (id,username,account_key,password_hash)
    SELECT rowid,username,account_key,password_hash FROM registered_accounts ORDER BY rowid;
DROP TABLE registered_accounts;
ALTER TABLE registered_accounts_join RENAME TO registered_accounts;
CREATE INDEX registered_accounts_join_pending ON registered_accounts(join_requested_at) WHERE join_nonce IS NOT NULL;
