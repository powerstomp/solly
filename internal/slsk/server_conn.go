package slsk

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

type serverConn struct {
	conn   net.Conn
	br     *bufio.Reader
	outbox chan []byte
	done   chan struct{}
	once   sync.Once
}

func newServerConn(conn net.Conn) *serverConn {
	return &serverConn{
		conn:   conn,
		br:     bufio.NewReaderSize(conn, 64*1024),
		outbox: make(chan []byte, 256),
		done:   make(chan struct{}),
	}
}

func (sc *serverConn) close() {
	sc.once.Do(func() {
		close(sc.done)
		_ = sc.conn.Close()
	})
}

func (sc *serverConn) enqueue(frame []byte) error {
	select {
	case <-sc.done:
		return ErrNotConnected
	default:
	}
	select {
	case sc.outbox <- frame:
		return nil
	case <-sc.done:
		return ErrNotConnected
	}
}

// SendServer encodes and sends a ServerMessage to the active Soulseek server connection.
func (m *NetManager) SendServer(ctx context.Context, msg ServerMessage) error {
	payload, err := msg.Pack()
	if err != nil {
		return err
	}
	frame := EncodeUint32Frame(msg.Code(), payload)

	m.stateMu.RLock()
	sc := m.serverConn
	st := m.state
	m.stateMu.RUnlock()

	if sc == nil {
		return ErrNotConnected
	}
	// Only Login is allowed prior to Online.
	if st != StateOnline && msg.Code() != CodeLogin {
		return ErrNotConnected
	}

	// Track expected responses automatically for convenience.
	switch v := msg.(type) {
	case *FileSearch:
		m.RegisterSearchToken(v.Token)
	case *RoomSearch:
		m.RegisterSearchToken(v.Token)
	case *UserSearch:
		m.RegisterSearchToken(v.Token)
	case *WishlistSearch:
		m.RegisterSearchToken(v.Token)
	case *WatchUser:
		m.addrMu.Lock()
		if _, ok := m.userAddrs[v.Username]; !ok {
			m.userAddrs[v.Username] = cachedAddr{}
		}
		m.addrMu.Unlock()
	case *UnwatchUser:
		if v.Username != m.cfg.Username {
			m.addrMu.Lock()
			delete(m.userAddrs, v.Username)
			m.addrMu.Unlock()
		}
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-sc.done:
		return ErrNotConnected
	case sc.outbox <- frame:
		return nil
	}
}

func (m *NetManager) sendServerRaw(msg ServerMessage) error {
	payload, err := msg.Pack()
	if err != nil {
		return err
	}
	frame := EncodeUint32Frame(msg.Code(), payload)

	m.stateMu.RLock()
	sc := m.serverConn
	m.stateMu.RUnlock()
	if sc == nil {
		return ErrNotConnected
	}
	return sc.enqueue(frame)
}

func (m *NetManager) serverLoop(ctx context.Context) {
	var backoff time.Duration

	for {
		if ctx.Err() != nil {
			return
		}

		m.setState(StateConnecting, nil)
		dialCtx, dialCancel := context.WithTimeout(ctx, m.cfg.DialTimeout*3)
		var d net.Dialer
		conn, err := d.DialContext(dialCtx, "tcp", m.cfg.ServerAddr)
		dialCancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			m.log.Warn("slsk: server dial failed", "addr", m.cfg.ServerAddr, "err", err)
			backoff = m.nextBackoff(backoff)
			m.setState(StateReconnecting, err)
			if !sleepContext(ctx, backoff) {
				return
			}
			continue
		}

		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(10 * time.Second)
		}
		m.log.Info("slsk: server TCP connected", "addr", m.cfg.ServerAddr)

		authFailed, relogged, sessionErr := m.runServerSession(ctx, conn)
		m.cleanupAfterServerDisconnect()

		if ctx.Err() != nil {
			return
		}
		if authFailed {
			m.setState(StateAuthFailed, sessionErr)
			return
		}
		if relogged {
			m.setState(StateDisconnected, errors.New("slsk: relogged elsewhere"))
			return
		}
		if sessionErr != nil {
			m.log.Warn("slsk: server session disconnected", "err", sessionErr)
		}

		// Reset backoff if we had reached online previously (sessionErr != nil on drop).
		if m.State() == StateOnline {
			backoff = 0
		}
		backoff = m.nextBackoff(backoff)
		m.setState(StateReconnecting, sessionErr)
		if !sleepContext(ctx, backoff) {
			return
		}
	}
}

func (m *NetManager) nextBackoff(prev time.Duration) time.Duration {
	if prev <= 0 {
		jitter := time.Duration(0)
		if m.cfg.ReconnectJitter > 0 {
			jitter = time.Duration(rand.Int64N(int64(m.cfg.ReconnectJitter)))
		}
		return min(m.cfg.ReconnectMinBackoff+jitter, m.cfg.ReconnectMaxBackoff)
	}
	return min(prev*2, m.cfg.ReconnectMaxBackoff)
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (m *NetManager) runServerSession(ctx context.Context, conn net.Conn) (authFailed, relogged bool, sessionErr error) {
	sc := newServerConn(conn)
	m.stateMu.Lock()
	m.serverConn = sc
	listenPort := m.listenPort
	localIP := m.localIP
	m.stateMu.Unlock()

	if localIP.IsValid() {
		m.addrMu.Lock()
		m.userAddrs[m.cfg.Username] = cachedAddr{
			addr:      netip.AddrPortFrom(localIP, listenPort),
			updatedAt: time.Now(),
		}
		m.addrMu.Unlock()
	}

	m.setState(StateHandshaking, nil)

	var writerWG sync.WaitGroup
	writerWG.Go(func() { m.serverWriteLoop(ctx, sc) })

	// Send Login frame.
	loginMsg := &Login{
		Username:     m.cfg.Username,
		Password:     m.cfg.Password,
		MajorVersion: m.cfg.MajorVersion,
		MinorVersion: m.cfg.MinorVersion,
	}
	if err := m.sendServerRaw(loginMsg); err != nil {
		sc.close()
		writerWG.Wait()
		return false, false, err
	}

	// Read frames until error or shutdown.
	for {
		if ctx.Err() != nil {
			sc.close()
			writerWG.Wait()
			return authFailed, relogged, ctx.Err()
		}

		code, payload, err := ReadUint32Frame(sc.br, MaxMsgSize16M)
		if err != nil {
			sc.close()
			writerWG.Wait()
			return authFailed, relogged, err
		}

		msg, err := UnpackServerMessage(code, payload)
		if err != nil {
			m.log.Debug("slsk: failed to unpack server message", "code", code, "err", err)
			continue
		}
		if msg == nil {
			m.log.Debug("slsk: ignored unhandled server message", "code", code, "bytes", len(payload))
			continue
		}
		if m.log.Enabled(ctx, slog.LevelDebug) && code != CodeEmbeddedMessage && code != CodeFileSearch {
			m.log.Debug("slsk: server message received", "code", code)
		}

		authErr, rl := m.handleServerMessage(ctx, msg, listenPort)
		if authErr != nil {
			sc.close()
			writerWG.Wait()
			return true, false, authErr
		}
		if rl {
			sc.close()
			writerWG.Wait()
			return false, true, errors.New("slsk: relogged")
		}
	}
}

func (m *NetManager) serverWriteLoop(ctx context.Context, sc *serverConn) {
	writeTimeout := max(m.cfg.DialTimeout*3, 15*time.Second)
	for {
		select {
		case <-ctx.Done():
			sc.close()
			return
		case <-sc.done:
			return
		case frame := <-sc.outbox:
			_ = sc.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
			if _, err := sc.conn.Write(frame); err != nil {
				sc.close()
				return
			}
		}
	}
}

func (m *NetManager) handleServerMessage(ctx context.Context, msg ServerMessage, listenPort uint16) (authErr error, relogged bool) {
	switch v := msg.(type) {
	case *Login:
		if !v.Success {
			m.log.Warn("slsk: login rejected", "reason", v.RejectionReason, "detail", v.RejectionDetail)
			if m.handlers.OnLogin != nil {
				m.handlers.OnLogin(v)
			}
			return formatLoginRejectError(v), false
		}
		m.log.Info("slsk: logged in", "ip", v.IPAddress, "supporter", v.IsSupporter)
		m.setState(StateOnline, nil)
		if v.IPAddress.IsValid() {
			m.addrMu.Lock()
			m.userAddrs[m.cfg.Username] = cachedAddr{
				addr:      netip.AddrPortFrom(v.IPAddress, listenPort),
				updatedAt: time.Now(),
			}
			m.addrMu.Unlock()
		}
		_ = m.sendServerRaw(&SetWaitPort{Port: uint32(listenPort)})
		m.sendHaveNoParent()
		if m.handlers.OnLogin != nil {
			m.handlers.OnLogin(v)
		}

	case *Relogged:
		m.log.Warn("slsk: relogged elsewhere")
		if m.handlers.OnRelogged != nil {
			m.handlers.OnRelogged()
		}
		return nil, true

	case *GetPeerAddress:
		m.handleGetPeerAddress(v)

	case *ConnectToPeer:
		m.handleConnectToPeer(ctx, v)

	case *CantConnectToPeer:
		m.handleCantConnectToPeer(v.Token)

	case *GetUserStatus:
		if v.Status == StatusOffline {
			m.addrMu.Lock()
			if _, ok := m.userAddrs[v.Username]; ok {
				m.userAddrs[v.Username] = cachedAddr{offline: true, updatedAt: time.Now()}
			}
			m.addrMu.Unlock()
		}
		if m.handlers.OnUserStatus != nil {
			m.handlers.OnUserStatus(v)
		}

	case *WatchUser:
		if v.Username == m.cfg.Username && v.Exists && v.Stats != nil {
			m.updateUploadSpeed(v.Stats.UploadSpeed)
		} else if !v.Exists {
			m.addrMu.Lock()
			delete(m.userAddrs, v.Username)
			m.addrMu.Unlock()
		}
		if m.handlers.OnWatchUser != nil {
			m.handlers.OnWatchUser(v)
		}

	case *GetUserStats:
		if v.Username == m.cfg.Username {
			m.updateUploadSpeed(v.Stats.UploadSpeed)
		}
		if m.handlers.OnUserStats != nil {
			m.handlers.OnUserStats(v)
		}

	case *FileSearch:
		if m.handlers.OnFileSearchRequest != nil {
			m.handlers.OnFileSearchRequest(ctx, MsgTypeServer, v.SearchUsername, v.Token, v.SearchTerm)
		}

	case *EmbeddedMessage:
		m.handleServerEmbeddedMessage(ctx, v)

	case *PossibleParents:
		m.log.Debug("slsk: received PossibleParents", "count", len(v.Candidates))
		m.handlePossibleParents(ctx, v.Candidates)

	case *ParentMinSpeed:
		m.log.Debug("slsk: received ParentMinSpeed", "speed", v.Speed)
		m.updateDistribMinSpeed(v.Speed)

	case *ParentSpeedRatio:
		m.log.Debug("slsk: received ParentSpeedRatio", "ratio", v.Ratio)
		m.updateDistribSpeedRatio(v.Ratio)

	case *ResetDistributed:
		m.log.Debug("slsk: received ResetDistributed")
		m.resetDistributed()

	case *SayChatroom:
		if m.handlers.OnSayChatroom != nil {
			m.handlers.OnSayChatroom(v)
		}
	case *GlobalRoomMessage:
		if m.handlers.OnGlobalRoomMessage != nil {
			m.handlers.OnGlobalRoomMessage(v)
		}
	case *JoinRoom:
		if m.handlers.OnJoinRoom != nil {
			m.handlers.OnJoinRoom(v)
		}
	case *LeaveRoom:
		if m.handlers.OnLeaveRoom != nil {
			m.handlers.OnLeaveRoom(v.RoomName)
		}
	case *UserJoinedRoom:
		if m.handlers.OnUserJoinedRoom != nil {
			m.handlers.OnUserJoinedRoom(v)
		}
	case *UserLeftRoom:
		if m.handlers.OnUserLeftRoom != nil {
			m.handlers.OnUserLeftRoom(v)
		}
	case *RoomList:
		if m.handlers.OnRoomList != nil {
			m.handlers.OnRoomList(v)
		}
	case *RoomTickers:
		if m.handlers.OnRoomTickers != nil {
			m.handlers.OnRoomTickers(v)
		}
	case *RoomTickerAdded:
		if m.handlers.OnRoomTickerAdded != nil {
			m.handlers.OnRoomTickerAdded(v)
		}
	case *RoomTickerRemoved:
		if m.handlers.OnRoomTickerRemoved != nil {
			m.handlers.OnRoomTickerRemoved(v)
		}
	case *CantCreateRoom:
		if m.handlers.OnCantCreateRoom != nil {
			m.handlers.OnCantCreateRoom(v.RoomName)
		}
	case *RoomMembers:
		if m.handlers.OnRoomMembers != nil {
			m.handlers.OnRoomMembers(v)
		}
	case *RoomOperators:
		if m.handlers.OnRoomOperators != nil {
			m.handlers.OnRoomOperators(v)
		}
	case *MessageUser:
		if m.handlers.OnPrivateMessage != nil {
			m.handlers.OnPrivateMessage(v)
		}
	case *PrivilegedUsers:
		if m.handlers.OnPrivilegedUsers != nil {
			m.handlers.OnPrivilegedUsers(v.Usernames)
		}
	case *ExcludedSearchPhrases:
		if m.handlers.OnExcludedSearchPhrases != nil {
			m.handlers.OnExcludedSearchPhrases(v.Phrases)
		}
	case *WishlistInterval:
		if m.handlers.OnWishlistInterval != nil {
			m.handlers.OnWishlistInterval(v.Seconds)
		}
	case *AdminMessage:
		if m.handlers.OnAdminMessage != nil {
			m.handlers.OnAdminMessage(v.Message)
		}
	}

	if m.handlers.OnServerMessage != nil {
		m.handlers.OnServerMessage(msg)
	}
	return nil, false
}

func formatLoginRejectError(msg *Login) error {
	reason := strings.TrimSpace(msg.RejectionReason)
	detail := strings.TrimSpace(msg.RejectionDetail)
	switch {
	case reason != "" && detail != "":
		return fmt.Errorf("slsk: login rejected (%s): %s", reason, detail)
	case reason != "":
		return fmt.Errorf("slsk: login rejected: %s", reason)
	case detail != "":
		return fmt.Errorf("slsk: login rejected: %s", detail)
	default:
		return errors.New("slsk: login rejected")
	}
}

func (m *NetManager) handleGetPeerAddress(msg *GetPeerAddress) {
	ip := msg.Addr.Addr()
	offline := !ip.IsValid() || ip == netip.IPv4Unspecified()
	res := addrResult{
		addr:    msg.Addr,
		offline: offline,
	}

	m.addrMu.Lock()
	if _, tracked := m.userAddrs[msg.Username]; tracked && msg.Username != m.cfg.Username {
		if offline || msg.Addr.Port() == 0 {
			delete(m.userAddrs, msg.Username)
		} else {
			m.userAddrs[msg.Username] = cachedAddr{
				addr:      msg.Addr,
				updatedAt: time.Now(),
			}
		}
	}
	waiters := m.pendingAddr[msg.Username]
	delete(m.pendingAddr, msg.Username)
	m.addrMu.Unlock()

	for _, ch := range waiters {
		ch <- res
	}
}

func (m *NetManager) lookupUserAddr(ctx context.Context, username string) (netip.AddrPort, error) {
	now := time.Now()

	m.addrMu.Lock()
	if cached, ok := m.userAddrs[username]; ok && !cached.offline && cached.addr.Port() != 0 {
		if username == m.cfg.Username || now.Sub(cached.updatedAt) <= m.cfg.UserAddrTTL {
			m.addrMu.Unlock()
			return cached.addr, nil
		}
	}

	ch := make(chan addrResult, 1)
	alreadyPending := len(m.pendingAddr[username]) > 0
	m.pendingAddr[username] = append(m.pendingAddr[username], ch)
	m.addrMu.Unlock()

	if !alreadyPending {
		if err := m.sendServerRaw(&GetPeerAddress{Username: username}); err != nil {
			m.addrMu.Lock()
			waiters := m.pendingAddr[username]
			delete(m.pendingAddr, username)
			m.addrMu.Unlock()
			for _, w := range waiters {
				w <- addrResult{err: err}
			}
		}
	}

	select {
	case <-ctx.Done():
		return netip.AddrPort{}, ctx.Err()
	case res := <-ch:
		if res.err != nil {
			return netip.AddrPort{}, res.err
		}
		if res.offline {
			return netip.AddrPort{}, ErrUserOffline
		}
		return res.addr, nil
	}
}

func (m *NetManager) cleanupAfterServerDisconnect() {
	m.stateMu.Lock()
	sc := m.serverConn
	m.serverConn = nil
	m.stateMu.Unlock()
	if sc != nil {
		sc.close()
	}

	m.addrMu.Lock()
	for u, waiters := range m.pendingAddr {
		for _, ch := range waiters {
			ch <- addrResult{err: ErrNotConnected}
		}
		delete(m.pendingAddr, u)
	}
	clear(m.userAddrs)
	m.addrMu.Unlock()

	m.closeAllPeerAndDistrib()
}

func (m *NetManager) closeAllConnections() {
	m.stateMu.Lock()
	sc := m.serverConn
	m.serverConn = nil
	m.stateMu.Unlock()
	if sc != nil {
		sc.close()
	}
	m.closeAllPeerAndDistrib()
}
