package transfers

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/powerstomp/sovlseek/internal/events"
)

// UploadQueueStats returns live upload slot availability and queued upload count.
func (m *Manager) UploadQueueStats() (slotsTotal, queuedCount uint32, slotAvailable bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	slotsTotal = uint32(max(m.cfg.UploadSlots, 0))
	queuedCount = uint32(len(m.uploadQueue))
	slotAvailable = !m.shuttingDown && len(m.uploadActive) < m.cfg.UploadSlots
	return slotsTotal, queuedCount, slotAvailable
}

// HandleQueueUpload processes an incoming QueueUpload request (peer code 43).
func (m *Manager) HandleQueueUpload(ctx context.Context, username, _ip, virtPath string) {
	if username == "" || virtPath == "" {
		return
	}

	allowed, reason, realPath, size := m.validateUploadRequest(username, virtPath)
	if !allowed {
		if reason != "" && reason != ReasonQueued && m.deps.Sender != nil {
			sender := m.deps.Sender
			m.spawnAsync(func(bgCtx context.Context) {
				_ = sender.SendUploadDenied(bgCtx, username, virtPath, reason)
			})
		}
		return
	}

	m.enqueueUpload(ctx, username, virtPath, realPath, size)
	m.scheduleUploads(ctx)
}

// HandleLegacyUploadRequest processes a legacy TransferRequest with direction=Download.
func (m *Manager) HandleLegacyUploadRequest(ctx context.Context, username, _ip string, _token uint32, virtPath string) (allowed bool, reason string) {
	if username == "" || virtPath == "" {
		return false, ReasonCancelled
	}

	ok, rejectReason, realPath, size := m.validateUploadRequest(username, virtPath)
	if !ok {
		return false, rejectReason
	}

	m.enqueueUpload(ctx, username, virtPath, realPath, size)
	m.scheduleUploads(ctx)
	return false, ReasonQueued
}

func (m *Manager) validateUploadRequest(username, virtPath string) (allowed bool, reason, realPath string, size uint64) {
	if m.isBanned(username) {
		return false, ReasonBanned, "", 0
	}

	m.mu.RLock()
	shuttingDown := m.shuttingDown
	if shuttingDown {
		m.mu.RUnlock()
		return false, ReasonPendingShutdown, "", 0
	}
	if active := m.uploadActive[username]; active != nil && active.VirtPath == virtPath {
		m.mu.RUnlock()
		return false, ReasonQueued, "", 0
	}
	if existing, exists := m.byKey[Key{Dir: DirUpload, Username: username, VirtPath: virtPath}]; exists && (existing.State == StateQueued || existing.State == StateTransferring) {
		m.mu.RUnlock()
		return false, ReasonQueued, "", 0
	}
	shares := m.deps.Shares
	cfg := m.cfg
	m.mu.RUnlock()

	if shares == nil {
		return false, ReasonFileNotShared, "", 0
	}
	isBuddy := m.isBuddy(username)
	f, info, resolvedPath, ok := openResolvedUpload(shares, username, virtPath, isBuddy)
	if !ok {
		return false, ReasonFileNotShared, "", 0
	}
	if f == nil || info == nil || info.IsDir() {
		if f != nil {
			_ = f.Close()
		}
		return false, ReasonFileReadError, "", 0
	}
	_ = f.Close()
	actualSize := uint64(info.Size())

	if !cfg.FriendsNoLimits || !isBuddy {
		m.mu.RLock()
		var queuedCount int
		var totalBytes uint64
		for _, q := range m.uploadQueue {
			if q.Username == username {
				queuedCount++
				totalBytes += q.Size
			}
		}
		m.mu.RUnlock()
		if cfg.QueueFileLimit > 0 && queuedCount >= cfg.QueueFileLimit {
			return false, ReasonTooManyFiles, "", 0
		}
		if cfg.QueueSizeLimitMB > 0 {
			limitBytes := uint64(cfg.QueueSizeLimitMB) * 1024 * 1024
			if totalBytes+actualSize > limitBytes {
				return false, ReasonTooManyMegabytes, "", 0
			}
		}
	}

	return true, "", resolvedPath, actualSize
}

func (m *Manager) enqueueUpload(ctx context.Context, username, virtPath, realPath string, size uint64) {
	m.mu.Lock()
	now := time.Now()
	key := Key{Dir: DirUpload, Username: username, VirtPath: virtPath}
	tr, exists := m.byKey[key]
	if !exists {
		m.nextSeq++
		tr = &Transfer{
			ID:        makeTransferID(DirUpload, username, virtPath),
			Dir:       DirUpload,
			State:     StateQueued,
			Username:  username,
			VirtPath:  virtPath,
			LocalPath: realPath,
			Size:      size,
			CreatedAt: now,
			UpdatedAt: now,
			seq:       m.nextSeq,
		}
		m.byID[tr.ID] = tr
		m.byKey[key] = tr
	} else {
		m.cleanupTransferRuntimeLocked(tr)
		m.dequeueUploadLocked(tr)
		tr.LocalPath = realPath
		tr.Size = size
		tr.BytesDone.Store(0)
		tr.SpeedBps.Store(0)
		tr.Err = ""
		tr.QueuePos = 0
		tr.State = StateQueued
		tr.UpdatedAt = now
	}

	m.uploadQueue = append(m.uploadQueue, tr)
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistUpsertRecord(ctx, rec)
	m.publishState(ev)
}

func (m *Manager) dequeueUploadLocked(tr *Transfer) {
	if tr.Dir != DirUpload {
		return
	}
	for i, item := range m.uploadQueue {
		if item == tr {
			m.uploadQueue = append(m.uploadQueue[:i], m.uploadQueue[i+1:]...)
			break
		}
	}
}

// HandlePlaceInQueueRequest calculates and replies with the peer's queue position (peer code 51).
func (m *Manager) HandlePlaceInQueueRequest(ctx context.Context, username, virtPath string) {
	m.mu.Lock()
	tr, ok := m.byKey[Key{Dir: DirUpload, Username: username, VirtPath: virtPath}]
	if !ok || tr.State != StateQueued || tr.Token != 0 {
		m.mu.Unlock()
		return
	}
	place := m.computeQueuePositionLocked(tr)
	tr.UpdatedAt = time.Now()
	ev := m.eventPayloadLocked(tr)
	sender := m.deps.Sender
	m.mu.Unlock()

	m.publishState(ev)
	if sender != nil && place > 0 {
		_ = sender.SendPlaceInQueueResponse(ctx, username, virtPath, place)
	}
}

func (m *Manager) computeQueuePositionLocked(target *Transfer) uint32 {
	targetPriv := m.isPrivilegedLocked(target.Username)
	var pos uint32
	if targetPriv {
		for _, tr := range m.uploadQueue {
			if !m.isPrivilegedLocked(tr.Username) {
				continue
			}
			pos++
			if tr == target {
				return pos
			}
		}
		return 0
	}

	var privCount uint32
	var nonPrivPos uint32
	found := false
	for _, tr := range m.uploadQueue {
		if m.isPrivilegedLocked(tr.Username) {
			privCount++
			continue
		}
		if !found {
			nonPrivPos++
			if tr == target {
				found = true
			}
		}
	}
	if !found {
		return 0
	}
	return privCount + nonPrivPos
}

func (m *Manager) pickUploadCandidateLocked() *Transfer {
	if len(m.uploadQueue) == 0 {
		return nil
	}
	if m.cfg.FIFOQueue {
		// Pass 1: privileged / buddy users with no active upload.
		for _, tr := range m.uploadQueue {
			if m.uploadActive[tr.Username] != nil {
				continue
			}
			if m.isPrivilegedLocked(tr.Username) {
				return tr
			}
		}
		// Pass 2: any user with no active upload.
		for _, tr := range m.uploadQueue {
			if m.uploadActive[tr.Username] != nil {
				continue
			}
			return tr
		}
		return nil
	}

	// Round-Robin: pick eligible user with earliest queued item, prioritizing buddies/privileged.
	var bestPriv *Transfer
	var bestAny *Transfer
	for _, tr := range m.uploadQueue {
		if m.uploadActive[tr.Username] != nil {
			continue
		}
		if m.isPrivilegedLocked(tr.Username) {
			if bestPriv == nil || tr.seq < bestPriv.seq {
				bestPriv = tr
			}
		} else if bestAny == nil || tr.seq < bestAny.seq {
			bestAny = tr
		}
	}
	if bestPriv != nil {
		return bestPriv
	}
	return bestAny
}

func (m *Manager) scheduleUploads(ctx context.Context) {
	for {
		m.mu.Lock()
		if m.shuttingDown || !m.online {
			m.mu.Unlock()
			return
		}
		if len(m.uploadActive) >= m.cfg.UploadSlots {
			m.mu.Unlock()
			return
		}
		cand := m.pickUploadCandidateLocked()
		if cand == nil {
			m.mu.Unlock()
			return
		}

		username := cand.Username
		virtPath := cand.VirtPath

		if !m.isOnline(username) {
			m.dequeueUploadLocked(cand)
			cand.State = StatePaused
			cand.Err = "offline"
			cand.UpdatedAt = time.Now()
			rec := cand.persistenceRecord()
			ev := m.eventPayloadLocked(cand)
			m.mu.Unlock()
			m.persistStateRecord(ctx, rec)
			m.publishState(ev)
			continue
		}

		shares := m.deps.Shares
		isBuddy := m.isBuddy(username)
		localPath := cand.LocalPath
		size := cand.Size
		m.mu.Unlock()

		var realPath string
		var info os.FileInfo
		if shares != nil {
			var f *os.File
			var ok bool
			f, info, realPath, ok = openResolvedUpload(shares, username, virtPath, isBuddy)
			if !ok {
				m.failQueuedUpload(ctx, cand, ReasonFileNotShared, true)
				continue
			}
			if f == nil || info == nil || info.IsDir() {
				if f != nil {
					_ = f.Close()
				}
				m.failQueuedUpload(ctx, cand, ReasonFileReadError, true)
				continue
			}
			_ = f.Close()
			size = uint64(info.Size())
		} else {
			realPath = localPath
			var err error
			info, err = os.Stat(realPath)
			if err != nil || info.IsDir() {
				m.failQueuedUpload(ctx, cand, ReasonFileReadError, true)
				continue
			}
		}
		actualSize := uint64(info.Size())
		if actualSize == 0 && size > 0 {
			actualSize = size
		}

		m.mu.Lock()
		if m.shuttingDown || !m.online || cand.State != StateQueued {
			m.mu.Unlock()
			return
		}
		if len(m.uploadActive) >= m.cfg.UploadSlots || m.uploadActive[username] != nil {
			m.mu.Unlock()
			return
		}

		token := m.allocTokenLocked(DirUpload, username)
		m.dequeueUploadLocked(cand)
		cand.LocalPath = realPath
		cand.Size = actualSize
		cand.Token = token
		cand.QueuePos = 0
		cand.Err = ""
		cand.State = StateQueued
		cand.UpdatedAt = time.Now()
		m.byToken[peerTokenKey{dir: DirUpload, username: username, token: token}] = cand
		m.uploadActive[username] = cand
		if cand.awaitingTimer != nil {
			cand.awaitingTimer.Stop()
		}
		cand.awaitingTimer = time.AfterFunc(m.cfg.AwaitingTimeout, func() {
			m.handleAwaitingTimeout(cand, token)
		})
		sender := m.deps.Sender
		rec := cand.persistenceRecord()
		ev := m.eventPayloadLocked(cand)
		m.mu.Unlock()

		m.persistStateRecord(ctx, rec)
		m.publishState(ev)

		if sender != nil {
			candRef := cand
			m.spawnAsync(func(bgCtx context.Context) {
				m.dispatchUploadRequest(bgCtx, candRef, token, username, virtPath, actualSize, sender)
			})
		}
	}
}

func (m *Manager) dispatchUploadRequest(
	ctx context.Context,
	cand *Transfer,
	token uint32,
	username, virtPath string,
	actualSize uint64,
	sender PeerSender,
) {
	if err := sender.SendTransferRequest(ctx, username, DirUpload, token, virtPath, actualSize); err != nil {
		m.mu.Lock()
		var (
			changed bool
			errRec  PersistenceRecord
			errEv   events.TransferPayload
		)
		if cand.Token == token && cand.State == StateQueued && cand.activeConn == nil {
			m.cleanupTransferRuntimeLocked(cand)
			cand.State = StateErrored
			cand.Err = err.Error()
			cand.UpdatedAt = time.Now()
			errRec = cand.persistenceRecord()
			errEv = m.eventPayloadLocked(cand)
			changed = true
		}
		m.mu.Unlock()
		if changed {
			m.persistStateRecord(ctx, errRec)
			m.publishState(errEv)
			m.scheduleUploads(ctx)
		}
	}
}

func (m *Manager) failQueuedUpload(ctx context.Context, tr *Transfer, reason string, notifyPeer bool) {
	m.mu.Lock()
	m.dequeueUploadLocked(tr)
	m.cleanupTransferRuntimeLocked(tr)
	tr.State = StateErrored
	tr.Err = reason
	tr.UpdatedAt = time.Now()
	sender := m.deps.Sender
	username := tr.Username
	virtPath := tr.VirtPath
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
	if notifyPeer && sender != nil {
		_ = sender.SendUploadDenied(ctx, username, virtPath, reason)
	}
}

// HandleTransferResponse processes a peer TransferResponse for an active upload request (peer code 41).
func (m *Manager) HandleTransferResponse(ctx context.Context, username string, token uint32, allowed bool, reason string) {
	m.mu.Lock()
	if m.shuttingDown {
		m.mu.Unlock()
		return
	}
	tr, ok := m.byToken[peerTokenKey{dir: DirUpload, username: username, token: token}]
	if !ok || tr.State != StateQueued || tr.Token != token || tr.activeConn != nil {
		m.mu.Unlock()
		return
	}
	if tr.awaitingTimer != nil {
		tr.awaitingTimer.Stop()
		tr.awaitingTimer = nil
	}

	if !allowed {
		m.cleanupTransferRuntimeLocked(tr)
		if reason == ReasonComplete {
			tr.State = StateCompleted
			tr.BytesDone.Store(tr.Size)
			tr.Err = ""
		} else {
			tr.State = StateErrored
			tr.Err = reason
		}
		tr.SpeedBps.Store(0)
		tr.UpdatedAt = time.Now()
		rec := tr.persistenceRecord()
		ev := m.eventPayloadLocked(tr)
		m.mu.Unlock()

		m.persistStateRecord(ctx, rec)
		m.publishState(ev)
		if rec.State == StateCompleted {
			m.mu.Lock()
			m.recordCompletedLocked(tr)
			m.mu.Unlock()
		}
		m.scheduleUploads(ctx)
		return
	}

	dialer := m.deps.Dialer
	if dialer == nil {
		m.cleanupTransferRuntimeLocked(tr)
		tr.State = StateErrored
		tr.Err = "no file dialer configured"
		tr.UpdatedAt = time.Now()
		rec := tr.persistenceRecord()
		ev := m.eventPayloadLocked(tr)
		m.mu.Unlock()
		m.persistStateRecord(ctx, rec)
		m.publishState(ev)
		m.scheduleUploads(ctx)
		return
	}

	ulCtx, cancel := context.WithCancel(m.asyncParentLocked())
	tr.cancelActive = cancel
	tr.State = StateTransferring
	m.active[tr.ID] = tr
	tr.startedAt = time.Now()
	tr.lastTickAt = time.Now()
	tr.lastTickBytes = 0
	tr.UpdatedAt = time.Now()
	localPath := tr.LocalPath
	fileSize := tr.Size
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)

	if !m.spawnAsync(func(_ context.Context) {
		defer cancel()
		m.runUploadStream(ulCtx, tr, token, username, localPath, fileSize, dialer)
	}) {
		cancel()
	}
}

func (m *Manager) runUploadStream(ctx context.Context, tr *Transfer, token uint32, username, localPath string, fileSize uint64, dialer FileConnector) {
	conn, err := dialer.DialFile(ctx, username, token)
	if err != nil {
		m.finishUploadError(tr, nil, err.Error(), false)
		return
	}

	m.mu.Lock()
	if tr.Token != token || tr.State != StateTransferring {
		m.mu.Unlock()
		_ = conn.Close()
		return
	}
	tr.activeConn = conn
	m.mu.Unlock()

	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopCancel()

	// Read 8-byte little-endian FileOffset from downloader.
	var offBuf [8]byte
	if _, err := io.ReadFull(idleConn{c: conn, timeout: 30 * time.Second}, offBuf[:]); err != nil {
		m.finishUploadError(tr, conn, err.Error(), true)
		return
	}

	offset := binary.LittleEndian.Uint64(offBuf[:])
	if offset > fileSize {
		m.finishUploadError(tr, conn, "invalid resume offset", true)
		return
	}

	m.mu.RLock()
	shares := m.deps.Shares
	isBuddy := m.isBuddy(tr.Username)
	m.mu.RUnlock()

	var f *os.File
	if opener, ok := shares.(RootedShareOpener); ok && shares != nil {
		var openOK bool
		f, _, _, openOK = opener.OpenUpload(tr.Username, tr.VirtPath, isBuddy)
		if !openOK || f == nil {
			m.finishUploadError(tr, conn, ReasonFileReadError, true)
			return
		}
	} else {
		var openErr error
		f, openErr = os.Open(localPath)
		if openErr != nil {
			m.finishUploadError(tr, conn, openErr.Error(), true)
			return
		}
	}
	defer func() { _ = f.Close() }()

	if offset > 0 {
		if _, err := f.Seek(int64(offset), io.SeekStart); err != nil {
			m.finishUploadError(tr, conn, err.Error(), true)
			return
		}
	}

	m.mu.Lock()
	tr.BytesDone.Store(offset)
	tr.lastTickBytes = offset
	tr.lastTickAt = time.Now()
	m.mu.Unlock()

	m.mu.RLock()
	idleTimeout := m.cfg.TransferIdleTimeout
	m.mu.RUnlock()

	sc := newStreamIdleConn(conn, idleTimeout)
	sent := offset
	rawConn := unwrapNetConn(conn)
	if rf, ok := rawConn.(io.ReaderFrom); ok && (idleTimeout == 0 || idleTimeout >= 10*time.Second) {
		// Unthrottled chunks can use kernel sendfile(2) via TCPConn.ReadFrom.
		// Re-check ulLimiter.Limit() each chunk so live rate-limit updates apply quickly.
		for sent < fileSize && m.ulLimiter.Limit() == 0 {
			if err := ctx.Err(); err != nil {
				m.finishUploadError(tr, conn, err.Error(), false)
				return
			}
			chunk := min(fileSize-sent, transferBufferSize)
			sc.refreshWrite()
			n, copyErr := rf.ReadFrom(io.LimitReader(f, int64(chunk)))
			if n > 0 {
				sent += uint64(n)
				tr.BytesDone.Store(sent)
			}
			if copyErr != nil {
				m.finishUploadError(tr, conn, copyErr.Error(), true)
				return
			}
			if n == 0 {
				break
			}
		}
	}

	if sent < fileSize {
		buf := make([]byte, transferBufferSize)
		for sent < fileSize {
			rem := fileSize - sent
			toRead := len(buf)
			if rem < uint64(toRead) {
				toRead = int(rem)
			}

			allowed, waitErr := m.ulLimiter.Wait(ctx, toRead)
			if waitErr != nil {
				m.finishUploadError(tr, conn, waitErr.Error(), false)
				return
			}

			rn, readErr := io.ReadFull(f, buf[:allowed])
			if rn > 0 {
				wn, writeErr := sc.Write(buf[:rn])
				if wn > 0 {
					sent += uint64(wn)
					tr.BytesDone.Store(sent)
				}
				if writeErr != nil {
					m.finishUploadError(tr, conn, writeErr.Error(), true)
					return
				}
				if wn != rn {
					m.finishUploadError(tr, conn, io.ErrShortWrite.Error(), true)
					return
				}
			}
			if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
				m.finishUploadError(tr, conn, readErr.Error(), true)
				return
			}
			if rn == 0 && errors.Is(readErr, io.EOF) {
				break
			}
		}
	}

	if err := completeIfExact(sent, fileSize); err != nil {
		m.finishUploadError(tr, conn, err.Error(), true)
		return
	}

	_ = conn.Close()

	var avgSpeed uint32
	m.mu.Lock()
	elapsed := time.Since(tr.startedAt).Seconds()
	if elapsed > 0 && sent > offset {
		avgSpeed = uint32(float64(sent-offset) / elapsed)
	}
	m.cleanupTransferRuntimeLocked(tr)
	tr.BytesDone.Store(fileSize)
	tr.State = StateCompleted
	tr.SpeedBps.Store(0)
	tr.Err = ""
	tr.UpdatedAt = time.Now()
	sender := m.deps.Sender
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	bg := context.Background()
	m.persistStateRecord(bg, rec)
	m.publishState(ev)
	m.mu.Lock()
	m.recordCompletedLocked(tr)
	m.mu.Unlock()
	if sender != nil && avgSpeed > 0 {
		_ = sender.SendUploadSpeed(bg, avgSpeed)
	}
	m.scheduleUploads(bg)
}

func (m *Manager) finishUploadError(tr *Transfer, conn net.Conn, errMsg string, notifyFailed bool) {
	if conn != nil {
		_ = conn.Close()
	}

	m.mu.Lock()
	wasPaused := tr.State == StatePaused
	shuttingDown := m.shuttingDown
	sender := m.deps.Sender
	username := tr.Username
	virtPath := tr.VirtPath
	if !wasPaused {
		m.cleanupTransferRuntimeLocked(tr)
		if shuttingDown {
			tr.State = StatePaused
			tr.Err = "shutdown"
		} else {
			tr.State = StateErrored
			tr.Err = errMsg
		}
		tr.SpeedBps.Store(0)
		tr.UpdatedAt = time.Now()
	}
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	bg := context.Background()
	m.persistStateRecord(bg, rec)
	m.publishState(ev)

	if notifyFailed && !wasPaused && !shuttingDown && sender != nil {
		_ = sender.SendUploadFailed(bg, username, virtPath)
	}
	if !shuttingDown {
		m.scheduleUploads(bg)
	}
}

// PauseUpload pauses an active or queued upload.
func (m *Manager) PauseUpload(ctx context.Context, id string) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok || tr.Dir != DirUpload {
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

// RetryUpload re-queues a paused or errored upload.
func (m *Manager) RetryUpload(ctx context.Context, id string) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok || tr.Dir != DirUpload {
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
	tr.State = StateQueued
	tr.Err = ""
	tr.SpeedBps.Store(0)
	tr.UpdatedAt = time.Now()
	m.uploadQueue = append(m.uploadQueue, tr)
	rec := tr.persistenceRecord()
	ev := m.eventPayloadLocked(tr)
	m.mu.Unlock()

	m.persistStateRecord(ctx, rec)
	m.publishState(ev)
	m.scheduleUploads(ctx)
	return nil
}

// RemoveUpload cancels and removes an upload from memory and persistent storage.
func (m *Manager) RemoveUpload(ctx context.Context, id string) error {
	m.mu.Lock()
	tr, ok := m.byID[id]
	if !ok {
		store := m.deps.Store
		m.mu.Unlock()
		if hs, hasHist := store.(TransferHistoryStore); hasHist {
			deleted, err := hs.DeleteTransferByDir(ctx, DirUpload, id)
			if err != nil {
				return err
			}
			if deleted {
				return nil
			}
		}
		return ErrTransferNotFound
	}
	if tr.Dir != DirUpload {
		m.mu.Unlock()
		return ErrTransferNotFound
	}
	m.dequeueUploadLocked(tr)
	m.cleanupTransferRuntimeLocked(tr)
	delete(m.byID, tr.ID)
	delete(m.byKey, Key{Dir: tr.Dir, Username: tr.Username, VirtPath: tr.VirtPath})
	store := m.deps.Store
	m.mu.Unlock()

	if store != nil {
		if err := store.DeleteTransfer(ctx, id); err != nil {
			return err
		}
	}
	m.scheduleUploads(ctx)
	return nil
}

// ResumeUpload resumes a paused or errored upload.
func (m *Manager) ResumeUpload(ctx context.Context, id string) error {
	return m.RetryUpload(ctx, id)
}

// ClearUploads removes uploads matching any of the given states (or all if states is empty).
func (m *Manager) ClearUploads(ctx context.Context, states ...State) error {
	return m.ClearUploadsFiltered(ctx, "", states...)
}

// ClearUploadsFiltered removes uploads matching optional userQuery and states across memory and SQLite.
func (m *Manager) ClearUploadsFiltered(ctx context.Context, userQuery string, states ...State) error {
	return m.clearByDirFiltered(ctx, DirUpload, userQuery, states...)
}

func (m *Manager) clearByDirFiltered(ctx context.Context, dir Direction, userQuery string, states ...State) error {
	stateSet := make(map[State]struct{}, len(states))
	for _, st := range states {
		stateSet[st] = struct{}{}
	}
	userNeedle := strings.ToLower(strings.TrimSpace(userQuery))

	m.mu.Lock()
	var removed []*Transfer
	for id, tr := range m.byID {
		if tr.Dir != dir {
			continue
		}
		if len(stateSet) > 0 {
			if _, ok := stateSet[tr.State]; !ok {
				continue
			}
		}
		if userNeedle != "" && !strings.Contains(strings.ToLower(tr.Username), userNeedle) {
			continue
		}
		if dir == DirUpload {
			m.dequeueUploadLocked(tr)
		}
		m.cleanupTransferRuntimeLocked(tr)
		delete(m.byID, id)
		delete(m.byKey, Key{Dir: tr.Dir, Username: tr.Username, VirtPath: tr.VirtPath})
		removed = append(removed, tr)
	}
	store := m.deps.Store
	m.mu.Unlock()

	var firstErr error
	if hs, ok := store.(TransferHistoryStore); ok {
		if err := hs.DeleteTransfersFiltered(ctx, dir, states, userQuery); err != nil {
			firstErr = err
		}
	} else if store != nil {
		for _, tr := range removed {
			if err := store.DeleteTransfer(ctx, tr.ID); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	if dir == DirUpload && len(removed) > 0 {
		m.scheduleUploads(ctx)
	}
	return firstErr
}

// BanUser cancels and denies all queued/active uploads for a banned peer.
func (m *Manager) BanUser(ctx context.Context, username string) {
	m.mu.Lock()
	var affected []*Transfer
	for _, tr := range m.byID {
		if tr.Dir == DirUpload && tr.Username == username && tr.State != StateCompleted {
			affected = append(affected, tr)
		}
	}
	sender := m.deps.Sender
	m.mu.Unlock()

	for _, tr := range affected {
		m.mu.Lock()
		wasQueued := tr.State == StateQueued && tr.Token == 0
		m.dequeueUploadLocked(tr)
		m.cleanupTransferRuntimeLocked(tr)
		tr.State = StateErrored
		tr.Err = ReasonBanned
		tr.SpeedBps.Store(0)
		tr.UpdatedAt = time.Now()
		virtPath := tr.VirtPath
		rec := tr.persistenceRecord()
		ev := m.eventPayloadLocked(tr)
		m.mu.Unlock()

		m.persistStateRecord(ctx, rec)
		m.publishState(ev)
		if wasQueued && sender != nil {
			vp := virtPath
			m.spawnAsync(func(bgCtx context.Context) {
				_ = sender.SendUploadDenied(bgCtx, username, vp, ReasonBanned)
			})
		}
	}
	m.scheduleUploads(ctx)
}

// HandleUserStatus pauses offline peers' pending transfers or resumes them when a peer logs back in.
func (m *Manager) HandleUserStatus(ctx context.Context, username string, online bool) {
	if !online {
		m.mu.Lock()
		var toPause []*Transfer
		for _, tr := range m.byID {
			if tr.Username != username {
				continue
			}
			if tr.State == StateQueued {
				toPause = append(toPause, tr)
			}
		}
		m.mu.Unlock()

		for _, tr := range toPause {
			m.pauseTransferLockedCall(ctx, tr, "user offline")
		}
		return
	}

	m.mu.Lock()
	var toResumeDL, toResumeUL []string
	for _, tr := range m.byID {
		if tr.Username != username || tr.State != StatePaused {
			continue
		}
		if tr.Err != "user offline" && tr.Err != "offline" {
			continue
		}
		if tr.Dir == DirDownload {
			toResumeDL = append(toResumeDL, tr.ID)
		} else {
			toResumeUL = append(toResumeUL, tr.ID)
		}
	}
	m.mu.Unlock()

	for _, id := range toResumeDL {
		_ = m.ResumeDownload(ctx, id)
	}
	for _, id := range toResumeUL {
		_ = m.RetryUpload(ctx, id)
	}
}

func openResolvedUpload(shares ShareResolver, username, virtPath string, isBuddy bool) (*os.File, os.FileInfo, string, bool) {
	if opener, ok := shares.(RootedShareOpener); ok {
		f, _, realPath, found := opener.OpenUpload(username, virtPath, isBuddy)
		if !found || f == nil {
			if f != nil {
				_ = f.Close()
			}
			return nil, nil, "", false
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, nil, realPath, true
		}
		return f, info, realPath, true
	}

	resolvedPath, _, found := shares.ResolveUpload(username, virtPath, isBuddy)
	if !found || resolvedPath == "" {
		return nil, nil, "", false
	}
	f, err := os.Open(resolvedPath)
	if err != nil {
		return nil, nil, resolvedPath, true
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, resolvedPath, true
	}
	return f, info, resolvedPath, true
}
