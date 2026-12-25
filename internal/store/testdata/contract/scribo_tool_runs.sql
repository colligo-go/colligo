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
INSERT INTO tool_runs VALUES(1,3,'scribo','v0.0.0-20261224213347-2c3feaaad1ac','2c3feaaad1ac3481c024b71e59f7c3dc365aa499','go1.27.5-X:nodwarf5','contract-fixture',NULL,NULL,'{"command":"scribo upsert","flags":["db","key","table"],"args":1}','2026-12-25T06:42:29.282Z','2026-12-25T06:42:29.284Z',0);
COMMIT;
