DROP TABLE IF EXISTS file_metadata_cache;

CREATE TABLE IF NOT EXISTS wishlist_results (
    wishlist_id    TEXT NOT NULL REFERENCES wishlists(id) ON DELETE CASCADE,
    username       TEXT NOT NULL,
    country        TEXT NOT NULL DEFAULT '',
    upload_speed   INTEGER NOT NULL DEFAULT 0,
    queue_len      INTEGER NOT NULL DEFAULT 0,
    slot_available INTEGER NOT NULL DEFAULT 0,
    virt_path      TEXT NOT NULL,
    size           INTEGER NOT NULL DEFAULT 0,
    duration       INTEGER NOT NULL DEFAULT 0,
    bitrate        INTEGER NOT NULL DEFAULT 0,
    sample_rate    INTEGER NOT NULL DEFAULT 0,
    bit_depth      INTEGER NOT NULL DEFAULT 0,
    is_vbr         INTEGER NOT NULL DEFAULT 0,
    is_private     INTEGER NOT NULL DEFAULT 0,
    seen_at        INTEGER NOT NULL,
    PRIMARY KEY (wishlist_id, username, virt_path)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_wishlist_results_seen ON wishlist_results(wishlist_id, seen_at DESC);
