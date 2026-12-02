package slsk

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/netip"
	"slices"
)

// Server message wire codes.
const (
	CodeLogin                   uint32 = 1
	CodeSetWaitPort             uint32 = 2
	CodeGetPeerAddress          uint32 = 3
	CodeWatchUser               uint32 = 5
	CodeUnwatchUser             uint32 = 6
	CodeGetUserStatus           uint32 = 7
	CodeIgnoreUser              uint32 = 11
	CodeUnignoreUser            uint32 = 12
	CodeSayChatroom             uint32 = 13
	CodeJoinRoom                uint32 = 14
	CodeLeaveRoom               uint32 = 15
	CodeUserJoinedRoom          uint32 = 16
	CodeUserLeftRoom            uint32 = 17
	CodeConnectToPeer           uint32 = 18
	CodeMessageUser             uint32 = 22
	CodeMessageAcked            uint32 = 23
	CodeFileSearchRoom          uint32 = 25
	CodeFileSearch              uint32 = 26
	CodeSetStatus               uint32 = 28
	CodeServerPing              uint32 = 32
	CodeSendConnectToken        uint32 = 33
	CodeSendDownloadSpeed       uint32 = 34
	CodeSharedFoldersFiles      uint32 = 35
	CodeGetUserStats            uint32 = 36
	CodeUploadSlotsFull         uint32 = 40
	CodeRelogged                uint32 = 41
	CodeUserSearch              uint32 = 42
	CodeSimilarRecommendations  uint32 = 50
	CodeAddThingILike           uint32 = 51
	CodeRemoveThingILike        uint32 = 52
	CodeRecommendations         uint32 = 54
	CodeMyRecommendations       uint32 = 55
	CodeGlobalRecommendations   uint32 = 56
	CodeUserInterests           uint32 = 57
	CodeAdminCommand            uint32 = 58
	CodePlaceInLineRequest      uint32 = 59
	CodePlaceInLineResponse     uint32 = 60
	CodeRoomAdded               uint32 = 62
	CodeRoomRemoved             uint32 = 63
	CodeRoomList                uint32 = 64
	CodeExactFileSearch         uint32 = 65
	CodeAdminMessage            uint32 = 66
	CodeGlobalUserList          uint32 = 67
	CodeTunneledMessage         uint32 = 68
	CodePrivilegedUsers         uint32 = 69
	CodeHaveNoParent            uint32 = 71
	CodeParentIP                uint32 = 73
	CodeParentMinSpeed          uint32 = 83
	CodeParentSpeedRatio        uint32 = 84
	CodeParentInactivityTimeout uint32 = 86
	CodeSearchInactivityTimeout uint32 = 87
	CodeMinParentsInCache       uint32 = 88
	CodeDistribPingInterval     uint32 = 90
	CodeAddToPrivileged         uint32 = 91
	CodeCheckPrivileges         uint32 = 92
	CodeEmbeddedMessage         uint32 = 93
	CodeAcceptChildren          uint32 = 100
	CodePossibleParents         uint32 = 102
	CodeWishlistSearch          uint32 = 103
	CodeWishlistInterval        uint32 = 104
	CodeSimilarUsers            uint32 = 110
	CodeItemRecommendations     uint32 = 111
	CodeItemSimilarUsers        uint32 = 112
	CodeRoomTickers             uint32 = 113
	CodeRoomTickerAdded         uint32 = 114
	CodeRoomTickerRemoved       uint32 = 115
	CodeSetRoomTicker           uint32 = 116
	CodeAddThingIHate           uint32 = 117
	CodeRemoveThingIHate        uint32 = 118
	CodeRoomSearch              uint32 = 120
	CodeSendUploadSpeed         uint32 = 121
	CodeUserPrivileged          uint32 = 122
	CodeGivePrivileges          uint32 = 123
	CodeNotifyPrivileges        uint32 = 124
	CodeAckNotifyPrivileges     uint32 = 125
	CodeBranchLevel             uint32 = 126
	CodeBranchRoot              uint32 = 127
	CodeChildDepth              uint32 = 129
	CodeResetDistributed        uint32 = 130
	CodeRoomMembers             uint32 = 133
	CodeAddRoomMember           uint32 = 134
	CodeRemoveRoomMember        uint32 = 135
	CodeCancelRoomMembership    uint32 = 136
	CodeCancelRoomOwnership     uint32 = 137
	CodeRoomSomething           uint32 = 138
	CodeRoomMembershipGranted   uint32 = 139
	CodeRoomMembershipRevoked   uint32 = 140
	CodeEnableRoomInvitations   uint32 = 141
	CodeChangePassword          uint32 = 142
	CodeAddRoomOperator         uint32 = 143
	CodeRemoveRoomOperator      uint32 = 144
	CodeRoomOperatorshipGranted uint32 = 145
	CodeRoomOperatorshipRevoked uint32 = 146
	CodeRoomOperators           uint32 = 148
	CodeMessageUsers            uint32 = 149
	CodeJoinGlobalRoom          uint32 = 150
	CodeLeaveGlobalRoom         uint32 = 151
	CodeGlobalRoomMessage       uint32 = 152
	CodeRelatedSearch           uint32 = 153
	CodeExcludedSearchPhrases   uint32 = 160
	CodeCantConnectToPeer       uint32 = 1001
	CodeCantCreateRoom          uint32 = 1003
)

// ServerMessage is implemented by all outgoing/incoming Soulseek server messages.
type ServerMessage interface {
	Code() uint32
	Pack() ([]byte, error)
}

// Login authenticates with the Soulseek server (code 1, bidirectional).
type Login struct {
	Username        string
	Password        string
	MajorVersion    uint32
	MinorVersion    uint32
	Success         bool
	RejectionReason string
	RejectionDetail string
	MOTD            string
	IPAddress       netip.Addr
	IsSupporter     bool
}

func (m *Login) Code() uint32 { return CodeLogin }

func (m *Login) Pack() ([]byte, error) {
	sum := md5.Sum([]byte(m.Username + m.Password))
	checksum := hex.EncodeToString(sum[:])

	w := NewWriter(len(m.Username) + len(m.Password) + 56)
	w.WriteString(m.Username)
	w.WriteString(m.Password)
	w.WriteUint32(m.MajorVersion)
	w.WriteString(checksum)
	w.WriteUint32(m.MinorVersion)
	return w.Bytes(), nil
}

func unpackLogin(r *Reader) (*Login, error) {
	ok, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	msg := &Login{Success: ok}
	if !ok {
		reason, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		msg.RejectionReason = reason
		if r.HasRemaining() {
			detail, err := r.ReadString()
			if err != nil {
				return nil, err
			}
			msg.RejectionDetail = detail
		}
		return msg, nil
	}
	motd, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	ip, err := r.ReadIP()
	if err != nil {
		return nil, err
	}
	if err := r.SkipString(); err != nil {
		return nil, err
	}
	supporter, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	msg.MOTD = motd
	msg.IPAddress = ip
	msg.IsSupporter = supporter
	return msg, nil
}

// SetWaitPort announces the peer listening port to the server (code 2).
type SetWaitPort struct {
	Port uint32
}

func (m *SetWaitPort) Code() uint32 { return CodeSetWaitPort }
func (m *SetWaitPort) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.Port)
	return w.Bytes(), nil
}

// GetPeerAddress queries or receives a user's IP/port (code 3).
type GetPeerAddress struct {
	Username        string
	Addr            netip.AddrPort
	ObfuscationType uint32
	ObfuscatedPort  uint16
}

func (m *GetPeerAddress) Code() uint32 { return CodeGetPeerAddress }
func (m *GetPeerAddress) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

func unpackGetPeerAddress(r *Reader) (*GetPeerAddress, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	ip, err := r.ReadIP()
	if err != nil {
		return nil, err
	}
	port, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	obfType, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	obfPort, err := r.ReadUint16()
	if err != nil {
		return nil, err
	}
	return &GetPeerAddress{
		Username:        user,
		Addr:            netip.AddrPortFrom(ip, uint16(port)),
		ObfuscationType: obfType,
		ObfuscatedPort:  obfPort,
	}, nil
}

// WatchUser subscribes to status updates for a user (code 5).
type WatchUser struct {
	Username string
	Exists   bool
	Stats    *UserStats
}

func (m *WatchUser) Code() uint32 { return CodeWatchUser }
func (m *WatchUser) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

func unpackWatchUser(r *Reader) (*WatchUser, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	exists, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	msg := &WatchUser{Username: user, Exists: exists}
	if !exists {
		return msg, nil
	}
	status, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	speed, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	upNum, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	unk, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	nFiles, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	nFolders, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	stats := &UserStats{
		Username:     user,
		Status:       UserStatus(status),
		HasStatus:    true,
		UploadSpeed:  speed,
		UploadNumber: upNum,
		Unknown:      unk,
		NumFiles:     nFiles,
		NumFolders:   nFolders,
	}
	if r.HasRemaining() {
		cc, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		stats.CountryCode = cc
	}
	msg.Stats = stats
	return msg, nil
}

// UnwatchUser cancels status updates for a user (code 6).
type UnwatchUser struct {
	Username string
}

func (m *UnwatchUser) Code() uint32 { return CodeUnwatchUser }
func (m *UnwatchUser) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

// GetUserStatus requests or receives a user's online/away/offline status (code 7).
type GetUserStatus struct {
	Username   string
	Status     UserStatus
	Privileged bool
}

func (m *GetUserStatus) Code() uint32 { return CodeGetUserStatus }
func (m *GetUserStatus) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

func unpackGetUserStatus(r *Reader) (*GetUserStatus, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	st, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	priv, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	return &GetUserStatus{Username: user, Status: UserStatus(st), Privileged: priv}, nil
}

// IgnoreUser (code 11, obsolete).
type IgnoreUser struct{ Username string }

func (m *IgnoreUser) Code() uint32 { return CodeIgnoreUser }
func (m *IgnoreUser) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

// UnignoreUser (code 12, obsolete).
type UnignoreUser struct{ Username string }

func (m *UnignoreUser) Code() uint32 { return CodeUnignoreUser }
func (m *UnignoreUser) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

// SayChatroom sends or receives a chatroom message (code 13).
type SayChatroom struct {
	RoomName string
	Message  string
	Username string // populated on unpack
}

func (m *SayChatroom) Code() uint32 { return CodeSayChatroom }
func (m *SayChatroom) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.RoomName) + len(m.Message))
	w.WriteString(m.RoomName)
	w.WriteString(m.Message)
	return w.Bytes(), nil
}

func unpackSayChatroom(r *Reader) (*SayChatroom, error) {
	room, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	msg, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	return &SayChatroom{RoomName: room, Username: user, Message: msg}, nil
}

// JoinRoom joins a public or private chatroom (code 14).
type JoinRoom struct {
	RoomName  string
	RoomType  RoomType
	Owner     string
	Users     []UserStats
	Operators []string
}

func (m *JoinRoom) Code() uint32 { return CodeJoinRoom }
func (m *JoinRoom) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.RoomName))
	w.WriteString(m.RoomName)
	w.WriteUint32(uint32(m.RoomType))
	return w.Bytes(), nil
}

func unpackJoinRoom(r *Reader) (*JoinRoom, error) {
	room, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	users, err := r.readUserStatsList()
	if err != nil {
		return nil, err
	}
	msg := &JoinRoom{
		RoomName: room,
		RoomType: RoomPublic,
		Users:    users,
	}
	if !r.HasRemaining() {
		return msg, nil
	}
	owner, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	ops, err := r.ReadStrings()
	if err != nil {
		return nil, err
	}
	msg.RoomType = RoomPrivate
	msg.Owner = owner
	msg.Operators = ops
	return msg, nil
}

// LeaveRoom leaves a chatroom (code 15).
type LeaveRoom struct {
	RoomName string
}

func (m *LeaveRoom) Code() uint32 { return CodeLeaveRoom }
func (m *LeaveRoom) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.RoomName))
	w.WriteString(m.RoomName)
	return w.Bytes(), nil
}

// UserJoinedRoom notifies that a user entered a joined room (code 16).
type UserJoinedRoom struct {
	RoomName string
	Username string
	Stats    UserStats
}

func (m *UserJoinedRoom) Code() uint32 { return CodeUserJoinedRoom }
func (m *UserJoinedRoom) Pack() ([]byte, error) {
	return nil, errors.New("slsk: UserJoinedRoom is server-only")
}

func unpackUserJoinedRoom(r *Reader) (*UserJoinedRoom, error) {
	room, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	status, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	speed, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	upNum, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	unk, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	nFiles, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	nFolders, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	slots, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	cc, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	return &UserJoinedRoom{
		RoomName: room,
		Username: user,
		Stats: UserStats{
			Username:     user,
			Status:       UserStatus(status),
			HasStatus:    true,
			UploadSpeed:  speed,
			UploadNumber: upNum,
			Unknown:      unk,
			NumFiles:     nFiles,
			NumFolders:   nFolders,
			SlotsFull:    slots,
			CountryCode:  cc,
		},
	}, nil
}

// UserLeftRoom notifies that a user left a joined room (code 17).
type UserLeftRoom struct {
	RoomName string
	Username string
}

func (m *UserLeftRoom) Code() uint32 { return CodeUserLeftRoom }
func (m *UserLeftRoom) Pack() ([]byte, error) {
	return nil, errors.New("slsk: UserLeftRoom is server-only")
}

// ConnectToPeer requests or receives an indirect peer connection request (code 18).
type ConnectToPeer struct {
	Token           uint32
	Username        string
	ConnType        ConnType
	Addr            netip.AddrPort
	Privileged      bool
	ObfuscationType uint32
	ObfuscatedPort  uint32
}

func (m *ConnectToPeer) Code() uint32 { return CodeConnectToPeer }
func (m *ConnectToPeer) Pack() ([]byte, error) {
	w := NewWriter(12 + len(m.Username) + len(m.ConnType))
	w.WriteUint32(m.Token)
	w.WriteString(m.Username)
	w.WriteString(string(m.ConnType))
	return w.Bytes(), nil
}

func unpackConnectToPeer(r *Reader) (*ConnectToPeer, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	ct, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	ip, err := r.ReadIP()
	if err != nil {
		return nil, err
	}
	port, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	tok, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	priv, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	obfType, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	obfPort, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	return &ConnectToPeer{
		Username:        user,
		ConnType:        ConnType(ct),
		Addr:            netip.AddrPortFrom(ip, uint16(port)),
		Token:           tok,
		Privileged:      priv,
		ObfuscationType: obfType,
		ObfuscatedPort:  obfPort,
	}, nil
}

// MessageUser sends or receives a private message (code 22).
type MessageUser struct {
	Username     string
	Message      string
	MessageID    uint32
	Timestamp    uint32
	IsNewMessage bool
}

func (m *MessageUser) Code() uint32 { return CodeMessageUser }
func (m *MessageUser) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Username) + len(m.Message))
	w.WriteString(m.Username)
	w.WriteString(m.Message)
	return w.Bytes(), nil
}

func unpackMessageUser(r *Reader) (*MessageUser, error) {
	id, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	ts, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	msg, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	isNew, err := r.ReadBool()
	if err != nil {
		return nil, err
	}
	return &MessageUser{
		MessageID:    id,
		Timestamp:    ts,
		Username:     user,
		Message:      msg,
		IsNewMessage: isNew,
	}, nil
}

// MessageAcked acknowledges receipt of a private message (code 23).
type MessageAcked struct {
	MessageID uint32
}

func (m *MessageAcked) Code() uint32 { return CodeMessageAcked }
func (m *MessageAcked) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.MessageID)
	return w.Bytes(), nil
}

// FileSearchRoom (code 25, obsolete).
type FileSearchRoom struct {
	Token      uint32
	RoomID     uint32
	SearchTerm string
}

func (m *FileSearchRoom) Code() uint32 { return CodeFileSearchRoom }
func (m *FileSearchRoom) Pack() ([]byte, error) {
	w := NewWriter(12 + len(m.SearchTerm))
	w.WriteUint32(m.Token)
	w.WriteUint32(m.RoomID)
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

// FileSearch issues a global file search or receives a direct server-routed search (code 26).
type FileSearch struct {
	Token          uint32
	SearchTerm     string
	SearchUsername string // populated on unpack
}

func (m *FileSearch) Code() uint32 { return CodeFileSearch }
func (m *FileSearch) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.SearchTerm))
	w.WriteUint32(m.Token)
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

func unpackFileSearch(r *Reader) (*FileSearch, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	tok, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	term, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	return &FileSearch{SearchUsername: user, Token: tok, SearchTerm: term}, nil
}

// SetStatus sets our away/online status (code 28).
type SetStatus struct {
	Status UserStatus
}

func (m *SetStatus) Code() uint32 { return CodeSetStatus }
func (m *SetStatus) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteInt32(int32(m.Status))
	return w.Bytes(), nil
}

// ServerPing is the server keepalive message (code 32).
type ServerPing struct{}

func (m *ServerPing) Code() uint32          { return CodeServerPing }
func (m *ServerPing) Pack() ([]byte, error) { return nil, nil }

// SendConnectToken (code 33, obsolete).
type SendConnectToken struct {
	Username string
	Token    uint32
}

func (m *SendConnectToken) Code() uint32 { return CodeSendConnectToken }
func (m *SendConnectToken) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Username))
	w.WriteString(m.Username)
	w.WriteUint32(m.Token)
	return w.Bytes(), nil
}

// SendDownloadSpeed (code 34, obsolete).
type SendDownloadSpeed struct {
	Username string
	Speed    uint32
}

func (m *SendDownloadSpeed) Code() uint32 { return CodeSendDownloadSpeed }
func (m *SendDownloadSpeed) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Username))
	w.WriteString(m.Username)
	w.WriteUint32(m.Speed)
	return w.Bytes(), nil
}

// SharedFoldersFiles reports our total shared folders and files to the server (code 35).
type SharedFoldersFiles struct {
	NumFolders uint32
	NumFiles   uint32
}

func (m *SharedFoldersFiles) Code() uint32 { return CodeSharedFoldersFiles }
func (m *SharedFoldersFiles) Pack() ([]byte, error) {
	w := NewWriter(8)
	w.WriteUint32(m.NumFolders)
	w.WriteUint32(m.NumFiles)
	return w.Bytes(), nil
}

// GetUserStats requests or receives a user's upload/share stats (code 36).
type GetUserStats struct {
	Username string
	Stats    UserStats
}

func (m *GetUserStats) Code() uint32 { return CodeGetUserStats }
func (m *GetUserStats) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

func unpackGetUserStats(r *Reader) (*GetUserStats, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	speed, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	upNum, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	unk, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	nFiles, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	nFolders, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	return &GetUserStats{
		Username: user,
		Stats: UserStats{
			Username:     user,
			UploadSpeed:  speed,
			UploadNumber: upNum,
			Unknown:      unk,
			NumFiles:     nFiles,
			NumFolders:   nFolders,
		},
	}, nil
}

// UploadSlotsFull (code 40, obsolete).
type UploadSlotsFull struct {
	SlotsFull uint32
	Username  string
}

func (m *UploadSlotsFull) Code() uint32 { return CodeUploadSlotsFull }
func (m *UploadSlotsFull) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.SlotsFull)
	return w.Bytes(), nil
}

// Relogged notifies that another client logged in with our username (code 41).
type Relogged struct{}

func (m *Relogged) Code() uint32          { return CodeRelogged }
func (m *Relogged) Pack() ([]byte, error) { return nil, errors.New("slsk: Relogged is server-only") }

// UserSearch searches a specific user's shares (code 42).
type UserSearch struct {
	Username   string
	Token      uint32
	SearchTerm string
}

func (m *UserSearch) Code() uint32 { return CodeUserSearch }
func (m *UserSearch) Pack() ([]byte, error) {
	w := NewWriter(12 + len(m.Username) + len(m.SearchTerm))
	w.WriteString(m.Username)
	w.WriteUint32(m.Token)
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

// SimilarRecommendations (code 50, obsolete).
type SimilarRecommendations struct {
	Recommendation string
	Similar        []string
}

func (m *SimilarRecommendations) Code() uint32 { return CodeSimilarRecommendations }
func (m *SimilarRecommendations) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Recommendation))
	w.WriteString(m.Recommendation)
	return w.Bytes(), nil
}

// AddThingILike adds a liked item (code 51).
type AddThingILike struct{ Item string }

func (m *AddThingILike) Code() uint32 { return CodeAddThingILike }
func (m *AddThingILike) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Item))
	w.WriteString(m.Item)
	return w.Bytes(), nil
}

// RemoveThingILike removes a liked item (code 52).
type RemoveThingILike struct{ Item string }

func (m *RemoveThingILike) Code() uint32 { return CodeRemoveThingILike }
func (m *RemoveThingILike) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Item))
	w.WriteString(m.Item)
	return w.Bytes(), nil
}

// Recommendations requests or receives personal recommendations (code 54).
type Recommendations struct {
	Recommendations   []Recommendation
	Unrecommendations []Recommendation
}

func (m *Recommendations) Code() uint32          { return CodeRecommendations }
func (m *Recommendations) Pack() ([]byte, error) { return nil, nil }

// MyRecommendations (code 55, obsolete).
type MyRecommendations struct{ Items []string }

func (m *MyRecommendations) Code() uint32          { return CodeMyRecommendations }
func (m *MyRecommendations) Pack() ([]byte, error) { return nil, nil }

// GlobalRecommendations requests or receives global recommendations (code 56).
type GlobalRecommendations struct {
	Recommendations   []Recommendation
	Unrecommendations []Recommendation
}

func (m *GlobalRecommendations) Code() uint32          { return CodeGlobalRecommendations }
func (m *GlobalRecommendations) Pack() ([]byte, error) { return nil, nil }

// UserInterests requests or receives a user's likes/hates (code 57).
type UserInterests struct {
	Username string
	Likes    []string
	Hates    []string
}

func (m *UserInterests) Code() uint32 { return CodeUserInterests }
func (m *UserInterests) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

// AdminCommand (code 58, obsolete).
type AdminCommand struct {
	Command string
	Args    []string
}

func (m *AdminCommand) Code() uint32 { return CodeAdminCommand }
func (m *AdminCommand) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Command))
	w.WriteString(m.Command)
	w.WriteStrings(m.Args)
	return w.Bytes(), nil
}

// PlaceInLineRequest (code 59, obsolete).
type PlaceInLineRequest struct {
	Username string
	Token    uint32
}

func (m *PlaceInLineRequest) Code() uint32 { return CodePlaceInLineRequest }
func (m *PlaceInLineRequest) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Username))
	w.WriteString(m.Username)
	w.WriteUint32(m.Token)
	return w.Bytes(), nil
}

// PlaceInLineResponse (code 60, obsolete).
type PlaceInLineResponse struct {
	Username string
	Token    uint32
	Place    uint32
}

func (m *PlaceInLineResponse) Code() uint32 { return CodePlaceInLineResponse }
func (m *PlaceInLineResponse) Pack() ([]byte, error) {
	w := NewWriter(12 + len(m.Username))
	w.WriteString(m.Username)
	w.WriteUint32(m.Token)
	w.WriteUint32(m.Place)
	return w.Bytes(), nil
}

// RoomAdded (code 62, obsolete) / RoomRemoved (code 63, obsolete).
type RoomAdded struct{ RoomName string }

func (m *RoomAdded) Code() uint32          { return CodeRoomAdded }
func (m *RoomAdded) Pack() ([]byte, error) { return nil, errors.New("slsk: RoomAdded is server-only") }

type RoomRemoved struct{ RoomName string }

func (m *RoomRemoved) Code() uint32 { return CodeRoomRemoved }
func (m *RoomRemoved) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomRemoved is server-only")
}

// RoomList requests or receives the server room list (code 64).
type RoomList struct {
	Rooms         []RoomStats
	RoomsOwner    []RoomStats
	RoomsMember   []RoomStats
	RoomsOperator []string
}

func (m *RoomList) Code() uint32          { return CodeRoomList }
func (m *RoomList) Pack() ([]byte, error) { return nil, nil }

func unpackRoomList(r *Reader) (*RoomList, error) {
	rooms, err := r.readRoomStatsList()
	if err != nil {
		return nil, err
	}
	owner, err := r.readRoomStatsList()
	if err != nil {
		return nil, err
	}
	member, err := r.readRoomStatsList()
	if err != nil {
		return nil, err
	}
	ops, err := r.ReadStrings()
	if err != nil {
		return nil, err
	}
	return &RoomList{
		Rooms:         rooms,
		RoomsOwner:    owner,
		RoomsMember:   member,
		RoomsOperator: ops,
	}, nil
}

// ExactFileSearch (code 65, obsolete).
type ExactFileSearch struct {
	Token      uint32
	FilePath   string
	FolderPath string
	FileSize   uint64
	Checksum   uint32
	Unknown    uint8
	Username   string
}

func (m *ExactFileSearch) Code() uint32 { return CodeExactFileSearch }
func (m *ExactFileSearch) Pack() ([]byte, error) {
	w := NewWriter(25 + len(m.FilePath) + len(m.FolderPath))
	w.WriteUint32(m.Token)
	w.WriteString(m.FilePath)
	w.WriteString(m.FolderPath)
	w.WriteUint64(m.FileSize)
	w.WriteUint32(m.Checksum)
	w.WriteUint8(m.Unknown)
	return w.Bytes(), nil
}

func unpackExactFileSearch(r *Reader) (*ExactFileSearch, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	tok, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	fp, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	dir, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	sz, err := r.ReadUint64()
	if err != nil {
		return nil, err
	}
	csum, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	return &ExactFileSearch{
		Username:   user,
		Token:      tok,
		FilePath:   fp,
		FolderPath: dir,
		FileSize:   sz,
		Checksum:   csum,
	}, nil
}

// AdminMessage carries a global message from the server admin (code 66).
type AdminMessage struct{ Message string }

func (m *AdminMessage) Code() uint32 { return CodeAdminMessage }
func (m *AdminMessage) Pack() ([]byte, error) {
	return nil, errors.New("slsk: AdminMessage is server-only")
}

// GlobalUserList (code 67, obsolete).
type GlobalUserList struct{ Users []UserStats }

func (m *GlobalUserList) Code() uint32          { return CodeGlobalUserList }
func (m *GlobalUserList) Pack() ([]byte, error) { return nil, nil }

// TunneledMessage (code 68, obsolete).
type TunneledMessage struct {
	Username string
	Token    uint32
	MsgCode  uint32
	Message  string
	Addr     netip.AddrPort
}

func (m *TunneledMessage) Code() uint32 { return CodeTunneledMessage }
func (m *TunneledMessage) Pack() ([]byte, error) {
	w := NewWriter(16 + len(m.Username) + len(m.Message))
	w.WriteString(m.Username)
	w.WriteUint32(m.Token)
	w.WriteUint32(m.MsgCode)
	w.WriteString(m.Message)
	return w.Bytes(), nil
}

func unpackTunneledMessage(r *Reader) (*TunneledMessage, error) {
	user, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	code, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	tok, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	ip, err := r.ReadIP()
	if err != nil {
		return nil, err
	}
	port, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	msg, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	return &TunneledMessage{
		Username: user,
		MsgCode:  code,
		Token:    tok,
		Addr:     netip.AddrPortFrom(ip, uint16(port)),
		Message:  msg,
	}, nil
}

// PrivilegedUsers delivers the list of privileged (donating) users (code 69).
type PrivilegedUsers struct{ Usernames []string }

func (m *PrivilegedUsers) Code() uint32 { return CodePrivilegedUsers }
func (m *PrivilegedUsers) Pack() ([]byte, error) {
	return nil, errors.New("slsk: PrivilegedUsers is server-only")
}

// HaveNoParent informs the server whether we need a distributed parent (code 71).
type HaveNoParent struct{ NoParent bool }

func (m *HaveNoParent) Code() uint32 { return CodeHaveNoParent }
func (m *HaveNoParent) Pack() ([]byte, error) {
	w := NewWriter(1)
	w.WriteBool(m.NoParent)
	return w.Bytes(), nil
}

// ParentIP (code 73, deprecated).
type ParentIP struct{ IP netip.Addr }

func (m *ParentIP) Code() uint32 { return CodeParentIP }
func (m *ParentIP) Pack() ([]byte, error) {
	w := NewWriter(4)
	if err := w.WriteIP(m.IP); err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

// ParentMinSpeed delivers minimum upload speed required to be a distributed parent (code 83).
type ParentMinSpeed struct{ Speed uint32 }

func (m *ParentMinSpeed) Code() uint32 { return CodeParentMinSpeed }
func (m *ParentMinSpeed) Pack() ([]byte, error) {
	return nil, errors.New("slsk: ParentMinSpeed is server-only")
}

// ParentSpeedRatio delivers speed ratio controlling max distributed children (code 84).
type ParentSpeedRatio struct{ Ratio uint32 }

func (m *ParentSpeedRatio) Code() uint32 { return CodeParentSpeedRatio }
func (m *ParentSpeedRatio) Pack() ([]byte, error) {
	return nil, errors.New("slsk: ParentSpeedRatio is server-only")
}

// Obsolete server distributed config messages (codes 86, 87, 88, 90, 91).
type ParentInactivityTimeout struct{ Seconds uint32 }

func (m *ParentInactivityTimeout) Code() uint32 { return CodeParentInactivityTimeout }
func (m *ParentInactivityTimeout) Pack() ([]byte, error) {
	return nil, errors.New("slsk: ParentInactivityTimeout is server-only")
}

type SearchInactivityTimeout struct{ Seconds uint32 }

func (m *SearchInactivityTimeout) Code() uint32 { return CodeSearchInactivityTimeout }
func (m *SearchInactivityTimeout) Pack() ([]byte, error) {
	return nil, errors.New("slsk: SearchInactivityTimeout is server-only")
}

type MinParentsInCache struct{ Number uint32 }

func (m *MinParentsInCache) Code() uint32 { return CodeMinParentsInCache }
func (m *MinParentsInCache) Pack() ([]byte, error) {
	return nil, errors.New("slsk: MinParentsInCache is server-only")
}

type DistribPingInterval struct{ Seconds uint32 }

func (m *DistribPingInterval) Code() uint32 { return CodeDistribPingInterval }
func (m *DistribPingInterval) Pack() ([]byte, error) {
	return nil, errors.New("slsk: DistribPingInterval is server-only")
}

type AddToPrivileged struct{ Username string }

func (m *AddToPrivileged) Code() uint32 { return CodeAddToPrivileged }
func (m *AddToPrivileged) Pack() ([]byte, error) {
	return nil, errors.New("slsk: AddToPrivileged is server-only")
}

// CheckPrivileges queries or receives remaining privilege seconds (code 92).
type CheckPrivileges struct{ Seconds uint32 }

func (m *CheckPrivileges) Code() uint32          { return CodeCheckPrivileges }
func (m *CheckPrivileges) Pack() ([]byte, error) { return nil, nil }

// EmbeddedMessage wraps an embedded distributed message sent by the server to branch roots (code 93).
type EmbeddedMessage struct {
	DistribCode    uint8
	DistribMessage []byte
}

func (m *EmbeddedMessage) Code() uint32 { return CodeEmbeddedMessage }
func (m *EmbeddedMessage) Pack() ([]byte, error) {
	return nil, errors.New("slsk: EmbeddedMessage is server-only")
}

// AcceptChildren informs the server whether we accept distributed child peers (code 100).
type AcceptChildren struct{ Accept bool }

func (m *AcceptChildren) Code() uint32 { return CodeAcceptChildren }
func (m *AcceptChildren) Pack() ([]byte, error) {
	w := NewWriter(1)
	w.WriteBool(m.Accept)
	return w.Bytes(), nil
}

// PossibleParents delivers up to 10 candidate distributed parents (code 102).
type PossibleParents struct{ Candidates []ParentCandidate }

func (m *PossibleParents) Code() uint32 { return CodePossibleParents }
func (m *PossibleParents) Pack() ([]byte, error) {
	return nil, errors.New("slsk: PossibleParents is server-only")
}

func unpackPossibleParents(r *Reader) (*PossibleParents, error) {
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*12 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	candidates := make([]ParentCandidate, count)
	for i := range candidates {
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		ip, err := r.ReadIP()
		if err != nil {
			return nil, err
		}
		port, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		candidates[i] = ParentCandidate{
			Username: user,
			Addr:     netip.AddrPortFrom(ip, uint16(port)),
		}
	}
	return &PossibleParents{Candidates: candidates}, nil
}

// WishlistSearch issues a wishlist search query (code 103).
type WishlistSearch struct {
	Token      uint32
	SearchTerm string
}

func (m *WishlistSearch) Code() uint32 { return CodeWishlistSearch }
func (m *WishlistSearch) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.SearchTerm))
	w.WriteUint32(m.Token)
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

// WishlistInterval delivers the server's wishlist search interval in seconds (code 104).
type WishlistInterval struct{ Seconds uint32 }

func (m *WishlistInterval) Code() uint32 { return CodeWishlistInterval }
func (m *WishlistInterval) Pack() ([]byte, error) {
	return nil, errors.New("slsk: WishlistInterval is server-only")
}

// SimilarUsers requests or receives similar users (code 110).
type SimilarUsers struct{ Users []SimilarUser }

func (m *SimilarUsers) Code() uint32          { return CodeSimilarUsers }
func (m *SimilarUsers) Pack() ([]byte, error) { return nil, nil }

// ItemRecommendations requests or receives recommendations for an item (code 111).
type ItemRecommendations struct {
	Item              string
	Recommendations   []Recommendation
	Unrecommendations []Recommendation
}

func (m *ItemRecommendations) Code() uint32 { return CodeItemRecommendations }
func (m *ItemRecommendations) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Item))
	w.WriteString(m.Item)
	return w.Bytes(), nil
}

// ItemSimilarUsers requests or receives similar users for an item (code 112).
type ItemSimilarUsers struct {
	Item  string
	Users []SimilarUser
}

func (m *ItemSimilarUsers) Code() uint32 { return CodeItemSimilarUsers }
func (m *ItemSimilarUsers) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Item))
	w.WriteString(m.Item)
	return w.Bytes(), nil
}

// RoomTickers delivers all tickers for a room (code 113).
type RoomTickers struct {
	RoomName string
	Tickers  []RoomTicker
}

func (m *RoomTickers) Code() uint32 { return CodeRoomTickers }
func (m *RoomTickers) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomTickers is server-only")
}

// RoomTickerAdded delivers a new ticker in a room (code 114).
type RoomTickerAdded struct {
	RoomName string
	Ticker   RoomTicker
}

func (m *RoomTickerAdded) Code() uint32 { return CodeRoomTickerAdded }
func (m *RoomTickerAdded) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomTickerAdded is server-only")
}

// RoomTickerRemoved notifies that a ticker was removed in a room (code 115).
type RoomTickerRemoved struct {
	RoomName string
	Username string
}

func (m *RoomTickerRemoved) Code() uint32 { return CodeRoomTickerRemoved }
func (m *RoomTickerRemoved) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomTickerRemoved is server-only")
}

// SetRoomTicker sets or clears our ticker in a chatroom (code 116).
type SetRoomTicker struct {
	RoomName string
	Message  string
}

func (m *SetRoomTicker) Code() uint32 { return CodeSetRoomTicker }
func (m *SetRoomTicker) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.RoomName) + len(m.Message))
	w.WriteString(m.RoomName)
	w.WriteString(m.Message)
	return w.Bytes(), nil
}

// AddThingIHate / RemoveThingIHate (codes 117, 118).
type AddThingIHate struct{ Item string }

func (m *AddThingIHate) Code() uint32 { return CodeAddThingIHate }
func (m *AddThingIHate) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Item))
	w.WriteString(m.Item)
	return w.Bytes(), nil
}

type RemoveThingIHate struct{ Item string }

func (m *RemoveThingIHate) Code() uint32 { return CodeRemoveThingIHate }
func (m *RemoveThingIHate) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Item))
	w.WriteString(m.Item)
	return w.Bytes(), nil
}

// RoomSearch searches files shared by users in a chatroom (code 120).
type RoomSearch struct {
	RoomName   string
	Token      uint32
	SearchTerm string
}

func (m *RoomSearch) Code() uint32 { return CodeRoomSearch }
func (m *RoomSearch) Pack() ([]byte, error) {
	w := NewWriter(12 + len(m.RoomName) + len(m.SearchTerm))
	w.WriteString(m.RoomName)
	w.WriteUint32(m.Token)
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

// SendUploadSpeed reports our upload speed after completing an upload (code 121).
type SendUploadSpeed struct{ Speed uint32 }

func (m *SendUploadSpeed) Code() uint32 { return CodeSendUploadSpeed }
func (m *SendUploadSpeed) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.Speed)
	return w.Bytes(), nil
}

// UserPrivileged (code 122, deprecated).
type UserPrivileged struct {
	Username   string
	Privileged bool
}

func (m *UserPrivileged) Code() uint32 { return CodeUserPrivileged }
func (m *UserPrivileged) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

// GivePrivileges gifts privilege days to another user (code 123).
type GivePrivileges struct {
	Username string
	Days     uint32
}

func (m *GivePrivileges) Code() uint32 { return CodeGivePrivileges }
func (m *GivePrivileges) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Username))
	w.WriteString(m.Username)
	w.WriteUint32(m.Days)
	return w.Bytes(), nil
}

// NotifyPrivileges (code 124, deprecated) / AckNotifyPrivileges (code 125, deprecated).
type NotifyPrivileges struct {
	Token    uint32
	Username string
}

func (m *NotifyPrivileges) Code() uint32 { return CodeNotifyPrivileges }
func (m *NotifyPrivileges) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Username))
	w.WriteUint32(m.Token)
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

type AckNotifyPrivileges struct{ Token uint32 }

func (m *AckNotifyPrivileges) Code() uint32 { return CodeAckNotifyPrivileges }
func (m *AckNotifyPrivileges) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.Token)
	return w.Bytes(), nil
}

// BranchLevel reports our distributed branch level to the server (code 126).
type BranchLevel struct{ Level uint32 }

func (m *BranchLevel) Code() uint32 { return CodeBranchLevel }
func (m *BranchLevel) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.Level)
	return w.Bytes(), nil
}

// BranchRoot reports our distributed branch root username to the server (code 127).
type BranchRoot struct{ Username string }

func (m *BranchRoot) Code() uint32 { return CodeBranchRoot }
func (m *BranchRoot) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Username))
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

// ChildDepth (code 129, obsolete).
type ChildDepth struct{ Depth uint32 }

func (m *ChildDepth) Code() uint32 { return CodeChildDepth }
func (m *ChildDepth) Pack() ([]byte, error) {
	w := NewWriter(4)
	w.WriteUint32(m.Depth)
	return w.Bytes(), nil
}

// ResetDistributed asks us to drop parent/children and re-join distributed tree (code 130).
type ResetDistributed struct{}

func (m *ResetDistributed) Code() uint32 { return CodeResetDistributed }
func (m *ResetDistributed) Pack() ([]byte, error) {
	return nil, errors.New("slsk: ResetDistributed is server-only")
}

// Private room management messages (codes 133-148).
type RoomMembers struct {
	RoomName string
	Members  []string
}

func (m *RoomMembers) Code() uint32 { return CodeRoomMembers }
func (m *RoomMembers) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomMembers is server-only")
}

type AddRoomMember struct {
	RoomName string
	Username string
}

func (m *AddRoomMember) Code() uint32 { return CodeAddRoomMember }
func (m *AddRoomMember) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.RoomName) + len(m.Username))
	w.WriteString(m.RoomName)
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

type RemoveRoomMember struct {
	RoomName string
	Username string
}

func (m *RemoveRoomMember) Code() uint32 { return CodeRemoveRoomMember }
func (m *RemoveRoomMember) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.RoomName) + len(m.Username))
	w.WriteString(m.RoomName)
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

type CancelRoomMembership struct{ RoomName string }

func (m *CancelRoomMembership) Code() uint32 { return CodeCancelRoomMembership }
func (m *CancelRoomMembership) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.RoomName))
	w.WriteString(m.RoomName)
	return w.Bytes(), nil
}

type CancelRoomOwnership struct{ RoomName string }

func (m *CancelRoomOwnership) Code() uint32 { return CodeCancelRoomOwnership }
func (m *CancelRoomOwnership) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.RoomName))
	w.WriteString(m.RoomName)
	return w.Bytes(), nil
}

type RoomSomething struct{ RoomName string }

func (m *RoomSomething) Code() uint32 { return CodeRoomSomething }
func (m *RoomSomething) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.RoomName))
	w.WriteString(m.RoomName)
	return w.Bytes(), nil
}

type RoomMembershipGranted struct{ RoomName string }

func (m *RoomMembershipGranted) Code() uint32 { return CodeRoomMembershipGranted }
func (m *RoomMembershipGranted) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomMembershipGranted is server-only")
}

type RoomMembershipRevoked struct{ RoomName string }

func (m *RoomMembershipRevoked) Code() uint32 { return CodeRoomMembershipRevoked }
func (m *RoomMembershipRevoked) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomMembershipRevoked is server-only")
}

type EnableRoomInvitations struct{ Enable bool }

func (m *EnableRoomInvitations) Code() uint32 { return CodeEnableRoomInvitations }
func (m *EnableRoomInvitations) Pack() ([]byte, error) {
	w := NewWriter(1)
	w.WriteBool(m.Enable)
	return w.Bytes(), nil
}

type ChangePassword struct{ Password string }

func (m *ChangePassword) Code() uint32 { return CodeChangePassword }
func (m *ChangePassword) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.Password))
	w.WriteString(m.Password)
	return w.Bytes(), nil
}

type AddRoomOperator struct {
	RoomName string
	Username string
}

func (m *AddRoomOperator) Code() uint32 { return CodeAddRoomOperator }
func (m *AddRoomOperator) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.RoomName) + len(m.Username))
	w.WriteString(m.RoomName)
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

type RemoveRoomOperator struct {
	RoomName string
	Username string
}

func (m *RemoveRoomOperator) Code() uint32 { return CodeRemoveRoomOperator }
func (m *RemoveRoomOperator) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.RoomName) + len(m.Username))
	w.WriteString(m.RoomName)
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

type RoomOperatorshipGranted struct{ RoomName string }

func (m *RoomOperatorshipGranted) Code() uint32 { return CodeRoomOperatorshipGranted }
func (m *RoomOperatorshipGranted) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomOperatorshipGranted is server-only")
}

type RoomOperatorshipRevoked struct{ RoomName string }

func (m *RoomOperatorshipRevoked) Code() uint32 { return CodeRoomOperatorshipRevoked }
func (m *RoomOperatorshipRevoked) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.RoomName))
	w.WriteString(m.RoomName)
	return w.Bytes(), nil
}

type RoomOperators struct {
	RoomName  string
	Operators []string
}

func (m *RoomOperators) Code() uint32 { return CodeRoomOperators }
func (m *RoomOperators) Pack() ([]byte, error) {
	return nil, errors.New("slsk: RoomOperators is server-only")
}

// MessageUsers broadcasts a private message to multiple online users (code 149).
type MessageUsers struct {
	Usernames []string
	Message   string
}

func (m *MessageUsers) Code() uint32 { return CodeMessageUsers }
func (m *MessageUsers) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Message))
	w.WriteStrings(m.Usernames)
	w.WriteString(m.Message)
	return w.Bytes(), nil
}

// JoinGlobalRoom / LeaveGlobalRoom / GlobalRoomMessage (codes 150-152).
type JoinGlobalRoom struct{}

func (m *JoinGlobalRoom) Code() uint32          { return CodeJoinGlobalRoom }
func (m *JoinGlobalRoom) Pack() ([]byte, error) { return nil, nil }

type LeaveGlobalRoom struct{}

func (m *LeaveGlobalRoom) Code() uint32          { return CodeLeaveGlobalRoom }
func (m *LeaveGlobalRoom) Pack() ([]byte, error) { return nil, nil }

type GlobalRoomMessage struct {
	RoomName string
	Username string
	Message  string
}

func (m *GlobalRoomMessage) Code() uint32 { return CodeGlobalRoomMessage }
func (m *GlobalRoomMessage) Pack() ([]byte, error) {
	return nil, errors.New("slsk: GlobalRoomMessage is server-only")
}

// RelatedSearch (code 153, obsolete).
type RelatedSearch struct {
	SearchTerm   string
	RelatedTerms []RelatedSearchTerm
}

func (m *RelatedSearch) Code() uint32 { return CodeRelatedSearch }
func (m *RelatedSearch) Pack() ([]byte, error) {
	w := NewWriter(4 + len(m.SearchTerm))
	w.WriteString(m.SearchTerm)
	return w.Bytes(), nil
}

// ExcludedSearchPhrases delivers server-forbidden search phrases (code 160).
type ExcludedSearchPhrases struct{ Phrases []string }

func (m *ExcludedSearchPhrases) Code() uint32 { return CodeExcludedSearchPhrases }
func (m *ExcludedSearchPhrases) Pack() ([]byte, error) {
	return nil, errors.New("slsk: ExcludedSearchPhrases is server-only")
}

// CantConnectToPeer notifies that an indirect ConnectToPeer failed (code 1001).
type CantConnectToPeer struct {
	Token    uint32
	Username string // populated on pack only
}

func (m *CantConnectToPeer) Code() uint32 { return CodeCantConnectToPeer }
func (m *CantConnectToPeer) Pack() ([]byte, error) {
	w := NewWriter(8 + len(m.Username))
	w.WriteUint32(m.Token)
	w.WriteString(m.Username)
	return w.Bytes(), nil
}

// CantCreateRoom notifies that room creation failed (code 1003).
type CantCreateRoom struct{ RoomName string }

func (m *CantCreateRoom) Code() uint32 { return CodeCantCreateRoom }
func (m *CantCreateRoom) Pack() ([]byte, error) {
	return nil, errors.New("slsk: CantCreateRoom is server-only")
}

// UnpackServerMessage decodes a server wire payload by message code.
// Unknown codes return (nil, nil) so callers can safely ignore future extensions.
func UnpackServerMessage(code uint32, payload []byte) (ServerMessage, error) {
	r := NewReader(payload)
	switch code {
	case CodeLogin:
		return unpackLogin(r)
	case CodeGetPeerAddress:
		return unpackGetPeerAddress(r)
	case CodeWatchUser:
		return unpackWatchUser(r)
	case CodeGetUserStatus:
		return unpackGetUserStatus(r)
	case CodeIgnoreUser:
		u, err := r.ReadString()
		return &IgnoreUser{Username: u}, err
	case CodeUnignoreUser:
		u, err := r.ReadString()
		return &UnignoreUser{Username: u}, err
	case CodeSayChatroom:
		return unpackSayChatroom(r)
	case CodeJoinRoom:
		return unpackJoinRoom(r)
	case CodeLeaveRoom:
		room, err := r.ReadString()
		return &LeaveRoom{RoomName: room}, err
	case CodeUserJoinedRoom:
		return unpackUserJoinedRoom(r)
	case CodeUserLeftRoom:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		return &UserLeftRoom{RoomName: room, Username: user}, err
	case CodeConnectToPeer:
		return unpackConnectToPeer(r)
	case CodeMessageUser:
		return unpackMessageUser(r)
	case CodeFileSearch:
		return unpackFileSearch(r)
	case CodeServerPing:
		return &ServerPing{}, nil
	case CodeSendConnectToken:
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		tok, err := r.ReadUint32()
		return &SendConnectToken{Username: user, Token: tok}, err
	case CodeGetUserStats:
		return unpackGetUserStats(r)
	case CodeUploadSlotsFull:
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		sf, err := r.ReadUint32()
		return &UploadSlotsFull{Username: user, SlotsFull: sf}, err
	case CodeRelogged:
		return &Relogged{}, nil
	case CodeSimilarRecommendations:
		rec, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		sim, err := r.ReadStrings()
		return &SimilarRecommendations{Recommendation: rec, Similar: sim}, err
	case CodeRecommendations:
		recs, unrecs, err := r.readRecommendations()
		return &Recommendations{Recommendations: recs, Unrecommendations: unrecs}, err
	case CodeMyRecommendations:
		items, err := r.ReadStrings()
		return &MyRecommendations{Items: items}, err
	case CodeGlobalRecommendations:
		recs, unrecs, err := r.readRecommendations()
		return &GlobalRecommendations{Recommendations: recs, Unrecommendations: unrecs}, err
	case CodeUserInterests:
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		likes, err := r.ReadStrings()
		if err != nil {
			return nil, err
		}
		hates, err := r.ReadStrings()
		return &UserInterests{Username: user, Likes: likes, Hates: hates}, err
	case CodePlaceInLineRequest:
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		tok, err := r.ReadUint32()
		return &PlaceInLineRequest{Username: user, Token: tok}, err
	case CodePlaceInLineResponse:
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		tok, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		place, err := r.ReadUint32()
		return &PlaceInLineResponse{Username: user, Token: tok, Place: place}, err
	case CodeRoomAdded:
		room, err := r.ReadString()
		return &RoomAdded{RoomName: room}, err
	case CodeRoomRemoved:
		room, err := r.ReadString()
		return &RoomRemoved{RoomName: room}, err
	case CodeRoomList:
		return unpackRoomList(r)
	case CodeExactFileSearch:
		return unpackExactFileSearch(r)
	case CodeAdminMessage:
		msg, err := r.ReadString()
		return &AdminMessage{Message: msg}, err
	case CodeGlobalUserList:
		users, err := r.readUserStatsList()
		return &GlobalUserList{Users: users}, err
	case CodeTunneledMessage:
		return unpackTunneledMessage(r)
	case CodePrivilegedUsers:
		users, err := r.ReadStrings()
		return &PrivilegedUsers{Usernames: users}, err
	case CodeParentMinSpeed:
		s, err := r.ReadUint32()
		return &ParentMinSpeed{Speed: s}, err
	case CodeParentSpeedRatio:
		ratio, err := r.ReadUint32()
		return &ParentSpeedRatio{Ratio: ratio}, err
	case CodeParentInactivityTimeout:
		sec, err := r.ReadUint32()
		return &ParentInactivityTimeout{Seconds: sec}, err
	case CodeSearchInactivityTimeout:
		sec, err := r.ReadUint32()
		return &SearchInactivityTimeout{Seconds: sec}, err
	case CodeMinParentsInCache:
		n, err := r.ReadUint32()
		return &MinParentsInCache{Number: n}, err
	case CodeDistribPingInterval:
		sec, err := r.ReadUint32()
		return &DistribPingInterval{Seconds: sec}, err
	case CodeAddToPrivileged:
		user, err := r.ReadString()
		return &AddToPrivileged{Username: user}, err
	case CodeCheckPrivileges:
		sec, err := r.ReadUint32()
		return &CheckPrivileges{Seconds: sec}, err
	case CodeEmbeddedMessage:
		dc, err := r.ReadUint8()
		if err != nil {
			return nil, err
		}
		rem := make([]byte, r.Remaining())
		copy(rem, r.RemainingBytes())
		return &EmbeddedMessage{DistribCode: dc, DistribMessage: rem}, nil
	case CodePossibleParents:
		return unpackPossibleParents(r)
	case CodeWishlistInterval:
		sec, err := r.ReadUint32()
		return &WishlistInterval{Seconds: sec}, err
	case CodeSimilarUsers:
		return unpackSimilarUsers(r)
	case CodeItemRecommendations:
		item, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		recs, unrecs, err := r.readRecommendations()
		return &ItemRecommendations{Item: item, Recommendations: recs, Unrecommendations: unrecs}, err
	case CodeItemSimilarUsers:
		return unpackItemSimilarUsers(r)
	case CodeRoomTickers:
		return unpackRoomTickers(r)
	case CodeRoomTickerAdded:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		msg, err := r.ReadString()
		return &RoomTickerAdded{RoomName: room, Ticker: RoomTicker{Username: user, Message: msg}}, err
	case CodeRoomTickerRemoved:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		return &RoomTickerRemoved{RoomName: room, Username: user}, err
	case CodeUserPrivileged:
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		priv, err := r.ReadBool()
		return &UserPrivileged{Username: user, Privileged: priv}, err
	case CodeNotifyPrivileges:
		tok, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		return &NotifyPrivileges{Token: tok, Username: user}, err
	case CodeAckNotifyPrivileges:
		tok, err := r.ReadUint32()
		return &AckNotifyPrivileges{Token: tok}, err
	case CodeResetDistributed:
		return &ResetDistributed{}, nil
	case CodeRoomMembers:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		members, err := r.ReadStrings()
		return &RoomMembers{RoomName: room, Members: members}, err
	case CodeAddRoomMember:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		return &AddRoomMember{RoomName: room, Username: user}, err
	case CodeRemoveRoomMember:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		return &RemoveRoomMember{RoomName: room, Username: user}, err
	case CodeRoomSomething:
		room, err := r.ReadString()
		return &RoomSomething{RoomName: room}, err
	case CodeRoomMembershipGranted:
		room, err := r.ReadString()
		return &RoomMembershipGranted{RoomName: room}, err
	case CodeRoomMembershipRevoked:
		room, err := r.ReadString()
		return &RoomMembershipRevoked{RoomName: room}, err
	case CodeEnableRoomInvitations:
		en, err := r.ReadBool()
		return &EnableRoomInvitations{Enable: en}, err
	case CodeChangePassword:
		pw, err := r.ReadString()
		return &ChangePassword{Password: pw}, err
	case CodeAddRoomOperator:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		return &AddRoomOperator{RoomName: room, Username: user}, err
	case CodeRemoveRoomOperator:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		return &RemoveRoomOperator{RoomName: room, Username: user}, err
	case CodeRoomOperatorshipGranted:
		room, err := r.ReadString()
		return &RoomOperatorshipGranted{RoomName: room}, err
	case CodeRoomOperatorshipRevoked:
		room, err := r.ReadString()
		return &RoomOperatorshipRevoked{RoomName: room}, err
	case CodeRoomOperators:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		ops, err := r.ReadStrings()
		return &RoomOperators{RoomName: room, Operators: ops}, err
	case CodeGlobalRoomMessage:
		room, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		msg, err := r.ReadString()
		return &GlobalRoomMessage{RoomName: room, Username: user, Message: msg}, err
	case CodeRelatedSearch:
		return unpackRelatedSearch(r)
	case CodeExcludedSearchPhrases:
		phrases, err := r.ReadStrings()
		return &ExcludedSearchPhrases{Phrases: phrases}, err
	case CodeCantConnectToPeer:
		tok, err := r.ReadUint32()
		return &CantConnectToPeer{Token: tok}, err
	case CodeCantCreateRoom:
		room, err := r.ReadString()
		return &CantCreateRoom{RoomName: room}, err
	default:
		return nil, nil
	}
}

func unpackSimilarUsers(r *Reader) (*SimilarUsers, error) {
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*8 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	users := make([]SimilarUser, count)
	for i := range users {
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		rating, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		users[i] = SimilarUser{Username: user, Rating: rating}
	}
	if len(users) > 1 {
		slices.SortFunc(users, func(a, b SimilarUser) int {
			if a.Rating > b.Rating {
				return -1
			}
			if a.Rating < b.Rating {
				return 1
			}
			return 0
		})
	}
	return &SimilarUsers{Users: users}, nil
}

func unpackItemSimilarUsers(r *Reader) (*ItemSimilarUsers, error) {
	item, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*4 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	users := make([]SimilarUser, count)
	for i := range users {
		u, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		users[i] = SimilarUser{Username: u}
	}
	return &ItemSimilarUsers{Item: item, Users: users}, nil
}

func unpackRoomTickers(r *Reader) (*RoomTickers, error) {
	room, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*8 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	tickers := make([]RoomTicker, count)
	for i := range tickers {
		user, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		msg, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		tickers[i] = RoomTicker{Username: user, Message: msg}
	}
	return &RoomTickers{RoomName: room, Tickers: tickers}, nil
}

func unpackRelatedSearch(r *Reader) (*RelatedSearch, error) {
	term, err := r.ReadString()
	if err != nil {
		return nil, err
	}
	count, err := r.ReadUint32()
	if err != nil {
		return nil, err
	}
	if uint64(count)*8 > uint64(r.Remaining()) {
		return nil, ErrInvalidCount
	}
	related := make([]RelatedSearchTerm, count)
	for i := range related {
		t, err := r.ReadString()
		if err != nil {
			return nil, err
		}
		score, err := r.ReadUint32()
		if err != nil {
			return nil, err
		}
		related[i] = RelatedSearchTerm{Term: t, Score: score}
	}
	return &RelatedSearch{SearchTerm: term, RelatedTerms: related}, nil
}
