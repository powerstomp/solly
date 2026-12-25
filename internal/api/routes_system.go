package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/events"
)

type healthOutput struct {
	Body struct {
		Status string `json:"status"`
	}
}

type statusOutput struct {
	Body StatusSnapshot
}

type configOutput struct {
	Body ConfigView
}

type updateConfigInput struct {
	Body ConfigUpdateRequest
}

type patchConfigInput struct {
	Body ConfigPatchRequest
}

type uploadProfilePictureInput struct {
	RawBody []byte
}

type sharesOutput struct {
	Body SharesSummary
}

type diagnosticsOutput struct {
	Body RuntimeDiagnosticsDTO
}

type rescanSharesInput struct {
	Body struct {
		Force bool `json:"force,omitempty"`
	}
}

func registerSystemRoutes(api huma.API, deps Dependencies) {
	huma.Register(api, huma.Operation{
		OperationID: "healthz",
		Method:      http.MethodGet,
		Path:        "/healthz",
		Summary:     "Daemon liveness probe",
		Tags:        []string{"System"},
	}, func(_ context.Context, _ *struct{}) (*healthOutput, error) {
		out := &healthOutput{}
		out.Body.Status = "ok"
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-status",
		Method:      http.MethodGet,
		Path:        "/api/v1/status",
		Summary:     "Get daemon connection, share, and transfer status",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*statusOutput, error) {
		var st StatusSnapshot
		if deps.Conn != nil {
			st = deps.Conn.Status(ctx)
		} else {
			st = StatusSnapshot{State: events.ConnDisconnected}
		}
		if deps.Shares != nil && st.SharesCount == 0 {
			sh := deps.Shares.Summary(ctx)
			st.SharesCount = sh.FileCount
			st.SharesScanning = sh.Scanning
		}
		if deps.Transfers != nil {
			ts := deps.Transfers.Stats()
			st.ActiveDownloads = ts.ActiveDownloads
			st.ActiveUploads = ts.ActiveUploads
			st.ErroredDownloads = ts.ErroredDownloads
			st.ErroredUploads = ts.ErroredUploads
			st.DownloadBps = ts.DownloadBps
			st.UploadBps = ts.UploadBps
		}
		return &statusOutput{Body: st}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "connect",
		Method:      http.MethodPost,
		Path:        "/api/v1/connection/connect",
		Summary:     "Connect to the Soulseek server",
		Errors:      []int{http.StatusServiceUnavailable},
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*statusMessageOutput, error) {
		if deps.Conn == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Conn.Connect(ctx); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "disconnect",
		Method:      http.MethodPost,
		Path:        "/api/v1/connection/disconnect",
		Summary:     "Disconnect from the Soulseek server",
		Errors:      []int{http.StatusServiceUnavailable},
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*statusMessageOutput, error) {
		if deps.Conn == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Conn.Disconnect(ctx); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-config",
		Method:      http.MethodGet,
		Path:        "/api/v1/config",
		Summary:     "Get daemon configuration (password redacted)",
		Tags:        []string{"Config"},
	}, func(ctx context.Context, _ *struct{}) (*configOutput, error) {
		if deps.Config == nil {
			return nil, mapErr(ErrUnavailable)
		}
		cfg, err := deps.Config.Get(ctx)
		if err != nil {
			return nil, mapErr(err)
		}
		return &configOutput{Body: redactConfig(cfg)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-config",
		Method:      http.MethodPut,
		Path:        "/api/v1/config",
		Summary:     "Validate, save, and apply full daemon configuration",
		Errors:      []int{http.StatusBadRequest, http.StatusServiceUnavailable},
		Tags:        []string{"Config"},
	}, func(ctx context.Context, in *updateConfigInput) (*configOutput, error) {
		if deps.Config == nil {
			return nil, mapErr(ErrUnavailable)
		}
		cfg, err := deps.Config.Update(ctx, in.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		return &configOutput{Body: redactConfig(cfg)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "patch-config",
		Method:      http.MethodPatch,
		Path:        "/api/v1/config",
		Summary:     "Partially update, save, and apply daemon configuration",
		Errors:      []int{http.StatusBadRequest, http.StatusServiceUnavailable},
		Tags:        []string{"Config"},
	}, func(ctx context.Context, in *patchConfigInput) (*configOutput, error) {
		if deps.Config == nil {
			return nil, mapErr(ErrUnavailable)
		}
		cfg, err := deps.Config.Patch(ctx, in.Body)
		if err != nil {
			return nil, mapErr(err)
		}
		return &configOutput{Body: redactConfig(cfg)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-profile-picture",
		Method:      http.MethodGet,
		Path:        "/api/v1/config/picture",
		Summary:     "Get the daemon's normalized profile picture",
		Errors:      []int{http.StatusNotFound, http.StatusServiceUnavailable},
		Tags:        []string{"Config"},
	}, func(ctx context.Context, _ *struct{}) (*huma.StreamResponse, error) {
		pps, ok := deps.Config.(ProfilePictureService)
		if !ok {
			return nil, mapErr(ErrUnavailable)
		}
		data, contentType, err := pps.GetPicture(ctx)
		if err != nil {
			return nil, mapErr(err)
		}
		return &huma.StreamResponse{
			Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", contentType)
				hctx.SetHeader("X-Content-Type-Options", "nosniff")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; sandbox")
				hctx.SetHeader("Cache-Control", "no-store")
				_, _ = hctx.BodyWriter().Write(data)
			},
		}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:  "upload-profile-picture",
		Method:       http.MethodPost,
		Path:         "/api/v1/config/picture",
		Summary:      "Upload, validate, resize, and store the daemon's profile picture",
		MaxBodyBytes: 8 << 20,
		Errors:       []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusServiceUnavailable},
		Tags:         []string{"Config"},
	}, func(ctx context.Context, in *uploadProfilePictureInput) (*configOutput, error) {
		pps, ok := deps.Config.(ProfilePictureService)
		if !ok {
			return nil, mapErr(ErrUnavailable)
		}
		cfg, err := pps.SetPicture(ctx, in.RawBody)
		if err != nil {
			return nil, mapErr(err)
		}
		return &configOutput{Body: redactConfig(cfg)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-profile-picture",
		Method:      http.MethodDelete,
		Path:        "/api/v1/config/picture",
		Summary:     "Remove the daemon's profile picture",
		Tags:        []string{"Config"},
	}, func(ctx context.Context, _ *struct{}) (*configOutput, error) {
		pps, ok := deps.Config.(ProfilePictureService)
		if !ok {
			return nil, mapErr(ErrUnavailable)
		}
		cfg, err := pps.DeletePicture(ctx)
		if err != nil {
			return nil, mapErr(err)
		}
		return &configOutput{Body: redactConfig(cfg)}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-diagnostics",
		Method:      http.MethodGet,
		Path:        "/api/v1/diagnostics",
		Summary:     "Get daemon runtime, network, search, and cache diagnostics",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*diagnosticsOutput, error) {
		if deps.Diagnostics == nil {
			return nil, mapErr(ErrUnavailable)
		}
		return &diagnosticsOutput{Body: deps.Diagnostics.Runtime(ctx)}, nil
	})
}

func registerShareRoutes(api huma.API, deps Dependencies) {
	huma.Register(api, huma.Operation{
		OperationID: "list-shares",
		Method:      http.MethodGet,
		Path:        "/api/v1/shares",
		Summary:     "List configured share roots and catalog summary",
		Tags:        []string{"Shares"},
	}, func(ctx context.Context, _ *struct{}) (*sharesOutput, error) {
		if deps.Shares == nil {
			return nil, mapErr(ErrUnavailable)
		}
		summary := deps.Shares.Summary(ctx)
		return &sharesOutput{Body: summary}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "rescan-shares",
		Method:      http.MethodPost,
		Path:        "/api/v1/shares/rescan",
		Summary:     "Trigger a local share catalog rescan",
		Errors:      []int{http.StatusConflict, http.StatusServiceUnavailable},
		Tags:        []string{"Shares"},
	}, func(ctx context.Context, in *rescanSharesInput) (*statusMessageOutput, error) {
		if deps.Shares == nil {
			return nil, mapErr(ErrUnavailable)
		}
		if err := deps.Shares.Rescan(ctx, in.Body.Force); err != nil {
			return nil, mapErr(err)
		}
		return okStatus(), nil
	})
}

func redactConfig(cfg config.Config) ConfigView {
	view := cfg.Clone()
	hasPass := view.Password != ""
	return ConfigView{
		ServerAddr:              view.ServerAddr,
		Username:                view.Username,
		Password:                "",
		PasswordSet:             hasPass,
		ListenPort:              view.ListenPort,
		HTTPListenAddr:          view.HTTPListenAddr,
		HTTPAuthToken:           view.HTTPAuthToken,
		AllowedOrigins:          view.AllowedOrigins,
		DataDir:                 view.DataDir,
		DownloadDir:             view.DownloadDir,
		IncompleteDir:           view.IncompleteDir,
		MaxSearchResults:        view.MaxSearchResults,
		MinSearchChars:          view.MinSearchChars,
		SearchEnabled:           view.SearchEnabled,
		RevealBuddyShares:       view.RevealBuddyShares,
		UploadSlots:             view.UploadSlots,
		MaxDownloadSpeedKBps:    view.MaxDownloadSpeedKBps,
		MaxUploadSpeedKBps:      view.MaxUploadSpeedKBps,
		MaxQueueSize:            view.MaxQueueSize,
		MaxUserQueueFiles:       view.MaxUserQueueFiles,
		MaxPeers:                view.MaxPeers,
		MaxBrowseFrameMB:        view.MaxBrowseFrameMB,
		MaxBrowseDecompressedMB: view.MaxBrowseDecompressedMB,
		TransferIdleTimeoutSec:  view.TransferIdleTimeoutSec,
		PreferBuddies:           view.PreferBuddies,
		BuddiesNoLimits:         view.BuddiesNoLimits,
		DownloadPathTemplate:    view.DownloadPathTemplate,
		SearchRankSpec:          view.SearchRankSpec,
		SearchRankCutoff:        view.SearchRankCutoff,
		AutoBuddyOnDownload:     view.AutoBuddyOnDownload,
		AutoBuddyNote:           view.AutoBuddyNote,
		RescanOnStartup:         view.RescanOnStartup,
		AutoConnect:             view.AutoConnect,
		AutoJoinRooms:           view.AutoJoinRooms,
		UserInfoDescription:     view.UserInfoDescription,
		UserInfoPicture:         view.UserInfoPicture,
		ShareFilters:            view.ShareFilters,
		Shares:                  view.Shares,
	}
}
