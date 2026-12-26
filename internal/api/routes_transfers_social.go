package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/powerstomp/solly/internal/events"
	"github.com/powerstomp/solly/internal/transfers"
)

type listTransfersInput struct {
	Direction events.TransferDirection `path:"direction" enum:"download,upload"`
	State     events.TransferState     `query:"state" enum:",queued,transferring,paused,completed,errored"`
	User      string                   `query:"q"`
	Grouped   bool                     `query:"grouped"`
	Sort      TransferSort             `query:"sort" enum:",status,created,recent,user"`
	Dir       SortDir                  `query:"dir" enum:",asc,desc"`
	Limit     int                      `query:"limit" minimum:"0" maximum:"500"`
	Offset    int                      `query:"offset" minimum:"0" default:"0"`
}

type listTransfersOutput struct {
	Body struct {
		Items          []transfers.TransferDTO       `json:"items"`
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
		VirtPath   string `json:"virt_path" minLength:"1" doc:"Remote peer virtual path as returned by search or browse endpoints."`
		DestSubdir string `json:"dest_subdir,omitempty" doc:"Optional relative subdirectory inside download_dir (e.g. staging/job-1); parent traversal and absolute paths are rejected."`
		Size       uint64 `json:"size,omitempty" doc:"Expected file size in bytes. Pass size from search/browse hits to enable exact-size completion verification and already-downloaded skipping."`
		Paused     bool   `json:"paused,omitempty"`
	}
}

type transferOutput struct {
	Body transfers.TransferDTO
}

type transferIDInput struct {
	Direction events.TransferDirection `path:"direction" enum:"download,upload"`
	ID        string                   `path:"id" minLength:"1"`
}

type deleteTransferInput struct {
	Direction        events.TransferDirection `path:"direction" enum:"download,upload"`
	ID               string                   `path:"id" minLength:"1"`
	DeleteIncomplete bool                     `query:"delete_incomplete"`
}

type clearTransfersInput struct {
	Direction events.TransferDirection `path:"direction" enum:"download,upload"`
	Body      struct {
		States []events.TransferState `json:"states,omitempty" enum:"queued,transferring,paused,completed,errored"`
		User   string                 `json:"user,omitempty"`
	}
}

type retryErroredInput struct {
	Direction events.TransferDirection `path:"direction" enum:"download,upload"`
	Body      struct {
		User string `json:"user,omitempty"`
	}
}

type retryErroredOutput struct {
	Body struct {
		Retried int `json:"retried"`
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

type chatMessageBody struct {
	Body string `json:"body" minLength:"1"`
}

type sayRoomInput struct {
	Room string `path:"room" minLength:"1"`
	Body chatMessageBody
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
	Body     chatMessageBody
}

type searchChatInput struct {
	Query   string   `query:"q" minLength:"1"`
	Kind    ChatKind `query:"kind" enum:",room,pm"`
	Channel string   `query:"channel"`
	Limit   int      `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Offset  int      `query:"offset" minimum:"0" default:"0"`
}

type listPeersInput struct {
	Filter PeerFilter `query:"filter" enum:",buddy,banned,ignored"`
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
		OperationID: "get-transfer",
		Method:      http.MethodGet,
		Path:        "/api/v1/transfers/{direction}/{id}",
		Summary:     "Get a single download or upload transfer by ID",
		Description: "Checks live in-memory transfers first and falls back to SQLite for evicted completed transfers.",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *transferIDInput) (*transferOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		snap, ok, err := deps.Transfers.GetByDir(ctx, parseTransferDirection(in.Direction), in.ID)
		if err != nil {
			return nil, mapErr(err)
		}
		if !ok {
			return nil, mapErr(transfers.ErrTransferNotFound)
		}
		return &transferOutput{Body: snap}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "enqueue-download",
		Method:        http.MethodPost,
		Path:          "/api/v1/transfers/download",
		Summary:       "Enqueue a file download from a remote peer",
		Description:   "Idempotent on (username, virt_path) while tracked. Always pass size from search/browse hits when available so already-complete files can be skipped and completion is verified against exact byte count.",
		DefaultStatus: http.StatusCreated,
		Errors:        []int{http.StatusBadRequest, http.StatusServiceUnavailable},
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
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable},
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
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable},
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
		Errors:      []int{http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable},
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
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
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
		Errors:      []int{http.StatusBadRequest, http.StatusServiceUnavailable},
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

	huma.Register(api, huma.Operation{
		OperationID: "retry-errored-transfers",
		Method:      http.MethodPost,
		Path:        "/api/v1/transfers/{direction}/retry-errored",
		Summary:     "Retry errored transfers matching optional username filter",
		Errors:      []int{http.StatusServiceUnavailable},
		Tags:        []string{"Transfers"},
	}, func(ctx context.Context, in *retryErroredInput) (*retryErroredOutput, error) {
		if deps.Transfers == nil {
			return nil, mapErr(ErrUnavailable)
		}
		var n int
		if parseTransferDirection(in.Direction) == transfers.DirUpload {
			n = deps.Transfers.RetryErroredUploads(ctx, in.Body.User)
		} else {
			n = deps.Transfers.RetryErroredDownloads(ctx, in.Body.User)
		}
		out := &retryErroredOutput{}
		out.Body.Retried = n
		return out, nil
	})
}

func parseTransferDirection(name events.TransferDirection) transfers.Direction {
	if name == events.TransferDirUpload {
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
		states, err := parseTransferStates([]events.TransferState{in.State})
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
		Sort:      string(in.Sort),
		Dir:       string(in.Dir),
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

func parseTransferStates(names []events.TransferState) ([]transfers.State, error) {
	if len(names) == 0 {
		return nil, nil
	}
	out := make([]transfers.State, 0, len(names))
	for _, name := range names {
		switch name {
		case events.TransferStateQueued:
			out = append(out, transfers.StateQueued)
		case events.TransferStateTransferring:
			out = append(out, transfers.StateTransferring)
		case events.TransferStatePaused:
			out = append(out, transfers.StatePaused)
		case events.TransferStateCompleted:
			out = append(out, transfers.StateCompleted)
		case events.TransferStateErrored:
			out = append(out, transfers.StateErrored)
		default:
			return nil, ErrInvalidInput
		}
	}
	return out, nil
}
