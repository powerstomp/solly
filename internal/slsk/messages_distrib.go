package slsk

import (
	"errors"
	"strings"
)

// Distributed ("D") wire message codes (uint8).
const (
	CodeDistribPing            uint8 = 0
	CodeDistribSearch          uint8 = 3
	CodeDistribBranchLevel     uint8 = 4
	CodeDistribBranchRoot      uint8 = 5
	CodeDistribChildDepth      uint8 = 7
	CodeDistribEmbeddedMessage uint8 = 93
)

// DistribSearchIdentifier is the ASCII code point '1' (49) expected in DistribSearch.
const DistribSearchIdentifier uint32 = '1'

// DistribMessage is implemented by all distributed ("D") wire messages.
type DistribMessage interface {
	DistribCode() uint8
	Pack() ([]byte, error)
}

// DistribPing (code 0, deprecated).
type DistribPing struct{}

func (m *DistribPing) DistribCode() uint8    { return CodeDistribPing }
func (m *DistribPing) Pack() ([]byte, error) { return nil, nil }

// DistribSearch carries a distributed search query (code 3).
type DistribSearch struct {
	Identifier     uint32
	SearchUsername string
	Token          uint32
	SearchTerm     string
	RawPayload     []byte // preserved raw payload for forwarding to child peers
}

func (m *DistribSearch) DistribCode() uint8 { return CodeDistribSearch }
func (m *DistribSearch) Pack() ([]byte, error) {
	if m.RawPayload != nil {
		return m.RawPayload, nil
	}
	id := m.Identifier
	if id == 0 {
		id = DistribSearchIdentifier
	}
	w := NewWriter(12 + len(m.SearchUsername) + len(m.SearchTerm))
	w.WriteUint32(id)
	w.WriteString(m.SearchUsername)
	w.WriteUint32(m.Token)
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

// DistribBranchLevel announces a parent's branch depth (code 4).
type DistribBranchLevel struct {
	Level int32
}

func (m *DistribBranchLevel) DistribCode() uint8 { return CodeDistribBranchLevel }
func (m *DistribBranchLevel) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteInt32(m.Level)
	return w.Bytes(), nil
}

// DistribBranchRoot announces the branch root username (code 5).
type DistribBranchRoot struct {
	RootUsername     string
	RootUsernameSize int
}

func (m *DistribBranchRoot) DistribCode() uint8 { return CodeDistribBranchRoot }
func (m *DistribBranchRoot) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.RootUsername))
	w.WriteString(m.RootUsername)
	return w.Bytes(), nil
}

// DistribChildDepth (code 7, obsolete).
type DistribChildDepth struct {
	Depth uint32
}

func (m *DistribChildDepth) DistribCode() uint8 { return CodeDistribChildDepth }
func (m *DistribChildDepth) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.Depth)
	return w.Bytes(), nil
}

// DistribEmbeddedMessage wraps an embedded distributed message sent by legacy parents (code 93).
type DistribEmbeddedMessage struct {
	EmbeddedCode   uint8
	DistribPayload []byte
}

func (m *DistribEmbeddedMessage) DistribCode() uint8 { return CodeDistribEmbeddedMessage }
func (m *DistribEmbeddedMessage) Pack() ([]byte, error) {
	return nil, errors.New("slsk: DistribEmbeddedMessage is deprecated/inbound-only")
}

// UnpackDistribMessage decodes a Distributed ("D") wire payload by uint8 code.
// Unknown codes return (nil, nil).
func UnpackDistribMessage(code uint8, payload []byte) (DistribMessage, error) {
	r := NewReader(payload)
	switch code {
	case CodeDistribPing:
		return &DistribPing{}, nil
	case CodeDistribSearch:
		ds, err := unpackDistribSearch(payload)
		if err != nil {
			return nil, err
		}
		return &ds, nil
	case CodeDistribBranchLevel:
		lvl, err := r.ReadInt32()
		return &DistribBranchLevel{Level: lvl}, err
	case CodeDistribBranchRoot:
		root, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		return &DistribBranchRoot{
			RootUsername:     root,
			RootUsernameSize: r.Offset() - 4,
		}, err
	case CodeDistribChildDepth:
		d, err := r.ReadUint32()
		return &DistribChildDepth{Depth: d}, err
	case CodeDistribEmbeddedMessage:
		// Older SoulseekQt versions sent embedded code as uint32 (3 leading zero bytes)
		// instead of uint8. Skip the 3 zero bytes if present.
		if len(payload) >= 4 && payload[0] == 0 && payload[1] == 0 && payload[2] == 0 {
			if err := r.SetOffset(3); err != nil {
				return nil, err
			}
		}
		ec, err := r.ReadUint8()
		if err != nil {
			return nil, err
		}
		rem := make([]byte, r.Remaining())
		copy(rem, r.RemainingBytes())
		return &DistribEmbeddedMessage{
			EmbeddedCode:   ec,
			DistribPayload: rem,
		}, nil
	default:
		return nil, nil
	}
}

func unpackDistribSearch(payload []byte) (DistribSearch, error) {
	r := NewReader(payload)
	id, err := r.ReadUint32()
	if err != nil {
		return DistribSearch{}, err
	}
	user, err := r.ReadString()
	if err != nil {
		return DistribSearch{}, err
	}
	tok, err := r.ReadUint32()
	if err != nil {
		return DistribSearch{}, err
	}
	term, err := r.ReadString()
	if err != nil {
		return DistribSearch{}, err
	}
	return DistribSearch{
		Identifier:     id,
		SearchUsername: user,
		Token:          tok,
		SearchTerm:     term,
	}, nil
}

func unpackDistribEmbeddedHeader(payload []byte) (embeddedCode uint8, inner []byte, err error) {
	r := NewReader(payload)
	// Older SoulseekQt versions sent embedded code as uint32 (3 leading zero bytes)
	// instead of uint8. Skip the 3 zero bytes if present.
	if len(payload) >= 4 && payload[0] == 0 && payload[1] == 0 && payload[2] == 0 {
		if err := r.SetOffset(3); err != nil {
			return 0, nil, err
		}
	}
	ec, err := r.ReadUint8()
	if err != nil {
		return 0, nil, err
	}
	return ec, r.RemainingBytes(), nil
}

func isValidPeerUsername(u string, rawByteLen int) bool {
	if rawByteLen <= 0 || rawByteLen > MaxUsernameSize {
		return false
	}
	if u == ServerUsername {
		return false
	}
	// Reject control characters / non-printable runes (matching Python username.isprintable()).
	return !strings.ContainsFunc(u, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	})
}
