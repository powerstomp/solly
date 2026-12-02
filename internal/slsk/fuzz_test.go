package slsk

import (
	"bytes"
	"testing"
)

func FuzzUnpackServerMessage(f *testing.F) {
	f.Add(CodeLogin, []byte("\x01\x04\x00\x00\x00motd\x04\x03\x02\x01\x00\x00\x00\x00\x01"))
	f.Add(CodeGetPeerAddress, []byte("\x05\x00\x00\x00alice\x04\x03\x02\x01\xba\x08\x00\x00\x00\x00\x00\x00\x00\x00"))
	f.Add(CodeJoinRoom, []byte("\x04\x00\x00\x00room\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))
	f.Add(CodePossibleParents, []byte("\x01\x00\x00\x00\x02\x00\x00\x00p1\x01\x01\x01\x01\xba\x08\x00\x00"))

	f.Fuzz(func(_ *testing.T, code uint32, payload []byte) {
		msg, err := UnpackServerMessage(code, payload)
		if err == nil && msg != nil {
			_, _ = msg.Pack()
		}
	})
}

func FuzzUnpackPeerInitMessage(f *testing.F) {
	f.Add(CodePierceFireWall, []byte{0x01, 0x02, 0x03, 0x04})
	f.Add(CodePeerInit, []byte("\x04\x00\x00\x00user\x01\x00\x00\x00P\x00\x00\x00\x00"))

	f.Fuzz(func(_ *testing.T, code uint8, payload []byte) {
		msg, err := UnpackPeerInitMessage(code, payload)
		if err == nil && msg != nil {
			_, _ = msg.Pack()
		}
	})
}

func FuzzUnpackPeerMessage(f *testing.F) {
	sflBytes, _ := (&SharedFileListResponse{
		PublicFolders: []ShareFolder{{Path: "dir", Files: []SharedFile{{Code: 1, Path: "a.flac", Size: 100}}}},
	}).Pack()
	fsrBytes, _ := (&FileSearchResponse{
		SearchUsername: "u",
		Token:          1,
		PublicFiles:    []SharedFile{{Code: 1, Path: "a.mp3", Size: 200}},
	}).Pack()

	f.Add(CodeSharedFileListResponse, sflBytes)
	f.Add(CodeFileSearchResponse, fsrBytes)
	f.Add(CodeUserInfoResponse, []byte("\x02\x00\x00\x00hi\x00\x01\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00"))
	f.Add(CodeTransferRequest, []byte("\x01\x00\x00\x00\x02\x00\x00\x00\x01\x00\x00\x00a\x10\x00\x00\x00\x00\x00\x00\x00"))

	f.Fuzz(func(_ *testing.T, code uint32, payload []byte) {
		msg, err := UnpackPeerMessage(code, payload)
		if err == nil && msg != nil {
			_, _ = msg.Pack()
		}
	})
}

func FuzzUnpackDistribMessage(f *testing.F) {
	dsBytes, _ := (&DistribSearch{Identifier: DistribSearchIdentifier, SearchUsername: "u", Token: 1, SearchTerm: "q"}).Pack()
	f.Add(CodeDistribSearch, dsBytes)
	f.Add(CodeDistribBranchLevel, []byte{0x02, 0x00, 0x00, 0x00})
	f.Add(CodeDistribBranchRoot, []byte("\x04\x00\x00\x00root"))
	f.Add(CodeDistribEmbeddedMessage, append([]byte{0x00, 0x00, 0x00, CodeDistribSearch}, dsBytes...))

	f.Fuzz(func(_ *testing.T, code uint8, payload []byte) {
		msg, err := UnpackDistribMessage(code, payload)
		if err == nil && msg != nil {
			_, _ = msg.Pack()
		}
	})
}

func FuzzReadFrames(f *testing.F) {
	f.Add(EncodeUint32Frame(CodeFileSearch, []byte("test")))
	f.Add(EncodeUint8Frame(CodePeerInit, []byte("test")))

	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _, _ = ReadUint32Frame(bytes.NewReader(data), MaxMsgSize1M)
		_, _, _ = ReadUint8Frame(bytes.NewReader(data), MaxMsgSize16K)
	})
}
