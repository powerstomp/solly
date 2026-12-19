package daemon

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/powerstomp/solly/internal/browse"
	"github.com/powerstomp/solly/internal/slsk"
)

type browseResult struct {
	tree *browse.Tree
	err  error
}

type browseWaiter struct {
	ch         chan browseResult
	progressCh chan struct{}
}

type folderTokenKey struct {
	username string
	token    uint32
}

type waiterMap[K comparable, T comparable] struct {
	entries map[K][]T
}

func newWaiterMap[K comparable, T comparable]() waiterMap[K, T] {
	return waiterMap[K, T]{entries: make(map[K][]T)}
}

func (w *waiterMap[K, T]) addLocked(key K, item T) {
	w.entries[key] = append(w.entries[key], item)
}

func (w *waiterMap[K, T]) removeLocked(key K, item T) {
	list := w.entries[key]
	for i, existing := range list {
		if existing == item {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(w.entries, key)
	} else {
		w.entries[key] = list
	}
}

func (w *waiterMap[K, T]) takeLocked(key K) []T {
	list := w.entries[key]
	delete(w.entries, key)
	return list
}

// peerCache stores transient peer status/stats, user info, and pending
// request waiters guarded by a single lock.
type peerCache struct {
	mu                 sync.RWMutex
	userStats          map[string]slsk.UserStats
	userInfo           map[string]*slsk.UserInfoResponse
	userInfoWaiters    waiterMap[string, chan *slsk.UserInfoResponse]
	browseWaiters      waiterMap[string, *browseWaiter]
	folderWaiters      waiterMap[string, chan *slsk.FolderContentsResponse]
	folderTokenWaiters waiterMap[folderTokenKey, chan *slsk.FolderContentsResponse]
	folderTokenSeq     atomic.Uint32
}

func newPeerCache() *peerCache {
	return &peerCache{
		userStats:          make(map[string]slsk.UserStats),
		userInfo:           make(map[string]*slsk.UserInfoResponse),
		userInfoWaiters:    newWaiterMap[string, chan *slsk.UserInfoResponse](),
		browseWaiters:      newWaiterMap[string, *browseWaiter](),
		folderWaiters:      newWaiterMap[string, chan *slsk.FolderContentsResponse](),
		folderTokenWaiters: newWaiterMap[folderTokenKey, chan *slsk.FolderContentsResponse](),
	}
}

func folderWaiterKey(username, folderPath string) string {
	return username + "\x00" + slsk.NormalizeFolderKey(folderPath)
}

func (p *peerCache) UpdateStatus(username string, status slsk.UserStatus) {
	p.mu.Lock()
	st := p.userStats[username]
	st.HasStatus = true
	st.Status = status
	p.userStats[username] = st
	p.mu.Unlock()
}

func (p *peerCache) MergeStats(username string, next slsk.UserStats) {
	p.mu.Lock()
	prev := p.userStats[username]
	if !next.HasStatus && prev.HasStatus {
		next.HasStatus = true
		next.Status = prev.Status
	}
	p.userStats[username] = next
	p.mu.Unlock()
}

func (p *peerCache) SetStats(username string, st slsk.UserStats) {
	p.mu.Lock()
	p.userStats[username] = st
	p.mu.Unlock()
}

func (p *peerCache) IsOnline(username string) bool {
	p.mu.RLock()
	st, ok := p.userStats[username]
	p.mu.RUnlock()
	if !ok || !st.HasStatus {
		return true
	}
	return st.Status != slsk.StatusOffline
}

// ClearStatuses clears cached peer online/away/offline status (e.g. on server disconnect).
func (p *peerCache) ClearStatuses() {
	p.mu.Lock()
	for u, st := range p.userStats {
		if st.HasStatus {
			st.HasStatus = false
			st.Status = slsk.StatusOffline
			p.userStats[u] = st
		}
	}
	p.mu.Unlock()
}

// MarkNotFound clears cached status for a user reported as non-existent by the server.
func (p *peerCache) MarkNotFound(username string) {
	p.mu.Lock()
	delete(p.userStats, username)
	delete(p.userInfo, username)
	p.mu.Unlock()
}

// Remove deletes cached stats and user info for a peer.
func (p *peerCache) Remove(username string) {
	p.mu.Lock()
	delete(p.userStats, username)
	delete(p.userInfo, username)
	p.mu.Unlock()
}

func (p *peerCache) UploadSpeed(username string) uint32 {
	if username == "" {
		return 0
	}
	p.mu.RLock()
	speed := p.userStats[username].UploadSpeed
	p.mu.RUnlock()
	return speed
}

func (p *peerCache) Snapshot(username string) (slsk.UserStats, bool, *slsk.UserInfoResponse) {
	p.mu.RLock()
	st, ok := p.userStats[username]
	info := p.userInfo[username]
	p.mu.RUnlock()
	return st, ok, info
}

func (p *peerCache) Picture(username string) []byte {
	p.mu.RLock()
	info := p.userInfo[username]
	var pic []byte
	if info != nil && len(info.Picture) > 0 {
		pic = slices.Clone(info.Picture)
	}
	p.mu.RUnlock()
	return pic
}

func (p *peerCache) SetUserInfo(username string, msg *slsk.UserInfoResponse) {
	p.mu.Lock()
	p.userInfo[username] = msg
	waiters := p.userInfoWaiters.takeLocked(username)
	p.mu.Unlock()
	for _, ch := range waiters {
		ch <- msg
	}
}

func (p *peerCache) WaitUserInfo(username string) (chan *slsk.UserInfoResponse, func()) {
	ch := make(chan *slsk.UserInfoResponse, 1)
	p.mu.Lock()
	p.userInfoWaiters.addLocked(username, ch)
	p.mu.Unlock()
	return ch, func() {
		p.mu.Lock()
		p.userInfoWaiters.removeLocked(username, ch)
		p.mu.Unlock()
	}
}

func (p *peerCache) WaitBrowse(username string) (*browseWaiter, func()) {
	waiter := &browseWaiter{
		ch:         make(chan browseResult, 1),
		progressCh: make(chan struct{}, 1),
	}
	p.mu.Lock()
	p.browseWaiters.addLocked(username, waiter)
	p.mu.Unlock()
	return waiter, func() {
		p.mu.Lock()
		p.browseWaiters.removeLocked(username, waiter)
		p.mu.Unlock()
	}
}

func (p *peerCache) NotifyBrowseProgress(username string) {
	p.mu.RLock()
	for _, w := range p.browseWaiters.entries[username] {
		select {
		case w.progressCh <- struct{}{}:
		default:
		}
	}
	p.mu.RUnlock()
}

func (p *peerCache) ResolveBrowseTree(username string, tree *browse.Tree) {
	p.mu.Lock()
	waiters := p.browseWaiters.takeLocked(username)
	p.mu.Unlock()
	for _, w := range waiters {
		w.ch <- browseResult{tree: tree}
	}
}

func (p *peerCache) FailBrowseWaiters(username string, err error) {
	if err == nil {
		return
	}
	p.mu.Lock()
	waiters := p.browseWaiters.takeLocked(username)
	p.mu.Unlock()
	for _, w := range waiters {
		w.ch <- browseResult{err: err}
	}
}

func (p *peerCache) WaitFolderContents(username, folderPath string) (uint32, chan *slsk.FolderContentsResponse, func()) {
	tok := p.folderTokenSeq.Add(1)
	key := folderWaiterKey(username, folderPath)
	tokKey := folderTokenKey{username: username, token: tok}
	ch := make(chan *slsk.FolderContentsResponse, 1)

	p.mu.Lock()
	p.folderWaiters.addLocked(key, ch)
	p.folderTokenWaiters.addLocked(tokKey, ch)
	p.mu.Unlock()

	return tok, ch, func() {
		p.mu.Lock()
		p.folderWaiters.removeLocked(key, ch)
		p.folderTokenWaiters.removeLocked(tokKey, ch)
		p.mu.Unlock()
	}
}

func (p *peerCache) ResolveFolderContents(username string, msg *slsk.FolderContentsResponse) {
	if msg == nil {
		return
	}
	key := folderWaiterKey(username, msg.FolderPath)
	tokKey := folderTokenKey{username: username, token: msg.Token}

	p.mu.Lock()
	var pathWaiters, tokWaiters []chan *slsk.FolderContentsResponse
	if msg.FolderPath != "" {
		pathWaiters = p.folderWaiters.takeLocked(key)
	}
	if msg.Token != 0 {
		tokWaiters = p.folderTokenWaiters.takeLocked(tokKey)
	}
	p.mu.Unlock()

	sent := make(map[chan *slsk.FolderContentsResponse]struct{}, len(pathWaiters)+len(tokWaiters))
	for _, ch := range pathWaiters {
		sent[ch] = struct{}{}
		ch <- msg
	}
	for _, ch := range tokWaiters {
		if _, ok := sent[ch]; ok {
			continue
		}
		ch <- msg
	}
}
