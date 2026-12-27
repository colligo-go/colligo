PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE rnaseq_qc (sample TEXT, mapped INTEGER, assigned INTEGER, UNIQUE(sample));
INSERT INTO rnaseq_qc VALUES('S1',90,40);
INSERT INTO rnaseq_qc VALUES('S2',70,NULL);
CREATE TABLE study_qc (study TEXT, mapped INTEGER, UNIQUE(study));
INSERT INTO study_qc VALUES('demo',90);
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
INSERT INTO tool_runs VALUES(1,4,'scribo','v0.0.0-20261227202559-4c54b8f91b78','4c54b8f91b78ac43d1975d19e6279f847003dc94','go1.27.5-X:nodwarf5','contract-fixture',NULL,'55b67b2737c21d8c73ee22725b90c99dfe9694c9051372c456894d72a4eb3c68','{"command":"scribo upsert","flags":["db","input","key","table"],"args":2,"declares":["inputs"]}','2026-12-27T20:27:21.038Z','2026-12-27T20:27:21.041Z',0);
INSERT INTO tool_runs VALUES(2,4,'scribo','v0.0.0-20261227202559-4c54b8f91b78','4c54b8f91b78ac43d1975d19e6279f847003dc94','go1.27.5-X:nodwarf5','contract-fixture',NULL,'55b67b2737c21d8c73ee22725b90c99dfe9694c9051372c456894d72a4eb3c68','{"command":"scribo upsert","flags":["db","input","key","table"],"args":1,"declares":["inputs"]}','2026-12-27T20:27:21.064Z','2026-12-27T20:27:21.067Z',0);
INSERT INTO tool_runs VALUES(3,4,'scribo','v0.0.0-20261227202559-4c54b8f91b78','4c54b8f91b78ac43d1975d19e6279f847003dc94','go1.27.5-X:nodwarf5','contract-fixture',NULL,'55b67b2737c21d8c73ee22725b90c99dfe9694c9051372c456894d72a4eb3c68','{"command":"scribo upsert","flags":["db","input","key","table"],"args":1,"declares":["inputs"]}','2026-12-27T20:27:21.093Z','2026-12-27T20:27:21.096Z',0);
INSERT INTO tool_runs VALUES(4,4,'scribo','v0.0.0-20261227202559-4c54b8f91b78','4c54b8f91b78ac43d1975d19e6279f847003dc94','go1.27.5-X:nodwarf5','contract-fixture',NULL,'55b67b2737c21d8c73ee22725b90c99dfe9694c9051372c456894d72a4eb3c68','{"command":"scribo upsert","flags":["db","input-result","key","table"],"args":1,"declares":["inputs"]}','2026-12-27T20:27:21.117Z','2026-12-27T20:27:21.121Z',0);
INSERT INTO tool_runs VALUES(5,4,'scribo','v0.0.0-20261227202559-4c54b8f91b78','4c54b8f91b78ac43d1975d19e6279f847003dc94','go1.27.5-X:nodwarf5','contract-fixture',NULL,'55b67b2737c21d8c73ee22725b90c99dfe9694c9051372c456894d72a4eb3c68','{"command":"scribo upsert","flags":["db","input","key","table"],"args":1,"declares":["inputs"]}','2026-12-27T20:27:21.149Z','2026-12-27T20:27:21.153Z',3);
CREATE TABLE result_inputs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id       INTEGER NOT NULL REFERENCES tool_runs(id),
    result_table TEXT NOT NULL,
    record_key   TEXT NOT NULL,
    field        TEXT,
    input_root   TEXT NOT NULL,
    input_kind   TEXT NOT NULL CHECK (input_kind IN ('file','result')),
    recorded_at  TEXT NOT NULL
) STRICT;
INSERT INTO result_inputs VALUES(1,1,'rnaseq_qc','[["sample","S1"]]','assigned','e0e63aa4c8e1ed796cb104d8a074e553c99fff18d140e886667013ef2780ae23','file','2026-12-27T20:27:21.038Z');
INSERT INTO result_inputs VALUES(2,1,'rnaseq_qc','[["sample","S1"]]','mapped','e0e63aa4c8e1ed796cb104d8a074e553c99fff18d140e886667013ef2780ae23','file','2026-12-27T20:27:21.038Z');
INSERT INTO result_inputs VALUES(3,2,'rnaseq_qc','[["sample","S1"]]','mapped','ef40086ad8a395c7a05b5f70cf2575ad187f637ad813136292cb39610694db73','file','2026-12-27T20:27:21.065Z');
INSERT INTO result_inputs VALUES(4,3,'rnaseq_qc','[["sample","S2"]]','mapped','e0e63aa4c8e1ed796cb104d8a074e553c99fff18d140e886667013ef2780ae23','file','2026-12-27T20:27:21.094Z');
INSERT INTO result_inputs VALUES(5,3,'rnaseq_qc','[["sample","S2"]]','mapped','ef40086ad8a395c7a05b5f70cf2575ad187f637ad813136292cb39610694db73','file','2026-12-27T20:27:21.094Z');
INSERT INTO result_inputs VALUES(6,4,'study_qc','[["study","demo"]]','mapped','["rnaseq_qc",[["sample","S1"]],3]','result','2026-12-27T20:27:21.118Z');
CREATE TABLE input_signals (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      INTEGER NOT NULL REFERENCES tool_runs(id),
    input_root  TEXT NOT NULL,
    signal      TEXT NOT NULL CHECK (signal IN ('suspect','identity_confirmed','identity_mismatch')),
    source      TEXT NOT NULL,
    detail      TEXT NOT NULL,
    created_at  TEXT NOT NULL
) STRICT;
INSERT INTO input_signals VALUES(1,5,'e0e63aa4c8e1ed796cb104d8a074e553c99fff18d140e886667013ef2780ae23','suspect','invariant:mapped in [0, 100]','{"field":"mapped","limit":100,"record_key":[["sample","S2"]],"table":"rnaseq_qc","value":101}','2026-12-27T20:27:21.152Z');
CREATE TABLE IF NOT EXISTS "rnaseq_qc_history" (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      INTEGER NOT NULL REFERENCES tool_runs(id),
    record_key  TEXT NOT NULL,
    field       TEXT NOT NULL,
    old_value   TEXT,
    old_is_null INTEGER NOT NULL,
    new_value   TEXT,
    new_is_null INTEGER NOT NULL,
    source      TEXT NOT NULL CHECK (source IN ('scribo','reconciled')),
    changed_at  TEXT NOT NULL
) STRICT;
INSERT INTO rnaseq_qc_history VALUES(1,1,'[["sample","S1"]]','assigned',NULL,1,'40',0,'scribo','2026-12-27T20:27:21.038Z');
INSERT INTO rnaseq_qc_history VALUES(2,1,'[["sample","S1"]]','mapped',NULL,1,'80',0,'scribo','2026-12-27T20:27:21.038Z');
INSERT INTO rnaseq_qc_history VALUES(3,2,'[["sample","S1"]]','mapped','80',0,'90',0,'scribo','2026-12-27T20:27:21.065Z');
INSERT INTO rnaseq_qc_history VALUES(4,3,'[["sample","S2"]]','mapped',NULL,1,'70',0,'scribo','2026-12-27T20:27:21.094Z');
CREATE TABLE IF NOT EXISTS "study_qc_history" (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      INTEGER NOT NULL REFERENCES tool_runs(id),
    record_key  TEXT NOT NULL,
    field       TEXT NOT NULL,
    old_value   TEXT,
    old_is_null INTEGER NOT NULL,
    new_value   TEXT,
    new_is_null INTEGER NOT NULL,
    source      TEXT NOT NULL CHECK (source IN ('scribo','reconciled')),
    changed_at  TEXT NOT NULL
) STRICT;
INSERT INTO study_qc_history VALUES(1,4,'[["study","demo"]]','mapped',NULL,1,'90',0,'scribo','2026-12-27T20:27:21.118Z');
COMMIT;
