package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/powerstomp/solly/internal/transfers"
)

type transferDirectionInput struct {
	Direction string `path:"direction" enum:"download,upload"`
}

type listTransfersInput struct {
	Direction string `path:"direction" enum:"download,upload"`
	State     string `query:"state" enum:",queued,transferring,paused,completed,errored"`
	User      string `query:"q"`
	Grouped   bool   `query:"grouped"`
	Sort      string `query:"sort" enum:",status,created,recent,user"`
	Dir       string `query:"dir" enum:",asc,desc"`
	Limit     int    `query:"limit" minimum:"0" maximum:"500"`
	Offset    int    `query:"offset" minimum:"0" default:"0"`
}

type listTransfersOutput struct {
	Body struct {
		Items          []transfers.Snapshot          `json:"items"`
		Total          int                           `json:"total"`
		TotalUsers     int                           `json:"total_users"`
		Counts         transfers.TransferStateCounts `json:"counts"`
		DownloadCounts transfers.TransferStateCounts `json:"download_counts"`
		UploadCounts   transfers.TransferStateCounts `json:"upload_counts"`
	}
}

type enqueueDownloadInput struct {
	Body struct {
		Username   string `json:"username" minLength:"1"`
		VirtPath   string `json:"virt_path" minLength:"1"`
		DestSubdir string `json:"dest_subdir,omitempty"`
		Size       uint64 `json:"size,omitempty"`
		Paused     bool   `json:"paused,omitempty"`
	}
}

type transferOutput struct {
	Body transfers.Snapshot
}

type transferIDInput struct {
	Direction string `path:"direction" enum:"download,upload"`
	ID        string `path:"id" minLength:"1"`
}

type deleteTransferInput struct {
	Direction        string `path:"direction" enum:"download,upload"`
	ID               string `path:"id" minLength:"1"`
	DeleteIncomplete bool   `query:"delete_incomplete"`
}

type clearTransfersInput struct {
	Direction string `path:"direction" enum:"download,upload"`
	Body      struct {
		States []string `json:"states,omitempty"`
		User   string   `json:"user,omitempty"`
	}
}

type listRoomsOutput struct {
	Body RoomsSnapshot
}

type roomPathInput struct {
	Room string `path:"room" minLength:"1"`
}

type listRoomMessagesInput struct {
	Room     string `path:"room" minLength:"1"`
	BeforeID int64  `query:"before_id"`
	Limit    int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Offset   int    `query:"offset" minimum:"0" default:"0"`
}

type listChatMessagesOutput struct {
	Body struct {
		Items []ChatMessageDTO `json:"items"`
	}
}

type sayRoomInput struct {
	Room string `path:"room" minLength:"1"`
	Body struct {
		Body string `json:"body" minLength:"1"`
	}
}

type chatMessageOutput struct {
	Body ChatMessageDTO
}

type listPMsInput struct {
	Username string `path:"username" minLength:"1"`
	BeforeID int64  `query:"before_id"`
	Limit    int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Offset   int    `query:"offset" minimum:"0" default:"0"`
}

type sendPMInput struct {
	Username string `path:"username" minLength:"1"`
	Body     struct {
		Body string `json:"body" minLength:"1"`
	}
}

type searchChatInput struct {
	Query   string `query:"q" minLength:"1"`
	Kind    string `query:"kind" enum:",room,pm"`
	Channel string `query:"channel"`
	Limit   int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Offset  int    `query:"offset" minimum:"0" default:"0"`
}

type listPeersInput struct {
	Filter string `query:"filter" enum:",buddy,banned,ignored"`
}

type listPeersOutput struct {
	Body struct {
		Items []PeerDTO `json:"items"`
	}
}

type usernameInput struct {
	Username string `path:"username" minLength:"1"`
}

type peerOutput struct {
	Body PeerDTO
}

type updatePeerInput struct {
	Username string `path:"username" minLength:"1"`
	Body     PeerUpdateRequest
}

func registerTransferRoutes(api huma.API, deps Dependencies) {
	huma.Register(api, huma.Operation{
		OperationID: "list-transfers",
		Method:      http.MethodGet,
		Path:        "/api/v1/transfers/{direction}",
		Summary:     "List downloads or uploads with counts for both directions",
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *listTransfersInput) (*listTransfersOutput, error) {
		return handleListTransfers(ctx, deps.Transfers, parseTransferDirection(in.Direction), in)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "enqueue-download",
		Method:        http.MethodPost,
		Path:          "/api/v1/transfers/download",
		Summary:       "Enqueue a file download from a remote peer",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Transfers"},
	}, func(ctx context.Context, in *enqueueDownloadInput) (*transferOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		snap, err := deps.Transfers.EnqueueDownload(ctx, transfers.DownloadRequest{
			Username:   in.Body.Username,
			VirtPath:   in.Body.VirtPath,
			DestSubdir: in.Body.DestSubdir,
			Size:       in.Body.Size,
			Paused:     in.Body.Paused,
		})
		if err != nil {
			return nil, mapErr(err)
		}
		return &transferOutput{Body: snap}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "pause-transfer",
		Method:      http.MethodPost,
		Path:        "/api/v1/transfers/{direction}/{id}/pause",
		Summary:     "Pause an active or queued transfer",
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *transferIDInput) (*statusMessageOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var err error
		if parseTransferDirection(in.Direction) == transfers.DirUpload {
			err = deps.Transfers.PauseUpload(ctx, in.ID)
		} else {
			err = deps.Transfers.PauseDownload(ctx, in.ID)
		}
		if err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "resume-transfer",
		Method:      http.MethodPost,
		Path:        "/api/v1/transfers/{direction}/{id}/resume",
		Summary:     "Resume a paused transfer",
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *transferIDInput) (*statusMessageOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var err error
		if parseTransferDirection(in.Direction) == transfers.DirUpload {
			err = deps.Transfers.ResumeUpload(ctx, in.ID)
		} else {
			err = deps.Transfers.ResumeDownload(ctx, in.ID)
		}
		if err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "retry-transfer",
		Method:      http.MethodPost,
		Path:        "/api/v1/transfers/{direction}/{id}/retry",
		Summary:     "Retry an errored or paused transfer",
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *transferIDInput) (*statusMessageOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var err error
		if parseTransferDirection(in.Direction) == transfers.DirUpload {
			err = deps.Transfers.RetryUpload(ctx, in.ID)
		} else {
			err = deps.Transfers.RetryDownload(ctx, in.ID)
		}
		if err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "remove-transfer",
		Method:      http.MethodDelete,
		Path:        "/api/v1/transfers/{direction}/{id}",
		Summary:     "Cancel and remove a transfer",
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *deleteTransferInput) (*statusMessageOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var err error
		if parseTransferDirection(in.Direction) == transfers.DirUpload {
			err = deps.Transfers.RemoveUpload(ctx, in.ID)
		} else {
			err = deps.Transfers.RemoveDownload(ctx, in.ID, in.DeleteIncomplete)
		}
		if err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "clear-transfers",
		Method:      http.MethodPost,
		Path:        "/api/v1/transfers/{direction}/clear",
		Summary:     "Clear transfers matching optional states",
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *clearTransfersInput) (*statusMessageOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		states, err := parseTransferStates(in.Body.States)
		if err != nil {
			return nil, mapErr(err)
		}
		if parseTransferDirection(in.Direction) == transfers.DirUpload {
			err = deps.Transfers.ClearUploadsFiltered(ctx, in.Body.User, states...)
		} else {
			err = deps.Transfers.ClearDownloadsFiltered(ctx, in.Body.User, states...)
		}
		if err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})
}

func parseTransferDirection(name string) transfers.Direction {
	if name == "upload" {
		return transfers.DirUpload
	}
	return transfers.DirDownload
}

func registerChatRoutes(api huma.API, deps Dependencies) {
	huma.Register(api, huma.Operation{
		OperationID: "list-rooms",
		Method:      http.MethodGet,
		Path:        "/api/v1/rooms",
		Summary:     "List joined and available Soulseek chatrooms",
		Tags:        []string{"Chat"},
	}, func(ctx context.Context, _ *struct{}) (*listRoomsOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		rooms, err := deps.Chat.ListRooms(ctx)
		if err != nil {
			return nil, mapErr(err)
		}
		if rooms.Joined == nil {
			rooms.Joined = []string{}
		}
		if rooms.Available == nil {
			rooms.Available = []RoomInfo{}
		}
		if rooms.PmPeers == nil {
			rooms.PmPeers = []string{}
		}
		return &listRoomsOutput{Body: rooms}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "join-room",
		Method:      http.MethodPost,
		Path:        "/api/v1/rooms/{room}/join",
		Summary:     "Join a Soulseek chatroom",
		Tags:        []string{"Chat"},
	}, func(ctx context.Context, in *roomPathInput) (*statusMessageOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Chat.JoinRoom(ctx, in.Room); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "leave-room",
		Method:      http.MethodPost,
		Path:        "/api/v1/rooms/{room}/leave",
		Summary:     "Leave a Soulseek chatroom",
		Tags:        []string{"Chat"},
	}, func(ctx context.Context, in *roomPathInput) (*statusMessageOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Chat.LeaveRoom(ctx, in.Room); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-room-messages",
		Method:      http.MethodGet,
		Path:        "/api/v1/rooms/{room}/messages",
		Summary:     "Get paginated chatroom message history",
		Tags:        []string{"Chat"},
	}, func(ctx context.Context, in *listRoomMessagesInput) (*listChatMessagesOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Chat.ListRoomMessages(ctx, in.Room, in.BeforeID, in.Limit, in.Offset)
		if err != nil {
			return nil, mapErr(err)
		}
		if items == nil {
			items = []ChatMessageDTO{}
		}
		out := &listChatMessagesOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "say-room",
		Method:        http.MethodPost,
		Path:          "/api/v1/rooms/{room}/messages",
		Summary:       "Send a message to a Soulseek chatroom",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Chat"},
	}, func(ctx context.Context, in *sayRoomInput) (*chatMessageOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		msg, err := deps.Chat.SayRoom(ctx, in.Room, in.Body.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		return &chatMessageOutput{Body: msg}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-pms",
		Method:      http.MethodGet,
		Path:        "/api/v1/pms/{username}",
		Summary:     "Get paginated private message history with a peer",
		Tags:        []string{"Chat"},
	}, func(ctx context.Context, in *listPMsInput) (*listChatMessagesOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Chat.ListPMs(ctx, in.Username, in.BeforeID, in.Limit, in.Offset)
		if err != nil {
			return nil, mapErr(err)
		}
		if items == nil {
			items = []ChatMessageDTO{}
		}
		out := &listChatMessagesOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "send-pm",
		Method:        http.MethodPost,
		Path:          "/api/v1/pms/{username}",
		Summary:       "Send a private message to a peer",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Chat"},
	}, func(ctx context.Context, in *sendPMInput) (*chatMessageOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		msg, err := deps.Chat.SendPM(ctx, in.Username, in.Body.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		return &chatMessageOutput{Body: msg}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "search-chat",
		Method:      http.MethodGet,
		Path:        "/api/v1/chat/search",
		Summary:     "Full-text search across chatroom and private messages (FTS5)",
		Tags:        []string{"Chat"},
	}, func(ctx context.Context, in *searchChatInput) (*listChatMessagesOutput, error) {
		if deps.Chat == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Chat.SearchMessages(ctx, in.Query, in.Kind, in.Channel, in.Limit, in.Offset)
		if err != nil {
			return nil, mapErr(err)
		}
		if items == nil {
			items = []ChatMessageDTO{}
		}
		out := &listChatMessagesOutput{}
		out.Body.Items = items
		return out, nil
	})
}

func registerPeerRoutes(api huma.API, deps Dependencies) {
	huma.Register(api, huma.Operation{
		OperationID: "list-peers",
		Method:      http.MethodGet,
		Path:        "/api/v1/peers",
		Summary:     "List buddies, banned, ignored, or noted peers",
		Tags:        []string{"Peers"},
	}, func(ctx context.Context, in *listPeersInput) (*listPeersOutput, error) {
		if deps.Peers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		items, err := deps.Peers.ListPeers(ctx, in.Filter)
		if err != nil {
			return nil, mapErr(err)
		}
		if items == nil {
			items = []PeerDTO{}
		}
		out := &listPeersOutput{}
		out.Body.Items = items
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-peer",
		Method:      http.MethodGet,
		Path:        "/api/v1/peers/{username}",
		Summary:     "Get peer relationship flags, note, and live stats",
		Tags:        []string{"Peers"},
	}, func(ctx context.Context, in *usernameInput) (*peerOutput, error) {
		if deps.Peers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		p, err := deps.Peers.GetPeer(ctx, in.Username)
		if err != nil {
			return nil, mapErr(err)
		}
		return &peerOutput{Body: p}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-peer",
		Method:      http.MethodPut,
		Path:        "/api/v1/peers/{username}",
		Summary:     "Update buddy, ban, ignore, or note metadata for a peer",
		Tags:        []string{"Peers"},
	}, func(ctx context.Context, in *updatePeerInput) (*peerOutput, error) {
		if deps.Peers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		p, err := deps.Peers.UpdatePeer(ctx, in.Username, in.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		return &peerOutput{Body: p}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-peer",
		Method:      http.MethodDelete,
		Path:        "/api/v1/peers/{username}",
		Summary:     "Remove a peer record",
		Tags:        []string{"Peers"},
	}, func(ctx context.Context, in *usernameInput) (*statusMessageOutput, error) {
		if deps.Peers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Peers.DeletePeer(ctx, in.Username); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "request-peer-info",
		Method:      http.MethodPost,
		Path:        "/api/v1/peers/{username}/info",
		Summary:     "Request live user info and stats from a peer/server",
		Tags:        []string{"Peers"},
	}, func(ctx context.Context, in *usernameInput) (*peerOutput, error) {
		if deps.Peers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		p, err := deps.Peers.RequestUserInfo(ctx, in.Username)
		if err != nil {
			return nil, mapErr(err)
		}
		return &peerOutput{Body: p}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-peer-picture",
		Method:      http.MethodGet,
		Path:        "/api/v1/peers/{username}/picture",
		Summary:     "Get cached profile picture image bytes for a peer",
		Tags:        []string{"Peers"},
	}, func(ctx context.Context, in *usernameInput) (*huma.StreamResponse, error) {
		if deps.Peers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		data, contentType, err := deps.Peers.GetPeerPicture(ctx, in.Username)
		if err != nil {
			return nil, mapErr(err)
		}
		return &huma.StreamResponse{
			Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", contentType)
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				hctx.SetHeader("Cache-Control", "private, max-age=300")
				_, _ = hctx.BodyWriter().Write(data)
			},
		}, nil
	})
}

func handleListTransfers(
	ctx context.Context,
	mgr *transfers.Manager,
	dir transfers.Direction,
	in *listTransfersInput,
) (*listTransfersOutput, error) {
	if mgr == nil {
		return nil, mapErr(ErrUnavailable)
	}
	var statePtr *transfers.State
	if in.State != "" {
		states, err := parseTransferStates([]string{in.State})
		if err != nil {
			return nil, mapErr(err)
		}
		if len(states) == 1 {
			statePtr = &states[0]
		}
	}
	q := transfers.HistoryQuery{
		State:     statePtr,
		UserQuery: in.User,
		Grouped:   in.Grouped,
		Sort:      in.Sort,
		Dir:       in.Dir,
		Limit:     in.Limit,
		Offset:    in.Offset,
	}
	var (
		page      transfers.HistoryPage
		otherPage transfers.HistoryPage
		err       error
	)
	countQ := transfers.HistoryQuery{
		UserQuery: in.User,
		Grouped:   false,
		Limit:     1,
		Offset:    0,
	}
	if dir == transfers.DirUpload {
		page, err = mgr.QueryUploads(ctx, q)
		if err == nil {
			otherPage, err = mgr.QueryDownloads(ctx, countQ)
		}
	} else {
		page, err = mgr.QueryDownloads(ctx, q)
		if err == nil {
			otherPage, err = mgr.QueryUploads(ctx, countQ)
		}
	}
	if err != nil {
		return nil, mapErr(err)
	}
	if page.Items == nil {
		page.Items = []transfers.Snapshot{}
	}
	out := &listTransfersOutput{}
	out.Body.Items = page.Items
	out.Body.Total = page.Total
	out.Body.TotalUsers = page.TotalUsers
	out.Body.Counts = page.Counts
	if dir == transfers.DirUpload {
		out.Body.UploadCounts = page.Counts
		out.Body.DownloadCounts = otherPage.Counts
	} else {
		out.Body.DownloadCounts = page.Counts
		out.Body.UploadCounts = otherPage.Counts
	}
	return out, nil
}

func parseTransferStates(names []string) ([]transfers.State, error) {
	if len(names) == 0 {
		return nil, nil
	}
	out := make([]transfers.State, 0, len(names))
	for _, name := range names {
		switch name {
		case "queued":
			out = append(out, transfers.StateQueued)
		case "transferring":
			out = append(out, transfers.StateTransferring)
		case "paused":
			out = append(out, transfers.StatePaused)
		case "completed":
			out = append(out, transfers.StateCompleted)
		case "errored":
			out = append(out, transfers.StateErrored)
		default:
			return nil, ErrInvalidInput
		}
	}
	return out, nil
}
