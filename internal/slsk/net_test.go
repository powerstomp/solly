package slsk

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockServer struct {
	ln       net.Listener
	mu       sync.Mutex
	conns    []net.Conn
	onClient func(c net.Conn, code uint32, payload []byte)
}

func startMockServer(t *testing.T, onClient func(c net.Conn, code uint32, payload []byte)) *mockServer {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ms := &mockServer{ln: ln, onClient: onClient}
	go ms.serve()
	t.Cleanup(func() { ms.close() })
	return ms
}

func (ms *mockServer) addr() string {
	return ms.ln.Addr().String()
}

func (ms *mockServer) serve() {
	for {
		c, err := ms.ln.Accept()
		if err != nil {
			return
		}
		ms.mu.Lock()
		ms.conns = append(ms.conns, c)
		ms.mu.Unlock()
		go ms.handleConn(c)
	}
}

func (ms *mockServer) handleConn(c net.Conn) {
	defer func() { _ = c.Close() }()
	for {
		code, payload, err := ReadUint32Frame(c, MaxMsgSize16M)
		if err != nil {
			return
		}
		if ms.onClient != nil {
			ms.onClient(c, code, payload)
		}
	}
}

func (ms *mockServer) closeConns() {
	ms.mu.Lock()
	conns := ms.conns
	ms.conns = nil
	ms.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (ms *mockServer) close() {
	_ = ms.ln.Close()
	ms.closeConns()
}

func sendServerFrame(c net.Conn, code uint32, payload []byte) {
	_ = WriteUint32Frame(c, code, payload)
}

func packLoginSuccess(motd string, ip netip.Addr) []byte {
	w := NewWriter(64)
	w.WriteBool(true)
	w.WriteString(motd)
	_ = w.WriteIP(ip)
	w.WriteString("checksum")
	w.WriteBool(false)
	return w.Bytes()
}

func packLoginFailure(reason string) []byte {
	w := NewWriter(32)
	w.WriteBool(false)
	w.WriteString(reason)
	return w.Bytes()
}

func packGetPeerAddressResp(user string, ap netip.AddrPort) []byte {
	w := NewWriter(32)
	w.WriteString(user)
	_ = w.WriteIP(ap.Addr())
	w.WriteUint32(uint32(ap.Port()))
	w.WriteUint32(0)
	w.WriteUint16(0)
	return w.Bytes()
}

func packConnectToPeerEvent(user string, ct ConnType, ap netip.AddrPort, token uint32) []byte {
	w := NewWriter(48)
	w.WriteString(user)
	w.WriteString(string(ct))
	_ = w.WriteIP(ap.Addr())
	w.WriteUint32(uint32(ap.Port()))
	w.WriteUint32(token)
	w.WriteBool(false)
	w.WriteUint32(0)
	w.WriteUint32(0)
	return w.Bytes()
}

func TestNetManagerServerLoginAndReconnect(t *testing.T) {
	var logins atomic.Int32
	waitPortCh := make(chan uint32, 4)

	ms := startMockServer(t, func(c net.Conn, code uint32, payload []byte) {
		switch code {
		case CodeLogin:
			logins.Add(1)
			sendServerFrame(c, CodeLogin, packLoginSuccess("hello", netip.MustParseAddr("127.0.0.1")))
		case CodeSetWaitPort:
			port, _ := NewReader(payload).ReadUint32()
			waitPortCh <- port
			if logins.Load() == 1 {
				// Force disconnect deterministically after initial SetWaitPort to trigger reconnect.
				_ = c.Close()
			}
		}
	})

	onlineCh := make(chan struct{}, 4)
	reconnCh := make(chan struct{}, 4)

	nm := NewNetManager(Config{
		ServerAddr:          ms.addr(),
		Username:            "alice",
		Password:            "pw",
		ListenAddr:          "127.0.0.1:0",
		DialTimeout:         time.Second,
		ReconnectMinBackoff: 20 * time.Millisecond,
		ReconnectJitter:     10 * time.Millisecond,
		ReconnectMaxBackoff: 80 * time.Millisecond,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			switch state {
			case StateOnline:
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			case StateReconnecting:
				select {
				case reconnCh <- struct{}{}:
				default:
				}
			case StateDisconnected, StateConnecting, StateHandshaking, StateAuthFailed, StateShuttingDown:
			}
		},
	})

	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()

	// First login + SetWaitPort.
	select {
	case <-onlineCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for initial online")
	}
	select {
	case p := <-waitPortCh:
		if p != uint32(nm.ListenPort()) || p == 0 {
			t.Fatalf("unexpected SetWaitPort: %d vs %d", p, nm.ListenPort())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for SetWaitPort")
	}

	// Reconnect after forced drop.
	select {
	case <-reconnCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for StateReconnecting")
	}
	select {
	case <-onlineCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for second StateOnline")
	}
}

func TestNetManagerAuthFailedStopsReconnect(t *testing.T) {
	var attempts atomic.Int32
	ms := startMockServer(t, func(c net.Conn, code uint32, _ []byte) {
		if code == CodeLogin {
			attempts.Add(1)
			sendServerFrame(c, CodeLogin, packLoginFailure(RejectInvalidPassword))
		}
	})

	authFailedCh := make(chan struct{}, 1)
	nm := NewNetManager(Config{
		ServerAddr:          ms.addr(),
		Username:            "alice",
		Password:            "bad",
		ListenAddr:          "127.0.0.1:0",
		ReconnectMinBackoff: 10 * time.Millisecond,
		ReconnectJitter:     5 * time.Millisecond,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateAuthFailed {
				select {
				case authFailedCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()

	select {
	case <-authFailedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for StateAuthFailed")
	}
	time.Sleep(50 * time.Millisecond)
	if got := attempts.Load(); got != 1 {
		t.Fatalf("expected 1 login attempt after auth failure, got %d", got)
	}
}

func TestNetManagerDirectAndIndirectPeerAndFileHandshake(t *testing.T) {
	var mu sync.Mutex
	serverConns := make(map[string]net.Conn)
	peerAddrs := make(map[string]netip.AddrPort)
	waitPortDone := make(chan string, 8)

	ms := startMockServer(t, func(c net.Conn, code uint32, payload []byte) {
		r := NewReader(payload)
		switch code {
		case CodeLogin:
			user, _ := r.ReadString()
			mu.Lock()
			serverConns[user] = c
			mu.Unlock()
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))

		case CodeSetWaitPort:
			port, _ := r.ReadUint32()
			var owner string
			mu.Lock()
			for u, sc := range serverConns {
				if sc == c {
					peerAddrs[u] = netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port))
					owner = u
				}
			}
			mu.Unlock()
			if owner != "" {
				waitPortDone <- owner
			}

		case CodeGetPeerAddress:
			target, _ := r.ReadString()
			mu.Lock()
			ap := peerAddrs[target]
			mu.Unlock()
			if !ap.IsValid() {
				ap = netip.AddrPortFrom(netip.IPv4Unspecified(), 0)
			}
			sendServerFrame(c, CodeGetPeerAddress, packGetPeerAddressResp(target, ap))

		case CodeConnectToPeer:
			tok, _ := r.ReadUint32()
			target, _ := r.ReadString()
			ct, _ := r.ReadString()
			mu.Lock()
			var caller string
			for u, sc := range serverConns {
				if sc == c {
					caller = u
				}
			}
			callerAP := peerAddrs[caller]
			targetConn := serverConns[target]
			mu.Unlock()
			if targetConn != nil && callerAP.IsValid() {
				sendServerFrame(targetConn, CodeConnectToPeer, packConnectToPeerEvent(caller, ConnType(ct), callerAP, tok))
			}
		}
	})

	// Alice and Bob both connect to the mock server.
	aliceOnline := make(chan struct{}, 1)
	bobOnline := make(chan struct{}, 1)
	bobGotQueue := make(chan string, 2)
	bobFileDone := make(chan []byte, 1)

	var bob *NetManager
	bob = NewNetManager(Config{
		ServerAddr:  ms.addr(),
		Username:    "bob",
		Password:    "pw",
		ListenAddr:  "127.0.0.1:0",
		DialTimeout: time.Second,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case bobOnline <- struct{}{}:
				default:
				}
			}
		},
		OnQueueUpload: func(username string, _ netip.AddrPort, msg *QueueUpload) {
			bobGotQueue <- username + ":" + msg.FilePath
			// Reply via PeerPool.
			_ = bob.SendPeer(context.Background(), username, &PlaceInQueueResponse{
				FilePath: msg.FilePath,
				Place:    2,
			})
		},
		OnIncomingFileConn: func(_ string, token uint32, conn net.Conn) {
			defer func() { _ = conn.Close() }()
			if token != 777 {
				return
			}
			// Downloader sends FileOffset(4), then reads remaining bytes.
			_, _ = conn.Write(FileOffset{Offset: 4}.Pack())
			data, _ := io.ReadAll(conn)
			bobFileDone <- data
		},
	})

	alicePlaceCh := make(chan uint32, 1)
	alice := NewNetManager(Config{
		ServerAddr:  ms.addr(),
		Username:    "alice",
		Password:    "pw",
		ListenAddr:  "127.0.0.1:0",
		DialTimeout: time.Second,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case aliceOnline <- struct{}{}:
				default:
				}
			}
		},
		OnPlaceInQueueResponse: func(_ string, msg *PlaceInQueueResponse) {
			alicePlaceCh <- msg.Place
		},
	})

	if err := alice.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = alice.Close() }()
	if err := bob.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bob.Close() }()

	<-aliceOnline
	<-bobOnline
	for range 2 {
		select {
		case <-waitPortDone:
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for SetWaitPort")
		}
	}

	// 1. Direct "P" peer message + pool reuse.
	if err := alice.SendPeer(t.Context(), "bob", &QueueUpload{FilePath: `music\one.flac`}); err != nil {
		t.Fatal(err)
	}
	if err := alice.SendPeer(t.Context(), "bob", &QueueUpload{FilePath: `music\two.flac`}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`alice:music\one.flac`, `alice:music\two.flac`} {
		select {
		case got := <-bobGotQueue:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timeout waiting for bobGotQueue %q", want)
		}
	}
	select {
	case place := <-alicePlaceCh:
		if place != 2 {
			t.Fatalf("got place %d, want 2", place)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for alice PlaceInQueueResponse")
	}

	// 2. Indirect "P" fallback when Bob's advertised address is unreachable (port 1).
	// Force Alice to re-lookup Bob at an unreachable port, so ConnectToPeer/PierceFireWall must succeed.
	mu.Lock()
	peerAddrs["bob"] = netip.MustParseAddrPort("127.0.0.1:1")
	mu.Unlock()

	carolOnline := make(chan struct{}, 1)
	carol := NewNetManager(Config{
		ServerAddr:      ms.addr(),
		Username:        "carol",
		Password:        "pw",
		ListenAddr:      "127.0.0.1:0",
		DialTimeout:     250 * time.Millisecond,
		IndirectTimeout: 3 * time.Second,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case carolOnline <- struct{}{}:
				default:
				}
			}
		},
	})
	if err := carol.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = carol.Close() }()
	<-carolOnline
	select {
	case <-waitPortDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for carol SetWaitPort")
	}

	if err := carol.SendPeer(t.Context(), "bob", &QueueUpload{FilePath: `music\indirect.flac`}); err != nil {
		t.Fatalf("indirect SendPeer failed: %v", err)
	}
	select {
	case got := <-bobGotQueue:
		if got != `carol:music\indirect.flac` {
			t.Fatalf("got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for indirect QueueUpload")
	}

	// 3. File ("F") handshake (indirect via Carol -> Bob using PierceFireWall + FileTransferInit + FileOffset).
	fconn, err := carol.DialFile(t.Context(), "bob", 777)
	if err != nil {
		t.Fatalf("DialFile failed: %v", err)
	}
	fo, err := ReadFileOffset(fconn)
	if err != nil || fo.Offset != 4 {
		t.Fatalf("ReadFileOffset got %+v %v", fo, err)
	}
	payload := []byte("0123hello world")
	if _, err := fconn.Write(payload[fo.Offset:]); err != nil {
		t.Fatal(err)
	}
	_ = fconn.Close()

	select {
	case got := <-bobFileDone:
		if !bytes.Equal(got, []byte("hello world")) {
			t.Fatalf("file stream got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for file stream")
	}
}

func TestNetManagerDistribTreeAdoptionAndForwarding(t *testing.T) {
	var mu sync.Mutex
	serverConns := make(map[string]net.Conn)
	branchRootUpdated := make(chan string, 4)

	ms := startMockServer(t, func(c net.Conn, code uint32, payload []byte) {
		r := NewReader(payload)
		switch code {
		case CodeLogin:
			user, _ := r.ReadString()
			mu.Lock()
			serverConns[user] = c
			mu.Unlock()
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
		case CodeBranchRoot:
			root, _ := r.ReadString()
			branchRootUpdated <- root
		}
	})

	// Spin up a fake parent listening for "D" PeerInit.
	var lc net.ListenConfig
	parentLn, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = parentLn.Close() }()
	parentAP := netip.MustParseAddrPort(parentLn.Addr().String())

	parentDone := make(chan struct{})
	parentStop := make(chan struct{})
	go func() {
		defer close(parentDone)
		c, err := parentLn.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		code, payload, err := ReadUint8Frame(c, MaxMsgSize16K)
		if err != nil || code != CodePeerInit {
			return
		}
		_, _ = UnpackPeerInitMessage(code, payload)

		// Send branch level 1, branch root "rootnode", and a DistribSearch.
		bLvl, _ := (&DistribBranchLevel{Level: 1}).Pack()
		_ = WriteUint8Frame(c, CodeDistribBranchLevel, bLvl)
		bRoot, _ := (&DistribBranchRoot{RootUsername: "rootnode"}).Pack()
		_ = WriteUint8Frame(c, CodeDistribBranchRoot, bRoot)
		bSearch, _ := (&DistribSearch{
			Identifier:     DistribSearchIdentifier,
			SearchUsername: "seeker",
			Token:          555,
			SearchTerm:     "boards of canada",
		}).Pack()
		_ = WriteUint8Frame(c, CodeDistribSearch, bSearch)
		<-parentStop
	}()

	onlineCh := make(chan struct{}, 1)
	searchCh := make(chan string, 1)

	nm := NewNetManager(Config{
		ServerAddr:  ms.addr(),
		Username:    "leaf",
		Password:    "pw",
		ListenAddr:  "127.0.0.1:0",
		DialTimeout: time.Second,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			}
		},
		OnFileSearchRequest: func(_ context.Context, source MessageType, username string, token uint32, query string) {
			if source == MsgTypeDistributed && token == 555 {
				searchCh <- username + ":" + query
			}
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()

	<-onlineCh

	// Send PossibleParents to "leaf".
	mu.Lock()
	leafConn := serverConns["leaf"]
	mu.Unlock()
	w := NewWriter(32)
	w.WriteUint32(1)
	w.WriteString("parent1")
	_ = w.WriteIP(parentAP.Addr())
	w.WriteUint32(uint32(parentAP.Port()))
	sendServerFrame(leafConn, CodePossibleParents, w.Bytes())

	select {
	case got := <-searchCh:
		if got != "seeker:boards of canada" {
			t.Fatalf("got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for DistribSearch")
	}

	// Verify branch root updated to "rootnode" and branch level == 2.
	foundRoot := false
	timeout := time.After(2 * time.Second)
	for !foundRoot {
		select {
		case r := <-branchRootUpdated:
			if r == "rootnode" {
				foundRoot = true
			}
		case <-timeout:
			t.Fatal("timeout waiting for BranchRoot update to rootnode")
		}
	}
	stats := nm.Stats()
	if !stats.HasDistribParent || stats.DistribBranchLevel != 2 || stats.DistribBranchRoot != "rootnode" {
		t.Fatalf("unexpected distrib stats: %+v", stats)
	}
	close(parentStop)
	<-parentDone
}

func TestNetManagerCantConnectToPeerFastFail(t *testing.T) {
	ms := startMockServer(t, func(c net.Conn, code uint32, payload []byte) {
		r := NewReader(payload)
		switch code {
		case CodeLogin:
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
		case CodeGetPeerAddress:
			target, _ := r.ReadString()
			// Unreachable port so direct dial fails quickly.
			sendServerFrame(c, CodeGetPeerAddress, packGetPeerAddressResp(target, netip.MustParseAddrPort("127.0.0.1:1")))
		case CodeConnectToPeer:
			tok, _ := r.ReadUint32()
			w := NewWriter(4)
			w.WriteUint32(tok)
			sendServerFrame(c, CodeCantConnectToPeer, w.Bytes())
		}
	})

	onlineCh := make(chan struct{}, 1)
	nm := NewNetManager(Config{
		ServerAddr:      ms.addr(),
		Username:        "alice",
		Password:        "pw",
		ListenAddr:      "127.0.0.1:0",
		DialTimeout:     250 * time.Millisecond,
		IndirectTimeout: 10 * time.Second, // long timeout; CantConnectToPeer must fast-fail
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			}
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()
	<-onlineCh

	start := time.Now()
	err := nm.SendPeer(t.Context(), "unreachable", &QueueUpload{FilePath: "a.mp3"})
	if !errors.Is(err, ErrPeerConnectFailed) {
		t.Fatalf("got %v, want ErrPeerConnectFailed", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("CantConnectToPeer took %v, expected fast fail", elapsed)
	}
}

func TestNetManagerStrictResponseFilter(t *testing.T) {
	ms := startMockServer(t, func(c net.Conn, code uint32, _ []byte) {
		if code == CodeLogin {
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
		}
	})

	onlineCh := make(chan struct{}, 1)
	gotSearch := make(chan uint32, 2)
	gotBrowse := make(chan string, 2)

	nm := NewNetManager(Config{
		ServerAddr:           ms.addr(),
		Username:             "alice",
		Password:             "pw",
		ListenAddr:           "127.0.0.1:0",
		DialTimeout:          time.Second,
		StrictResponseFilter: true,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			}
		},
		OnFileSearchResponse: func(_ string, msg *FileSearchResponse) {
			gotSearch <- msg.Token
		},
		OnSharedFileListResponse: func(username string, _ *SharedFileListResponse) {
			gotBrowse <- username
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()
	<-onlineCh

	// Register search token 100 and expect browse from "friend".
	nm.RegisterSearchToken(100)
	nm.ExpectBrowse("friend")

	// Simulate peer "stranger" connecting and sending unsolicited search token 999 and expected token 100.
	var d net.Dialer
	c1, err := d.DialContext(t.Context(), "tcp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), nm.ListenPort()).String())
	if err != nil {
		t.Fatal(err)
	}
	piPayload, _ := (&PeerInit{InitUsername: "stranger", ConnType: ConnPeer}).Pack()
	_ = WriteUint8Frame(c1, CodePeerInit, piPayload)

	badFSR, _ := (&FileSearchResponse{SearchUsername: "stranger", Token: 999}).Pack()
	_ = WriteUint32Frame(c1, CodeFileSearchResponse, badFSR)
	goodFSR, _ := (&FileSearchResponse{SearchUsername: "stranger", Token: 100}).Pack()
	_ = WriteUint32Frame(c1, CodeFileSearchResponse, goodFSR)
	_ = c1.Close()

	select {
	case tok := <-gotSearch:
		if tok != 100 {
			t.Fatalf("got unexpected search token %d", tok)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for allowed FileSearchResponse")
	}

	// Unsolicited SharedFileListResponse from "stranger" is dropped; from "friend" is delivered.
	c2, err := d.DialContext(t.Context(), "tcp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), nm.ListenPort()).String())
	if err != nil {
		t.Fatal(err)
	}
	piBad, _ := (&PeerInit{InitUsername: "stranger", ConnType: ConnPeer}).Pack()
	_ = WriteUint8Frame(c2, CodePeerInit, piBad)
	sflBody, _ := (&SharedFileListResponse{}).Pack()
	_ = WriteUint32Frame(c2, CodeSharedFileListResponse, sflBody)
	_ = c2.Close()

	c3, err := d.DialContext(t.Context(), "tcp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), nm.ListenPort()).String())
	if err != nil {
		t.Fatal(err)
	}
	piGood, _ := (&PeerInit{InitUsername: "friend", ConnType: ConnPeer}).Pack()
	_ = WriteUint8Frame(c3, CodePeerInit, piGood)
	_ = WriteUint32Frame(c3, CodeSharedFileListResponse, sflBody)
	_ = c3.Close()

	select {
	case u := <-gotBrowse:
		if u != "friend" {
			t.Fatalf("got browse from %q, want friend", u)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for allowed SharedFileListResponse")
	}
}

func TestNetManagerBrowseFrameLimitAndStreaming(t *testing.T) {
	ms := startMockServer(t, func(c net.Conn, code uint32, _ []byte) {
		if code == CodeLogin {
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
		}
	})

	onlineCh := make(chan struct{}, 1)
	gotBrowse := make(chan *SharedFileListResponse, 2)

	nm := NewNetManager(Config{
		ServerAddr:           ms.addr(),
		Username:             "alice",
		Password:             "pw",
		ListenAddr:           "127.0.0.1:0",
		DialTimeout:          time.Second,
		MaxBrowseFrameBytes:  256,
		MaxDecompressedBytes: 4096,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			}
		},
		OnSharedFileListResponse: func(_ string, msg *SharedFileListResponse) {
			gotBrowse <- msg
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()
	<-onlineCh

	var d net.Dialer
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), nm.ListenPort()).String()

	// Oversized browse frame (> MaxBrowseFrameBytes) should be rejected cleanly without panicking.
	bigFiles := make([]SharedFile, 64)
	for i := range bigFiles {
		bigFiles[i] = SharedFile{Code: 1, Path: fmt.Sprintf("track_%04x_%08x.flac", i, uint32(i)*2654435761), Size: uint64(i + 1)}
	}
	bigMsg := &SharedFileListResponse{
		PublicFolders: []ShareFolder{{
			Path:  strings.Repeat("a", 500),
			Files: bigFiles,
		}},
	}
	bigPayload, err := bigMsg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if len(bigPayload) <= 256 {
		t.Fatalf("expected compressed bigPayload > 256 bytes, got %d", len(bigPayload))
	}
	c1, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	pi, _ := (&PeerInit{InitUsername: "bob", ConnType: ConnPeer}).Pack()
	_ = WriteUint8Frame(c1, CodePeerInit, pi)
	_ = WriteUint32Frame(c1, CodeSharedFileListResponse, bigPayload)
	_ = c1.Close()

	// Valid small browse within MaxBrowseFrameBytes should stream through.
	smallMsg := &SharedFileListResponse{
		PublicFolders: []ShareFolder{{
			Path:  `@@music\ok`,
			Files: []SharedFile{{Code: 1, Path: "ok.flac", Size: 1234}},
		}},
	}
	smallPayload, err := smallMsg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	c2, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = WriteUint8Frame(c2, CodePeerInit, pi)
	_ = WriteUint32Frame(c2, CodeSharedFileListResponse, smallPayload)
	_ = c2.Close()

	select {
	case msg := <-gotBrowse:
		if len(msg.PublicFolders) != 1 || msg.PublicFolders[0].Path != `@@music\ok` {
			t.Fatalf("unexpected browse response: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for small streamed SharedFileListResponse")
	}
}

func TestNetManagerSlowTricklingBrowseRefreshesDeadline(t *testing.T) {
	ms := startMockServer(t, func(c net.Conn, code uint32, _ []byte) {
		if code == CodeLogin {
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
		}
	})

	onlineCh := make(chan struct{}, 1)
	gotBrowse := make(chan *SharedFileListResponse, 1)
	nm := NewNetManager(Config{
		ServerAddr:          ms.addr(),
		Username:            "alice",
		Password:            "pw",
		ListenAddr:          "127.0.0.1:0",
		DialTimeout:         time.Second,
		LargeMsgReadTimeout: 80 * time.Millisecond,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			}
		},
		OnSharedFileListResponse: func(_ string, msg *SharedFileListResponse) {
			gotBrowse <- msg
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()
	<-onlineCh

	var d net.Dialer
	addr := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), nm.ListenPort()).String()
	c, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	pi, _ := (&PeerInit{InitUsername: "bob", ConnType: ConnPeer}).Pack()
	_ = WriteUint8Frame(c, CodePeerInit, pi)

	browsePayload, err := (&SharedFileListResponse{
		PublicFolders: []ShareFolder{{
			Path:  `@@music\Trickle`,
			Files: []SharedFile{{Code: 1, Path: "track.flac", Size: 42}},
		}},
	}).Pack()
	if err != nil {
		t.Fatal(err)
	}
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[0:4], uint32(4+len(browsePayload)))
	binary.LittleEndian.PutUint32(hdr[4:8], CodeSharedFileListResponse)
	_, _ = c.Write(hdr[:])

	// Trickle chunks every 40ms across ~160ms (> 80ms LargeMsgReadTimeout).
	chunks := 4
	step := max(len(browsePayload)/chunks, 1)
	for off := 0; off < len(browsePayload); off += step {
		time.Sleep(40 * time.Millisecond)
		end := min(off+step, len(browsePayload))
		_, _ = c.Write(browsePayload[off:end])
	}
	_ = c.Close()

	select {
	case msg := <-gotBrowse:
		if len(msg.PublicFolders) != 1 || msg.PublicFolders[0].Path != `@@music\Trickle` {
			t.Fatalf("unexpected streamed trickle browse: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for trickled browse response")
	}
}

func TestNetManagerServerRejectsOversizedFrame(t *testing.T) {
	triggerOversized := make(chan net.Conn, 1)
	ms := startMockServer(t, func(c net.Conn, code uint32, _ []byte) {
		if code == CodeLogin {
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
			select {
			case triggerOversized <- c:
			default:
			}
		}
	})

	onlineCh := make(chan struct{}, 2)
	reconnCh := make(chan error, 4)
	nm := NewNetManager(Config{
		ServerAddr:  ms.addr(),
		Username:    "alice",
		Password:    "pw",
		ListenAddr:  "127.0.0.1:0",
		DialTimeout: time.Second,
	}, Handlers{
		OnStateChange: func(state ConnState, err error) {
			if state == StateOnline {
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			}
			if state == StateReconnecting && err != nil {
				select {
				case reconnCh <- err:
				default:
				}
			}
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()
	<-onlineCh

	sc := <-triggerOversized
	// Send only the 8-byte frame header advertising > MaxMsgSize16M.
	var hdr [8]byte
	binary.LittleEndian.PutUint32(hdr[0:4], MaxMsgSize16M+5)
	binary.LittleEndian.PutUint32(hdr[4:8], CodeSayChatroom)
	_, _ = sc.Write(hdr[:])

	select {
	case err := <-reconnCh:
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge on oversized server frame, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for oversized server frame disconnect")
	}
}

func TestNetManagerConcurrentSendPeerDuringCloseRaceFree(t *testing.T) {
	var lc net.ListenConfig
	peerLn, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peerLn.Close() }()
	peerAP := netip.MustParseAddrPort(peerLn.Addr().String())

	go func() {
		for {
			c, err := peerLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()

	ms := startMockServer(t, func(c net.Conn, code uint32, payload []byte) {
		r := NewReader(payload)
		switch code {
		case CodeLogin:
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
		case CodeGetPeerAddress:
			target, _ := r.ReadString()
			sendServerFrame(c, CodeGetPeerAddress, packGetPeerAddressResp(target, peerAP))
		}
	})

	for range 10 {
		onlineCh := make(chan struct{}, 1)
		nm := NewNetManager(Config{
			ServerAddr:      ms.addr(),
			Username:        "alice",
			Password:        "pw",
			ListenAddr:      "127.0.0.1:0",
			DialTimeout:     250 * time.Millisecond,
			IndirectTimeout: 250 * time.Millisecond,
		}, Handlers{
			OnStateChange: func(state ConnState, _ error) {
				if state == StateOnline {
					select {
					case onlineCh <- struct{}{}:
					default:
					}
				}
			},
		})
		if err := nm.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		select {
		case <-onlineCh:
		case <-time.After(2 * time.Second):
			_ = nm.Close()
			t.Fatal("timed out waiting for online")
		}

		var wg sync.WaitGroup
		for i := range 6 {
			user := fmt.Sprintf("peer-%d", i)
			wg.Go(func() {
				_ = nm.SendPeer(t.Context(), user, &QueueUpload{FilePath: `music\a.flac`})
			})
		}
		wg.Go(func() {
			_ = nm.Close()
		})
		wg.Wait()
	}
}

type mockBrowseSink struct {
	folders int
	files   int
}

func (s *mockBrowseSink) BeginFolderBytes(_ []byte, _ bool, _ int) int {
	s.folders++
	return s.folders - 1
}

func (s *mockBrowseSink) AddFileBytes(_ int, _ []byte, _ uint64, _, _, _ uint32, _ uint8, _ bool) {
	s.files++
}

func TestNetManagerBrowseStreamErrorAndNormalizedFolder(t *testing.T) {
	ms := startMockServer(t, func(c net.Conn, code uint32, _ []byte) {
		if code == CodeLogin {
			sendServerFrame(c, CodeLogin, packLoginSuccess("ok", netip.MustParseAddr("127.0.0.1")))
		}
	})

	onlineCh := make(chan struct{}, 1)
	streamDone := make(chan error, 4)
	gotFolder := make(chan *FolderContentsResponse, 1)

	nm := NewNetManager(Config{
		ServerAddr:           ms.addr(),
		Username:             "alice",
		Password:             "pw",
		ListenAddr:           "127.0.0.1:0",
		DialTimeout:          time.Second,
		MaxBrowseFrameBytes:  64,
		MaxDecompressedBytes: 256,
		StrictResponseFilter: true,
	}, Handlers{
		OnStateChange: func(state ConnState, _ error) {
			if state == StateOnline {
				select {
				case onlineCh <- struct{}{}:
				default:
				}
			}
		},
		OnSharedFileListStream: func(_ string) (BrowseStreamSink, func(int64), func(error)) {
			sink := &mockBrowseSink{}
			return sink, nil, func(err error) {
				streamDone <- err
			}
		},
		OnSharedFileListError: func(_ string, err error) {
			streamDone <- err
		},
		OnFolderContentsResponse: func(_ string, msg *FolderContentsResponse) {
			gotFolder <- msg
		},
	})
	if err := nm.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = nm.Close() }()
	<-onlineCh

	// 1. Oversized frame immediately delivers ErrFrameTooLarge via OnSharedFileListError.
	nm.ExpectBrowse("bigpeer")
	bigSFL, _ := (&SharedFileListResponse{
		PublicFolders: []ShareFolder{{
			Path: `Music\Huge`,
			Files: []SharedFile{
				{Code: 1, Path: "01 - A Very Long Track Filename To Exceed Tiny Frame Cap.flac", Size: 1000},
				{Code: 1, Path: "02 - Another Long Track Filename To Exceed Tiny Frame Cap.flac", Size: 1000},
			},
		}},
	}).Pack()
	var d net.Dialer
	c1, err := d.DialContext(t.Context(), "tcp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), nm.ListenPort()).String())
	if err != nil {
		t.Fatal(err)
	}
	pi1, _ := (&PeerInit{InitUsername: "bigpeer", ConnType: ConnPeer}).Pack()
	_ = WriteUint8Frame(c1, CodePeerInit, pi1)
	_ = WriteUint32Frame(c1, CodeSharedFileListResponse, bigSFL)
	_ = c1.Close()

	select {
	case bErr := <-streamDone:
		if !errors.Is(bErr, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge, got %v", bErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for immediate ErrFrameTooLarge browse callback")
	}

	// 2. FolderContentsResponse with mixed slashes/trailing slash matches normalized expectation + token.
	nm.ExpectFolderContentsToken("folderpeer", 77, `Music\Sub\`)
	fcrBody, _ := (&FolderContentsResponse{
		Token:      77,
		FolderPath: `music/sub`,
		Folders: []ShareFolder{{
			Path:  `music/sub`,
			Files: []SharedFile{{Code: 1, Path: "01.flac", Size: 512}},
		}},
	}).Pack()
	c2, err := d.DialContext(t.Context(), "tcp", netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), nm.ListenPort()).String())
	if err != nil {
		t.Fatal(err)
	}
	pi2, _ := (&PeerInit{InitUsername: "folderpeer", ConnType: ConnPeer}).Pack()
	_ = WriteUint8Frame(c2, CodePeerInit, pi2)
	_ = WriteUint32Frame(c2, CodeFolderContentsResponse, fcrBody)
	_ = c2.Close()

	select {
	case resp := <-gotFolder:
		if resp.Token != 77 || len(resp.Folders) != 1 {
			t.Fatalf("unexpected folder response: %+v", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for normalized FolderContentsResponse")
	}
}

type packCountingMsg struct {
	PeerMessage
	packs *int
}

func (m *packCountingMsg) Code() uint32 { return CodeQueueUpload }
func (m *packCountingMsg) Pack() ([]byte, error) {
	*m.packs++
	return (&QueueUpload{FilePath: "a.mp3"}).Pack()
}

func TestSendPeerSkipsPackWhenDialFails(t *testing.T) {
	nm := NewNetManager(Config{}, Handlers{})
	packs := 0
	err := nm.SendPeer(t.Context(), "nobody", &packCountingMsg{packs: &packs})
	if !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("expected ErrShuttingDown, got %v", err)
	}
	if packs != 0 {
		t.Fatalf("expected Pack not called when dial fails, got %d", packs)
	}
}
