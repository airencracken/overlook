CREATE TABLE shared_page (
    id INTEGER PRIMARY KEY CHECK(id=1),
    revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 9007199254740991),
    document TEXT NOT NULL CHECK(length(CAST(document AS BLOB)) <= 262144 AND json_valid(document))
        CHECK(json_type(document, '$.revision') IS 'integer' AND json_extract(document, '$.revision') = revision)
) STRICT;
