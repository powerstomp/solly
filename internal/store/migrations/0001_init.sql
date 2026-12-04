CREATE TABLE IF NOT EXISTS file_metadata_cache (
    real_path   TEXT PRIMARY KEY,
    mtime_ns    INTEGER NOT NULL,
    size        INTEGER NOT NULL,
    duration    INTEGER NOT NULL,
    bitrate     INTEGER NOT NULL,
    sample_rate INTEGER NOT NULL,
    bit_depth   INTEGER NOT NULL,
    flags       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS transfers (
    id          TEXT PRIMARY KEY,
    direction   INTEGER NOT NULL,
    state       INTEGER NOT NULL,
    username    TEXT NOT NULL,
    virt_path   TEXT NOT NULL,
    local_path  TEXT NOT NULL,
    size        INTEGER NOT NULL,
    bytes_done  INTEGER NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    UNIQUE(direction, username, virt_path)
);
CREATE INDEX IF NOT EXISTS idx_transfers_state ON transfers(direction, state, updated_at);

CREATE TABLE IF NOT EXISTS chat_messages (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    kind        INTEGER NOT NULL,
    channel     TEXT NOT NULL,
    sender      TEXT NOT NULL,
    body        TEXT NOT NULL,
    is_outgoing INTEGER NOT NULL,
    timestamp   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chat_channel_ts ON chat_messages(kind, channel, timestamp);

CREATE VIRTUAL TABLE IF NOT EXISTS chat_messages_fts USING fts5(
    channel, sender, body,
    content='chat_messages', content_rowid='id'
);

CREATE TRIGGER IF NOT EXISTS chat_messages_ai AFTER INSERT ON chat_messages BEGIN
    INSERT INTO chat_messages_fts(rowid, channel, sender, body)
    VALUES (new.id, new.channel, new.sender, new.body);
END;

CREATE TRIGGER IF NOT EXISTS chat_messages_ad AFTER DELETE ON chat_messages BEGIN
    INSERT INTO chat_messages_fts(chat_messages_fts, rowid, channel, sender, body)
    VALUES ('delete', old.id, old.channel, old.sender, old.body);
END;

CREATE TRIGGER IF NOT EXISTS chat_messages_au AFTER UPDATE ON chat_messages BEGIN
    INSERT INTO chat_messages_fts(chat_messages_fts, rowid, channel, sender, body)
    VALUES ('delete', old.id, old.channel, old.sender, old.body);
    INSERT INTO chat_messages_fts(rowid, channel, sender, body)
    VALUES (new.id, new.channel, new.sender, new.body);
END;

CREATE TABLE IF NOT EXISTS search_history (
    query        TEXT PRIMARY KEY,
    last_used_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_search_history_last_used ON search_history(last_used_at DESC);

CREATE TABLE IF NOT EXISTS wishlists (
    id          TEXT PRIMARY KEY,
    query       TEXT NOT NULL UNIQUE,
    auto_search INTEGER NOT NULL DEFAULT 1,
    filter_json TEXT NOT NULL DEFAULT '{}',
    created_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS peers (
    username   TEXT PRIMARY KEY,
    is_buddy   INTEGER NOT NULL DEFAULT 0,
    is_banned  INTEGER NOT NULL DEFAULT 0,
    is_ignored INTEGER NOT NULL DEFAULT 0,
    note       TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_peers_flags ON peers(is_buddy, is_banned, is_ignored);
