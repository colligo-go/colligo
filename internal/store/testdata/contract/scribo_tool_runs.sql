PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE tool_runs (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    contract_version INTEGER NOT NULL,
    tool             TEXT NOT NULL CHECK (tool IN ('colligo','scribo')),
    tool_version     TEXT NOT NULL,
    git_sha          TEXT NOT NULL,
    go_version       TEXT NOT NULL,
    host             TEXT,
    step             TEXT,
    config_hash      TEXT,
    argv_shape       TEXT NOT NULL,
    started_at       TEXT NOT NULL,
    ended_at         TEXT,
    exit_code        INTEGER
) STRICT;
INSERT INTO tool_runs VALUES(1,1,'scribo','v0.0.0-20261108191557-7349b77b07e4','7349b77b07e404850f0d58dfb64dfa468aab1efa','go1.27.4-X:nodwarf5','contract-fixture',NULL,NULL,'{"command":"scribo upsert","flags":["db","key","table"],"args":1}','2026-12-06T19:25:28.451Z','2026-12-06T19:25:28.452Z',0);
COMMIT;
