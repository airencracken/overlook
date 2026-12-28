CREATE TABLE app_addresses (
    app TEXT PRIMARY KEY CHECK(app IN ('tidings', 'imvault', 'folkweave', 'witmoot', 'songstead')),
    address TEXT NOT NULL CHECK(length(CAST(address AS BLOB)) BETWEEN 8 AND 300
        AND (address GLOB 'https://*' OR address GLOB 'http://*')
        AND instr(CAST(address AS BLOB), x'00') = 0),
    added_at INTEGER NOT NULL CHECK(added_at > 0)
) WITHOUT ROWID, STRICT;
CREATE TABLE tidings_connections (
    account_key TEXT PRIMARY KEY CHECK(length(account_key) BETWEEN 1 AND 32),
    api_key TEXT NOT NULL CHECK(length(CAST(api_key AS BLOB)) = 68 AND substr(api_key,1,4) = 'tds_'
        AND substr(api_key,5) NOT GLOB '*[^a-f0-9]*'),
    username TEXT NOT NULL CHECK(length(CAST(username AS BLOB)) <= 256
        AND instr(CAST(username AS BLOB), x'00') = 0),
    connected_at INTEGER NOT NULL CHECK(connected_at > 0)
) WITHOUT ROWID, STRICT;
CREATE TABLE today_visits (
    account_key TEXT PRIMARY KEY CHECK(length(account_key) BETWEEN 1 AND 32),
    -- When this account last had Today open, and when the visit before that ended.
    latest INTEGER NOT NULL CHECK(latest > 0),
    previous INTEGER NOT NULL CHECK(previous BETWEEN 0 AND latest)
) WITHOUT ROWID, STRICT;
