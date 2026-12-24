CREATE TABLE schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
) STRICT;

CREATE TABLE study_meta (
    key        TEXT PRIMARY KEY,
    value      BLOB NOT NULL,
    updated_at TEXT NOT NULL
) STRICT;

CREATE TABLE sources (
    id             TEXT PRIMARY KEY,
    classification TEXT NOT NULL CHECK (classification IN ('public','restricted')),
    declared_at    TEXT NOT NULL
) STRICT;

CREATE TABLE experiments (
    id                  TEXT PRIMARY KEY,
    source              TEXT NOT NULL REFERENCES sources(id),
    type                TEXT NOT NULL,
    condition           TEXT,
    organism            TEXT,
    declared_at         TEXT NOT NULL,
    fetched_at          TEXT,
    expected_file_count INTEGER,
    expected_set_hash   TEXT,
    status              TEXT NOT NULL DEFAULT 'pending'
) STRICT;

CREATE TABLE samples (
    id                 TEXT PRIMARY KEY,
    experiment_id      TEXT NOT NULL REFERENCES experiments(id),
    accession          TEXT NOT NULL,
    role               TEXT NOT NULL,
    replicate          TEXT,
    paired             INTEGER,
    confidence         TEXT NOT NULL,
    source_status      TEXT,
    source_checked_at  TEXT,
    UNIQUE(experiment_id, accession)
) STRICT;

CREATE TABLE files (
    id                 TEXT PRIMARY KEY,
    sample_id          TEXT NOT NULL REFERENCES samples(id),
    origin             TEXT NOT NULL CHECK (origin IN ('fetched','adopted')),
    url                TEXT,
    url_query_stripped INTEGER NOT NULL DEFAULT 0,
    path               TEXT,
    path_part          TEXT,
    format             TEXT,
    format_confidence  TEXT,
    size_expected      INTEGER,
    md5_expected       TEXT,
    sha256_expected    TEXT,
    reads_expected     INTEGER,
    bases_expected     INTEGER,
    blake3_root        TEXT,
    outboard_path      TEXT,
    etag               TEXT,
    last_modified      TEXT,
    pair_id            TEXT,
    supersedes         TEXT REFERENCES files(id),
    status             TEXT NOT NULL DEFAULT 'pending',
    attempts           INTEGER NOT NULL DEFAULT 0,
    last_verified_at   TEXT,
    verified_size      INTEGER,
    verified_mtime     TEXT,
    verified_inode     INTEGER,
    created_at         TEXT NOT NULL,
    updated_at         TEXT NOT NULL,
    UNIQUE(sample_id, url, supersedes)
) STRICT;

CREATE TABLE file_groups (
    file_id     TEXT NOT NULL REFERENCES files(id),
    idx         INTEGER NOT NULL,
    byte_offset INTEGER NOT NULL,
    size        INTEGER NOT NULL,
    cv          TEXT,
    state       TEXT NOT NULL DEFAULT 'pending',
    PRIMARY KEY (file_id, idx)
) STRICT;

CREATE TABLE facts (
    root              TEXT NOT NULL,
    kind              TEXT NOT NULL,
    extractor_version TEXT NOT NULL,
    value             BLOB NOT NULL,
    extracted_at      TEXT NOT NULL,
    run_id            INTEGER REFERENCES tool_runs(id),
    PRIMARY KEY (root, kind, extractor_version)
) STRICT;

CREATE TABLE file_events (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id      INTEGER NOT NULL REFERENCES tool_runs(id),
    file_id     TEXT NOT NULL REFERENCES files(id),
    from_status TEXT,
    to_status   TEXT NOT NULL,
    reason      TEXT,
    occurred_at TEXT NOT NULL
) STRICT;

CREATE TABLE raw_responses (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id        INTEGER NOT NULL REFERENCES tool_runs(id),
    source        TEXT NOT NULL REFERENCES sources(id),
    endpoint      TEXT NOT NULL,
    accession     TEXT NOT NULL,
    body          BLOB,
    body_encoding TEXT NOT NULL CHECK (body_encoding IN ('zstd','none','hash_only')),
    body_hash     TEXT NOT NULL,
    body_size     INTEGER NOT NULL,
    fetched_at    TEXT NOT NULL
) STRICT;

CREATE TABLE discrepancies (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id        INTEGER NOT NULL REFERENCES tool_runs(id),
    experiment_id TEXT REFERENCES experiments(id),
    file_id       TEXT REFERENCES files(id),
    field         TEXT NOT NULL,
    declared      TEXT,
    observed      TEXT,
    severity      TEXT NOT NULL CHECK (severity IN ('fatal','blocking','advisory')),
    resolved      INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL
) STRICT;

CREATE TABLE reference_assets (
    id                 TEXT PRIMARY KEY,
    experiment_id      TEXT NOT NULL REFERENCES experiments(id),
    asset_kind         TEXT NOT NULL CHECK (asset_kind IN ('fasta','transcripts','gtf','gff3','blacklist','proteome')),
    assembly           TEXT NOT NULL,
    release            TEXT,
    release_confidence TEXT NOT NULL,
    chromosome_naming  TEXT,
    seqcol_digest      TEXT,
    coord_digest       TEXT,
    file_id            TEXT NOT NULL REFERENCES files(id)
) STRICT;

CREATE TABLE experiment_references (
    experiment_id TEXT NOT NULL REFERENCES experiments(id),
    asset_id      TEXT NOT NULL REFERENCES reference_assets(id),
    PRIMARY KEY (experiment_id, asset_id)
) STRICT;

CREATE TABLE derived_files (
    id               TEXT PRIMARY KEY,
    path             TEXT NOT NULL,
    format           TEXT,
    blake3_root      TEXT,
    classification   TEXT NOT NULL,
    builder          TEXT NOT NULL,
    builder_version  TEXT NOT NULL,
    params_hash      TEXT NOT NULL,
    built_at         TEXT NOT NULL,
    run_id           INTEGER NOT NULL REFERENCES tool_runs(id)
) STRICT;

CREATE TABLE derived_parents (
    derived_id  TEXT NOT NULL REFERENCES derived_files(id),
    parent_kind TEXT NOT NULL CHECK (parent_kind IN ('file','derived')),
    parent_id   TEXT NOT NULL,
    PRIMARY KEY (derived_id, parent_kind, parent_id)
) STRICT;

CREATE TABLE chipseq_samples (
    sample_id       TEXT PRIMARY KEY REFERENCES samples(id),
    target          TEXT,
    input_sample_id TEXT REFERENCES samples(id),
    antibody        TEXT
) STRICT;

CREATE TABLE rnaseq_samples (
    sample_id    TEXT PRIMARY KEY REFERENCES samples(id),
    treatment    TEXT,
    strandedness TEXT,
    time_point   TEXT
) STRICT;

CREATE TABLE singlecell_samples (
    sample_id    TEXT PRIMARY KEY REFERENCES samples(id),
    library_type TEXT,
    chemistry    TEXT,
    barcode_read TEXT
) STRICT;

CREATE TABLE tabular_samples (
    sample_id   TEXT PRIMARY KEY REFERENCES samples(id),
    kind        TEXT,
    row_count   INTEGER,
    column_hash TEXT
) STRICT;

CREATE INDEX idx_files_status        ON files(status);
CREATE INDEX idx_files_sample_id     ON files(sample_id);
CREATE INDEX idx_files_verified      ON files(last_verified_at);
CREATE INDEX idx_files_pair          ON files(pair_id);
CREATE INDEX idx_groups_file         ON file_groups(file_id, state);
CREATE INDEX idx_files_root          ON files(blake3_root);
CREATE INDEX idx_samples_exp_id      ON samples(experiment_id);
CREATE INDEX idx_samples_role        ON samples(role, experiment_id);
CREATE INDEX idx_raw_responses_acc   ON raw_responses(accession, source);
CREATE INDEX idx_discrepancies_open  ON discrepancies(resolved, severity);
CREATE INDEX idx_events_file         ON file_events(file_id, occurred_at);
CREATE INDEX idx_events_run          ON file_events(run_id);
CREATE INDEX idx_derived_parents_rev ON derived_parents(parent_id);
CREATE UNIQUE INDEX idx_files_path_unique ON files(path) WHERE path IS NOT NULL;
CREATE UNIQUE INDEX idx_files_part_unique ON files(path_part) WHERE path_part IS NOT NULL;
