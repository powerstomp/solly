package transfers

import (
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/powerstomp/sovlseek/internal/events"
)

// DownloadRequest describes a file to enqueue for download from a remote peer.
type DownloadRequest struct {
	Username string
	VirtPath string
	DestDir  string
	Size     uint64
	Paused   bool
}

// EnqueueDownload registers a download and sends QueueUpload when online.
func (m *Manager) EnqueueDownload(ctx context.Context, req DownloadRequest) (Snapshot, error) {
	if req.Username == "" || req.VirtPath == "" {
		return Snapshot{}, ErrInvalidRequest
	}

	m.mu.Lock()
	key := Key{Dir: DirDownload, Username: req.Username, VirtPath: req.VirtPath}
	if existing, ok := m.byKey[key]; ok {
		snap := m.snapshotLocked(existing)
		m.mu.Unlock()
		return snap, nil
	}

	now := time.Now()
	localPath := m.buildDownloadLocalPath(req.Username, req.VirtPath, req.DestDir)
	incompletePath := m.buildIncompletePath(req.Username, req.VirtPath)

	m.nextSeq++
	tr := &Transfer{
		ID:             makeTransferID(DirDownload, req.Username, req.VirtPath),
		Dir:            DirDownload,
		State:          StateQueued,
		Username:       req.Username,
		VirtPath:       req.VirtPath,
		LocalPath:      localPath,
		Size:           req.Size,
		CreatedAt:      now,
		UpdatedAt:      now,
		seq:            m.nextSeq,
		incompletePath: incompletePath,
	}

	if req.Paused {
		tr.State = StatePaused
	} else if req.Size > 0 && fileExistsWithSize(localPath, req.Size) {
		tr.State = StateCompleted
		tr.BytesDone.Store(req.Size)
	}

	m.byID[tr.ID] = tr
	m.byKey[key] = tr
	shouldDispatch := tr.State == StateQueued && m.online
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistUpsertRecord(ctx, rec)
	m.publishState(ev)
	if rec.State == StateCompleted {
		m.mu.Lock()
		m.recordCompletedLocked(tr)
		m.mu.Unlock()
	}

	if shouldDispatch {
		m.spawnAsync(func(bgCtx context.Context) {
			m.dispatchDownloadRequest(bgCtx, tr)
		})
	}

	m.mu.RLock()
	snap := m.snapshotLocked(tr)
	m.mu.RUnlock()
	return snap, nil
}

func (m *Manager) dispatchDownloadRequest(ctx context.Context, tr *Transfer) {
	m.mu.Lock()
	if tr.State != StateQueued {
		m.mu.Unlock()
		return
	}
	if !m.isOnline(tr.Username) {
		tr.State = StatePaused
		tr.Err = "offline"
		tr.UpdatedAt = time.Now()
		rec := tr.persistenceRecord()
		ev := m.eventPayloadLocked(tr)
		m.mu.Unlock()
		m.persistStateRecord(ctx, rec)
		m.publishState(ev)
		return
	}
	sender := m.deps.Sender
	tr.Err = ""
	tr.UpdatedAt = time.Now()
	username := tr.Username
	virtPath := tr.VirtPath
	m.mu.Unlock()

	if sender == nil {
		return
	}
	if err := sender.SendQueueUpload(ctx, username, virtPath); err != nil {
		m.mu.Lock()
		var (
			changed bool
			rec     PersistenceRecord
			ev      events.TransferPayload
		)
		if tr.State == StateQueued && tr.Token == 0 {
			tr.State = StateErrored
			tr.Err = err.Error()
			tr.UpdatedAt = time.Now()
			rec = tr.persistenceRecord()
			ev = m.eventPayloadLocked(tr)
			changed = true
		}
		m.mu.Unlock()
		if changed {
			m.persistStateRecord(ctx, rec)
			m.publishState(ev)
		}
	}
}

// PauseDownload pauses an active or queued download, closing any active socket.
func (m *Manager) PauseDownload(ctx context.Context, id string) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok || tr.Dir != DirDownload {
		m.mu.Unlock()
		return ErrTransferNotFound
	}
	if tr.State == StateCompleted {
		m.mu.Unlock()
		return ErrInvalidState
	}
	m.mu.Unlock()

	m.pauseTransferLockedCall(ctx, tr, "")
	return nil
}

// ResumeDownload resumes a paused or errored download.
func (m *Manager) ResumeDownload(ctx context.Context, id string) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok || tr.Dir != DirDownload {
		m.mu.Unlock()
		return ErrTransferNotFound
	}
	if tr.State == StateCompleted {
		m.mu.Unlock()
		return ErrInvalidState
	}
	if tr.State != StatePaused && tr.State != StateErrored {
		m.mu.Unlock()
		return nil
	}
	if tr.incompletePath == "" {
		tr.incompletePath = m.buildIncompletePath(tr.Username, tr.VirtPath)
	}
	tr.State = StateQueued
	tr.Err = ""
	tr.QueuePos = 0
	tr.UpdatedAt = time.Now()
	shouldDispatch := m.online
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
	if shouldDispatch {
		m.spawnAsync(func(bgCtx context.Context) {
			m.dispatchDownloadRequest(bgCtx, tr)
		})
	}
	return nil
}

// RetryDownload retries a paused or errored download.
func (m *Manager) RetryDownload(ctx context.Context, id string) error {
	return m.ResumeDownload(ctx, id)
}

// RemoveDownload cancels and removes a download from memory and persistent storage.
func (m *Manager) RemoveDownload(ctx context.Context, id string, deleteIncomplete bool) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok {
		store := m.deps.Store
		m.mu.Unlock()
		if hs, hasHist := store.(TransferHistoryStore); hasHist {
			deleted, err := hs.DeleteTransferByDir(ctx, DirDownload, id)
			if err != nil {
				return err
			}
			if deleted {
				return nil
			}
		}
		return ErrTransferNotFound
	}
	if tr.Dir != DirDownload {
		m.mu.Unlock()
		return ErrTransferNotFound
	}
	m.cleanupTransferRuntimeLocked(tr)
	delete(m.byID, tr.ID)
	delete(m.byKey, Key{Dir: tr.Dir, Username: tr.Username, VirtPath: tr.VirtPath})
	incPath := tr.incompletePath
	store := m.deps.Store
	m.mu.Unlock()

	if deleteIncomplete && incPath != "" {
		_ = os.Remove(incPath)
	}
	if store != nil {
		return store.DeleteTransfer(ctx, id)
	}
	return nil
}

// ClearDownloads removes downloads matching any of the given states (or all if states is empty).
func (m *Manager) ClearDownloads(ctx context.Context, states ...State) error {
	return m.ClearDownloadsFiltered(ctx, "", states...)
}

// ClearDownloadsFiltered removes downloads matching optional userQuery and states across memory and SQLite.
func (m *Manager) ClearDownloadsFiltered(ctx context.Context, userQuery string, states ...State) error {
	return m.clearByDirFiltered(ctx, DirDownload, userQuery, states...)
}

// HandlePlaceInQueueResponse updates QueuePos for a queued download.
func (m *Manager) HandlePlaceInQueueResponse(ctx context.Context, username, virtPath string, place uint32) {
	m.mu.Lock()
	tr, ok := m.byKey[Key{Dir: DirDownload, Username: username, VirtPath: virtPath}]
	if !ok {
		m.mu.Unlock()
		return
	}
	if tr.State == StateQueued {
		tr.QueuePos = place
		tr.UpdatedAt = time.Now()
		rec := tr.persistenceRecord()
		ev := m.eventPayloadLocked(tr)
		m.mu.Unlock()
		m.persistStateRecord(ctx, rec)
		m.publishState(ev)
		return
	}
	m.mu.Unlock()
}

// HandleTransferRequest processes an incoming TransferRequest from a peer.
// For direction=DirUpload, the peer is ready to send us a file we queued for download.
func (m *Manager) HandleTransferRequest(ctx context.Context, username, ip string, dir Direction, token uint32, virtPath string, size uint64) (allowed bool, reason string) {
	if dir == DirDownload {
		return m.HandleLegacyUploadRequest(ctx, username, ip, token, virtPath)
	}

	m.mu.Lock()
	tr, ok := m.byKey[Key{Dir: DirDownload, Username: username, VirtPath: virtPath}]
	if !ok {
		m.mu.Unlock()
		return false, ReasonCancelled
	}
	if tr.State == StateCompleted {
		m.mu.Unlock()
		return false, ReasonComplete
	}
	if tr.State == StatePaused {
		m.mu.Unlock()
		return false, ReasonCancelled
	}

	if size > 0 {
		if tr.Size > 0 && tr.Size != size && tr.incompletePath != "" {
			// Remote file changed size since queued; wipe partial file to avoid corruption.
			_ = os.Remove(tr.incompletePath)
			tr.BytesDone.Store(0)
		}
		tr.Size = size
	}

	if tr.Token != 0 {
		delete(m.byToken, peerTokenKey{dir: DirDownload, username: username, token: tr.Token})
	}
	tr.Token = token
	tr.QueuePos = 0
	tr.Err = ""
	tr.State = StateQueued
	tr.UpdatedAt = time.Now()
	m.byToken[peerTokenKey{dir: DirDownload, username: username, token: token}] = tr

	if tr.awaitingTimer != nil {
		tr.awaitingTimer.Stop()
	}
	timeout := m.cfg.AwaitingTimeout
	tr.awaitingTimer = time.AfterFunc(timeout, func() {
		m.handleAwaitingTimeout(tr, token)
	})
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
	return true, ""
}

// HandleUploadDenied processes a peer UploadDenied message for one of our downloads.
func (m *Manager) HandleUploadDenied(ctx context.Context, username, virtPath, reason string) {
	m.mu.Lock()
	tr, ok := m.byKey[Key{Dir: DirDownload, Username: username, VirtPath: virtPath}]
	if !ok {
		m.mu.Unlock()
		return
	}
	if tr.State == StateCompleted || tr.State == StateTransferring {
		m.mu.Unlock()
		return
	}

	m.cleanupTransferRuntimeLocked(tr)
	if reason == ReasonTooManyFiles || reason == ReasonTooManyMegabytes || strings.HasPrefix(reason, "User limit of") {
		tr.State = StateQueued
		tr.Err = reason
	} else {
		tr.State = StateErrored
		tr.Err = reason
	}
	tr.UpdatedAt = time.Now()
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
}

// HandleUploadFailed processes a peer UploadFailed message for one of our downloads.
func (m *Manager) HandleUploadFailed(ctx context.Context, username, virtPath string) {
	m.mu.Lock()
	tr, ok := m.byKey[Key{Dir: DirDownload, Username: username, VirtPath: virtPath}]
	if !ok {
		m.mu.Unlock()
		return
	}
	if tr.State == StateCompleted || tr.State == StatePaused {
		m.mu.Unlock()
		return
	}
	m.cleanupTransferRuntimeLocked(tr)
	tr.State = StateErrored
	tr.Err = "upload failed"
	tr.SpeedBps.Store(0)
	tr.UpdatedAt = time.Now()
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
}

// HandleIncomingFileConn reads the 4-byte FileTransferInit token on an incoming "F" socket
// and starts streaming the matching download.
func (m *Manager) HandleIncomingFileConn(ctx context.Context, username string, conn net.Conn) error {
	var buf [4]byte
	if _, err := io.ReadFull(idleConn{c: conn, timeout: 15 * time.Second}, buf[:]); err != nil {
		_ = conn.Close()
		return fmt.Errorf("read file transfer init: %w", err)
	}
	token := binary.LittleEndian.Uint32(buf[:])
	return m.HandleFileDownloadInit(ctx, username, token, conn)
}

// HandleFileDownloadInit attaches an authenticated "F" socket (with pre-read token)
// and streams the file starting at the current incomplete file offset.
func (m *Manager) HandleFileDownloadInit(ctx context.Context, username string, token uint32, conn net.Conn) error {
	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		_ = conn.Close()
		return context.Canceled
	}
	tr, ok := m.byToken[peerTokenKey{dir: DirDownload, username: username, token: token}]
	if !ok || tr.activeConn != nil || tr.State != StateQueued || tr.Token != token {
		m.mu.Unlock()
		_ = conn.Close()
		return ErrTransferNotFound
	}
	if tr.awaitingTimer != nil {
		tr.awaitingTimer.Stop()
		tr.awaitingTimer = nil
	}
	if tr.incompletePath == "" {
		tr.incompletePath = m.buildIncompletePath(tr.Username, tr.VirtPath)
	}

	dlCtx, cancel := context.WithCancel(ctx)
	tr.activeConn = conn
	tr.cancelActive = cancel
	tr.startedAt = time.Now()
	incPath := tr.incompletePath
	targetSize := tr.Size
	m.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(incPath), 0o755); err != nil {
		m.failDownloadStream(ctx, tr, conn, err.Error())
		return err
	}

	f, err := os.OpenFile(incPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		m.failDownloadStream(ctx, tr, conn, err.Error())
		return err
	}

	offsetInt, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		_ = f.Close()
		m.failDownloadStream(ctx, tr, conn, err.Error())
		return err
	}
	offset := uint64(offsetInt)

	// If incomplete file is already complete on disk, finalize without requesting bytes.
	if targetSize > 0 && offset >= targetSize {
		_ = f.Close()
		_ = conn.Close()
		return m.finalizeDownload(ctx, tr, incPath)
	}

	m.mu.Lock()
	if tr.activeConn != conn {
		m.mu.Unlock()
		_ = f.Close()
		_ = conn.Close()
		return context.Canceled
	}
	tr.State = StateTransferring
	m.active[tr.ID] = tr
	tr.BytesDone.Store(offset)
	tr.lastTickBytes = offset
	tr.lastTickAt = time.Now()
	tr.UpdatedAt = time.Now()
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)

	// Send 8-byte little-endian FileOffset handshake.
	var offBuf [8]byte
	binary.LittleEndian.PutUint64(offBuf[:], offset)
	if _, err := (idleConn{c: conn, timeout: 15 * time.Second}).Write(offBuf[:]); err != nil {
		_ = f.Close()
		m.failDownloadStream(ctx, tr, conn, err.Error())
		return err
	}

	// Stream remaining bytes synchronously or in goroutine?
	// HandleIncomingFileConn / HandleFileDownloadInit is typically invoked on a per-conn goroutine.
	// Doing the copy here keeps socket lifecycle direct and backpressure-aware.
	err = m.streamDownload(dlCtx, tr, conn, f, offset, targetSize)
	_ = f.Close()
	_ = conn.Close()

	if err != nil {
		m.mu.Lock()
		var (
			changed bool
			rec     PersistenceRecord
			ev      events.TransferPayload
		)
		wasPaused := tr.State == StatePaused
		if !wasPaused && tr.activeConn == conn {
			m.cleanupTransferRuntimeLocked(tr)
			if errors.Is(err, context.Canceled) {
				tr.State = StatePaused
			} else {
				tr.State = StateErrored
				tr.Err = err.Error()
			}
			tr.SpeedBps.Store(0)
			tr.UpdatedAt = time.Now()
			rec = tr.persistenceRecord()
			ev = m.eventPayloadLocked(tr)
			changed = true
		}
		m.mu.Unlock()
		if changed {
			m.persistStateRecord(ctx, rec)
			m.publishState(ev)
		}
		return err
	}

	return m.finalizeDownload(ctx, tr, incPath)
}

func (m *Manager) streamDownload(ctx context.Context, tr *Transfer, conn net.Conn, f *os.File, offset, targetSize uint64) error {
	buf := make([]byte, 32*1024)
	written := offset

	m.mu.RLock()
	idleTimeout := m.cfg.TransferIdleTimeout
	m.mu.RUnlock()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopCancel()

	ic := idleConn{c: conn, timeout: idleTimeout}
	for targetSize == 0 || written < targetSize {
		toRead := len(buf)
		if targetSize > 0 {
			rem := targetSize - written
			if rem < uint64(toRead) {
				toRead = int(rem)
			}
		}

		allowed, err := m.dlLimiter.Wait(ctx, toRead)
		if err != nil {
			return err
		}

		n, readErr := ic.Read(buf[:allowed])
		if n > 0 {
			wn, writeErr := f.Write(buf[:n])
			if wn > 0 {
				written += uint64(wn)
				tr.BytesDone.Store(written)
			}
			if writeErr != nil {
				return writeErr
			}
			if wn != n {
				return io.ErrShortWrite
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return completeIfExact(written, targetSize)
			}
			return readErr
		}
	}

	return completeIfExact(written, targetSize)
}

func (m *Manager) finalizeDownload(ctx context.Context, tr *Transfer, incPath string) error {
	m.mu.Lock()
	destPath := tr.LocalPath
	targetSize := tr.Size
	m.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		m.failDownloadStream(ctx, tr, nil, err.Error())
		return err
	}

	finalPath := resolveDownloadConflict(destPath, targetSize)
	if !fileExistsWithSize(finalPath, targetSize) || targetSize == 0 {
		if err := moveFile(incPath, finalPath); err != nil {
			m.failDownloadStream(ctx, tr, nil, err.Error())
			return err
		}
	} else {
		_ = os.Remove(incPath)
	}

	m.mu.Lock()
	m.cleanupTransferRuntimeLocked(tr)
	tr.LocalPath = finalPath
	if targetSize > 0 {
		tr.BytesDone.Store(targetSize)
	}
	tr.State = StateCompleted
	tr.SpeedBps.Store(0)
	tr.Err = ""
	tr.QueuePos = 0
	tr.UpdatedAt = time.Now()
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
	m.mu.Lock()
	m.recordCompletedLocked(tr)
	m.mu.Unlock()
	return nil
}

func (m *Manager) failDownloadStream(ctx context.Context, tr *Transfer, conn net.Conn, errMsg string) {
	if conn != nil {
		_ = conn.Close()
	}
	m.mu.Lock()
	m.cleanupTransferRuntimeLocked(tr)
	if tr.State != StatePaused {
		tr.State = StateErrored
		tr.Err = errMsg
	}
	tr.SpeedBps.Store(0)
	tr.UpdatedAt = time.Now()
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
}

func (m *Manager) handleAwaitingTimeout(tr *Transfer, token uint32) {
	m.mu.Lock()
	if tr.Token != token || tr.State != StateQueued || tr.activeConn != nil {
		m.mu.Unlock()
		return
	}
	m.cleanupTransferRuntimeLocked(tr)
	tr.State = StateErrored
	tr.Err = "connection timeout"
	tr.SpeedBps.Store(0)
	tr.UpdatedAt = time.Now()
	dir := tr.Dir
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	ctx := context.Background()
	m.persistStateRecord(ctx, rec)
	m.publishState(ev)

	if dir == DirUpload {
		m.scheduleUploads(ctx)
	}
}

func (m *Manager) pauseTransferLockedCall(ctx context.Context, tr *Transfer, reason string) {
	m.mu.Lock()
	if tr.State == StateCompleted || tr.State == StatePaused {
		m.mu.Unlock()
		return
	}
	wasUpload := tr.Dir == DirUpload
	m.dequeueUploadLocked(tr)
	m.cleanupTransferRuntimeLocked(tr)
	tr.State = StatePaused
	tr.Err = reason
	tr.SpeedBps.Store(0)
	tr.QueuePos = 0
	tr.UpdatedAt = time.Now()
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)

	if wasUpload {
		m.scheduleUploads(ctx)
	}
}

func (m *Manager) cleanupTransferRuntimeLocked(tr *Transfer) {
	delete(m.active, tr.ID)
	if tr.awaitingTimer != nil {
		tr.awaitingTimer.Stop()
		tr.awaitingTimer = nil
	}
	if tr.Token != 0 {
		delete(m.byToken, peerTokenKey{dir: tr.Dir, username: tr.Username, token: tr.Token})
		tr.Token = 0
	}
	if tr.cancelActive != nil {
		tr.cancelActive()
		tr.cancelActive = nil
	}
	if tr.activeConn != nil {
		_ = tr.activeConn.Close()
		tr.activeConn = nil
	}
	if tr.Dir == DirUpload && m.uploadActive[tr.Username] == tr {
		delete(m.uploadActive, tr.Username)
	}
}

func (m *Manager) buildDownloadLocalPath(username, virtPath, destDir string) string {
	baseDir := m.cfg.DownloadDir
	if baseDir == "" {
		baseDir = "./downloads"
	}
	if destDir != "" {
		baseDir = filepath.Clean(destDir)
	} else if m.cfg.UsernameSubfolders {
		baseDir = filepath.Join(baseDir, sanitizeFilename(username))
	}
	basename := sanitizeFilename(virtualBasename(virtPath))
	return filepath.Join(baseDir, basename)
}

func (m *Manager) buildIncompletePath(username, virtPath string) string {
	incDir := m.cfg.IncompleteDir
	if incDir == "" {
		incDir = filepath.Join(m.cfg.DownloadDir, "incomplete")
	}
	sum := md5.Sum([]byte(virtPath + username))
	prefix := "INCOMPLETE" + hex.EncodeToString(sum[:])
	base := sanitizeFilename(virtualBasename(virtPath))
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	maxStem := max(240-len(prefix)-len(ext), 1)
	if len(stem) > maxStem {
		stem = stem[:maxStem]
	}
	return filepath.Join(incDir, prefix+stem+ext)
}

func virtualBasename(virtPath string) string {
	normalized := strings.ReplaceAll(virtPath, "\\", "/")
	parts := strings.Split(normalized, "/")
	for i := len(parts) - 1; ; i-- {
		if i < 0 {
			break
		}
		if parts[i] != "" {
			return parts[i]
		}
	}
	return "file"
}

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			b.WriteByte('_')
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" || out == "." || out == ".." {
		return "file"
	}
	return out
}

func fileExistsWithSize(path string, size uint64) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return uint64(info.Size()) == size
}

func resolveDownloadConflict(destPath string, targetSize uint64) string {
	info, err := os.Stat(destPath)
	if err != nil {
		return destPath
	}
	if !info.IsDir() && targetSize > 0 && uint64(info.Size()) == targetSize {
		return destPath
	}

	dir := filepath.Dir(destPath)
	base := filepath.Base(destPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	for i := 1; i < 10000; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		cInfo, cErr := os.Stat(candidate)
		if cErr != nil {
			return candidate
		}
		if !cInfo.IsDir() && targetSize > 0 && uint64(cInfo.Size()) == targetSize {
			return candidate
		}
	}
	return destPath
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	_ = in.Close()
	return os.Remove(src)
}
