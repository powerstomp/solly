package slsk

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"net/netip"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestNicotineServerMessageVectors(t *testing.T) {
	tests := []struct {
		name string
		msg  ServerMessage
		want []byte
	}{
		{
			name: "Login",
			msg: &Login{
				Username:     "test",
				Password:     "s33cr3t",
				MajorVersion: 157,
				MinorVersion: 19,
			},
			want: []byte("\x04\x00\x00\x00test\x07\x00\x00\x00s33cr3t\x9d\x00\x00\x00 " +
				"\x00\x00\x00dbc93f24d8f3f109deed23c3e2f8b74c\x13\x00\x00\x00"),
		},
		{
			name: "ChangePassword",
			msg:  &ChangePassword{Password: "s33cr3t"},
			want: []byte("\x07\x00\x00\x00s33cr3t"),
		},
		{
			name: "SetWaitPort",
			msg:  &SetWaitPort{Port: 1337},
			want: []byte("9\x05\x00\x00"),
		},
		{
			name: "GetPeerAddress",
			msg:  &GetPeerAddress{Username: "user1"},
			want: []byte("\x05\x00\x00\x00user1"),
		},
		{
			name: "WatchUser",
			msg:  &WatchUser{Username: "user2"},
			want: []byte("\x05\x00\x00\x00user2"),
		},
		{
			name: "UnwatchUser",
			msg:  &UnwatchUser{Username: "user3"},
			want: []byte("\x05\x00\x00\x00user3"),
		},
		{
			name: "GetUserStatus",
			msg:  &GetUserStatus{Username: "user4"},
			want: []byte("\x05\x00\x00\x00user4"),
		},
		{
			name: "FileSearch",
			msg:  &FileSearch{Token: 524700074, SearchTerm: "70 gwen auto"},
			want: []byte("\xaaIF\x1f\x0c\x00\x00\x0070 gwen auto"),
		},
		{
			name: "SetStatus",
			msg:  &SetStatus{Status: StatusAway},
			want: []byte("\x01\x00\x00\x00"),
		},
		{
			name: "NotifyPrivileges",
			msg:  &NotifyPrivileges{Token: 123456, Username: "user5"},
			want: []byte("@\xe2\x01\x00\x05\x00\x00\x00user5"),
		},
		{
			name: "AckNotifyPrivileges",
			msg:  &AckNotifyPrivileges{Token: 123456},
			want: []byte("@\xe2\x01\x00"),
		},
		{
			name: "JoinGlobalRoom",
			msg:  &JoinGlobalRoom{},
			want: nil,
		},
		{
			name: "LeaveGlobalRoom",
			msg:  &LeaveGlobalRoom{},
			want: nil,
		},
		{
			name: "SayChatroom",
			msg:  &SayChatroom{RoomName: "room1", Message: "Wassup?"},
			want: []byte("\x05\x00\x00\x00room1\x07\x00\x00\x00Wassup?"),
		},
		{
			name: "JoinRoomPublic",
			msg:  &JoinRoom{RoomName: "room2", RoomType: RoomPublic},
			want: []byte("\x05\x00\x00\x00room2\x00\x00\x00\x00"),
		},
		{
			name: "JoinRoomPrivate",
			msg:  &JoinRoom{RoomName: "room2", RoomType: RoomPrivate},
			want: []byte("\x05\x00\x00\x00room2\x01\x00\x00\x00"),
		},
		{
			name: "AddRoomMember",
			msg:  &AddRoomMember{RoomName: "room3", Username: "admin"},
			want: []byte("\x05\x00\x00\x00room3\x05\x00\x00\x00admin"),
		},
		{
			name: "CancelRoomMembership",
			msg:  &CancelRoomMembership{RoomName: "room4"},
			want: []byte("\x05\x00\x00\x00room4"),
		},
		{
			name: "CancelRoomOwnership",
			msg:  &CancelRoomOwnership{RoomName: "room5"},
			want: []byte("\x05\x00\x00\x00room5"),
		},
		{
			name: "RoomSomething",
			msg:  &RoomSomething{RoomName: "room6"},
			want: []byte("\x05\x00\x00\x00room6"),
		},
		{
			name: "RemoveRoomMember",
			msg:  &RemoveRoomMember{RoomName: "room7", Username: "admin"},
			want: []byte("\x05\x00\x00\x00room7\x05\x00\x00\x00admin"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.msg.Pack()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("got %x, want %x", got, tc.want)
			}
		})
	}

	// RemoveRoomMember unpack vector from test_slskmessages.py.
	unpacked, err := UnpackServerMessage(CodeRemoveRoomMember, []byte("\x05\x00\x00\x00room7\x05\x00\x00\x00admin"))
	if err != nil {
		t.Fatal(err)
	}
	rm := unpacked.(*RemoveRoomMember)
	if rm.RoomName != "room7" || rm.Username != "admin" {
		t.Fatalf("got %+v", rm)
	}
}

func TestServerMessageUnpackRoundTrips(t *testing.T) {
	// Login success & failure.
	w := NewWriter(64)
	w.WriteBool(true)
	w.WriteString("Welcome!")
	_ = w.WriteIP(netip.MustParseAddr("198.51.100.2"))
	w.WriteString("deadbeef")
	w.WriteBool(true)
	m, err := UnpackServerMessage(CodeLogin, w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	login := m.(*Login)
	if !login.Success || login.MOTD != "Welcome!" || login.IPAddress != netip.MustParseAddr("198.51.100.2") || !login.IsSupporter {
		t.Fatalf("unexpected login: %+v", login)
	}

	w.Reset()
	w.WriteBool(false)
	w.WriteString(RejectInvalidPassword)
	w.WriteString("wrong pass")
	m, err = UnpackServerMessage(CodeLogin, w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if m.(*Login).Success || m.(*Login).RejectionReason != RejectInvalidPassword || m.(*Login).RejectionDetail != "wrong pass" {
		t.Fatalf("unexpected failed login: %+v", m)
	}

	// GetPeerAddress response.
	w.Reset()
	w.WriteString("alice")
	_ = w.WriteIP(netip.MustParseAddr("10.0.0.5"))
	w.WriteUint32(2234)
	w.WriteUint32(0)
	w.WriteUint16(0)
	m, err = UnpackServerMessage(CodeGetPeerAddress, w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	gpa := m.(*GetPeerAddress)
	if gpa.Username != "alice" || gpa.Addr != netip.MustParseAddrPort("10.0.0.5:2234") {
		t.Fatalf("unexpected GetPeerAddress: %+v", gpa)
	}

	// ConnectToPeer response.
	w.Reset()
	w.WriteString("bob")
	w.WriteString("P")
	_ = w.WriteIP(netip.MustParseAddr("192.0.2.10"))
	w.WriteUint32(4500)
	w.WriteUint32(999)
	w.WriteBool(true)
	w.WriteUint32(0)
	w.WriteUint32(0)
	m, err = UnpackServerMessage(CodeConnectToPeer, w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	ctp := m.(*ConnectToPeer)
	if ctp.Username != "bob" || ctp.ConnType != ConnPeer || ctp.Addr != netip.MustParseAddrPort("192.0.2.10:4500") || ctp.Token != 999 || !ctp.Privileged {
		t.Fatalf("unexpected ConnectToPeer: %+v", ctp)
	}

	// JoinRoom private response with UserStats.
	w.Reset()
	w.WriteString("jazz")
	w.WriteUint32(1) // 1 user
	w.WriteString("miles")
	w.WriteUint32(1) // 1 status
	w.WriteUint32(uint32(StatusOnline))
	w.WriteUint32(1) // 1 stats
	w.WriteUint32(100000)
	w.WriteUint32(5)
	w.WriteUint32(0)
	w.WriteUint32(42)
	w.WriteUint32(3)
	w.WriteUint32(1) // 1 slots_full
	w.WriteUint32(0)
	w.WriteUint32(1) // 1 country
	w.WriteString("US")
	w.WriteString("miles")               // owner
	w.WriteStrings([]string{"coltrane"}) // operators
	m, err = UnpackServerMessage(CodeJoinRoom, w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	jr := m.(*JoinRoom)
	if jr.RoomName != "jazz" || jr.RoomType != RoomPrivate || jr.Owner != "miles" || len(jr.Users) != 1 || jr.Users[0].CountryCode != "US" {
		t.Fatalf("unexpected JoinRoom: %+v", jr)
	}

	// PossibleParents.
	w.Reset()
	w.WriteUint32(2)
	w.WriteString("p1")
	_ = w.WriteIP(netip.MustParseAddr("1.1.1.1"))
	w.WriteUint32(2234)
	w.WriteString("p2")
	_ = w.WriteIP(netip.MustParseAddr("2.2.2.2"))
	w.WriteUint32(2235)
	m, err = UnpackServerMessage(CodePossibleParents, w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	pp := m.(*PossibleParents)
	if len(pp.Candidates) != 2 || pp.Candidates[1].Addr != netip.MustParseAddrPort("2.2.2.2:2235") {
		t.Fatalf("unexpected PossibleParents: %+v", pp)
	}

	// EmbeddedMessage.
	ds := &DistribSearch{Identifier: DistribSearchIdentifier, SearchUsername: "u", Token: 77, SearchTerm: "flac"}
	dsRaw, _ := ds.Pack()
	w.Reset()
	w.WriteUint8(CodeDistribSearch)
	w.WriteRaw(dsRaw)
	m, err = UnpackServerMessage(CodeEmbeddedMessage, w.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	em := m.(*EmbeddedMessage)
	if em.DistribCode != CodeDistribSearch || !bytes.Equal(em.DistribMessage, dsRaw) {
		t.Fatalf("unexpected EmbeddedMessage: %+v", em)
	}
}

func TestPeerAndFileMessageRoundTrips(t *testing.T) {
	// PeerInit & PierceFireWall.
	pi := &PeerInit{InitUsername: "me", ConnType: ConnPeer, Token: 0}
	piBytes, err := pi.Pack()
	if err != nil {
		t.Fatal(err)
	}
	piOut, err := UnpackPeerInitMessage(CodePeerInit, piBytes)
	if err != nil {
		t.Fatal(err)
	}
	if piOut.(*PeerInit).Username != "me" || piOut.(*PeerInit).ConnType != ConnPeer {
		t.Fatalf("unexpected PeerInit: %+v", piOut)
	}

	pfBytes, _ := (&PierceFireWall{Token: 12345}).Pack()
	pfOut, err := UnpackPeerInitMessage(CodePierceFireWall, pfBytes)
	if err != nil || pfOut.(*PierceFireWall).Token != 12345 {
		t.Fatalf("unexpected PierceFireWall: %+v %v", pfOut, err)
	}

	// SharedFileListResponse with lossy & lossless FileInfo attributes (keys 0,1,2,4,5).
	sfl := &SharedFileListResponse{
		PublicFolders: []ShareFolder{
			{
				Path: `music\Miles`,
				Files: []SharedFile{
					{
						Code: 1,
						Path: "01 - So What.flac",
						Size: 30_000_000,
						Attrs: FileAttributes{
							Length:     545,
							SampleRate: 44100,
							BitDepth:   16,
							Present:    AttrPresentLength | AttrPresentSampleRate | AttrPresentBitDepth,
						},
					},
					{
						Code: 1,
						Path: "02 - Freddie.mp3",
						Size: 8_000_000,
						Attrs: FileAttributes{
							Bitrate: 320,
							Length:  420,
							VBR:     0,
							Present: AttrPresentBitrate | AttrPresentLength | AttrPresentVBR,
						},
					},
				},
			},
		},
		PrivateFolders: []ShareFolder{
			{
				Path: `buddy\Secret`,
				Files: []SharedFile{
					{Code: 1, Path: "track.mp3", Size: 1234, Attrs: FileAttributes{Bitrate: 192, VBR: 1}},
				},
			},
		},
	}
	packedSFL, err := sfl.Pack()
	if err != nil {
		t.Fatal(err)
	}
	m, err := UnpackPeerMessage(CodeSharedFileListResponse, packedSFL)
	if err != nil {
		t.Fatal(err)
	}
	sflOut := m.(*SharedFileListResponse)
	if len(sflOut.PublicFolders) != 1 || len(sflOut.PublicFolders[0].Files) != 2 || len(sflOut.PrivateFolders) != 1 {
		t.Fatalf("unexpected SharedFileListResponse: %+v", sflOut)
	}
	flacAttrs := sflOut.PublicFolders[0].Files[0].Attrs
	if !flacAttrs.Has(AttrSampleRate) || flacAttrs.SampleRate != 44100 || flacAttrs.BitDepth != 16 || flacAttrs.Length != 545 {
		t.Fatalf("unexpected flac attrs: %+v", flacAttrs)
	}
	mp3Attrs := sflOut.PublicFolders[0].Files[1].Attrs
	if !mp3Attrs.Has(AttrBitrate) || mp3Attrs.Bitrate != 320 || !mp3Attrs.Has(AttrVBR) || mp3Attrs.VBR != 0 {
		t.Fatalf("unexpected mp3 attrs: %+v", mp3Attrs)
	}

	// SharedFileListResponse with pre-packed RawZlib returns the buffer verbatim.
	rawSFL := &SharedFileListResponse{RawZlib: packedSFL}
	if got, err := rawSFL.Pack(); err != nil || !bytes.Equal(got, packedSFL) {
		t.Fatalf("RawZlib Pack mismatch: err=%v len=%d/%d", err, len(got), len(packedSFL))
	}

	// FileSearchResponse + token filter optimization.
	fsr := &FileSearchResponse{
		SearchUsername:   "peer1",
		Token:            9001,
		SlotAvailable:    true,
		UploadSpeed:      512000,
		NumQueuedUploads: 2,
		PublicFiles: []SharedFile{
			{Code: 1, Path: `music\test.flac`, Size: 1024, Attrs: FileAttributes{Length: 10, SampleRate: 48000, BitDepth: 24}},
		},
	}
	packedFSR, err := fsr.Pack()
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := UnpackFileSearchResponseWithFilter(packedFSR, func(tok uint32) bool { return tok == 42 })
	if err != nil || !rejected.Rejected || rejected.Token != 9001 {
		t.Fatalf("expected rejected response, got %+v %v", rejected, err)
	}
	accepted, err := UnpackFileSearchResponseWithFilter(packedFSR, func(tok uint32) bool { return tok == 9001 })
	if err != nil || accepted.Rejected || len(accepted.PublicFiles) != 1 || accepted.UploadSpeed != 512000 {
		t.Fatalf("unexpected accepted FileSearchResponse: %+v %v", accepted, err)
	}

	// FolderContentsResponse round-trip.
	fcr := &FolderContentsResponse{
		Token:      7,
		FolderPath: `music\Album`,
		Folders: []ShareFolder{
			{
				Path:  `music\Album`,
				Files: []SharedFile{{Code: 1, Path: "a.mp3", Size: 500}},
			},
		},
	}
	packedFCR, err := fcr.Pack()
	if err != nil {
		t.Fatal(err)
	}
	fcrOut, err := UnpackFolderContentsResponseWithFilter(packedFCR, nil)
	if err != nil || fcrOut.Token != 7 || len(fcrOut.Folders) != 1 || fcrOut.Folders[0].Files[0].Path != "a.mp3" {
		t.Fatalf("unexpected FolderContentsResponse: %+v %v", fcrOut, err)
	}

	// TransferRequest / TransferResponse / QueueUpload / PlaceInQueue / UploadFailed / UploadDenied.
	peerMsgs := []PeerMessage{
		&TransferRequest{Direction: TransferUpload, Token: 55, FilePath: `music\a.flac`, FileSize: 99999},
		&TransferRequest{Direction: TransferDownload, Token: 56, FilePath: `music\b.flac`},
		&TransferResponse{Token: 55, Allowed: true, FileSize: 99999, HasFileSize: true},
		&TransferResponse{Token: 56, Allowed: false, Reason: TransferRejectQueued},
		&QueueUpload{FilePath: `music\a.flac`},
		&PlaceInQueueRequest{FilePath: `music\a.flac`},
		&PlaceInQueueResponse{FilePath: `music\a.flac`, Place: 3},
		&UploadFailed{FilePath: `music\a.flac`},
		&UploadDenied{FilePath: `music\a.flac`, Reason: TransferRejectBanned},
	}
	for _, pm := range peerMsgs {
		b, err := pm.Pack()
		if err != nil {
			t.Fatal(err)
		}
		got, err := UnpackPeerMessage(pm.Code(), b)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, pm) {
			t.Fatalf("roundtrip mismatch for code %d: got %#v, want %#v", pm.Code(), got, pm)
		}
	}

	// UserInfoResponse with Museek+ 3-byte trailing garbage guard.
	uw := NewWriter(32)
	uw.WriteString("hi")
	uw.WriteBool(false)
	uw.WriteUint32(2)
	uw.WriteUint32(1)
	uw.WriteBool(true)
	uw.WriteRaw([]byte{0x00, 0x00, 0x00}) // 3 bytes garbage instead of 4-byte uint32
	uiOut, err := UnpackPeerMessage(CodeUserInfoResponse, uw.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if uiOut.(*UserInfoResponse).HasUploadPermission || !uiOut.(*UserInfoResponse).SlotAvailable {
		t.Fatalf("unexpected UserInfoResponse: %+v", uiOut)
	}

	// FileTransferInit & FileOffset.
	fti, err := ReadFileTransferInit(bytes.NewReader(FileTransferInit{Token: 777}.Pack()))
	if err != nil || fti.Token != 777 {
		t.Fatalf("FileTransferInit mismatch: %+v %v", fti, err)
	}
	fo, err := ReadFileOffset(bytes.NewReader(FileOffset{Offset: 1 << 33}.Pack()))
	if err != nil || fo.Offset != 1<<33 {
		t.Fatalf("FileOffset mismatch: %+v %v", fo, err)
	}
}

func TestDistribMessageRoundTrips(t *testing.T) {
	ds := &DistribSearch{
		Identifier:     DistribSearchIdentifier,
		SearchUsername: "alice",
		Token:          88,
		SearchTerm:     "miles davis",
	}
	raw, err := ds.Pack()
	if err != nil {
		t.Fatal(err)
	}
	out, err := UnpackDistribMessage(CodeDistribSearch, raw)
	if err != nil {
		t.Fatal(err)
	}
	dsOut := out.(*DistribSearch)
	if dsOut.SearchUsername != "alice" || dsOut.Token != 88 || dsOut.SearchTerm != "miles davis" {
		t.Fatalf("unexpected DistribSearch: %+v", dsOut)
	}

	lvlBytes, _ := (&DistribBranchLevel{Level: 3}).Pack()
	lvlOut, err := UnpackDistribMessage(CodeDistribBranchLevel, lvlBytes)
	if err != nil || lvlOut.(*DistribBranchLevel).Level != 3 {
		t.Fatalf("unexpected DistribBranchLevel: %+v %v", lvlOut, err)
	}

	rootBytes, _ := (&DistribBranchRoot{RootUsername: "rootuser"}).Pack()
	rootOut, err := UnpackDistribMessage(CodeDistribBranchRoot, rootBytes)
	if err != nil || rootOut.(*DistribBranchRoot).RootUsername != "rootuser" || rootOut.(*DistribBranchRoot).RootUsernameSize != 8 {
		t.Fatalf("unexpected DistribBranchRoot: %+v %v", rootOut, err)
	}

	// Legacy SoulseekQt uint32 embedded code quirk (3 leading zero bytes).
	embPayload := append([]byte{0x00, 0x00, 0x00, CodeDistribSearch}, raw...)
	embOut, err := UnpackDistribMessage(CodeDistribEmbeddedMessage, embPayload)
	if err != nil {
		t.Fatal(err)
	}
	em := embOut.(*DistribEmbeddedMessage)
	if em.EmbeddedCode != CodeDistribSearch || !bytes.Equal(em.DistribPayload, raw) {
		t.Fatalf("unexpected DistribEmbeddedMessage: %+v", em)
	}
}

func TestUnpackSharedFileListResponseReader(t *testing.T) {
	in := &SharedFileListResponse{
		PublicFolders: []ShareFolder{
			{
				Path: `@@music\Jazz`,
				Files: []SharedFile{
					{
						Code: 1,
						Path: "01 - Blue in Green.flac",
						Size: 28_500_000,
						Attrs: FileAttributes{
							Bitrate: 920,
							Length:  327,
							Present: AttrPresentBitrate | AttrPresentLength,
						},
					},
				},
			},
		},
		Unknown: 0,
		PrivateFolders: []ShareFolder{
			{
				Path: `@@private\Unreleased`,
				Files: []SharedFile{
					{Code: 1, Path: "demo.mp3", Size: 4_000_000},
				},
			},
		},
	}

	raw, err := in.Pack()
	if err != nil {
		t.Fatal(err)
	}

	// Stream via small read chunks to exercise chunked reader paths.
	got, err := UnpackSharedFileListResponseReader(&oneByteReader{r: bytes.NewReader(raw)}, 1<<20)
	if err != nil {
		t.Fatalf("UnpackSharedFileListResponseReader failed: %v", err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("stream roundtrip mismatch:\ngot:  %#v\nwant: %#v", got, in)
	}

	// Bomb guard: enforce custom maxDecompressed limit.
	var hugeBuf bytes.Buffer
	zw := zlib.NewWriter(&hugeBuf)
	w := NewWriter(4096)
	w.WriteUint32(1)
	w.WriteString(strings.Repeat("a", 2048))
	w.WriteUint32(0) // files
	w.WriteUint32(0) // unknown
	w.WriteUint32(0) // private
	_, _ = zw.Write(w.Bytes())
	_ = zw.Close()

	_, err = UnpackSharedFileListResponseReader(&hugeBuf, 1024)
	if !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("expected ErrDecompressedTooLarge, got %v", err)
	}

	// Corrupt huge string length (50 MiB) inside valid zlib frame fails cleanly without large alloc.
	var corruptBuf bytes.Buffer
	zw2 := zlib.NewWriter(&corruptBuf)
	cw := NewWriter(16)
	cw.WriteUint32(1)        // 1 folder
	cw.WriteUint32(50 << 20) // 50 MiB string length, payload ends right after
	_, _ = zw2.Write(cw.Bytes())
	_ = zw2.Close()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := UnpackSharedFileListResponseReader(&corruptBuf, 1<<20); err == nil {
		t.Fatal("expected error for truncated corrupt folder path")
	}
	runtime.ReadMemStats(&after)
	if allocBytes := after.TotalAlloc - before.TotalAlloc; allocBytes > 1<<20 {
		t.Fatalf("corrupt string length allocated too much memory: %d bytes", allocBytes)
	}
}

func TestUnpackFileSearchAndFolderContentsReader(t *testing.T) {
	fsr := &FileSearchResponse{
		SearchUsername:   "peer1",
		Token:            42,
		SlotAvailable:    true,
		UploadSpeed:      123456,
		NumQueuedUploads: 3,
		Unknown:          7,
		PublicFiles: []SharedFile{
			{Code: 1, Path: `music\a.flac`, Size: 1000, Attrs: FileAttributes{Bitrate: 900, Present: AttrPresentBitrate}},
		},
		PrivateFiles: []SharedFile{
			{Code: 1, Path: `buddy\b.mp3`, Size: 500},
		},
	}
	packedFSR, err := fsr.Pack()
	if err != nil {
		t.Fatal(err)
	}

	gotFSR, err := UnpackFileSearchResponseReader(&oneByteReader{r: bytes.NewReader(packedFSR)}, 1<<20, func(tok uint32) bool { return tok == 42 })
	if err != nil {
		t.Fatalf("UnpackFileSearchResponseReader failed: %v", err)
	}
	if !reflect.DeepEqual(gotFSR, fsr) {
		t.Fatalf("search stream roundtrip mismatch:\ngot:  %#v\nwant: %#v", gotFSR, fsr)
	}

	// Early rejection must not fail even with tiny limit on the rest of payload after token.
	rejFSR, err := UnpackFileSearchResponseReader(bytes.NewReader(packedFSR), 64, func(tok uint32) bool { return tok == 999 })
	if err != nil || !rejFSR.Rejected || rejFSR.Token != 42 || len(rejFSR.PublicFiles) != 0 {
		t.Fatalf("unexpected rejected FileSearchResponse: %+v err=%v", rejFSR, err)
	}

	// Decompression limit enforced on accepted search response.
	if _, err := UnpackFileSearchResponseReader(bytes.NewReader(packedFSR), 32, nil); !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("expected ErrDecompressedTooLarge for search response, got %v", err)
	}

	fcr := &FolderContentsResponse{
		Token:      88,
		FolderPath: `music\Album`,
		Folders: []ShareFolder{
			{Path: `music\Album`, Files: []SharedFile{{Code: 1, Path: "track.flac", Size: 2048}}},
		},
	}
	packedFCR, err := fcr.Pack()
	if err != nil {
		t.Fatal(err)
	}

	gotFCR, err := UnpackFolderContentsResponseReader(&oneByteReader{r: bytes.NewReader(packedFCR)}, 1<<20, func(tok uint32, p string) bool {
		return tok == 88 && p == `music\Album`
	})
	if err != nil {
		t.Fatalf("UnpackFolderContentsResponseReader failed: %v", err)
	}
	if !reflect.DeepEqual(gotFCR, fcr) {
		t.Fatalf("folder stream roundtrip mismatch:\ngot:  %#v\nwant: %#v", gotFCR, fcr)
	}

	rejFCR, err := UnpackFolderContentsResponseReader(bytes.NewReader(packedFCR), 64, func(_ uint32, _ string) bool { return false })
	if err != nil || !rejFCR.Rejected || rejFCR.Token != 88 || len(rejFCR.Folders) != 0 {
		t.Fatalf("unexpected rejected FolderContentsResponse: %+v err=%v", rejFCR, err)
	}

	if _, err := UnpackFolderContentsResponseReader(bytes.NewReader(packedFCR), 24, nil); !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("expected ErrDecompressedTooLarge for folder response, got %v", err)
	}
}

type sinkFolder struct {
	dir       string
	isPrivate bool
	files     []SharedFile
}

type captureBrowseSink struct {
	folders []sinkFolder
}

func (c *captureBrowseSink) BeginFolderBytes(path []byte, isPrivate bool, fileCap int) int {
	idx := len(c.folders)
	c.folders = append(c.folders, sinkFolder{
		dir:       string(path),
		isPrivate: isPrivate,
		files:     make([]SharedFile, 0, fileCap),
	})
	return idx
}

func (c *captureBrowseSink) AddFileBytes(folderIdx int, name []byte, size uint64, duration, bitrate, sampleRate uint32, bitDepth uint8, isVBR bool) {
	var vbr uint32
	if isVBR {
		vbr = 1
	}
	c.folders[folderIdx].files = append(c.folders[folderIdx].files, SharedFile{
		Code: 1,
		Path: string(name),
		Size: size,
		Attrs: FileAttributes{
			Length:     duration,
			Bitrate:    bitrate,
			SampleRate: sampleRate,
			BitDepth:   uint32(bitDepth),
			VBR:        vbr,
		},
	})
}

func TestUnpackSharedFileListResponseIntoMatchesReader(t *testing.T) {
	orig := &SharedFileListResponse{
		PublicFolders: []ShareFolder{{
			Path: `Music\Public`,
			Files: []SharedFile{{
				Code: 1,
				Path: "01 - Track.flac",
				Size: 42_000,
				Attrs: FileAttributes{
					Length:     215,
					SampleRate: 44100,
					BitDepth:   16,
				},
			}},
		}},
		Unknown: 0,
		PrivateFolders: []ShareFolder{{
			Path: `Private\Set`,
			Files: []SharedFile{{
				Code: 1,
				Path: "02 - Secret.mp3",
				Size: 9_000,
				Attrs: FileAttributes{
					Length:  180,
					Bitrate: 320,
					VBR:     1,
				},
			}},
		}},
	}
	packed, err := orig.Pack()
	if err != nil {
		t.Fatal(err)
	}

	sink := &captureBrowseSink{}
	var progressCalls int
	if err := UnpackSharedFileListResponseInto(&oneByteReader{r: bytes.NewReader(packed)}, 1<<20, sink, func(_ int64) {
		progressCalls++
	}); err != nil {
		t.Fatalf("UnpackSharedFileListResponseInto: %v", err)
	}
	if progressCalls == 0 {
		t.Fatal("expected at least one progress callback")
	}
	if len(sink.folders) != 2 || sink.folders[0].isPrivate || !sink.folders[1].isPrivate {
		t.Fatalf("unexpected sink folders: %+v", sink.folders)
	}
	if sink.folders[0].files[0].Path != "01 - Track.flac" || sink.folders[0].files[0].Attrs.BitDepth != 16 {
		t.Fatalf("unexpected public file decoded: %+v", sink.folders[0].files[0])
	}
	if sink.folders[1].files[0].Path != "02 - Secret.mp3" || sink.folders[1].files[0].Attrs.VBR != 1 {
		t.Fatalf("unexpected private file decoded: %+v", sink.folders[1].files[0])
	}

	if err := UnpackSharedFileListResponseInto(bytes.NewReader(packed), 16, &captureBrowseSink{}, nil); !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("expected ErrDecompressedTooLarge, got %v", err)
	}
}

type oneByteReader struct{ r io.Reader }

func (o *oneByteReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

func TestReadUint8FrameIntoReusesBuffer(t *testing.T) {
	var stream bytes.Buffer
	stream.Write(EncodeUint8Frame(CodeDistribPing, nil))
	small := bytes.Repeat([]byte("a"), 32)
	stream.Write(EncodeUint8Frame(CodeDistribSearch, small))
	large := bytes.Repeat([]byte("b"), 512)
	stream.Write(EncodeUint8Frame(CodeDistribSearch, large))
	again := bytes.Repeat([]byte("c"), 64)
	stream.Write(EncodeUint8Frame(CodeDistribSearch, again))

	r := bytes.NewReader(stream.Bytes())
	var buf []byte

	code, payload, buf, err := ReadUint8FrameInto(r, MaxMsgSize16K, buf)
	if err != nil || code != CodeDistribPing || len(payload) != 0 {
		t.Fatalf("empty frame = (%d, %d, %v)", code, len(payload), err)
	}
	code, payload, buf, err = ReadUint8FrameInto(r, MaxMsgSize16K, buf)
	if err != nil || code != CodeDistribSearch || !bytes.Equal(payload, small) {
		t.Fatalf("small frame mismatch: %v", err)
	}
	code, payload, buf, err = ReadUint8FrameInto(r, MaxMsgSize16K, buf)
	if err != nil || code != CodeDistribSearch || !bytes.Equal(payload, large) {
		t.Fatalf("large frame mismatch: %v", err)
	}
	grownCap := cap(buf)
	code, payload, buf, err = ReadUint8FrameInto(r, MaxMsgSize16K, buf)
	if err != nil || code != CodeDistribSearch || !bytes.Equal(payload, again) {
		t.Fatalf("second small frame mismatch: %v", err)
	}
	if cap(buf) != grownCap {
		t.Fatalf("expected buffer cap %d to be reused, got %d", grownCap, cap(buf))
	}
}
