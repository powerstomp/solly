package api

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/sse"

	"github.com/powerstomp/solly/internal/events"
)

type sseInput struct {
	Token string `query:"token" doc:"Optional bearer token for EventSource clients."`
}

func registerSSERoute(api huma.API, deps Dependencies) {
	eventTypes := map[string]any{
		string(events.TypeSearchUpdated):   events.SearchUpdatedPayload{},
		string(events.TypeTransfersTick):   events.TransfersTickPayload{},
		string(events.TypeTransferState):   events.TransferPayload{},
		string(events.TypeChatMessage):     events.ChatMessagePayload{},
		string(events.TypePrivateMessage):  events.PrivateMessagePayload{},
		string(events.TypeConnStatus):      events.ConnStatusPayload{},
		string(events.TypeSharesUpdated):   SharesSummary{},
		string(events.TypeBrowseUpdated):   BrowseUpdatedEvent{},
		string(events.TypePeerUpdated):     PeerDTO{},
		string(events.TypeWishlistUpdated): WishlistDTO{},
		string(events.TypeConfigUpdated):   events.ConfigUpdatedPayload{},
	}

	op := huma.Operation{
		OperationID: "stream-events",
		Method:      http.MethodGet,
		Path:        "/api/v1/events",
		Summary:     "Stream live daemon events over Server-Sent Events",
		Tags:        []string{"Events"},
	}

	sse.Register(api, op, eventTypes, func(ctx context.Context, _ *sseInput, send sse.Sender) {
		var ch <-chan events.Event
		if deps.Broker != nil {
			// Subscribe before sending the initial snapshot so events published in
			// immediate response to connection.status are never missed.
			ch = deps.Broker.SubscribeContext(ctx, events.SubscribeOptions{
				BufSize:    128,
				DropPolicy: events.DropOldest,
			})
		}

		if deps.Conn != nil {
			st := deps.Conn.Status(ctx)
			_ = send(sse.Message{
				IDString: "0",
				Data: events.ConnStatusPayload{
					State:      st.State,
					Username:   st.Username,
					ServerAddr: st.ServerAddr,
					ListenPort: st.ListenPort,
					Error:      st.Error,
				},
			})
		}
		if deps.Transfers != nil {
			ts := deps.Transfers.Stats()
			_ = send(sse.Message{
				IDString: "0",
				Data: events.TransfersTickPayload{
					Downloads:       []events.TransferPayload{},
					Uploads:         []events.TransferPayload{},
					DownloadBps:     ts.DownloadBps,
					UploadBps:       ts.UploadBps,
					ActiveDownloads: ts.ActiveDownloads,
					ActiveUploads:   ts.ActiveUploads,
				},
			})
		}

		if ch == nil {
			<-ctx.Done()
			return
		}

		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeat.C:
				if err := send.Comment("keepalive"); err != nil {
					return
				}
			case ev, ok := <-ch:
				if !ok {
					return
				}
				typed, matched := normalizeSSEPayload(ev)
				if !matched {
					continue
				}
				if err := send(sse.Message{
					IDString: strconv.FormatUint(ev.ID, 10),
					Data:     typed,
				}); err != nil {
					return
				}
			}
		}
	})
}

func normalizeSSEPayload(ev events.Event) (any, bool) {
	switch ev.Type {
	case events.TypeSearchUpdated:
		p, ok := coercePayload[events.SearchUpdatedPayload](ev.Payload)
		if !ok {
			return nil, false
		}
		if p.SearchID == "" {
			if fb, ok2 := coercePayload[struct {
				SessionID string `json:"session_id"`
			}](ev.Payload); ok2 && fb.SessionID != "" {
				p.SearchID = fb.SessionID
			}
		}
		return p, true
	case events.TypeTransfersTick:
		return coercePayload[events.TransfersTickPayload](ev.Payload)
	case events.TypeTransferState:
		return coercePayload[events.TransferPayload](ev.Payload)
	case events.TypeChatMessage:
		return coercePayload[events.ChatMessagePayload](ev.Payload)
	case events.TypePrivateMessage:
		return coercePayload[events.PrivateMessagePayload](ev.Payload)
	case events.TypeConnStatus:
		return coercePayload[events.ConnStatusPayload](ev.Payload)
	case events.TypeSharesUpdated:
		return coercePayload[SharesSummary](ev.Payload)
	case events.TypeBrowseUpdated:
		return coercePayload[BrowseUpdatedEvent](ev.Payload)
	case events.TypePeerUpdated:
		return coercePayload[PeerDTO](ev.Payload)
	case events.TypeWishlistUpdated:
		return coercePayload[WishlistDTO](ev.Payload)
	case events.TypeConfigUpdated:
		return coercePayload[events.ConfigUpdatedPayload](ev.Payload)
	default:
		return nil, false
	}
}

func coercePayload[T any](v any) (T, bool) {
	if direct, ok := v.(T); ok {
		return direct, true
	}
	if ptr, ok := v.(*T); ok && ptr != nil {
		return *ptr, true
	}
	var out T
	raw, err := json.Marshal(v)
	if err != nil {
		return out, false
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, false
	}
	return out, true
}
