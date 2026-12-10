CREATE INDEX IF NOT EXISTS idx_transfers_dir_created ON transfers(direction, created_at DESC);
