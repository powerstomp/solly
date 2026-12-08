CREATE TABLE IF NOT EXISTS file_metadata_cache (
    real_path   TEXT PRIMARY KEY,
    mtime_ns    INTEGER NOT NULL,
    size        INTEGER NOT NULL,
    duration    INTEGER NOT NULL,
    bitrate     INTEGER NOT NULL,
    sample_rate INTEGER NOT NULL,
    bit_depth   INTEGER NOT NULL,
    flags       INTEGER NOT NULL
) WITHOUT ROWID;
