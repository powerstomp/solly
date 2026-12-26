package transfers

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/powerstomp/solly/internal/dlpath"
)

// DownloadRequest describes a file to enqueue for download from a remote peer.
type DownloadRequest struct {
	Username   string
	VirtPath   string
	DestSubdir string
	Size       uint64
	Paused     bool
}

// EnqueueDownload registers a download and sends QueueUpload when online.
func (m *Manager) EnqueueDownload(ctx context.Context, req DownloadRequest) (TransferDTO, error) {
	if req.Username == "" || req.VirtPath == "" {
		return TransferDTO{}, ErrInvalidRequest
	}

	m.mu.Lock()
	key := Key{Dir: DirDownload, Username: req.Username, VirtPath: req.VirtPath}
	if existing, ok := m.byKey[key]; ok {
		snap := m.snapshotLocked(existing)
		m.mu.Unlock()
		return snap, nil
	}
	storage := m.storage
	tmpl := m.dlTmpl
	m.mu.Unlock()

	destRel, err := dlpath.ExpandRelPath(tmpl, req.Username, req.VirtPath, req.DestSubdir)
	if err != nil {
		return TransferDTO{}, fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	var alreadyComplete bool
	if req.Size > 0 && !req.Paused {
		alreadyComplete, err = storage.existsWithSize(destRel, req.Size)
		if err != nil {
			return TransferDTO{}, err
		}
	}
	localPath := storage.displayPath(destRel)

	m.mu.Lock()
	if existing, ok := m.byKey[key]; ok {
		snap := m.snapshotLocked(existing)
		m.mu.Unlock()
		return snap, nil
	}

	now := time.Now().UTC()
	m.nextSeq++
	tr := &Transfer{
		ID:        makeTransferID(DirDownload, req.Username, req.VirtPath),
		Dir:       DirDownload,
		Username:  req.Username,
		VirtPath:  req.VirtPath,
		LocalPath: localPath,
		Size:      req.Size,
		CreatedAt: now,
		destRel:   destRel,
		seq:       m.nextSeq,
	}

	initialState := StateQueued
	switch {
	case req.Paused:
		initialState = StatePaused
	case alreadyComplete:
		initialState = StateCompleted
		tr.BytesDone.Store(req.Size)
	}

	m.byID[tr.ID] = tr
	m.byKey[key] = tr
	res := m.transitionLocked(tr, initialState, "")
	shouldDispatch := tr.State == StateQueued && m.online
	m.mu.Unlock()

	m.finishTransition(ctx, res, true)
	m.notifyDownloadLifecycle("enqueue", req.Username, req.VirtPath)
	if res.rec.State == StateCompleted {
		m.mu.Lock()
		m.recordCompletedLocked(tr)
		m.mu.Unlock()
		m.notifyDownloadLifecycle("complete", req.Username, req.VirtPath)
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

var downloadRetryBackoff = []time.Duration{15 * time.Second, 60 * time.Second}

type dlFailAction uint8

const (
	dlFailErrored dlFailAction = iota
	dlFailWaitPeer
	dlFailRetryLater
)

func classifyDownloadErr(err error, msg string) dlFailAction {
	if errors.Is(err, ErrUserOffline) {
		return dlFailWaitPeer
	}
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return dlFailRetryLater
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
			return dlFailRetryLater
		}
	}
	switch msg {
	case "upload failed", "connection timeout", ReasonPendingShutdown:
		return dlFailRetryLater
	default:
		return dlFailErrored
	}
}

func (m *Manager) cancelRetryLocked(tr *Transfer) {
	tr.retryGen++
	if tr.retryTimer != nil {
		tr.retryTimer.Stop()
		tr.retryTimer = nil
	}
}

// OfflineWaitingUsers returns unique usernames with downloads paused for "user offline".
func (m *Manager) OfflineWaitingUsers() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := make(map[string]struct{})
	var out []string
	for _, tr := range m.byID {
		if tr.Dir == DirDownload && tr.State == StatePaused && tr.Err == "user offline" {
			if _, ok := seen[tr.Username]; !ok {
				seen[tr.Username] = struct{}{}
				out = append(out, tr.Username)
			}
		}
	}
	return out
}

func (m *Manager) failOrRetryDownloadLocked(tr *Transfer, err error, msg string) (transitionResult, string) {
	m.cleanupSessionLocked(tr)
	m.cancelRetryLocked(tr)

	switch classifyDownloadErr(err, msg) {
	case dlFailWaitPeer:
		return m.transitionLocked(tr, StatePaused, "user offline"), tr.Username
	case dlFailRetryLater:
		if m.online && tr.retryAttempts < len(downloadRetryBackoff) {
			delay := downloadRetryBackoff[tr.retryAttempts]
			tr.retryAttempts++
			gen := tr.retryGen
			tr.retryTimer = time.AfterFunc(delay, func() {
				m.runScheduledDownloadRetry(tr, gen)
			})
			return m.transitionLocked(tr, StateQueued, msg), ""
		}
	case dlFailErrored:
	}
	return m.transitionLocked(tr, StateErrored, msg), ""
}

func (m *Manager) runScheduledDownloadRetry(tr *Transfer, gen uint64) {
	m.mu.Lock()
	if tr.retryGen != gen || tr.State != StateQueued || tr.session != nil || !m.online {
		m.mu.Unlock()
		return
	}
	tr.retryTimer = nil
	m.mu.Unlock()

	m.spawnAsync(func(bgCtx context.Context) {
		m.dispatchDownloadRequest(bgCtx, tr)
	})
}

func (m *Manager) notifyWatchUser(username string) {
	if username == "" {
		return
	}
	m.mu.RLock()
	hook := m.deps.OnWatchUser
	m.mu.RUnlock()
	if hook == nil {
		return
	}
	m.spawnAsync(func(bgCtx context.Context) {
		hook(bgCtx, username)
	})
}

func (m *Manager) dispatchDownloadRequest(ctx context.Context, tr *Transfer) {
	m.mu.Lock()
	if tr.State != StateQueued {
		m.mu.Unlock()
		return
	}
	if !m.isOnline(tr.Username) {
		res := m.transitionLocked(tr, StatePaused, "offline")
		m.mu.Unlock()
		m.finishTransition(ctx, res, false)
		return
	}
	sender := m.deps.Sender
	tr.Err = ""
	tr.UpdatedAt = time.Now().UTC()
	username := tr.Username
	virtPath := tr.VirtPath
	m.mu.Unlock()

	if sender == nil {
		return
	}
	if err := sender.SendQueueUpload(ctx, username, virtPath); err != nil {
		m.mu.Lock()
		var (
			changed   bool
			res       transitionResult
			watchUser string
		)
		if tr.isQueuedLocally() {
			res, watchUser = m.failOrRetryDownloadLocked(tr, err, err.Error())
			changed = true
		}
		m.mu.Unlock()
		if changed {
			m.finishTransition(ctx, res, false)
			m.notifyWatchUser(watchUser)
		}
	}
}

// PauseDownload pauses an active or queued download, closing any active socket.
func (m *Manager) PauseDownload(ctx context.Context, id string) error {
	return m.pauseByDir(ctx, DirDownload, id)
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
	tr.retryAttempts = 0
	m.cancelRetryLocked(tr)
	res := m.transitionLocked(tr, StateQueued, "")
	shouldDispatch := m.online
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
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

// RetryErroredDownloads retries errored downloads matching optional userQuery and returns how many were re-queued.
func (m *Manager) RetryErroredDownloads(ctx context.Context, userQuery string) int {
	return m.retryErroredByDir(ctx, DirDownload, userQuery)
}

// RemoveDownload cancels and removes a download from memory and persistent storage.
func (m *Manager) RemoveDownload(ctx context.Context, id string, deleteIncomplete bool) error {
	return m.removeByDir(ctx, DirDownload, id, deleteIncomplete)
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
	if !ok || tr.State != StateQueued {
		m.mu.Unlock()
		return
	}
	tr.QueuePos = place
	res := m.transitionLocked(tr, StateQueued, tr.Err)
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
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

	var wipeInc bool
	var incRel string
	storage := m.storage
	if size > 0 {
		if tr.Size > 0 && tr.Size != size {
			// Remote file changed size since queued; wipe partial file to avoid corruption.
			wipeInc = true
			incRel = incompleteRelName(tr.ID)
			tr.BytesDone.Store(0)
		}
		tr.Size = size
	}

	m.cleanupSessionLocked(tr)
	timeout := m.cfg.AwaitingTimeout
	sess := &transferSession{token: token}
	sess.awaitingTimer = time.AfterFunc(timeout, func() {
		m.handleAwaitingTimeout(tr, token)
	})
	tr.session = sess
	m.byToken[peerTokenKey{dir: DirDownload, username: username, token: token}] = tr
	res := m.transitionLocked(tr, StateQueued, "")
	m.mu.Unlock()

	if wipeInc {
		storage.removeIncomplete(incRel)
	}
	m.finishTransition(ctx, res, false)
	return true, ""
}

// HandleUploadDenied processes a peer UploadDenied message for one of our downloads.
func (m *Manager) HandleUploadDenied(ctx context.Context, username, virtPath, reason string) {
	m.mu.Lock()
	tr, ok := m.byKey[Key{Dir: DirDownload, Username: username, VirtPath: virtPath}]
	if !ok || tr.State == StateCompleted || tr.State == StateTransferring {
		m.mu.Unlock()
		return
	}

	var res transitionResult
	if reason == ReasonTooManyFiles || reason == ReasonTooManyMegabytes || strings.HasPrefix(reason, "User limit of") {
		m.cleanupSessionLocked(tr)
		m.cancelRetryLocked(tr)
		res = m.transitionLocked(tr, StateQueued, reason)
		m.mu.Unlock()
		m.finishTransition(ctx, res, false)
		return
	}
	res, watchUser := m.failOrRetryDownloadLocked(tr, nil, reason)
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	m.notifyWatchUser(watchUser)
}

// HandleUploadFailed processes a peer UploadFailed message for one of our downloads.
func (m *Manager) HandleUploadFailed(ctx context.Context, username, virtPath string) {
	m.mu.Lock()
	tr, ok := m.byKey[Key{Dir: DirDownload, Username: username, VirtPath: virtPath}]
	if !ok || tr.State == StateCompleted || tr.State == StatePaused {
		m.mu.Unlock()
		return
	}
	res, watchUser := m.failOrRetryDownloadLocked(tr, nil, "upload failed")
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	m.notifyWatchUser(watchUser)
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
	tr, dlCtx, incRel, storage, targetSize, err := m.prepareDownloadStream(ctx, username, token, conn)
	if err != nil {
		return err
	}

	f, offset, err := storage.openIncomplete(incRel)
	if err != nil {
		m.failDownloadStream(ctx, tr, conn, err.Error())
		return err
	}

	// If incomplete file is already complete on disk, finalize without requesting bytes.
	if targetSize > 0 && offset >= targetSize {
		_ = f.Close()
		_ = conn.Close()
		return m.finalizeDownload(ctx, tr, incRel)
	}

	if err := m.beginDownloadStream(ctx, tr, conn, offset); err != nil {
		_ = f.Close()
		_ = conn.Close()
		return err
	}

	// Send 8-byte little-endian FileOffset handshake.
	var offBuf [8]byte
	binary.LittleEndian.PutUint64(offBuf[:], offset)
	if _, err := (idleConn{c: conn, timeout: 15 * time.Second}).Write(offBuf[:]); err != nil {
		_ = f.Close()
		m.failDownloadStream(ctx, tr, conn, err.Error())
		return err
	}

	err = m.streamDownload(dlCtx, tr, conn, f, offset, targetSize)
	_ = f.Close()
	_ = conn.Close()

	if err != nil {
		m.finishDownloadError(ctx, tr, conn, err)
		return err
	}
	return m.finalizeDownload(ctx, tr, incRel)
}

func (m *Manager) prepareDownloadStream(
	ctx context.Context,
	username string,
	token uint32,
	conn net.Conn,
) (tr *Transfer, dlCtx context.Context, incRel string, storage downloadStorage, targetSize uint64, err error) {
	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		_ = conn.Close()
		return nil, nil, "", downloadStorage{}, 0, context.Canceled
	}
	tr, ok := m.byToken[peerTokenKey{dir: DirDownload, username: username, token: token}]
	if !ok || !tr.isAwaitingToken(token) {
		m.mu.Unlock()
		_ = conn.Close()
		return nil, nil, "", downloadStorage{}, 0, ErrTransferNotFound
	}
	if tr.session.awaitingTimer != nil {
		tr.session.awaitingTimer.Stop()
		tr.session.awaitingTimer = nil
	}
	dlCtx, cancel := context.WithCancel(ctx)
	tr.session.activeConn = conn
	tr.session.cancelActive = cancel
	tr.session.startedAt = time.Now()
	incRel = incompleteRelName(tr.ID)
	storage = m.storage
	targetSize = tr.Size
	m.mu.Unlock()
	return tr, dlCtx, incRel, storage, targetSize, nil
}

func (m *Manager) beginDownloadStream(ctx context.Context, tr *Transfer, conn net.Conn, offset uint64) error {
	m.mu.Lock()
	if tr.session == nil || tr.session.activeConn != conn {
		m.mu.Unlock()
		return context.Canceled
	}
	tr.BytesDone.Store(offset)
	tr.lastTickBytes = offset
	tr.lastTickAt = time.Now()
	res := m.transitionLocked(tr, StateTransferring, "")
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	return nil
}

func (m *Manager) finishDownloadError(ctx context.Context, tr *Transfer, conn net.Conn, err error) {
	m.mu.Lock()
	var (
		changed   bool
		res       transitionResult
		watchUser string
	)
	if tr.State != StatePaused && tr.session != nil && tr.session.activeConn == conn {
		if errors.Is(err, context.Canceled) {
			m.cancelRetryLocked(tr)
			res = m.transitionLocked(tr, StatePaused, "")
		} else {
			res, watchUser = m.failOrRetryDownloadLocked(tr, err, err.Error())
		}
		changed = true
	}
	m.mu.Unlock()
	if changed {
		m.finishTransition(ctx, res, false)
		m.notifyWatchUser(watchUser)
	}
}

func (m *Manager) streamDownload(ctx context.Context, tr *Transfer, conn net.Conn, f *os.File, offset, targetSize uint64) error {
	buf := make([]byte, transferBufferSize)
	bw := bufio.NewWriterSize(f, transferBufferSize)
	written := offset

	m.mu.RLock()
	idleTimeout := m.cfg.TransferIdleTimeout
	m.mu.RUnlock()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopCancel()

	sc := newStreamIdleConn(conn, idleTimeout)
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
			if flushErr := bw.Flush(); flushErr != nil {
				return flushErr
			}
			return err
		}

		n, readErr := sc.Read(buf[:allowed])
		if n < allowed {
			m.dlLimiter.Return(allowed - n)
		}
		if n > 0 {
			wn, writeErr := bw.Write(buf[:n])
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
			if flushErr := bw.Flush(); flushErr != nil {
				return flushErr
			}
			if errors.Is(readErr, io.EOF) {
				return completeIfExact(written, targetSize)
			}
			return readErr
		}
	}

	if err := bw.Flush(); err != nil {
		return err
	}
	return completeIfExact(written, targetSize)
}

func (m *Manager) finalizeDownload(ctx context.Context, tr *Transfer, incRel string) error {
	m.mu.Lock()
	destRel := tr.destRel
	if destRel == "" {
		var err error
		destRel, err = dlpath.ExpandRelPath(m.dlTmpl, tr.Username, tr.VirtPath, "")
		if err != nil {
			m.mu.Unlock()
			m.failDownloadStream(ctx, tr, nil, err.Error())
			return err
		}
		tr.destRel = destRel
	}
	targetSize := tr.Size
	storage := m.storage
	username := tr.Username
	virtPath := tr.VirtPath
	m.mu.Unlock()

	finalRel, err := storage.commit(incRel, destRel, targetSize)
	if err != nil {
		m.failDownloadStream(ctx, tr, nil, err.Error())
		return err
	}
	finalPath := storage.displayPath(finalRel)

	m.mu.Lock()
	tr.destRel = finalRel
	tr.LocalPath = finalPath
	if targetSize > 0 {
		tr.BytesDone.Store(targetSize)
	}
	res := m.transitionLocked(tr, StateCompleted, "")
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	m.mu.Lock()
	m.recordCompletedLocked(tr)
	m.mu.Unlock()
	m.notifyDownloadLifecycle("complete", username, virtPath)
	return nil
}

func (m *Manager) failDownloadStream(ctx context.Context, tr *Transfer, conn net.Conn, errMsg string) {
	if conn != nil {
		_ = conn.Close()
	}
	m.mu.Lock()
	if tr.State == StatePaused {
		m.cleanupSessionLocked(tr)
		m.mu.Unlock()
		return
	}
	res, watchUser := m.failOrRetryDownloadLocked(tr, nil, errMsg)
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	m.notifyWatchUser(watchUser)
}

func (m *Manager) handleAwaitingTimeout(tr *Transfer, token uint32) {
	m.mu.Lock()
	if !tr.isAwaitingToken(token) {
		m.mu.Unlock()
		return
	}
	dir := tr.Dir
	var (
		res       transitionResult
		watchUser string
	)
	if dir == DirDownload {
		res, watchUser = m.failOrRetryDownloadLocked(tr, nil, "connection timeout")
	} else {
		res = m.transitionLocked(tr, StateErrored, "connection timeout")
	}
	m.mu.Unlock()

	ctx := context.Background()
	m.finishTransition(ctx, res, false)
	m.notifyWatchUser(watchUser)
	if dir == DirUpload {
		m.scheduleUploads(ctx)
	}
}

func (m *Manager) notifyDownloadLifecycle(stage, username, virtPath string) {
	m.mu.RLock()
	hook := m.deps.OnDownloadLifecycle
	m.mu.RUnlock()
	if hook == nil {
		return
	}
	m.spawnAsync(func(bgCtx context.Context) {
		hook(bgCtx, stage, username, virtPath)
	})
}

func incompleteRelName(id string) string {
	return id + ".part"
}
