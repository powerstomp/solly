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

	allowed, reason, size := m.validateUploadRequest(username, virtPath)
	if !allowed {
		if reason != "" && reason != ReasonQueued && m.deps.Sender != nil {
			sender := m.deps.Sender
			m.spawnAsync(func(bgCtx context.Context) {
				_ = sender.SendUploadDenied(bgCtx, username, virtPath, reason)
			})
		}
		return
	}

	m.enqueueUpload(ctx, username, virtPath, size)
	m.scheduleUploads(ctx)
}

// HandleLegacyUploadRequest processes a legacy TransferRequest with direction=Download.
func (m *Manager) HandleLegacyUploadRequest(ctx context.Context, username, _ip string, _token uint32, virtPath string) (allowed bool, reason string) {
	if username == "" || virtPath == "" {
		return false, ReasonCancelled
	}

	ok, rejectReason, size := m.validateUploadRequest(username, virtPath)
	if !ok {
		return false, rejectReason
	}

	m.enqueueUpload(ctx, username, virtPath, size)
	m.scheduleUploads(ctx)
	return false, ReasonQueued
}

func (m *Manager) validateUploadRequest(username, virtPath string) (allowed bool, reason string, size uint64) {
	if m.isBanned(username) {
		return false, ReasonBanned, 0
	}

	m.mu.RLock()
	if m.shuttingDown {
		m.mu.RUnlock()
		return false, ReasonPendingShutdown, 0
	}
	if active := m.uploadActive[username]; active != nil && active.VirtPath == virtPath {
		m.mu.RUnlock()
		return false, ReasonQueued, 0
	}
	if existing, exists := m.byKey[Key{Dir: DirUpload, Username: username, VirtPath: virtPath}]; exists && (existing.State == StateQueued || existing.State == StateTransferring) {
		m.mu.RUnlock()
		return false, ReasonQueued, 0
	}
	shares := m.deps.Shares
	cfg := m.cfg
	m.mu.RUnlock()

	if shares == nil {
		return false, ReasonFileNotShared, 0
	}
	isBuddy := m.isBuddy(username)
	actualSize, err := shares.StatUpload(username, virtPath, isBuddy)
	if err != nil {
		if errors.Is(err, ErrFileNotShared) {
			return false, ReasonFileNotShared, 0
		}
		return false, ReasonFileReadError, 0
	}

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
			return false, ReasonTooManyFiles, 0
		}
		if cfg.QueueSizeLimitMB > 0 {
			limitBytes := uint64(cfg.QueueSizeLimitMB) * 1024 * 1024
			if totalBytes+actualSize > limitBytes {
				return false, ReasonTooManyMegabytes, 0
			}
		}
	}

	return true, "", actualSize
}

func (m *Manager) enqueueUpload(ctx context.Context, username, virtPath string, size uint64) {
	m.mu.Lock()
	now := time.Now().UTC()
	key := Key{Dir: DirUpload, Username: username, VirtPath: virtPath}
	tr, exists := m.byKey[key]
	if !exists {
		m.nextSeq++
		tr = &Transfer{
			ID:        makeTransferID(DirUpload, username, virtPath),
			Dir:       DirUpload,
			Username:  username,
			VirtPath:  virtPath,
			Size:      size,
			CreatedAt: now,
			seq:       m.nextSeq,
		}
		m.byID[tr.ID] = tr
		m.byKey[key] = tr
	} else {
		m.cleanupSessionLocked(tr)
		m.dequeueUploadLocked(tr)
		tr.Size = size
		tr.BytesDone.Store(0)
	}

	m.uploadQueue = append(m.uploadQueue, tr)
	res := m.transitionLocked(tr, StateQueued, "")
	m.mu.Unlock()

	m.finishTransition(ctx, res, true)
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
	if !ok || !tr.isQueuedLocally() {
		m.mu.Unlock()
		return
	}
	place := m.computeQueuePositionLocked(tr)
	tr.UpdatedAt = time.Now().UTC()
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
		cand, shares, isBuddy, ok := m.reserveNextUploadCandidate(ctx)
		if !ok {
			return
		}
		if shares == nil {
			m.failQueuedUpload(ctx, cand, ReasonFileNotShared, true)
			continue
		}
		actualSize, err := shares.StatUpload(cand.Username, cand.VirtPath, isBuddy)
		if err != nil {
			reason := ReasonFileReadError
			if errors.Is(err, ErrFileNotShared) {
				reason = ReasonFileNotShared
			}
			m.failQueuedUpload(ctx, cand, reason, true)
			continue
		}

		if !m.activateUploadCandidate(ctx, cand, actualSize) {
			return
		}
	}
}

func (m *Manager) reserveNextUploadCandidate(ctx context.Context) (cand *Transfer, shares ShareOpener, isBuddy, ok bool) {
	for {
		m.mu.Lock()
		if m.shuttingDown || !m.online || len(m.uploadActive) >= m.cfg.UploadSlots {
			m.mu.Unlock()
			return nil, nil, false, false
		}
		cand = m.pickUploadCandidateLocked()
		if cand == nil {
			m.mu.Unlock()
			return nil, nil, false, false
		}
		if !m.isOnline(cand.Username) {
			res := m.transitionLocked(cand, StatePaused, "offline")
			m.mu.Unlock()
			m.finishTransition(ctx, res, false)
			continue
		}
		shares = m.deps.Shares
		isBuddy = m.isBuddy(cand.Username)
		m.mu.Unlock()
		return cand, shares, isBuddy, true
	}
}

func (m *Manager) activateUploadCandidate(ctx context.Context, cand *Transfer, actualSize uint64) bool {
	m.mu.Lock()
	if m.shuttingDown || !m.online || !cand.isQueuedLocally() {
		m.mu.Unlock()
		return false
	}
	if len(m.uploadActive) >= m.cfg.UploadSlots || m.uploadActive[cand.Username] != nil {
		m.mu.Unlock()
		return false
	}

	token := m.allocTokenLocked(DirUpload, cand.Username)
	m.dequeueUploadLocked(cand)
	cand.Size = actualSize
	cand.QueuePos = 0
	sess := &transferSession{token: token}
	sess.awaitingTimer = time.AfterFunc(m.cfg.AwaitingTimeout, func() {
		m.handleAwaitingTimeout(cand, token)
	})
	cand.session = sess
	m.byToken[peerTokenKey{dir: DirUpload, username: cand.Username, token: token}] = cand
	m.uploadActive[cand.Username] = cand
	sender := m.deps.Sender
	username := cand.Username
	virtPath := cand.VirtPath
	res := m.transitionLocked(cand, StateQueued, "")
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	if sender != nil {
		candRef := cand
		m.spawnAsync(func(bgCtx context.Context) {
			m.dispatchUploadRequest(bgCtx, candRef, token, username, virtPath, actualSize, sender)
		})
	}
	return true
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
			res     transitionResult
		)
		if cand.isAwaitingToken(token) {
			res = m.transitionLocked(cand, StateErrored, err.Error())
			changed = true
		}
		m.mu.Unlock()
		if changed {
			m.finishTransition(ctx, res, false)
			m.scheduleUploads(ctx)
		}
	}
}

func (m *Manager) failQueuedUpload(ctx context.Context, tr *Transfer, reason string, notifyPeer bool) {
	m.mu.Lock()
	sender := m.deps.Sender
	username := tr.Username
	virtPath := tr.VirtPath
	res := m.transitionLocked(tr, StateErrored, reason)
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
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
	if !ok || !tr.isAwaitingToken(token) {
		m.mu.Unlock()
		return
	}
	if tr.session.awaitingTimer != nil {
		tr.session.awaitingTimer.Stop()
		tr.session.awaitingTimer = nil
	}

	if !allowed {
		var res transitionResult
		if reason == ReasonComplete {
			tr.BytesDone.Store(tr.Size)
			res = m.transitionLocked(tr, StateCompleted, "")
		} else {
			res = m.transitionLocked(tr, StateErrored, reason)
		}
		m.mu.Unlock()

		m.finishTransition(ctx, res, false)
		if res.rec.State == StateCompleted {
			m.mu.Lock()
			m.recordCompletedLocked(tr)
			m.mu.Unlock()
		}
		m.scheduleUploads(ctx)
		return
	}

	dialer := m.deps.Dialer
	if dialer == nil {
		res := m.transitionLocked(tr, StateErrored, "no file dialer configured")
		m.mu.Unlock()
		m.finishTransition(ctx, res, false)
		m.scheduleUploads(ctx)
		return
	}

	ulCtx, cancel := context.WithCancel(m.asyncParentLocked())
	tr.session.cancelActive = cancel
	tr.session.startedAt = time.Now()
	tr.lastTickAt = time.Now()
	tr.lastTickBytes = 0
	fileSize := tr.Size
	res := m.transitionLocked(tr, StateTransferring, "")
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	if !m.spawnAsync(func(_ context.Context) {
		defer cancel()
		m.runUploadStream(ulCtx, tr, token, username, fileSize, dialer)
	}) {
		cancel()
	}
}

func (m *Manager) runUploadStream(ctx context.Context, tr *Transfer, token uint32, username string, fileSize uint64, dialer FileConnector) {
	conn, offset, ok := m.dialAndReadOffset(ctx, tr, token, username, fileSize, dialer)
	if !ok {
		return
	}
	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	defer stopCancel()

	m.mu.RLock()
	shares := m.deps.Shares
	isBuddy := m.isBuddy(tr.Username)
	idleTimeout := m.cfg.TransferIdleTimeout
	m.mu.RUnlock()

	if shares == nil {
		m.finishUploadError(tr, conn, ReasonFileNotShared, true)
		return
	}
	f, _, err := shares.OpenUpload(tr.Username, tr.VirtPath, isBuddy)
	if err != nil || f == nil {
		reason := ReasonFileReadError
		if errors.Is(err, ErrFileNotShared) {
			reason = ReasonFileNotShared
		}
		m.finishUploadError(tr, conn, reason, true)
		return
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

	sent, err := m.streamUpload(ctx, tr, conn, f, offset, fileSize, idleTimeout)
	if err != nil {
		m.finishUploadError(tr, conn, err.Error(), true)
		return
	}
	if err := completeIfExact(sent, fileSize); err != nil {
		m.finishUploadError(tr, conn, err.Error(), true)
		return
	}

	m.completeUpload(tr, conn, offset, sent, fileSize)
}

func (m *Manager) dialAndReadOffset(
	ctx context.Context,
	tr *Transfer,
	token uint32,
	username string,
	fileSize uint64,
	dialer FileConnector,
) (net.Conn, uint64, bool) {
	conn, err := dialer.DialFile(ctx, username, token)
	if err != nil {
		m.finishUploadError(tr, nil, err.Error(), false)
		return nil, 0, false
	}

	m.mu.Lock()
	if tr.State != StateTransferring || !tr.hasToken(token) || tr.session == nil {
		m.mu.Unlock()
		_ = conn.Close()
		return nil, 0, false
	}
	tr.session.activeConn = conn
	m.mu.Unlock()

	var offBuf [8]byte
	if _, err := io.ReadFull(idleConn{c: conn, timeout: 30 * time.Second}, offBuf[:]); err != nil {
		m.finishUploadError(tr, conn, err.Error(), true)
		return nil, 0, false
	}
	offset := binary.LittleEndian.Uint64(offBuf[:])
	if offset > fileSize {
		m.finishUploadError(tr, conn, "invalid resume offset", true)
		return nil, 0, false
	}
	return conn, offset, true
}

func (m *Manager) streamUpload(
	ctx context.Context,
	tr *Transfer,
	conn net.Conn,
	f *os.File,
	offset, fileSize uint64,
	idleTimeout time.Duration,
) (uint64, error) {
	sc := newStreamIdleConn(conn, idleTimeout)
	sent := offset
	rawConn := unwrapNetConn(conn)
	rf, canReadFrom := rawConn.(io.ReaderFrom)
	useSendfile := canReadFrom && (idleTimeout == 0 || idleTimeout >= 10*time.Second)

	var buf []byte
	for sent < fileSize {
		rem := fileSize - sent
		toRead := transferBufferSize
		if rem < uint64(toRead) {
			toRead = int(rem)
		}

		allowed, waitErr := m.ulLimiter.Wait(ctx, toRead)
		if waitErr != nil {
			return sent, waitErr
		}

		if useSendfile {
			sc.refreshWrite()
			n, copyErr := rf.ReadFrom(io.LimitReader(f, int64(allowed)))
			if n > 0 {
				sent += uint64(n)
				tr.BytesDone.Store(sent)
			}
			if copyErr != nil {
				return sent, copyErr
			}
			if n == 0 {
				break
			}
			continue
		}

		if buf == nil {
			buf = make([]byte, transferBufferSize)
		}
		rn, readErr := io.ReadFull(f, buf[:allowed])
		if rn > 0 {
			wn, writeErr := sc.Write(buf[:rn])
			if wn > 0 {
				sent += uint64(wn)
				tr.BytesDone.Store(sent)
			}
			if writeErr != nil {
				return sent, writeErr
			}
			if wn != rn {
				return sent, io.ErrShortWrite
			}
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return sent, readErr
		}
		if rn == 0 && errors.Is(readErr, io.EOF) {
			break
		}
	}
	return sent, nil
}

func (m *Manager) completeUpload(tr *Transfer, conn net.Conn, offset, sent, fileSize uint64) {
	_ = conn.Close()

	var avgSpeed uint32
	m.mu.Lock()
	if tr.session != nil {
		elapsed := time.Since(tr.session.startedAt).Seconds()
		if elapsed > 0 && sent > offset {
			avgSpeed = uint32(float64(sent-offset) / elapsed)
		}
	}
	tr.BytesDone.Store(fileSize)
	sender := m.deps.Sender
	res := m.transitionLocked(tr, StateCompleted, "")
	m.mu.Unlock()

	bg := context.Background()
	m.finishTransition(bg, res, false)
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
	var res transitionResult
	if !wasPaused {
		nextState := StateErrored
		reason := errMsg
		if shuttingDown {
			nextState = StatePaused
			reason = "shutdown"
		}
		res = m.transitionLocked(tr, nextState, reason)
	}
	m.mu.Unlock()

	bg := context.Background()
	if !wasPaused {
		m.finishTransition(bg, res, false)
	}
	if notifyFailed && !wasPaused && !shuttingDown && sender != nil {
		_ = sender.SendUploadFailed(bg, username, virtPath)
	}
	if !shuttingDown {
		m.scheduleUploads(bg)
	}
}

// PauseUpload pauses an active or queued upload.
func (m *Manager) PauseUpload(ctx context.Context, id string) error {
	return m.pauseByDir(ctx, DirUpload, id)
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
	m.uploadQueue = append(m.uploadQueue, tr)
	res := m.transitionLocked(tr, StateQueued, "")
	m.mu.Unlock()

	m.finishTransition(ctx, res, false)
	m.scheduleUploads(ctx)
	return nil
}

// RemoveUpload cancels and removes an upload from memory and persistent storage.
func (m *Manager) RemoveUpload(ctx context.Context, id string) error {
	return m.removeByDir(ctx, DirUpload, id, false)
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

// RetryErroredUploads retries errored uploads matching optional userQuery and returns how many were re-queued.
func (m *Manager) RetryErroredUploads(ctx context.Context, userQuery string) int {
	return m.retryErroredByDir(ctx, DirUpload, userQuery)
}

func matchesTransferFilter(tr *Transfer, dir Direction, userNeedle string, stateSet map[State]struct{}) bool {
	if tr.Dir != dir {
		return false
	}
	if len(stateSet) > 0 {
		if _, ok := stateSet[tr.State]; !ok {
			return false
		}
	}
	if userNeedle != "" && !strings.Contains(strings.ToLower(tr.Username), userNeedle) {
		return false
	}
	return true
}

func (m *Manager) retryErroredByDir(ctx context.Context, dir Direction, userQuery string) int {
	userNeedle := strings.ToLower(strings.TrimSpace(userQuery))
	stateSet := map[State]struct{}{StateErrored: {}}
	m.mu.RLock()
	var ids []string
	for _, tr := range m.byID {
		if !matchesTransferFilter(tr, dir, userNeedle, stateSet) {
			continue
		}
		ids = append(ids, tr.ID)
	}
	m.mu.RUnlock()

	retried := 0
	for _, id := range ids {
		var err error
		if dir == DirUpload {
			err = m.RetryUpload(ctx, id)
		} else {
			err = m.RetryDownload(ctx, id)
		}
		if err == nil {
			retried++
		}
	}
	return retried
}

func (m *Manager) clearByDirFiltered(ctx context.Context, dir Direction, userQuery string, states ...State) error {
	stateSet := make(map[State]struct{}, len(states))
	for _, st := range states {
		stateSet[st] = struct{}{}
	}
	userNeedle := strings.ToLower(strings.TrimSpace(userQuery))

	m.mu.Lock()
	var removed []*Transfer
	for _, tr := range m.byID {
		if !matchesTransferFilter(tr, dir, userNeedle, stateSet) {
			continue
		}
		m.removeTransferLocked(tr)
		removed = append(removed, tr)
	}
	store := m.deps.Store
	m.mu.Unlock()

	var firstErr error
	if store != nil {
		m.persistMu.Lock()
		firstErr = store.DeleteTransfersFiltered(ctx, dir, states, userQuery)
		m.persistMu.Unlock()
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
		wasQueued := tr.isQueuedLocally()
		virtPath := tr.VirtPath
		res := m.transitionLocked(tr, StateErrored, ReasonBanned)
		m.mu.Unlock()

		m.finishTransition(ctx, res, false)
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
		for _, tr := range m.live {
			if tr.Username == username && tr.State == StateQueued {
				toPause = append(toPause, tr)
			}
		}
		m.mu.Unlock()

		for _, tr := range toPause {
			m.pauseTransfer(ctx, tr, "user offline")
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
