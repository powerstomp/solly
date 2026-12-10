// Package store manages SQLite persistence in WAL mode with a single batched writer goroutine.
package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // Register pure-Go sqlite driver.
)

const (
	writeQueueSize     = 256
	maxWriteBatch      = 64
	sqliteBindChunk    = 500
	metadataBatchChunk = 2500
	defaultChatLimit   = 50
	maxChatLimit       = 500
)

// ErrNotFound reports that a requested or updated row does not exist.
var ErrNotFound = errors.New("store: record not found")

// ErrClosed reports that the store has been closed.
var ErrClosed = errors.New("store: database closed")

// MetadataRecord caches Soulseek audio metadata for a local file path.
type MetadataRecord struct {
	RealPath   string
	MtimeNs    int64
	Size       uint64
	Duration   uint32
	Bitrate    uint32
	SampleRate uint32
	BitDepth   uint8
	Flags      uint8
}

// TransferRecord represents a persisted upload or download transfer.
type TransferRecord struct {
	ID        string
	Direction uint8
	State     uint8
	Username  string
	VirtPath  string
	LocalPath string
	Size      uint64
	BytesDone uint64
	Error     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// TransferCheckpoint updates mutable progress/state fields of a persisted transfer.
type TransferCheckpoint struct {
	ID        string
	State     uint8
	BytesDone uint64
	Error     string
	UpdatedAt time.Time
}

// TransferPageQuery configures paginated/filtered transfer reads against SQLite.
type TransferPageQuery struct {
	Direction uint8
	State     *uint8
	UserQuery string
	Grouped   bool
	Sort      string
	Dir       string
	Limit     int
	Offset    int
}

// TransferStateCounts breaks down matching transfers per lifecycle state.
type TransferStateCounts struct {
	All          int
	Transferring int
	Queued       int
	Paused       int
	Completed    int
	Errored      int
}

// TransferPageResult holds one page of transfers plus totals and per-state counts.
type TransferPageResult struct {
	Items      []TransferRecord
	Total      int
	TotalUsers int
	Counts     TransferStateCounts
}

// ChatKind distinguishes chatroom messages from direct private messages.
type ChatKind uint8

const (
	ChatRoom    ChatKind = 0
	ChatPrivate ChatKind = 1
)

// ChatMessage represents a persisted room or private chat message.
type ChatMessage struct {
	ID         int64
	Kind       ChatKind
	Channel    string
	Sender     string
	Body       string
	IsOutgoing bool
	Timestamp  time.Time
}

// ChatListQuery configures paginated room or DM history reads (newest first).
type ChatListQuery struct {
	Kind     ChatKind
	Channel  string
	BeforeID int64
	Limit    int
	Offset   int
}

// ChatSearchQuery configures full-text search over chat_messages_fts.
type ChatSearchQuery struct {
	Query   string
	Kind    *ChatKind
	Channel string
	Limit   int
	Offset  int
}

// SearchHistoryEntry represents a deduplicated outbound search query timestamp.
type SearchHistoryEntry struct {
	Query      string
	LastUsedAt time.Time
}

// WishlistEntry represents a persisted wishlist search configuration.
type WishlistEntry struct {
	ID         string
	Query      string
	AutoSearch bool
	FilterJSON string
	CreatedAt  time.Time
}

// WishlistResultRecord stores a deduplicated hit accumulated by a wishlist search session.
type WishlistResultRecord struct {
	WishlistID    string
	Username      string
	Country       string
	UploadSpeed   uint32
	QueueLen      uint32
	SlotAvailable bool
	VirtPath      string
	Size          uint64
	Duration      uint32
	Bitrate       uint32
	SampleRate    uint32
	BitDepth      uint8
	IsVBR         bool
	IsPrivate     bool
	SeenAt        time.Time
}

// PeerRecord stores buddy/ban/ignore flags and an optional note for a Soulseek username.
type PeerRecord struct {
	Username  string
	IsBuddy   bool
	IsBanned  bool
	IsIgnored bool
	Note      string
	UpdatedAt time.Time
}

type writeFunc func(ctx context.Context, tx *sql.Tx) error

type writeReq struct {
	ctx  context.Context
	fn   writeFunc
	done chan error
}

// DB wraps SQLite reader/writer handles and coordinates all writes through a single goroutine.
type DB struct {
	writer     *sql.DB
	reader     *sql.DB
	sharedPool bool

	closeMu    sync.RWMutex
	closed     bool
	closeOnce  sync.Once
	writeCh    chan writeReq
	writerDone chan struct{}
}

// Open initializes SQLite at dsn with WAL mode (for file-backed DBs), synchronous=NORMAL,
// busy_timeout=5000, applies the embedded schema, and starts the single-writer goroutine.
func Open(ctx context.Context, dsn string) (*DB, error) {
	return openDB(ctx, dsn, applyMigrations)
}

// OpenCache initializes a dedicated metadata cache SQLite DB at dsn using the WITHOUT ROWID cache schema.
func OpenCache(ctx context.Context, dsn string) (*DB, error) {
	return openDB(ctx, dsn, applyCacheMigrations)
}

func openDB(ctx context.Context, dsn string, migrateFn func(context.Context, *sql.DB) error) (*DB, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("store: dsn must not be empty")
	}

	isMem := isMemoryDSN(dsn)
	writerDSN := buildDSN(dsn, !isMem, false)
	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	if err := writer.PingContext(ctx); err != nil {
		_ = writer.Close()
		return nil, err
	}
	if err := migrateFn(ctx, writer); err != nil {
		_ = writer.Close()
		return nil, err
	}

	reader := writer
	sharedPool := true
	if !isMem {
		readerDSN := buildDSN(dsn, false, true)
		reader, err = sql.Open("sqlite", readerDSN)
		if err != nil {
			_ = writer.Close()
			return nil, err
		}
		readerConns := max(4, runtime.NumCPU())
		reader.SetMaxOpenConns(readerConns)
		reader.SetMaxIdleConns(readerConns)
		if err := reader.PingContext(ctx); err != nil {
			_ = reader.Close()
			_ = writer.Close()
			return nil, err
		}
		sharedPool = false
	}

	db := &DB{
		writer:     writer,
		reader:     reader,
		sharedPool: sharedPool,
		writeCh:    make(chan writeReq, writeQueueSize),
		writerDone: make(chan struct{}),
	}
	go db.writerLoop()
	return db, nil
}

// Close drains all queued write batches, stops the writer goroutine, and closes SQL handles.
func (d *DB) Close() error {
	var closeErr error
	d.closeOnce.Do(func() {
		d.closeMu.Lock()
		d.closed = true
		close(d.writeCh)
		d.closeMu.Unlock()

		<-d.writerDone

		if !d.sharedPool && d.reader != nil {
			closeErr = errors.Join(closeErr, d.reader.Close())
		}
		if d.writer != nil {
			closeErr = errors.Join(closeErr, d.writer.Close())
		}
	})
	return closeErr
}

// Flush blocks until all write operations submitted prior to Flush have been committed.
func (d *DB) Flush(ctx context.Context) error {
	return d.submit(ctx, func(context.Context, *sql.Tx) error {
		return nil
	})
}

// JournalMode returns the active SQLite journal_mode pragma on the writer connection.
func (d *DB) JournalMode(ctx context.Context) (string, error) {
	var mode string
	err := d.reader.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode)
	return mode, err
}

// SchemaVersion returns the current SQLite PRAGMA user_version.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var ver int
	err := d.reader.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&ver)
	return ver, err
}

func (d *DB) submit(ctx context.Context, fn writeFunc) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	req := writeReq{
		ctx:  ctx,
		fn:   fn,
		done: make(chan error, 1),
	}

	d.closeMu.RLock()
	if d.closed {
		d.closeMu.RUnlock()
		return ErrClosed
	}
	select {
	case d.writeCh <- req:
		d.closeMu.RUnlock()
	case <-ctx.Done():
		d.closeMu.RUnlock()
		return ctx.Err()
	}

	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func submitResult[T any](d *DB, ctx context.Context, fn func(context.Context, *sql.Tx) (T, error)) (T, error) {
	var zero T
	resCh := make(chan T, 1)
	err := d.submit(ctx, func(fnCtx context.Context, tx *sql.Tx) error {
		val, fnErr := fn(fnCtx, tx)
		if fnErr != nil {
			return fnErr
		}
		// Drain any prior value in case execBatch rolled back and replayed this op via execSingle.
		select {
		case <-resCh:
		default:
		}
		resCh <- val
		return nil
	})
	if err != nil {
		return zero, err
	}
	return <-resCh, nil
}

func (d *DB) writerLoop() {
	defer close(d.writerDone)

	batch := make([]writeReq, 0, maxWriteBatch)
	active := make([]writeReq, 0, maxWriteBatch)

	for first := range d.writeCh {
		batch = append(batch[:0], first)
		for len(batch) < maxWriteBatch {
			select {
			case next, ok := <-d.writeCh:
				if !ok {
					goto flush
				}
				batch = append(batch, next)
			default:
				goto flush
			}
		}

	flush:
		active = active[:0]
		for _, req := range batch {
			if err := req.ctx.Err(); err != nil {
				req.done <- err
				continue
			}
			active = append(active, req)
		}
		if len(active) > 0 {
			d.execBatch(active)
		}
	}
}

func (d *DB) execBatch(batch []writeReq) {
	if len(batch) == 1 {
		d.execSingle(batch[0])
		return
	}

	tx, err := d.writer.BeginTx(context.Background(), nil)
	if err != nil {
		for _, req := range batch {
			req.done <- err
		}
		return
	}

	for _, req := range batch {
		if err := req.fn(req.ctx, tx); err != nil {
			_ = tx.Rollback()
			for _, single := range batch {
				d.execSingle(single)
			}
			return
		}
	}

	commitErr := tx.Commit()
	for _, req := range batch {
		req.done <- commitErr
	}
}

func (d *DB) execSingle(req writeReq) {
	if err := req.ctx.Err(); err != nil {
		req.done <- err
		return
	}
	tx, err := d.writer.BeginTx(req.ctx, nil)
	if err != nil {
		req.done <- err
		return
	}
	if err := req.fn(req.ctx, tx); err != nil {
		_ = tx.Rollback()
		req.done <- err
		return
	}
	req.done <- tx.Commit()
}

// GetMetadata looks up a single cached audio metadata record by real_path.
func (d *DB) GetMetadata(ctx context.Context, realPath string) (MetadataRecord, bool, error) {
	const q = `
		SELECT real_path, mtime_ns, size, duration, bitrate, sample_rate, bit_depth, flags
		FROM file_metadata_cache
		WHERE real_path = ?`
	var rec MetadataRecord
	err := d.reader.QueryRowContext(ctx, q, realPath).Scan(
		&rec.RealPath,
		&rec.MtimeNs,
		&rec.Size,
		&rec.Duration,
		&rec.Bitrate,
		&rec.SampleRate,
		&rec.BitDepth,
		&rec.Flags,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return MetadataRecord{}, false, nil
	}
	if err != nil {
		return MetadataRecord{}, false, err
	}
	return rec, true, nil
}

// GetMetadataBatch looks up cached audio metadata records for all realPaths in chunked queries.
func (d *DB) GetMetadataBatch(ctx context.Context, realPaths []string) (map[string]MetadataRecord, error) {
	out := make(map[string]MetadataRecord, len(realPaths))
	if len(realPaths) == 0 {
		return out, nil
	}

	for start := 0; start < len(realPaths); start += sqliteBindChunk {
		end := min(start+sqliteBindChunk, len(realPaths))
		chunk := realPaths[start:end]

		var b strings.Builder
		b.WriteString(`SELECT real_path, mtime_ns, size, duration, bitrate, sample_rate, bit_depth, flags FROM file_metadata_cache WHERE real_path IN (`)
		args := make([]any, len(chunk))
		for i, p := range chunk {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('?')
			args[i] = p
		}
		b.WriteByte(')')

		if err := d.scanMetadataRows(ctx, b.String(), args, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// LoadAllMetadata loads all cached file metadata records keyed by real_path.
func (d *DB) LoadAllMetadata(ctx context.Context) (map[string]MetadataRecord, error) {
	out := make(map[string]MetadataRecord)
	if err := d.ForEachMetadata(ctx, func(rec MetadataRecord) error {
		out[rec.RealPath] = rec
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// ForEachMetadata streams all cached file metadata records to fn without forcing
// callers to materialize an intermediate map.
func (d *DB) ForEachMetadata(ctx context.Context, fn func(MetadataRecord) error) error {
	const q = `SELECT real_path, mtime_ns, size, duration, bitrate, sample_rate, bit_depth, flags FROM file_metadata_cache`
	return d.scanMetadataQuery(ctx, q, nil, fn)
}

// ForEachMetadataPath streams every cached real_path without decoding audio metadata columns.
func (d *DB) ForEachMetadataPath(ctx context.Context, fn func(realPath string) error) error {
	rows, err := d.reader.QueryContext(ctx, `SELECT real_path FROM file_metadata_cache`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (d *DB) scanMetadataRows(ctx context.Context, query string, args []any, dst map[string]MetadataRecord) error {
	return d.scanMetadataQuery(ctx, query, args, func(rec MetadataRecord) error {
		dst[rec.RealPath] = rec
		return nil
	})
}

func (d *DB) scanMetadataQuery(ctx context.Context, query string, args []any, fn func(MetadataRecord) error) error {
	rows, err := d.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var rec MetadataRecord
		if err := rows.Scan(
			&rec.RealPath,
			&rec.MtimeNs,
			&rec.Size,
			&rec.Duration,
			&rec.Bitrate,
			&rec.SampleRate,
			&rec.BitDepth,
			&rec.Flags,
		); err != nil {
			return err
		}
		if err := fn(rec); err != nil {
			return err
		}
	}
	return rows.Err()
}

// UpsertMetadataBatch inserts or updates metadata cache records in bounded chunked transactions.
func (d *DB) UpsertMetadataBatch(ctx context.Context, records []MetadataRecord) error {
	if len(records) == 0 {
		return nil
	}
	const q = `
		INSERT INTO file_metadata_cache (real_path, mtime_ns, size, duration, bitrate, sample_rate, bit_depth, flags)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(real_path) DO UPDATE SET
			mtime_ns    = excluded.mtime_ns,
			size        = excluded.size,
			duration    = excluded.duration,
			bitrate     = excluded.bitrate,
			sample_rate = excluded.sample_rate,
			bit_depth   = excluded.bit_depth,
			flags       = excluded.flags`
	for chunk := range slices.Chunk(records, metadataBatchChunk) {
		if err := d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
			stmt, err := tx.PrepareContext(ctx, q)
			if err != nil {
				return err
			}
			defer func() { _ = stmt.Close() }()

			for _, rec := range chunk {
				if _, err := stmt.ExecContext(ctx,
					rec.RealPath,
					rec.MtimeNs,
					int64(rec.Size),
					int64(rec.Duration),
					int64(rec.Bitrate),
					int64(rec.SampleRate),
					int64(rec.BitDepth),
					int64(rec.Flags),
				); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// DeleteMetadataBatch removes metadata cache rows for the specified real_path values in bounded chunks.
func (d *DB) DeleteMetadataBatch(ctx context.Context, realPaths []string) error {
	if len(realPaths) == 0 {
		return nil
	}
	for chunk := range slices.Chunk(realPaths, metadataBatchChunk) {
		if err := d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
			stmt, err := tx.PrepareContext(ctx, `DELETE FROM file_metadata_cache WHERE real_path = ?`)
			if err != nil {
				return err
			}
			defer func() { _ = stmt.Close() }()

			for _, p := range chunk {
				if _, err := stmt.ExecContext(ctx, p); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// UpsertTransfer inserts a transfer or updates an existing transfer matching (direction, username, virt_path).
func (d *DB) UpsertTransfer(ctx context.Context, tr TransferRecord) error {
	now := time.Now().UTC()
	if tr.CreatedAt.IsZero() {
		tr.CreatedAt = now
	}
	if tr.UpdatedAt.IsZero() {
		tr.UpdatedAt = now
	}

	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		const q = `
			INSERT INTO transfers (id, direction, state, username, virt_path, local_path, size, bytes_done, error, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(direction, username, virt_path) DO UPDATE SET
				state      = excluded.state,
				local_path = excluded.local_path,
				size       = excluded.size,
				bytes_done = excluded.bytes_done,
				error      = excluded.error,
				updated_at = excluded.updated_at`
		_, err := tx.ExecContext(ctx, q,
			tr.ID,
			int64(tr.Direction),
			int64(tr.State),
			tr.Username,
			tr.VirtPath,
			tr.LocalPath,
			int64(tr.Size),
			int64(tr.BytesDone),
			tr.Error,
			tr.CreatedAt.UnixMilli(),
			tr.UpdatedAt.UnixMilli(),
		)
		return err
	})
}

// UpdateTransferState updates state, bytes_done, error, and updated_at for a single transfer ID.
func (d *DB) UpdateTransferState(ctx context.Context, cp TransferCheckpoint) error {
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = time.Now().UTC()
	}
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		const q = `
			UPDATE transfers
			SET state = ?, bytes_done = ?, error = ?, updated_at = ?
			WHERE id = ?`
		res, err := tx.ExecContext(ctx, q,
			int64(cp.State),
			int64(cp.BytesDone),
			cp.Error,
			cp.UpdatedAt.UnixMilli(),
			cp.ID,
		)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// UpdateTransferCheckpoints applies a batch of transfer state/progress checkpoints in one transaction.
func (d *DB) UpdateTransferCheckpoints(ctx context.Context, cps []TransferCheckpoint) error {
	if len(cps) == 0 {
		return nil
	}
	now := time.Now().UTC()
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		const q = `
			UPDATE transfers
			SET state = ?, bytes_done = ?, error = ?, updated_at = ?
			WHERE id = ?`
		stmt, err := tx.PrepareContext(ctx, q)
		if err != nil {
			return err
		}
		defer func() { _ = stmt.Close() }()

		for _, cp := range cps {
			updatedAt := cp.UpdatedAt
			if updatedAt.IsZero() {
				updatedAt = now
			}
			if _, err := stmt.ExecContext(ctx,
				int64(cp.State),
				int64(cp.BytesDone),
				cp.Error,
				updatedAt.UnixMilli(),
				cp.ID,
			); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetTransfer retrieves a transfer by ID.
func (d *DB) GetTransfer(ctx context.Context, id string) (TransferRecord, bool, error) {
	const q = `
		SELECT id, direction, state, username, virt_path, local_path, size, bytes_done, error, created_at, updated_at
		FROM transfers
		WHERE id = ?`
	var tr TransferRecord
	var createdMs, updatedMs int64
	err := d.reader.QueryRowContext(ctx, q, id).Scan(
		&tr.ID,
		&tr.Direction,
		&tr.State,
		&tr.Username,
		&tr.VirtPath,
		&tr.LocalPath,
		&tr.Size,
		&tr.BytesDone,
		&tr.Error,
		&createdMs,
		&updatedMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return TransferRecord{}, false, nil
	}
	if err != nil {
		return TransferRecord{}, false, err
	}
	tr.CreatedAt = time.UnixMilli(createdMs).UTC()
	tr.UpdatedAt = time.UnixMilli(updatedMs).UTC()
	return tr, true, nil
}

// ListTransfers loads persisted transfers optionally filtered by direction and/or state.
func (d *DB) ListTransfers(ctx context.Context, direction, state *uint8) ([]TransferRecord, error) {
	var b strings.Builder
	b.WriteString(`SELECT id, direction, state, username, virt_path, local_path, size, bytes_done, error, created_at, updated_at FROM transfers WHERE 1=1`)
	var args []any
	if direction != nil {
		b.WriteString(` AND direction = ?`)
		args = append(args, int64(*direction))
	}
	if state != nil {
		b.WriteString(` AND state = ?`)
		args = append(args, int64(*state))
	}
	b.WriteString(` ORDER BY created_at ASC, id ASC`)

	rows, err := d.reader.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	return scanTransferRows(rows)
}

// ListActiveTransfers loads all persisted transfers whose state != completedState,
// allowing daemon startup to keep completed history cold on disk.
func (d *DB) ListActiveTransfers(ctx context.Context, completedState uint8) ([]TransferRecord, error) {
	const q = `
		SELECT id, direction, state, username, virt_path, local_path, size, bytes_done, error, created_at, updated_at
		FROM transfers
		WHERE state != ?
		ORDER BY created_at ASC, id ASC`
	rows, err := d.reader.QueryContext(ctx, q, int64(completedState))
	if err != nil {
		return nil, err
	}
	return scanTransferRows(rows)
}

// QueryTransfersPage returns paginated flat or user-grouped transfer history plus state counts.
func (d *DB) QueryTransfersPage(ctx context.Context, q TransferPageQuery) (TransferPageResult, error) {
	userNeedle := strings.ToLower(strings.TrimSpace(q.UserQuery))
	limit := q.Limit
	if limit <= 0 {
		if q.Grouped {
			limit = 30
		} else {
			limit = 100
		}
	}
	offset := max(0, q.Offset)

	counts, err := d.countTransferStates(ctx, q.Direction, userNeedle)
	if err != nil {
		return TransferPageResult{}, err
	}

	total := counts.forState(q.State)
	res := TransferPageResult{
		Items:  []TransferRecord{},
		Total:  total,
		Counts: counts,
	}
	if total == 0 {
		return res, nil
	}

	const priorityExpr = `CASE state WHEN 1 THEN 3 WHEN 0 THEN 2 WHEN 2 THEN 1 WHEN 4 THEN 1 ELSE 0 END`
	itemOrder, userOrderExpr := transferSortOrders(q.Sort, q.Dir, priorityExpr)

	if !q.Grouped {
		if offset >= total {
			return res, nil
		}
		var b strings.Builder
		b.WriteString(`SELECT id, direction, state, username, virt_path, local_path, size, bytes_done, error, created_at, updated_at FROM transfers WHERE direction = ?`)
		args := []any{int64(q.Direction)}
		if q.State != nil {
			b.WriteString(` AND state = ?`)
			args = append(args, int64(*q.State))
		}
		if userNeedle != "" {
			b.WriteString(` AND instr(lower(username), ?) > 0`)
			args = append(args, userNeedle)
		}
		b.WriteString(` ORDER BY ` + itemOrder + ` LIMIT ? OFFSET ?`)
		args = append(args, limit, offset)

		rows, err := d.reader.QueryContext(ctx, b.String(), args...)
		if err != nil {
			return TransferPageResult{}, err
		}
		items, err := scanTransferRows(rows)
		if err != nil {
			return TransferPageResult{}, err
		}
		if items == nil {
			items = []TransferRecord{}
		}
		res.Items = items
		return res, nil
	}

	// Grouped mode: count distinct users matching filter, then page by user.
	var cb strings.Builder
	cb.WriteString(`SELECT COUNT(DISTINCT username) FROM transfers WHERE direction = ?`)
	cArgs := []any{int64(q.Direction)}
	if q.State != nil {
		cb.WriteString(` AND state = ?`)
		cArgs = append(cArgs, int64(*q.State))
	}
	if userNeedle != "" {
		cb.WriteString(` AND instr(lower(username), ?) > 0`)
		cArgs = append(cArgs, userNeedle)
	}
	if err := d.reader.QueryRowContext(ctx, cb.String(), cArgs...).Scan(&res.TotalUsers); err != nil {
		return TransferPageResult{}, err
	}
	if offset >= res.TotalUsers {
		return res, nil
	}

	var ub strings.Builder
	ub.WriteString(`SELECT username FROM transfers WHERE direction = ?`)
	uArgs := []any{int64(q.Direction)}
	if q.State != nil {
		ub.WriteString(` AND state = ?`)
		uArgs = append(uArgs, int64(*q.State))
	}
	if userNeedle != "" {
		ub.WriteString(` AND instr(lower(username), ?) > 0`)
		uArgs = append(uArgs, userNeedle)
	}
	ub.WriteString(` GROUP BY username ORDER BY ` + userOrderExpr + ` LIMIT ? OFFSET ?`)
	uArgs = append(uArgs, limit, offset)

	uRows, err := d.reader.QueryContext(ctx, ub.String(), uArgs...)
	if err != nil {
		return TransferPageResult{}, err
	}
	users, err := scanUsernames(uRows)
	if err != nil {
		return TransferPageResult{}, err
	}

	if len(users) == 0 {
		return res, nil
	}

	var fb strings.Builder
	fb.WriteString(`SELECT id, direction, state, username, virt_path, local_path, size, bytes_done, error, created_at, updated_at FROM transfers WHERE direction = ?`)
	fArgs := make([]any, 0, 2+len(users))
	fArgs = append(fArgs, int64(q.Direction))
	if q.State != nil {
		fb.WriteString(` AND state = ?`)
		fArgs = append(fArgs, int64(*q.State))
	}
	fb.WriteString(` AND username IN (`)
	for i, u := range users {
		if i > 0 {
			fb.WriteString(`,`)
		}
		fb.WriteString(`?`)
		fArgs = append(fArgs, u)
	}
	fb.WriteString(`) ORDER BY ` + itemOrder)

	rows, err := d.reader.QueryContext(ctx, fb.String(), fArgs...)
	if err != nil {
		return TransferPageResult{}, err
	}
	items, err := scanTransferRows(rows)
	if err != nil {
		return TransferPageResult{}, err
	}
	if items == nil {
		items = []TransferRecord{}
	} else if len(users) > 1 {
		userOrder := make(map[string]int, len(users))
		for i, u := range users {
			userOrder[u] = i
		}
		slices.SortStableFunc(items, func(a, b TransferRecord) int {
			return cmp.Compare(userOrder[a.Username], userOrder[b.Username])
		})
	}
	res.Items = items
	return res, nil
}

func transferSortOrders(sortBy, dir, priorityExpr string) (itemOrder, userOrder string) {
	key := strings.ToLower(strings.TrimSpace(sortBy))
	switch key {
	case "created", "recent", "user":
	default:
		key = "status"
	}

	order := "DESC"
	switch strings.ToLower(strings.TrimSpace(dir)) {
	case "asc":
		order = "ASC"
	case "desc":
		order = "DESC"
	default:
		if key == "user" {
			order = "ASC"
		}
	}

	switch key {
	case "created":
		itemOrder = "created_at " + order + ", id ASC"
		if order == "ASC" {
			userOrder = "MIN(created_at) ASC, username ASC"
		} else {
			userOrder = "MAX(created_at) DESC, username ASC"
		}
	case "recent":
		itemOrder = "updated_at " + order + ", id ASC"
		if order == "ASC" {
			userOrder = "MIN(updated_at) ASC, username ASC"
		} else {
			userOrder = "MAX(updated_at) DESC, username ASC"
		}
	case "user":
		itemOrder = "lower(username) " + order + ", created_at DESC, id ASC"
		userOrder = "lower(username) " + order + ", username ASC"
	default:
		itemOrder = priorityExpr + " " + order + ", created_at " + order + ", id ASC"
		userOrder = "MAX(" + priorityExpr + ") " + order + ", MAX(created_at) " + order + ", username ASC"
	}
	return itemOrder, userOrder
}

func (d *DB) countTransferStates(ctx context.Context, direction uint8, userNeedle string) (TransferStateCounts, error) {
	var b strings.Builder
	b.WriteString(`SELECT state, COUNT(*) FROM transfers WHERE direction = ?`)
	args := []any{int64(direction)}
	if userNeedle != "" {
		b.WriteString(` AND instr(lower(username), ?) > 0`)
		args = append(args, userNeedle)
	}
	b.WriteString(` GROUP BY state`)

	rows, err := d.reader.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return TransferStateCounts{}, err
	}
	defer func() { _ = rows.Close() }()

	var counts TransferStateCounts
	for rows.Next() {
		var st, cnt int64
		if err := rows.Scan(&st, &cnt); err != nil {
			return TransferStateCounts{}, err
		}
		n := int(cnt)
		counts.All += n
		switch st {
		case 0:
			counts.Queued += n
		case 1:
			counts.Transferring += n
		case 2:
			counts.Paused += n
		case 3:
			counts.Completed += n
		case 4:
			counts.Errored += n
		}
	}
	if err := rows.Err(); err != nil {
		return TransferStateCounts{}, err
	}
	return counts, nil
}

func (c TransferStateCounts) forState(state *uint8) int {
	if state == nil {
		return c.All
	}
	switch *state {
	case 0:
		return c.Queued
	case 1:
		return c.Transferring
	case 2:
		return c.Paused
	case 3:
		return c.Completed
	case 4:
		return c.Errored
	default:
		return 0
	}
}

func scanUsernames(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanTransferRows(rows *sql.Rows) ([]TransferRecord, error) {
	defer func() { _ = rows.Close() }()

	var out []TransferRecord
	for rows.Next() {
		var tr TransferRecord
		var createdMs, updatedMs int64
		if err := rows.Scan(
			&tr.ID,
			&tr.Direction,
			&tr.State,
			&tr.Username,
			&tr.VirtPath,
			&tr.LocalPath,
			&tr.Size,
			&tr.BytesDone,
			&tr.Error,
			&createdMs,
			&updatedMs,
		); err != nil {
			return nil, err
		}
		tr.CreatedAt = time.UnixMilli(createdMs).UTC()
		tr.UpdatedAt = time.UnixMilli(updatedMs).UTC()
		out = append(out, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteTransfer removes a transfer row by ID.
func (d *DB) DeleteTransfer(ctx context.Context, id string) error {
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM transfers WHERE id = ?`, id)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// DeleteCompletedTransfers deletes transfers matching completedState (and optional direction), returning deleted count.
func (d *DB) DeleteCompletedTransfers(ctx context.Context, direction *uint8, completedState uint8) (int64, error) {
	return submitResult(d, ctx, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		var res sql.Result
		var execErr error
		if direction != nil {
			res, execErr = tx.ExecContext(ctx, `DELETE FROM transfers WHERE direction = ? AND state = ?`, int64(*direction), int64(completedState))
		} else {
			res, execErr = tx.ExecContext(ctx, `DELETE FROM transfers WHERE state = ?`, int64(completedState))
		}
		if execErr != nil {
			return 0, execErr
		}
		return res.RowsAffected()
	})
}

// DeleteTransfersFiltered removes persisted transfers matching direction, optional states, and optional username substring.
func (d *DB) DeleteTransfersFiltered(ctx context.Context, direction uint8, states []uint8, userQuery string) (int64, error) {
	userNeedle := strings.ToLower(strings.TrimSpace(userQuery))
	return submitResult(d, ctx, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		var b strings.Builder
		b.WriteString(`DELETE FROM transfers WHERE direction = ?`)
		args := make([]any, 0, 2+len(states))
		args = append(args, int64(direction))
		if len(states) > 0 {
			b.WriteString(` AND state IN (`)
			for i, st := range states {
				if i > 0 {
					b.WriteString(`,`)
				}
				b.WriteString(`?`)
				args = append(args, int64(st))
			}
			b.WriteString(`)`)
		}
		if userNeedle != "" {
			b.WriteString(` AND instr(lower(username), ?) > 0`)
			args = append(args, userNeedle)
		}
		res, err := tx.ExecContext(ctx, b.String(), args...)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	})
}

// InsertChatMessage persists a chat message (automatically indexing it into chat_messages_fts)
// and returns the assigned row ID.
func (d *DB) InsertChatMessage(ctx context.Context, msg ChatMessage) (int64, error) {
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now().UTC()
	}
	return submitResult(d, ctx, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		const q = `
			INSERT INTO chat_messages (kind, channel, sender, body, is_outgoing, timestamp)
			VALUES (?, ?, ?, ?, ?, ?)`
		res, execErr := tx.ExecContext(ctx, q,
			int64(msg.Kind),
			msg.Channel,
			msg.Sender,
			msg.Body,
			boolToInt(msg.IsOutgoing),
			msg.Timestamp.UnixMilli(),
		)
		if execErr != nil {
			return 0, execErr
		}
		return res.LastInsertId()
	})
}

// ListChatMessages returns paginated messages for a room or DM channel ordered newest-first
// (timestamp DESC, id DESC). When BeforeID > 0, only messages with id < BeforeID are returned.
func (d *DB) ListChatMessages(ctx context.Context, q ChatListQuery) ([]ChatMessage, error) {
	limit := clampLimit(q.Limit)
	offset := max(0, q.Offset)

	var b strings.Builder
	b.WriteString(`SELECT id, kind, channel, sender, body, is_outgoing, timestamp FROM chat_messages WHERE kind = ? AND channel = ?`)
	args := []any{int64(q.Kind), q.Channel}
	if q.BeforeID > 0 {
		b.WriteString(` AND id < ?`)
		args = append(args, q.BeforeID)
		offset = 0
	}
	b.WriteString(` ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?`)
	args = append(args, limit, offset)

	return d.scanChatMessages(ctx, b.String(), args...)
}

// ListPrivateMessagePeers returns distinct DM peer usernames sorted by most recent activity.
func (d *DB) ListPrivateMessagePeers(ctx context.Context) ([]string, error) {
	rows, err := d.reader.QueryContext(
		ctx,
		`SELECT channel FROM chat_messages WHERE kind = ? GROUP BY channel ORDER BY MAX(timestamp) DESC, MAX(id) DESC`,
		int64(ChatPrivate),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var peer string
		if err := rows.Scan(&peer); err != nil {
			return nil, err
		}
		if peer != "" {
			out = append(out, peer)
		}
	}
	return out, rows.Err()
}

// SearchChatMessages queries chat_messages_fts using FTS5 MATCH, ordered newest-first.
func (d *DB) SearchChatMessages(ctx context.Context, q ChatSearchQuery) ([]ChatMessage, error) {
	trimmed := strings.TrimSpace(q.Query)
	if trimmed == "" {
		return nil, nil
	}
	limit := clampLimit(q.Limit)
	offset := max(0, q.Offset)

	var b strings.Builder
	b.WriteString(`SELECT m.id, m.kind, m.channel, m.sender, m.body, m.is_outgoing, m.timestamp
		FROM chat_messages_fts f
		JOIN chat_messages m ON m.id = f.rowid
		WHERE chat_messages_fts MATCH ?`)
	args := []any{trimmed}
	if q.Kind != nil {
		b.WriteString(` AND m.kind = ?`)
		args = append(args, int64(*q.Kind))
	}
	if q.Channel != "" {
		b.WriteString(` AND m.channel = ?`)
		args = append(args, q.Channel)
	}
	b.WriteString(` ORDER BY m.timestamp DESC, m.id DESC LIMIT ? OFFSET ?`)
	args = append(args, limit, offset)

	return d.scanChatMessages(ctx, b.String(), args...)
}

func (d *DB) scanChatMessages(ctx context.Context, query string, args ...any) ([]ChatMessage, error) {
	rows, err := d.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ChatMessage
	for rows.Next() {
		var m ChatMessage
		var outgoing int64
		var tsMs int64
		if err := rows.Scan(&m.ID, &m.Kind, &m.Channel, &m.Sender, &m.Body, &outgoing, &tsMs); err != nil {
			return nil, err
		}
		m.IsOutgoing = outgoing != 0
		m.Timestamp = time.UnixMilli(tsMs).UTC()
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteChatMessage deletes a chat message by ID (triggering automatic FTS5 cleanup).
func (d *DB) DeleteChatMessage(ctx context.Context, id int64) error {
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM chat_messages WHERE id = ?`, id)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// DeleteChannelMessages deletes all messages in a room or DM channel and returns the count removed.
func (d *DB) DeleteChannelMessages(ctx context.Context, kind ChatKind, channel string) (int64, error) {
	return submitResult(d, ctx, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		res, execErr := tx.ExecContext(ctx, `DELETE FROM chat_messages WHERE kind = ? AND channel = ?`, int64(kind), channel)
		if execErr != nil {
			return 0, execErr
		}
		return res.RowsAffected()
	})
}

// RecordSearchHistory inserts or updates a search query's last_used_at timestamp.
func (d *DB) RecordSearchHistory(ctx context.Context, query string, usedAt time.Time) error {
	query = strings.TrimSpace(query)
	if query == "" {
		return errors.New("store: search history query must not be empty")
	}
	if usedAt.IsZero() {
		usedAt = time.Now().UTC()
	}
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		const q = `
			INSERT INTO search_history (query, last_used_at)
			VALUES (?, ?)
			ON CONFLICT(query) DO UPDATE SET last_used_at = excluded.last_used_at`
		if _, err := tx.ExecContext(ctx, q, query, usedAt.UnixMilli()); err != nil {
			return err
		}
		const trimQ = `
			DELETE FROM search_history
			WHERE query NOT IN (
				SELECT query FROM search_history
				ORDER BY last_used_at DESC, query ASC
				LIMIT 100
			)`
		_, err := tx.ExecContext(ctx, trimQ)
		return err
	})
}

// ListSearchHistory returns recent search history entries ordered newest-first.
func (d *DB) ListSearchHistory(ctx context.Context, limit int) ([]SearchHistoryEntry, error) {
	limit = clampLimit(limit)
	const q = `SELECT query, last_used_at FROM search_history ORDER BY last_used_at DESC, query ASC LIMIT ?`
	rows, err := d.reader.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []SearchHistoryEntry
	for rows.Next() {
		var entry SearchHistoryEntry
		var tsMs int64
		if err := rows.Scan(&entry.Query, &tsMs); err != nil {
			return nil, err
		}
		entry.LastUsedAt = time.UnixMilli(tsMs).UTC()
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteSearchHistory removes a single entry from search_history.
func (d *DB) DeleteSearchHistory(ctx context.Context, query string) error {
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM search_history WHERE query = ?`, query)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ClearSearchHistory removes all entries from search_history.
func (d *DB) ClearSearchHistory(ctx context.Context) error {
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM search_history`)
		return err
	})
}

// UpsertWishlist creates or updates a wishlist search entry.
func (d *DB) UpsertWishlist(ctx context.Context, w WishlistEntry) error {
	if strings.TrimSpace(w.ID) == "" {
		return errors.New("store: wishlist id must not be empty")
	}
	if strings.TrimSpace(w.Query) == "" {
		return errors.New("store: wishlist query must not be empty")
	}
	if strings.TrimSpace(w.FilterJSON) == "" {
		w.FilterJSON = "{}"
	}
	if w.CreatedAt.IsZero() {
		w.CreatedAt = time.Now().UTC()
	}
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		const q = `
			INSERT INTO wishlists (id, query, auto_search, filter_json, created_at)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				query       = excluded.query,
				auto_search = excluded.auto_search,
				filter_json = excluded.filter_json`
		_, err := tx.ExecContext(ctx, q,
			w.ID,
			w.Query,
			boolToInt(w.AutoSearch),
			w.FilterJSON,
			w.CreatedAt.UnixMilli(),
		)
		return err
	})
}

// GetWishlist retrieves a single wishlist entry by ID.
func (d *DB) GetWishlist(ctx context.Context, id string) (WishlistEntry, bool, error) {
	const q = `SELECT id, query, auto_search, filter_json, created_at FROM wishlists WHERE id = ?`
	var w WishlistEntry
	var autoSearch int64
	var createdMs int64
	err := d.reader.QueryRowContext(ctx, q, id).Scan(&w.ID, &w.Query, &autoSearch, &w.FilterJSON, &createdMs)
	if errors.Is(err, sql.ErrNoRows) {
		return WishlistEntry{}, false, nil
	}
	if err != nil {
		return WishlistEntry{}, false, err
	}
	w.AutoSearch = autoSearch != 0
	w.CreatedAt = time.UnixMilli(createdMs).UTC()
	return w, true, nil
}

// GetWishlistByQuery retrieves a single wishlist entry by exact query text.
func (d *DB) GetWishlistByQuery(ctx context.Context, query string) (WishlistEntry, bool, error) {
	const q = `SELECT id, query, auto_search, filter_json, created_at FROM wishlists WHERE query = ?`
	var w WishlistEntry
	var autoSearch int64
	var createdMs int64
	err := d.reader.QueryRowContext(ctx, q, strings.TrimSpace(query)).Scan(&w.ID, &w.Query, &autoSearch, &w.FilterJSON, &createdMs)
	if errors.Is(err, sql.ErrNoRows) {
		return WishlistEntry{}, false, nil
	}
	if err != nil {
		return WishlistEntry{}, false, err
	}
	w.AutoSearch = autoSearch != 0
	w.CreatedAt = time.UnixMilli(createdMs).UTC()
	return w, true, nil
}

// ListWishlists returns all saved wishlists ordered by creation time.
func (d *DB) ListWishlists(ctx context.Context) ([]WishlistEntry, error) {
	const q = `SELECT id, query, auto_search, filter_json, created_at FROM wishlists ORDER BY created_at ASC, id ASC`
	rows, err := d.reader.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []WishlistEntry
	for rows.Next() {
		var w WishlistEntry
		var autoSearch int64
		var createdMs int64
		if err := rows.Scan(&w.ID, &w.Query, &autoSearch, &w.FilterJSON, &createdMs); err != nil {
			return nil, err
		}
		w.AutoSearch = autoSearch != 0
		w.CreatedAt = time.UnixMilli(createdMs).UTC()
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteWishlist deletes a wishlist entry by ID.
func (d *DB) DeleteWishlist(ctx context.Context, id string) error {
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM wishlists WHERE id = ?`, id)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// UpsertWishlistResults persists deduplicated hits for a wishlist ID and keeps at most maxPerWishlist newest rows.
func (d *DB) UpsertWishlistResults(ctx context.Context, wishlistID string, rows []WishlistResultRecord, maxPerWishlist int) error {
	if strings.TrimSpace(wishlistID) == "" {
		return errors.New("store: wishlist id must not be empty")
	}
	if len(rows) == 0 {
		return nil
	}
	if maxPerWishlist > 0 && len(rows) > maxPerWishlist {
		rows = rows[len(rows)-maxPerWishlist:]
	}
	const q = `
		INSERT INTO wishlist_results (
			wishlist_id, username, country, upload_speed, queue_len, slot_available,
			virt_path, size, duration, bitrate, sample_rate, bit_depth, is_vbr, is_private, seen_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(wishlist_id, username, virt_path) DO UPDATE SET
			country        = excluded.country,
			upload_speed   = excluded.upload_speed,
			queue_len      = excluded.queue_len,
			slot_available = excluded.slot_available,
			size           = excluded.size,
			duration       = excluded.duration,
			bitrate        = excluded.bitrate,
			sample_rate    = excluded.sample_rate,
			bit_depth      = excluded.bit_depth,
			is_vbr         = excluded.is_vbr,
			is_private     = excluded.is_private,
			seen_at        = excluded.seen_at`

	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, q)
		if err != nil {
			return err
		}
		defer func() { _ = stmt.Close() }()

		nowMs := time.Now().UTC().UnixMilli()
		for _, r := range rows {
			seenMs := nowMs
			if !r.SeenAt.IsZero() {
				seenMs = r.SeenAt.UnixMilli()
			}
			if _, err := stmt.ExecContext(ctx,
				wishlistID,
				r.Username,
				r.Country,
				int64(r.UploadSpeed),
				int64(r.QueueLen),
				boolToInt(r.SlotAvailable),
				r.VirtPath,
				int64(r.Size),
				int64(r.Duration),
				int64(r.Bitrate),
				int64(r.SampleRate),
				int64(r.BitDepth),
				boolToInt(r.IsVBR),
				boolToInt(r.IsPrivate),
				seenMs,
			); err != nil {
				return err
			}
		}

		if maxPerWishlist > 0 {
			const trimQ = `
				DELETE FROM wishlist_results
				WHERE wishlist_id = ?
				  AND (username, virt_path) NOT IN (
					SELECT username, virt_path FROM wishlist_results
					WHERE wishlist_id = ?
					ORDER BY seen_at DESC, username ASC, virt_path ASC
					LIMIT ?
				  )`
			if _, err := tx.ExecContext(ctx, trimQ, wishlistID, wishlistID, maxPerWishlist); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListWishlistResults returns persisted hits for wishlistID ordered oldest-first for session restoration.
func (d *DB) ListWishlistResults(ctx context.Context, wishlistID string) ([]WishlistResultRecord, error) {
	const q = `
		SELECT wishlist_id, username, country, upload_speed, queue_len, slot_available,
		       virt_path, size, duration, bitrate, sample_rate, bit_depth, is_vbr, is_private, seen_at
		FROM wishlist_results
		WHERE wishlist_id = ?
		ORDER BY seen_at ASC, username ASC, virt_path ASC`
	rows, err := d.reader.QueryContext(ctx, q, wishlistID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []WishlistResultRecord
	for rows.Next() {
		var r WishlistResultRecord
		var speed, qLen, slot, size, dur, br, sr, bd, vbr, priv, seenMs int64
		if err := rows.Scan(
			&r.WishlistID,
			&r.Username,
			&r.Country,
			&speed,
			&qLen,
			&slot,
			&r.VirtPath,
			&size,
			&dur,
			&br,
			&sr,
			&bd,
			&vbr,
			&priv,
			&seenMs,
		); err != nil {
			return nil, err
		}
		r.UploadSpeed = uint32(max(0, speed))
		r.QueueLen = uint32(max(0, qLen))
		r.SlotAvailable = slot != 0
		r.Size = uint64(max(0, size))
		r.Duration = uint32(max(0, dur))
		r.Bitrate = uint32(max(0, br))
		r.SampleRate = uint32(max(0, sr))
		r.BitDepth = uint8(max(0, bd))
		r.IsVBR = vbr != 0
		r.IsPrivate = priv != 0
		r.SeenAt = time.UnixMilli(seenMs).UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteWishlistResults removes all persisted hits for a wishlist ID.
func (d *DB) DeleteWishlistResults(ctx context.Context, wishlistID string) error {
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM wishlist_results WHERE wishlist_id = ?`, wishlistID)
		return err
	})
}

// UpsertPeer inserts or updates buddy, ban, ignore, and note metadata for a username.
func (d *DB) UpsertPeer(ctx context.Context, p PeerRecord) error {
	if strings.TrimSpace(p.Username) == "" {
		return errors.New("store: peer username must not be empty")
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = time.Now().UTC()
	}
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		const q = `
			INSERT INTO peers (username, is_buddy, is_banned, is_ignored, note, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(username) DO UPDATE SET
				is_buddy   = excluded.is_buddy,
				is_banned  = excluded.is_banned,
				is_ignored = excluded.is_ignored,
				note       = excluded.note,
				updated_at = excluded.updated_at`
		_, err := tx.ExecContext(ctx, q,
			p.Username,
			boolToInt(p.IsBuddy),
			boolToInt(p.IsBanned),
			boolToInt(p.IsIgnored),
			p.Note,
			p.UpdatedAt.UnixMilli(),
		)
		return err
	})
}

// GetPeer retrieves peer metadata by username.
func (d *DB) GetPeer(ctx context.Context, username string) (PeerRecord, bool, error) {
	const q = `SELECT username, is_buddy, is_banned, is_ignored, note, updated_at FROM peers WHERE username = ?`
	var p PeerRecord
	var isBuddy, isBanned, isIgnored, updatedMs int64
	err := d.reader.QueryRowContext(ctx, q, username).Scan(
		&p.Username,
		&isBuddy,
		&isBanned,
		&isIgnored,
		&p.Note,
		&updatedMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return PeerRecord{}, false, nil
	}
	if err != nil {
		return PeerRecord{}, false, err
	}
	p.IsBuddy = isBuddy != 0
	p.IsBanned = isBanned != 0
	p.IsIgnored = isIgnored != 0
	p.UpdatedAt = time.UnixMilli(updatedMs).UTC()
	return p, true, nil
}

// ListPeers returns all persisted peer records ordered by username.
func (d *DB) ListPeers(ctx context.Context) ([]PeerRecord, error) {
	return d.queryPeers(ctx, `SELECT username, is_buddy, is_banned, is_ignored, note, updated_at FROM peers ORDER BY username ASC`)
}

// ListBuddies returns all peers marked as buddies ordered by username.
func (d *DB) ListBuddies(ctx context.Context) ([]PeerRecord, error) {
	return d.queryPeers(ctx, `SELECT username, is_buddy, is_banned, is_ignored, note, updated_at FROM peers WHERE is_buddy = 1 ORDER BY username ASC`)
}

// ListBannedPeers returns all peers marked as banned ordered by username.
func (d *DB) ListBannedPeers(ctx context.Context) ([]PeerRecord, error) {
	return d.queryPeers(ctx, `SELECT username, is_buddy, is_banned, is_ignored, note, updated_at FROM peers WHERE is_banned = 1 ORDER BY username ASC`)
}

// ListIgnoredPeers returns all peers marked as ignored ordered by username.
func (d *DB) ListIgnoredPeers(ctx context.Context) ([]PeerRecord, error) {
	return d.queryPeers(ctx, `SELECT username, is_buddy, is_banned, is_ignored, note, updated_at FROM peers WHERE is_ignored = 1 ORDER BY username ASC`)
}

func (d *DB) queryPeers(ctx context.Context, query string) ([]PeerRecord, error) {
	rows, err := d.reader.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []PeerRecord
	for rows.Next() {
		var p PeerRecord
		var isBuddy, isBanned, isIgnored, updatedMs int64
		if err := rows.Scan(&p.Username, &isBuddy, &isBanned, &isIgnored, &p.Note, &updatedMs); err != nil {
			return nil, err
		}
		p.IsBuddy = isBuddy != 0
		p.IsBanned = isBanned != 0
		p.IsIgnored = isIgnored != 0
		p.UpdatedAt = time.UnixMilli(updatedMs).UTC()
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// DeletePeer removes a peer record by username.
func (d *DB) DeletePeer(ctx context.Context, username string) error {
	return d.submit(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM peers WHERE username = ?`, username)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func isMemoryDSN(dsn string) bool {
	return dsn == ":memory:" || strings.HasPrefix(dsn, ":memory:?") || strings.Contains(dsn, "mode=memory")
}

func buildDSN(dsn string, enableWAL, readOnly bool) string {
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	params := []string{
		"_busy_timeout=5000",
		"_synchronous=NORMAL",
		"_foreign_keys=on",
	}
	if enableWAL {
		params = append(params, "_journal_mode=WAL", "_txlock=immediate")
	}
	if readOnly {
		params = append(params, "_query_only=1")
	}
	return fmt.Sprintf("%s%s%s", dsn, sep, strings.Join(params, "&"))
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return defaultChatLimit
	}
	return min(limit, maxChatLimit)
}

func boolToInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
