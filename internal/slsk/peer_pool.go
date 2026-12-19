package slsk

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

type peerConn struct {
	username       string
	addr           netip.AddrPort
	conn           *BufferedConn
	outbox         chan []byte
	done           chan struct{}
	closeOnce      sync.Once
	lastActive     atomic.Int64 // unix nanos
	postInit       atomic.Bool
	searchReceived atomic.Bool
}

func newPeerConn(username string, addr netip.AddrPort, bc *BufferedConn) *peerConn {
	pc := &peerConn{
		username: username,
		addr:     addr,
		conn:     bc,
		outbox:   make(chan []byte, 128),
		done:     make(chan struct{}),
	}
	pc.touch()
	return pc
}

func (pc *peerConn) touch() {
	pc.lastActive.Store(time.Now().UnixNano())
}

func (pc *peerConn) close() {
	pc.closeOnce.Do(func() {
		close(pc.done)
		_ = pc.conn.Close()
	})
}

func (pc *peerConn) enqueue(frame []byte) bool {
	select {
	case <-pc.done:
		return false
	default:
	}
	select {
	case pc.outbox <- frame:
		pc.postInit.Store(true)
		pc.searchReceived.Store(false)
		pc.touch()
		return true
	case <-pc.done:
		return false
	}
}

type inflightPeerDial struct {
	done chan struct{}
	pc   *peerConn
	err  error
}

type indirectWaiter struct {
	username string
	connType ConnType
	ch       chan *BufferedConn
	cantCh   chan struct{}
	once     sync.Once
}

type latePeerToken struct {
	username  string
	expiresAt time.Time
}

func (w *indirectWaiter) deliver(bc *BufferedConn) bool {
	delivered := false
	w.once.Do(func() {
		delivered = true
		w.ch <- bc
	})
	return delivered
}

func (w *indirectWaiter) cancelCantConnect() {
	select {
	case w.cantCh <- struct{}{}:
	default:
	}
}

// SendPeer sends a Peer ("P") message to username, reusing an active pooled "P"
// connection or establishing one via direct dial + indirect ConnectToPeer/PierceFireWall.
func (m *NetManager) SendPeer(ctx context.Context, username string, msg PeerMessage) error {
	pc, err := m.getOrDialPeer(ctx, username)
	if err != nil {
		return err
	}

	payload, err := msg.Pack()
	if err != nil {
		return err
	}
	frame := EncodeUint32Frame(msg.Code(), payload)

	// Record expected responses before sending.
	switch v := msg.(type) {
	case *SharedFileListRequest:
		m.ExpectBrowse(username)
	case *UserInfoRequest:
		m.ExpectUserInfo(username)
	case *FolderContentsRequest:
		m.ExpectFolderContentsToken(username, v.Token, v.FolderPath)
	}

	if !pc.enqueue(frame) {
		// Pooled socket closed just before enqueue; retry once with a fresh dial.
		pc, err = m.getOrDialPeer(ctx, username)
		if err != nil {
			return err
		}
		if !pc.enqueue(frame) {
			return ErrPeerConnectFailed
		}
	}
	return nil
}

// DialFile opens an outbound "F" file connection to username, sends FileTransferInit{transferToken},
// and returns the net.Conn ready to read FileOffset and stream file bytes.
func (m *NetManager) DialFile(ctx context.Context, username string, transferToken uint32) (net.Conn, error) {
	if m.managerContext() == nil || m.State() == StateShuttingDown {
		return nil, ErrShuttingDown
	}
	addr, err := m.lookupUserAddr(ctx, username)
	if err != nil {
		return nil, err
	}
	bc, _, err := m.dialDirectOrIndirect(ctx, username, ConnFile, addr)
	if err != nil {
		return nil, err
	}
	if _, err := bc.Write(FileTransferInit{Token: transferToken}.Pack()); err != nil {
		_ = bc.Close()
		return nil, err
	}
	return bc, nil
}

func (m *NetManager) getOrDialPeer(ctx context.Context, username string) (*peerConn, error) {
	m.peerMu.Lock()
	if pc, ok := m.peers[username]; ok {
		select {
		case <-pc.done:
			delete(m.peers, username)
		default:
			m.peerMu.Unlock()
			return pc, nil
		}
	}
	if inf, ok := m.inflightDials[username]; ok {
		m.peerMu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-inf.done:
			return inf.pc, inf.err
		}
	}

	inf := &inflightPeerDial{done: make(chan struct{})}
	m.inflightDials[username] = inf
	m.peerMu.Unlock()

	pc, err := m.dialPeerP(ctx, username)

	m.peerMu.Lock()
	delete(m.inflightDials, username)
	inf.pc = pc
	inf.err = err
	close(inf.done)
	m.peerMu.Unlock()

	return pc, err
}

func (m *NetManager) dialPeerP(ctx context.Context, username string) (*peerConn, error) {
	if m.managerContext() == nil || m.State() == StateShuttingDown {
		return nil, ErrShuttingDown
	}
	addr, err := m.lookupUserAddr(ctx, username)
	if err != nil {
		return nil, err
	}
	bc, remoteAddr, err := m.dialDirectOrIndirect(ctx, username, ConnPeer, addr)
	if err != nil {
		return nil, err
	}

	// An incoming PeerInit("P") from username might have arrived concurrently while we dialed.
	pc := newPeerConn(username, remoteAddr, bc)
	m.registerPrimaryPeer(pc)
	return pc, nil
}

func (m *NetManager) dialDirectOrIndirect(
	ctx context.Context,
	username string,
	connType ConnType,
	addr netip.AddrPort,
) (*BufferedConn, netip.AddrPort, error) {
	pierceTok := m.NextToken()
	waiter := &indirectWaiter{
		username: username,
		connType: connType,
		ch:       make(chan *BufferedConn, 1),
		cantCh:   make(chan struct{}, 1),
	}

	m.peerMu.Lock()
	m.pendingIndirect[pierceTok] = waiter
	m.peerMu.Unlock()

	usedIndirect := false
	defer func() {
		m.peerMu.Lock()
		delete(m.pendingIndirect, pierceTok)
		if connType == ConnPeer && !usedIndirect && m.State() != StateShuttingDown {
			m.latePeerTokens[pierceTok] = latePeerToken{
				username:  username,
				expiresAt: time.Now().Add(m.cfg.DialTimeout + m.cfg.IndirectTimeout),
			}
		}
		m.peerMu.Unlock()
		// Claim and close any late-arriving indirect socket if we exited via timeout/cancel/direct.
		waiter.deliver(nil)
		select {
		case bc := <-waiter.ch:
			if bc != nil {
				if connType == ConnPeer && m.State() != StateShuttingDown {
					pc := newPeerConn(username, remoteAddrPort(bc.RemoteAddr()), bc)
					m.peerMu.Lock()
					m.secondaryPeers[pc] = struct{}{}
					m.peerMu.Unlock()
					if !m.spawnWG(func(runCtx context.Context) { m.runPeerLoops(runCtx, pc, false) }) {
						m.peerMu.Lock()
						delete(m.secondaryPeers, pc)
						m.peerMu.Unlock()
						pc.close()
					}
				} else {
					_ = bc.Close()
				}
			}
		default:
		}
	}()

	// Ask the server to tell the peer to PierceFireWall back to us.
	_ = m.sendServerRaw(&ConnectToPeer{
		Token:    pierceTok,
		Username: username,
		ConnType: connType,
	})

	directCh := make(chan *BufferedConn)
	directErrCh := make(chan error, 1)

	canDirect := addr.Addr().IsValid() && addr.Addr() != netip.IPv4Unspecified() && addr.Port() > 0
	dialCtx, dialCancel := context.WithTimeout(ctx, m.cfg.DialTimeout)
	defer dialCancel()

	if canDirect {
		go func() {
			var d net.Dialer
			c, err := d.DialContext(dialCtx, "tcp", addr.String())
			if err != nil {
				directErrCh <- err
				return
			}
			if tc, ok := c.(*net.TCPConn); ok {
				_ = tc.SetNoDelay(true)
			}
			initMsg := &PeerInit{
				InitUsername: m.cfg.Username,
				ConnType:     connType,
				Token:        0,
			}
			payload, err := initMsg.Pack()
			if err != nil {
				_ = c.Close()
				directErrCh <- err
				return
			}
			_ = c.SetWriteDeadline(time.Now().Add(m.cfg.DialTimeout))
			if err := WriteUint8Frame(c, initMsg.InitCode(), payload); err != nil {
				_ = c.Close()
				directErrCh <- err
				return
			}
			_ = c.SetWriteDeadline(time.Time{})

			// If an indirect connection already won the race, close the direct socket cleanly.
			if !waiter.deliver(nil) {
				_ = c.Close()
				directErrCh <- ErrPeerConnectFailed
				return
			}
			select {
			case directCh <- NewBufferedConn(c):
			case <-dialCtx.Done():
				_ = c.Close()
			}
		}()
	} else {
		directErrCh <- errors.New("slsk: no direct address")
	}

	indirectTimer := time.NewTimer(m.cfg.IndirectTimeout)
	defer indirectTimer.Stop()

	directFailed := false
	cantConnect := false

	for {
		select {
		case <-ctx.Done():
			return nil, netip.AddrPort{}, ctx.Err()

		case bc := <-directCh:
			return bc, addr, nil

		case bc := <-waiter.ch:
			if bc != nil {
				usedIndirect = true
				dialCancel()
				return bc, remoteAddrPort(bc.RemoteAddr()), nil
			}
			// Waiter was closed by direct dial winning; continue waiting for directCh.

		case err := <-directErrCh:
			_ = err
			directFailed = true
			if cantConnect {
				return nil, netip.AddrPort{}, ErrPeerConnectFailed
			}

		case <-waiter.cantCh:
			cantConnect = true
			if directFailed {
				return nil, netip.AddrPort{}, ErrPeerConnectFailed
			}

		case <-indirectTimer.C:
			return nil, netip.AddrPort{}, ErrPeerConnectFailed
		}
	}
}

func (m *NetManager) handleCantConnectToPeer(token uint32) {
	m.peerMu.Lock()
	waiter := m.pendingIndirect[token]
	m.peerMu.Unlock()
	if waiter != nil {
		waiter.cancelCantConnect()
	}
}

func (m *NetManager) handleConnectToPeer(ctx context.Context, msg *ConnectToPeer) {
	switch msg.ConnType {
	case ConnPeer, ConnFile, ConnDistrib:
	default:
		m.log.Debug("slsk: ignoring ConnectToPeer with unknown type", "type", msg.ConnType)
		return
	}
	if !msg.Addr.Addr().IsValid() || msg.Addr.Port() == 0 {
		_ = m.sendServerRaw(&CantConnectToPeer{Token: msg.Token, Username: msg.Username})
		return
	}

	if !m.spawnWG(func(ctx context.Context) {
		dialCtx, cancel := context.WithTimeout(ctx, m.cfg.DialTimeout)
		defer cancel()

		var d net.Dialer
		c, err := d.DialContext(dialCtx, "tcp", msg.Addr.String())
		if err != nil {
			m.log.Debug("slsk: ConnectToPeer dial failed", "user", msg.Username, "type", msg.ConnType, "addr", msg.Addr.String(), "err", err)
			_ = m.sendServerRaw(&CantConnectToPeer{Token: msg.Token, Username: msg.Username})
			return
		}
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		pf := &PierceFireWall{Token: msg.Token}
		payload, _ := pf.Pack()
		_ = c.SetWriteDeadline(time.Now().Add(m.cfg.DialTimeout))
		if err := WriteUint8Frame(c, pf.InitCode(), payload); err != nil {
			_ = c.Close()
			_ = m.sendServerRaw(&CantConnectToPeer{Token: msg.Token, Username: msg.Username})
			return
		}
		_ = c.SetWriteDeadline(time.Time{})

		bc := NewBufferedConn(c)
		m.dispatchEstablishedConn(ctx, msg.Username, msg.ConnType, msg.Addr, bc)
	}) {
		return
	}
}

func (m *NetManager) acceptLoop(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.log.Debug("slsk: accept error", "err", err)
			return
		}
		m.peerMu.Lock()
		total := len(m.peers) + len(m.secondaryPeers)
		m.peerMu.Unlock()
		if total >= m.cfg.MaxPeers {
			m.log.Debug("slsk: peer capacity reached; rejecting incoming conn", "remote", conn.RemoteAddr().String(), "max_peers", m.cfg.MaxPeers)
			_ = conn.Close()
			continue
		}

		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		if !m.spawnWG(func(ctx context.Context) { m.handleIncomingConn(ctx, conn) }) {
			_ = conn.Close()
		}
	}
}

func (m *NetManager) handleIncomingConn(ctx context.Context, conn net.Conn) {
	bc := NewBufferedConn(conn)
	_ = bc.SetReadDeadline(time.Now().Add(m.cfg.DialTimeout))
	code, payload, err := ReadUint8Frame(bc.Reader(), MaxMsgSize16K)
	_ = bc.SetReadDeadline(time.Time{})
	if err != nil {
		_ = bc.Close()
		return
	}

	initMsg, err := UnpackPeerInitMessage(code, payload)
	if err != nil {
		_ = bc.Close()
		return
	}

	switch v := initMsg.(type) {
	case *PierceFireWall:
		m.peerMu.Lock()
		waiter := m.pendingIndirect[v.Token]
		if waiter != nil {
			delete(m.pendingIndirect, v.Token)
		}
		var lateUser string
		if waiter == nil {
			if late, ok := m.latePeerTokens[v.Token]; ok {
				delete(m.latePeerTokens, v.Token)
				if time.Now().Before(late.expiresAt) {
					lateUser = late.username
				}
			}
		}
		m.peerMu.Unlock()

		if waiter == nil {
			if lateUser != "" {
				// Peer sent PierceFireWall after our direct dial won; keep reading so messages sent on it aren't lost.
				pc := newPeerConn(lateUser, remoteAddrPort(bc.RemoteAddr()), bc)
				m.peerMu.Lock()
				m.secondaryPeers[pc] = struct{}{}
				m.peerMu.Unlock()
				m.runPeerLoops(ctx, pc, false)
				return
			}
			_ = bc.Close()
			return
		}
		if waiter.deliver(bc) {
			return
		}
		// Direct dial already won the race.
		if waiter.connType == ConnPeer {
			// Keep secondary "P" socket open as reader in case peer sends messages on it.
			pc := newPeerConn(waiter.username, remoteAddrPort(bc.RemoteAddr()), bc)
			m.peerMu.Lock()
			m.secondaryPeers[pc] = struct{}{}
			m.peerMu.Unlock()
			m.runPeerLoops(ctx, pc, false)
			return
		}
		_ = bc.Close()

	case *PeerInit:
		if !isValidPeerUsername(v.Username, len(v.Username)) {
			_ = bc.Close()
			return
		}
		switch v.ConnType {
		case ConnPeer, ConnFile, ConnDistrib:
		default:
			_ = bc.Close()
			return
		}
		m.dispatchEstablishedConn(ctx, v.Username, v.ConnType, remoteAddrPort(bc.RemoteAddr()), bc)
	}
}

func (m *NetManager) dispatchEstablishedConn(
	ctx context.Context,
	username string,
	connType ConnType,
	addr netip.AddrPort,
	bc *BufferedConn,
) {
	switch connType {
	case ConnPeer:
		pc := newPeerConn(username, addr, bc)
		m.registerPrimaryPeer(pc)
	case ConnFile:
		_ = bc.SetReadDeadline(time.Now().Add(m.cfg.DialTimeout * 4))
		init, err := ReadFileTransferInit(bc.Reader())
		_ = bc.SetReadDeadline(time.Time{})
		if err != nil {
			_ = bc.Close()
			return
		}
		if m.handlers.OnIncomingFileConn != nil {
			m.handlers.OnIncomingFileConn(username, init.Token, bc)
		} else {
			_ = bc.Close()
		}
	case ConnDistrib:
		m.acceptDistribConn(ctx, username, addr, bc)
	}
}

func (m *NetManager) registerPrimaryPeer(pc *peerConn) {
	isPrimary := true
	m.peerMu.Lock()
	old := m.peers[pc.username]
	if old != nil && pc.username != m.cfg.Username {
		select {
		case <-old.done:
			m.peers[pc.username] = pc
		default:
			isPrimary = false
			m.secondaryPeers[pc] = struct{}{}
		}
	} else {
		m.peers[pc.username] = pc
	}
	m.peerMu.Unlock()

	if !m.spawnWG(func(ctx context.Context) { m.runPeerLoops(ctx, pc, isPrimary) }) {
		m.peerMu.Lock()
		if isPrimary {
			if cur, ok := m.peers[pc.username]; ok && cur == pc {
				delete(m.peers, pc.username)
			}
		} else {
			delete(m.secondaryPeers, pc)
		}
		m.peerMu.Unlock()
		pc.close()
	}
}

func (m *NetManager) runPeerLoops(ctx context.Context, pc *peerConn, isPrimary bool) {
	defer func() {
		pc.close()
		m.peerMu.Lock()
		if isPrimary {
			if cur, ok := m.peers[pc.username]; ok && cur == pc {
				delete(m.peers, pc.username)
			}
		} else {
			delete(m.secondaryPeers, pc)
		}
		m.peerMu.Unlock()
	}()

	var writeWG sync.WaitGroup
	writeWG.Go(func() {
		for {
			select {
			case <-ctx.Done():
				pc.close()
				return
			case <-pc.done:
				return
			case frame := <-pc.outbox:
				if _, err := pc.conn.Write(frame); err != nil {
					pc.close()
					return
				}
				pc.touch()
			}
		}
	})

	for {
		msgLen, code, err := ReadUint32FrameHeader(pc.conn.Reader())
		if err != nil {
			pc.close()
			writeWG.Wait()
			return
		}

		maxSize := MaxMsgSize1M
		switch code {
		case CodeSharedFileListResponse, CodeFileSearchResponse, CodeFolderContentsResponse:
			if !m.streamZlibPeerMessage(pc, code, msgLen) {
				pc.close()
				writeWG.Wait()
				return
			}
			continue
		case CodeUserInfoResponse:
			maxSize = m.cfg.MaxUserInfoFrameBytes
			if !m.isPeerResponseAllowed(code, pc.username) {
				pc.close()
				writeWG.Wait()
				return
			}
		default:
			if !isKnownPeerCode(code) {
				maxSize = MaxMsgSize16M
			}
		}

		if msgLen > maxSize {
			pc.close()
			writeWG.Wait()
			return
		}

		payloadLen := msgLen - 4
		var payload []byte
		if payloadLen > 0 {
			payload = make([]byte, payloadLen)
			if _, err := readFull(pc.conn.Reader(), payload); err != nil {
				pc.close()
				writeWG.Wait()
				return
			}
		}
		pc.postInit.Store(true)
		pc.touch()

		m.handlePeerPayload(ctx, pc, code, payload)
	}
}

func readFull(r interface{ Read([]byte) (int, error) }, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		k, err := r.Read(buf[n:])
		n += k
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func isKnownPeerCode(code uint32) bool {
	switch code {
	case CodeSharedFileListRequest, CodeSharedFileListResponse,
		CodeFileSearchRequest, CodeFileSearchResponse,
		CodeUserInfoRequest, CodeUserInfoResponse,
		CodeFolderContentsRequest, CodeFolderContentsResponse,
		CodeTransferRequest, CodeTransferResponse,
		CodePlaceholdUpload, CodeQueueUpload,
		CodePlaceInQueueResponse, CodeUploadFailed,
		CodeUploadDenied, CodePlaceInQueueRequest,
		CodeUploadQueueNotification, CodeUnknownPeerMessage:
		return true
	default:
		return false
	}
}

func (m *NetManager) isPeerResponseAllowed(code uint32, username string) bool {
	if !m.cfg.StrictResponseFilter {
		return true
	}
	now := time.Now()
	m.peerMu.Lock()
	defer m.peerMu.Unlock()
	switch code {
	case CodeSharedFileListResponse:
		exp, ok := m.allowedBrowse[username]
		return ok && now.Before(exp)
	case CodeUserInfoResponse:
		exp, ok := m.allowedUserInfo[username]
		return ok && now.Before(exp)
	default:
		return true
	}
}

func (m *NetManager) isSearchTokenAllowed(token uint32) bool {
	if !m.cfg.StrictResponseFilter {
		return true
	}
	m.peerMu.Lock()
	_, ok := m.allowedSearchTokens[token]
	m.peerMu.Unlock()
	return ok
}

func (m *NetManager) isFolderAllowed(username string, token uint32, folderPath string) bool {
	if !m.cfg.StrictResponseFilter {
		return true
	}
	now := time.Now()
	m.peerMu.Lock()
	defer m.peerMu.Unlock()
	if folderPath != "" {
		if exp, ok := m.allowedFolders[username+"\x00"+NormalizeFolderKey(folderPath)]; ok && now.Before(exp) {
			return true
		}
	}
	if token != 0 {
		if exp, ok := m.allowedFolderTokens[folderTokenKey{username: username, token: token}]; ok && now.Before(exp) {
			return true
		}
	}
	return false
}

func (m *NetManager) reportBrowseError(username string, err error) {
	if err != nil && m.handlers.OnSharedFileListError != nil {
		m.handlers.OnSharedFileListError(username, err)
	}
}

func (m *NetManager) streamZlibPeerMessage(pc *peerConn, code uint32, msgLen uint32) bool {
	maxSize := MaxMsgSize16M
	if code == CodeSharedFileListResponse {
		maxSize = m.cfg.MaxBrowseFrameBytes
		if !m.isPeerResponseAllowed(code, pc.username) {
			return false
		}
	}
	if msgLen <= 4 {
		if code == CodeSharedFileListResponse {
			m.reportBrowseError(pc.username, ErrFrameTooSmall)
		}
		return false
	}
	if msgLen > maxSize {
		if code == CodeSharedFileListResponse {
			m.reportBrowseError(pc.username, fmt.Errorf(
				"%w: compressed share list (%d MiB) exceeds max_browse_frame_mb (%d MiB)",
				ErrFrameTooLarge,
				(msgLen+(1<<20)-1)>>20,
				maxSize>>20,
			))
		}
		return false
	}

	pc.postInit.Store(true)
	pc.searchReceived.Store(code == CodeFileSearchResponse)
	lr := io.LimitReader(&deadlineReader{
		r:       pc.conn.Reader(),
		pc:      pc,
		timeout: m.cfg.LargeMsgReadTimeout,
	}, int64(msgLen-4))

	var (
		deliver func()
		err     error
	)
	switch code {
	case CodeSharedFileListResponse:
		if m.handlers.OnSharedFileListStream != nil {
			sink, onProgress, complete := m.handlers.OnSharedFileListStream(pc.username)
			if sink != nil {
				err = UnpackSharedFileListResponseInto(lr, m.cfg.MaxDecompressedBytes, sink, onProgress)
				if err == nil {
					_, err = io.Copy(io.Discard, lr)
				} else if errors.Is(err, ErrDecompressedTooLarge) {
					err = fmt.Errorf(
						"%w: decompressed share list exceeds max_browse_decompressed_mb (%d MiB)",
						err,
						m.cfg.MaxDecompressedBytes>>20,
					)
				}
				_ = pc.conn.SetReadDeadline(time.Time{})
				if err != nil {
					if complete != nil {
						complete(err)
					} else {
						m.reportBrowseError(pc.username, err)
					}
					return false
				}
				pc.touch()
				if complete != nil {
					complete(nil)
				}
				return true
			}
		}
		var msg *SharedFileListResponse
		msg, err = UnpackSharedFileListResponseReader(lr, m.cfg.MaxDecompressedBytes)
		if errors.Is(err, ErrDecompressedTooLarge) {
			err = fmt.Errorf(
				"%w: decompressed share list exceeds max_browse_decompressed_mb (%d MiB)",
				err,
				m.cfg.MaxDecompressedBytes>>20,
			)
		}
		if err == nil && m.handlers.OnSharedFileListResponse != nil {
			deliver = func() { m.handlers.OnSharedFileListResponse(pc.username, msg) }
		}
	case CodeFileSearchResponse:
		var filter func(uint32) bool
		if m.cfg.StrictResponseFilter {
			filter = m.isSearchTokenAllowed
		}
		var msg *FileSearchResponse
		msg, err = UnpackFileSearchResponseReader(lr, m.cfg.MaxDecompressedBytes, filter)
		if err == nil && msg != nil && !msg.Rejected && m.handlers.OnFileSearchResponse != nil {
			deliver = func() { m.handlers.OnFileSearchResponse(pc.username, msg) }
		}
	case CodeFolderContentsResponse:
		var filter func(uint32, string) bool
		if m.cfg.StrictResponseFilter {
			filter = func(tok uint32, fp string) bool {
				return m.isFolderAllowed(pc.username, tok, fp)
			}
		}
		var msg *FolderContentsResponse
		msg, err = UnpackFolderContentsResponseReader(lr, m.cfg.MaxDecompressedBytes, filter)
		if err == nil && msg != nil && !msg.Rejected && m.handlers.OnFolderContentsResponse != nil {
			deliver = func() { m.handlers.OnFolderContentsResponse(pc.username, msg) }
		}
	}

	if err == nil {
		// Drain unread compressed tail (including early-rejected frames) to preserve stream framing.
		_, err = io.Copy(io.Discard, lr)
	}
	_ = pc.conn.SetReadDeadline(time.Time{})
	if err != nil {
		if code == CodeSharedFileListResponse {
			m.reportBrowseError(pc.username, err)
		}
		return false
	}
	pc.touch()
	if deliver != nil {
		deliver()
	}
	return true
}

func (m *NetManager) handlePeerPayload(ctx context.Context, pc *peerConn, code uint32, payload []byte) {
	pc.searchReceived.Store(false)
	msg, err := UnpackPeerMessage(code, payload)
	if err != nil || msg == nil {
		return
	}

	switch v := msg.(type) {
	case *SharedFileListRequest:
		if m.handlers.OnSharedFileListRequest != nil {
			resp, err := m.handlers.OnSharedFileListRequest(ctx, pc.username, pc.addr)
			if err == nil && resp != nil {
				if body, err := resp.Pack(); err == nil {
					pc.enqueue(EncodeUint32Frame(resp.Code(), body))
				}
			}
		}
	case *SharedFileListResponse:
		if m.handlers.OnSharedFileListResponse != nil {
			m.handlers.OnSharedFileListResponse(pc.username, v)
		}
	case *FileSearchRequest:
		if m.handlers.OnFileSearchRequest != nil {
			m.handlers.OnFileSearchRequest(ctx, MsgTypePeer, pc.username, v.Token, v.SearchTerm)
		}
	case *UserInfoRequest:
		if m.handlers.OnUserInfoRequest != nil {
			resp, err := m.handlers.OnUserInfoRequest(pc.username, pc.addr)
			if err == nil && resp != nil {
				if body, err := resp.Pack(); err == nil {
					pc.enqueue(EncodeUint32Frame(resp.Code(), body))
				}
			}
		}
	case *UserInfoResponse:
		if m.handlers.OnUserInfoResponse != nil {
			m.handlers.OnUserInfoResponse(pc.username, v)
		}
	case *FolderContentsRequest:
		if m.handlers.OnFolderContentsRequest != nil {
			resp, err := m.handlers.OnFolderContentsRequest(ctx, pc.username, pc.addr, v)
			if err == nil && resp != nil {
				if body, err := resp.Pack(); err == nil {
					pc.enqueue(EncodeUint32Frame(resp.Code(), body))
				}
			}
		}
	case *QueueUpload:
		if m.handlers.OnQueueUpload != nil {
			m.handlers.OnQueueUpload(pc.username, pc.addr, v)
		}
	case *PlaceInQueueRequest:
		if m.handlers.OnPlaceInQueueRequest != nil {
			m.handlers.OnPlaceInQueueRequest(pc.username, v)
		}
	case *PlaceInQueueResponse:
		if m.handlers.OnPlaceInQueueResponse != nil {
			m.handlers.OnPlaceInQueueResponse(pc.username, v)
		}
	case *TransferRequest:
		if m.handlers.OnTransferRequest != nil {
			m.handlers.OnTransferRequest(pc.username, v)
		}
	case *TransferResponse:
		if m.handlers.OnTransferResponse != nil {
			m.handlers.OnTransferResponse(pc.username, v)
		}
	case *UploadFailed:
		if m.handlers.OnUploadFailed != nil {
			m.handlers.OnUploadFailed(pc.username, v)
		}
	case *UploadDenied:
		if m.handlers.OnUploadDenied != nil {
			m.handlers.OnUploadDenied(pc.username, v)
		}
	}
}

func (m *NetManager) peerReapLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.reapIdlePeers()
		}
	}
}

func (m *NetManager) reapIdlePeers() {
	now := time.Now()
	var toClose []*peerConn

	m.peerMu.Lock()
	for _, pc := range m.peers {
		if m.shouldReapPeer(pc, now) {
			toClose = append(toClose, pc)
		}
	}
	for pc := range m.secondaryPeers {
		if m.shouldReapPeer(pc, now) {
			toClose = append(toClose, pc)
		}
	}
	// Prune expired allow-list entries.
	for k, exp := range m.allowedBrowse {
		if now.After(exp) {
			delete(m.allowedBrowse, k)
		}
	}
	for k, exp := range m.allowedUserInfo {
		if now.After(exp) {
			delete(m.allowedUserInfo, k)
		}
	}
	for k, exp := range m.allowedFolders {
		if now.After(exp) {
			delete(m.allowedFolders, k)
		}
	}
	for tok, exp := range m.allowedFolderTokens {
		if now.After(exp) {
			delete(m.allowedFolderTokens, tok)
		}
	}
	for tok, late := range m.latePeerTokens {
		if now.After(late.expiresAt) {
			delete(m.latePeerTokens, tok)
		}
	}
	m.peerMu.Unlock()

	for _, pc := range toClose {
		pc.close()
	}
}

func (m *NetManager) shouldReapPeer(pc *peerConn, now time.Time) bool {
	if pc.username == m.cfg.Username {
		return false
	}
	if len(pc.outbox) > 0 {
		return false
	}
	idle := now.Sub(time.Unix(0, pc.lastActive.Load()))
	if pc.searchReceived.Load() && idle > 2*time.Second {
		return true
	}
	if !pc.postInit.Load() && idle > m.cfg.PeerGhostTimeout {
		return true
	}
	return idle > m.cfg.PeerIdleTimeout
}

func (m *NetManager) closeAllPeerAndDistrib() {
	m.peerMu.Lock()
	toClose := make([]*peerConn, 0, len(m.peers)+len(m.secondaryPeers))
	for _, pc := range m.peers {
		toClose = append(toClose, pc)
	}
	for pc := range m.secondaryPeers {
		toClose = append(toClose, pc)
	}
	clear(m.peers)
	clear(m.secondaryPeers)
	for tok, w := range m.pendingIndirect {
		w.cancelCantConnect()
		delete(m.pendingIndirect, tok)
	}
	clear(m.allowedBrowse)
	clear(m.allowedUserInfo)
	clear(m.allowedFolders)
	clear(m.allowedSearchTokens)
	clear(m.latePeerTokens)
	m.peerMu.Unlock()

	for _, pc := range toClose {
		pc.close()
	}

	m.closeAllDistrib()
}

type deadlineReader struct {
	r       io.Reader
	pc      *peerConn
	timeout time.Duration
}

func (dr *deadlineReader) Read(p []byte) (int, error) {
	if dr.timeout > 0 {
		_ = dr.pc.conn.SetReadDeadline(time.Now().Add(dr.timeout))
	}
	n, err := dr.r.Read(p)
	if n > 0 {
		dr.pc.touch()
	}
	return n, err
}

func remoteAddrPort(addr net.Addr) netip.AddrPort {
	if ta, ok := addr.(*net.TCPAddr); ok {
		if ip, ok := netip.AddrFromSlice(ta.IP); ok {
			return netip.AddrPortFrom(ip.Unmap(), uint16(ta.Port))
		}
	}
	return netip.AddrPort{}
}
