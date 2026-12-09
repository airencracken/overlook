CREATE TABLE dashboard_documents (
    account_key TEXT PRIMARY KEY NOT NULL CHECK(length(account_key) BETWEEN 1 AND 32),
    revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 9007199254740991),
    document TEXT NOT NULL CHECK(length(CAST(document AS BLOB)) <= 262144 AND json_valid(document))
        CHECK(json_type(document, '$.revision') IS 'integer' AND json_extract(document, '$.revision') = revision)
) WITHOUT ROWID, STRICT;

CREATE TABLE IF NOT EXISTS calendar_connections (
    account_key TEXT NOT NULL CHECK(length(account_key) BETWEEN 1 AND 32),
    id TEXT NOT NULL CHECK(length(id)=36),
    label TEXT NOT NULL CHECK(length(trim(label)) BETWEEN 1 AND 64),
    address TEXT NOT NULL CHECK(length(address) BETWEEN 1 AND 2048 AND substr(address,1,8)='https://'),
    PRIMARY KEY(account_key,id)
) WITHOUT ROWID, STRICT;

CREATE TABLE registration_policy (
    id INTEGER PRIMARY KEY CHECK(id=1),
    mode TEXT NOT NULL CHECK(mode IN ('invite','open','closed'))
);

CREATE TABLE registered_accounts (
    username TEXT PRIMARY KEY NOT NULL,
    account_key TEXT NOT NULL UNIQUE,
    password_hash BLOB NOT NULL CHECK(length(password_hash)=60)
);

CREATE TABLE invitations (
    id INTEGER PRIMARY KEY,
    token_hash TEXT NOT NULL UNIQUE CHECK(length(token_hash)=64),
    label TEXT NOT NULL,
    expires_at INTEGER,
    used INTEGER NOT NULL DEFAULT 0 CHECK(used IN (0,1)),
    revoked INTEGER NOT NULL DEFAULT 0 CHECK(revoked IN (0,1))
);
