package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/powerstomp/solly/internal/api"
	"github.com/powerstomp/solly/internal/config"
	"github.com/powerstomp/solly/internal/slsk"
)

// bgGroup owns the daemon's background goroutine lifecycle and shutdown gate.
type bgGroup struct {
	shuttingDown atomic.Bool
	mu           sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	closed       bool
	wg           sync.WaitGroup
}

func (g *bgGroup) Start() context.Context {
	bgCtx, cancel := context.WithCancel(context.Background())
	g.mu.Lock()
	g.ctx = bgCtx
	g.cancel = cancel
	g.closed = false
	g.mu.Unlock()
	return bgCtx
}

func (g *bgGroup) Closing() bool {
	return g.shuttingDown.Load()
}

func (g *bgGroup) Context() context.Context {
	g.mu.Lock()
	bg := g.ctx
	g.mu.Unlock()
	if bg != nil {
		return bg
	}
	return context.Background()
}

func (g *bgGroup) Spawn(fn func(context.Context)) bool {
	g.mu.Lock()
	if g.shuttingDown.Load() || g.closed {
		g.mu.Unlock()
		return false
	}
	parent := g.ctx
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		g.mu.Unlock()
		return false
	}
	g.wg.Go(func() {
		fn(parent)
	})
	g.mu.Unlock()
	return true
}

func (g *bgGroup) Dispatch(timeout time.Duration, fn func(context.Context)) {
	g.Spawn(func(parent context.Context) {
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		fn(ctx)
	})
}

func (g *bgGroup) BeginShutdown() {
	g.shuttingDown.Store(true)
	g.mu.Lock()
	g.closed = true
	cancel := g.cancel
	g.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (g *bgGroup) Wait() {
	g.wg.Wait()
}

// netController serializes slsk.NetManager connect/disconnect lifecycle while
// guarding current manager pointer and last connection error under mu.
// Lock order: lifecycleMu -> mu.
type netController struct {
	lifecycleMu sync.Mutex
	mu          sync.Mutex
	nm          *slsk.NetManager
	errText     string
}

func (n *netController) Current() *slsk.NetManager {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.nm
}

func (n *netController) Snapshot() (*slsk.NetManager, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.nm, n.errText
}

func (n *netController) RecordTransition(state slsk.ConnState, err error) string {
	n.mu.Lock()
	if err != nil {
		n.errText = err.Error()
	} else if state == slsk.StateOnline || state == slsk.StateDisconnected {
		n.errText = ""
	}
	errText := n.errText
	n.mu.Unlock()
	return errText
}

func (n *netController) Connect(
	parentCtx context.Context,
	isClosing func() bool,
	cfg config.Config,
	handlers slsk.Handlers,
	log *slog.Logger,
) error {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()

	if isClosing() {
		return fmt.Errorf("%w: daemon is shutting down", api.ErrUnavailable)
	}
	if cfg.NeedSetup() {
		return fmt.Errorf("%w: username and password are required", api.ErrInvalidInput)
	}

	var stale *slsk.NetManager
	n.mu.Lock()
	if n.nm != nil {
		st := n.nm.State()
		if st != slsk.StateAuthFailed && st != slsk.StateDisconnected && st != slsk.StateShuttingDown {
			n.mu.Unlock()
			return nil
		}
		stale = n.nm
		n.nm = nil
	}
	n.mu.Unlock()
	if stale != nil {
		_ = stale.Close()
	}

	if isClosing() {
		return fmt.Errorf("%w: daemon is shutting down", api.ErrUnavailable)
	}

	n.mu.Lock()
	if n.nm != nil {
		n.mu.Unlock()
		return nil
	}
	listenAddr := fmt.Sprintf(":%d", cfg.ListenPort)
	nm := slsk.NewNetManager(slsk.Config{
		ServerAddr:           cfg.ServerAddr,
		Username:             cfg.Username,
		Password:             cfg.Password,
		ListenAddr:           listenAddr,
		MaxPeers:             cfg.MaxPeers,
		MaxBrowseFrameBytes:  uint32(max(cfg.MaxBrowseFrameMB, 0)) << 20,
		MaxDecompressedBytes: int64(max(cfg.MaxBrowseDecompressedMB, 0)) << 20,
		StrictResponseFilter: true,
		Logger:               log,
	}, handlers)
	n.nm = nm
	n.errText = ""
	n.mu.Unlock()

	log.Info("connecting to Soulseek", "server", cfg.ServerAddr, "slsk_port", cfg.ListenPort)
	if err := nm.Start(parentCtx); err != nil {
		n.mu.Lock()
		if n.nm == nm {
			n.nm = nil
			n.errText = err.Error()
		}
		n.mu.Unlock()
		return err
	}
	return nil
}

func (n *netController) Disconnect(beforeClose func(), log *slog.Logger) error {
	n.lifecycleMu.Lock()
	defer n.lifecycleMu.Unlock()

	n.mu.Lock()
	nm := n.nm
	n.nm = nil
	n.errText = ""
	n.mu.Unlock()

	if nm == nil {
		return nil
	}
	log.Info("disconnecting from Soulseek")
	if beforeClose != nil {
		beforeClose()
	}
	return nm.Close()
}

// roomState tracks joined chat rooms and the latest server room list.
type roomState struct {
	mu        sync.RWMutex
	joined    map[string]struct{}
	available []api.RoomInfo
}

func newRoomState() *roomState {
	return &roomState{joined: make(map[string]struct{})}
}

func (r *roomState) Join(room string) {
	r.mu.Lock()
	r.joined[room] = struct{}{}
	r.mu.Unlock()
}

func (r *roomState) Leave(room string) {
	r.mu.Lock()
	delete(r.joined, room)
	r.mu.Unlock()
}

func (r *roomState) ClearJoined() {
	r.mu.Lock()
	clear(r.joined)
	r.mu.Unlock()
}

func (r *roomState) SetAvailable(rooms []api.RoomInfo) {
	r.mu.Lock()
	r.available = rooms
	r.mu.Unlock()
}

func (r *roomState) Snapshot() ([]string, []api.RoomInfo) {
	r.mu.RLock()
	joined := make([]string, 0, len(r.joined))
	for name := range r.joined {
		joined = append(joined, name)
	}
	slices.Sort(joined)
	avail := slices.Clone(r.available)
	r.mu.RUnlock()
	if avail == nil {
		avail = []api.RoomInfo{}
	}
	return joined, avail
}
