CREATE TABLE hub_connections (
    account_key TEXT NOT NULL CHECK(length(account_key) BETWEEN 1 AND 32),
    app TEXT NOT NULL CHECK(app IN ('folkweave', 'songstead', 'witmoot')),
    api_key TEXT NOT NULL CHECK(length(CAST(api_key AS BLOB)) = 49
        AND substr(api_key,1,4) = CASE app WHEN 'folkweave' THEN 'fwk_' WHEN 'songstead' THEN 'sgs_' WHEN 'witmoot' THEN 'wit_' ELSE '' END
        AND substr(api_key,17,1) = '_' AND substr(api_key,5) NOT GLOB '*[^a-z0-9_]*'
        AND instr(CAST(api_key AS BLOB), x'00') = 0),
    username TEXT NOT NULL CHECK(length(CAST(username AS BLOB)) <= 256
        AND (username = '' OR length(trim(username)) BETWEEN 1 AND 64)
        AND instr(CAST(username AS BLOB), x'00') = 0),
    connected_at INTEGER NOT NULL CHECK(connected_at > 0),
    PRIMARY KEY (account_key, app)
) WITHOUT ROWID, STRICT;
