package slsk

import (
	"context"
	"net/netip"
	"sync"
)

type distribConn struct {
	username  string
	addr      netip.AddrPort
	conn      *BufferedConn
	outbox    chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

func newDistribConn(username string, addr netip.AddrPort, bc *BufferedConn) *distribConn {
	return &distribConn{
		username: username,
		addr:     addr,
		conn:     bc,
		outbox:   make(chan []byte, 128),
		done:     make(chan struct{}),
	}
}

func (dc *distribConn) close() {
	dc.closeOnce.Do(func() {
		close(dc.done)
		_ = dc.conn.Close()
	})
}

func (dc *distribConn) enqueue(frame []byte) {
	select {
	case <-dc.done:
		return
	default:
	}
	select {
	case dc.outbox <- frame:
	case <-dc.done:
	default:
		// Drop if a slow child cannot keep up with distributed search traffic.
	}
}

type parentCandidateState struct {
	candidate   ParentCandidate
	dc          *distribConn
	branchLevel int32
	hasLevel    bool
	branchRoot  string
}

func (m *NetManager) sendHaveNoParent() {
	m.distribMu.Lock()
	m.distribParent = nil
	m.branchLevel = 0
	m.branchRoot = m.cfg.Username
	root := m.branchRoot
	m.distribMu.Unlock()

	_ = m.sendServerRaw(&HaveNoParent{NoParent: true})
	_ = m.sendServerRaw(&BranchRoot{Username: root})
	_ = m.sendServerRaw(&BranchLevel{Level: 0})
	_ = m.sendServerRaw(&AcceptChildren{Accept: false})
}

func (m *NetManager) updateUploadSpeed(speed uint32) {
	m.distribMu.Lock()
	m.uploadSpeed = speed
	m.recomputeMaxChildrenLocked()
	m.distribMu.Unlock()
}

func (m *NetManager) updateDistribMinSpeed(minSpeed uint32) {
	m.distribMu.Lock()
	m.distribMinSpeed = minSpeed
	m.recomputeMaxChildrenLocked()
	m.distribMu.Unlock()
}

func (m *NetManager) updateDistribSpeedRatio(ratio uint32) {
	m.distribMu.Lock()
	m.distribSpeedRatio = ratio
	m.recomputeMaxChildrenLocked()
	m.distribMu.Unlock()
}

func (m *NetManager) recomputeMaxChildrenLocked() {
	prev := m.maxDistribChild
	nChildren := len(m.distribChildren)
	if m.uploadSpeed >= m.distribMinSpeed && m.distribSpeedRatio > 0 {
		m.maxDistribChild = min(int(m.uploadSpeed/m.distribSpeedRatio/100), 10)
	} else {
		m.maxDistribChild = 0
	}
	if m.maxDistribChild <= nChildren && nChildren < prev {
		_ = m.sendServerRaw(&AcceptChildren{Accept: false})
	}
}

func (m *NetManager) handlePossibleParents(ctx context.Context, candidates []ParentCandidate) {
	m.distribMu.Lock()
	if m.distribParent != nil {
		m.distribMu.Unlock()
		return
	}
	oldCandidates := make([]*distribConn, 0, len(m.potentialParents))
	for _, pc := range m.potentialParents {
		if pc.dc != nil {
			oldCandidates = append(oldCandidates, pc.dc)
		}
	}
	m.potentialParents = make(map[string]*parentCandidateState, len(candidates))
	for _, c := range candidates {
		m.potentialParents[c.Username] = &parentCandidateState{candidate: c}
	}
	m.distribMu.Unlock()

	for _, dc := range oldCandidates {
		dc.close()
	}

	for _, c := range candidates {
		cand := c
		m.spawnWG(func(ctx context.Context) {
			bc, addr, err := m.dialDirectOrIndirect(ctx, cand.Username, ConnDistrib, cand.Addr)
			if err != nil {
				return
			}
			m.acceptDistribConn(ctx, cand.Username, addr, bc)
		})
	}
}

func (m *NetManager) acceptDistribConn(ctx context.Context, username string, addr netip.AddrPort, bc *BufferedConn) {
	if username == m.cfg.Username {
		_ = bc.Close()
		return
	}

	dc := newDistribConn(username, addr, bc)

	m.distribMu.Lock()
	if cand, ok := m.potentialParents[username]; ok {
		if cand.dc != nil {
			cand.dc.close()
		}
		cand.dc = dc
		m.distribMu.Unlock()
		if !m.spawnWG(func(ctx context.Context) { m.runDistribLoops(ctx, dc) }) {
			dc.close()
			m.onDistribClosed(dc)
		}
		return
	}

	// Otherwise this is an incoming distributed child connection.
	if m.distribParent == nil && !m.isServerParent {
		m.distribMu.Unlock()
		dc.close()
		return
	}
	if _, exists := m.distribChildren[username]; exists {
		m.distribMu.Unlock()
		dc.close()
		return
	}
	if len(m.distribChildren) >= m.maxDistribChild {
		m.distribMu.Unlock()
		dc.close()
		return
	}
	m.distribChildren[username] = dc
	bl := m.branchLevel
	br := m.branchRoot
	reachedLimit := len(m.distribChildren) >= m.maxDistribChild
	m.distribMu.Unlock()

	lvlBytes, _ := (&DistribBranchLevel{Level: bl}).Pack()
	rootBytes, _ := (&DistribBranchRoot{RootUsername: br}).Pack()
	dc.enqueue(EncodeUint8Frame(CodeDistribBranchLevel, lvlBytes))
	dc.enqueue(EncodeUint8Frame(CodeDistribBranchRoot, rootBytes))

	if reachedLimit {
		_ = m.sendServerRaw(&AcceptChildren{Accept: false})
	}

	if !m.spawnWG(func(ctx context.Context) { m.runDistribLoops(ctx, dc) }) {
		dc.close()
		m.onDistribClosed(dc)
	}
}

func (m *NetManager) runDistribLoops(ctx context.Context, dc *distribConn) {
	defer func() {
		dc.close()
		m.onDistribClosed(dc)
	}()

	var writeWG sync.WaitGroup
	writeWG.Go(func() {
		for {
			select {
			case <-ctx.Done():
				dc.close()
				return
			case <-dc.done:
				return
			case frame := <-dc.outbox:
				if _, err := dc.conn.Write(frame); err != nil {
					dc.close()
					return
				}
			}
		}
	})

	var frameBuf []byte
	for {
		var code uint8
		var payload []byte
		var err error
		code, payload, frameBuf, err = ReadUint8FrameInto(dc.conn.Reader(), MaxMsgSize16K, frameBuf)
		if err != nil {
			dc.close()
			writeWG.Wait()
			return
		}
		switch code {
		case CodeDistribSearch:
			ds, err := unpackDistribSearch(payload)
			if err != nil {
				continue
			}
			if ds.Identifier == DistribSearchIdentifier && !m.processDistribSearch(ctx, dc, &ds, payload) {
				dc.close()
				writeWG.Wait()
				return
			}
			continue
		case CodeDistribEmbeddedMessage:
			ec, innerPayload, err := unpackDistribEmbeddedHeader(payload)
			if err != nil || ec != CodeDistribSearch {
				continue
			}
			ds, err := unpackDistribSearch(innerPayload)
			if err != nil {
				continue
			}
			if ds.Identifier == DistribSearchIdentifier && !m.processDistribSearch(ctx, dc, &ds, innerPayload) {
				dc.close()
				writeWG.Wait()
				return
			}
			continue
		}

		msg, err := UnpackDistribMessage(code, payload)
		if err != nil || msg == nil {
			continue
		}
		if !m.handleDistribMessage(ctx, dc, msg, payload) {
			dc.close()
			writeWG.Wait()
			return
		}
	}
}

func (m *NetManager) handleDistribMessage(ctx context.Context, dc *distribConn, msg DistribMessage, rawPayload []byte) bool {
	switch v := msg.(type) {
	case *DistribSearch:
		if v.Identifier != DistribSearchIdentifier {
			return true
		}
		return m.processDistribSearch(ctx, dc, v, rawPayload)

	case *DistribEmbeddedMessage:
		if v.EmbeddedCode != CodeDistribSearch {
			return true
		}
		inner, err := UnpackDistribMessage(CodeDistribSearch, v.DistribPayload)
		if err != nil {
			return true
		}
		ds, ok := inner.(*DistribSearch)
		if !ok || ds.Identifier != DistribSearchIdentifier {
			return true
		}
		return m.processDistribSearch(ctx, dc, ds, v.DistribPayload)

	case *DistribBranchLevel:
		if v.Level < 0 {
			return false
		}
		m.distribMu.Lock()
		isParent := m.distribParent == dc
		isWaiting := m.distribParent == nil
		var childFrames [][]byte
		var children []*distribConn
		var newLevel int32
		if isParent {
			m.branchLevel = v.Level + 1
			newLevel = m.branchLevel
			lvlBytes, _ := (&DistribBranchLevel{Level: newLevel}).Pack()
			childFrames = [][]byte{EncodeUint8Frame(CodeDistribBranchLevel, lvlBytes)}
			children = m.snapshotChildrenLocked()
		} else if isWaiting {
			if cand, ok := m.potentialParents[dc.username]; ok {
				cand.dc = dc
				cand.branchLevel = v.Level
				cand.hasLevel = true
				if v.Level == 0 {
					cand.branchRoot = dc.username
				}
			}
		}
		m.distribMu.Unlock()

		if !isParent && !isWaiting {
			return false
		}
		if isParent {
			_ = m.sendServerRaw(&BranchLevel{Level: uint32(newLevel)})
			forwardFrames(children, childFrames)
		}
		return true

	case *DistribBranchRoot:
		if !isValidPeerUsername(v.RootUsername, v.RootUsernameSize) {
			return false
		}
		m.distribMu.Lock()
		isParent := m.distribParent == dc
		isWaiting := m.distribParent == nil
		var childFrames [][]byte
		var children []*distribConn
		var newRoot string
		if isParent {
			m.branchRoot = v.RootUsername
			newRoot = m.branchRoot
			rootBytes, _ := (&DistribBranchRoot{RootUsername: newRoot}).Pack()
			childFrames = [][]byte{EncodeUint8Frame(CodeDistribBranchRoot, rootBytes)}
			children = m.snapshotChildrenLocked()
		} else if isWaiting {
			if cand, ok := m.potentialParents[dc.username]; ok {
				cand.dc = dc
				cand.branchRoot = v.RootUsername
			}
		}
		m.distribMu.Unlock()

		if !isParent && !isWaiting {
			return false
		}
		if isParent {
			_ = m.sendServerRaw(&BranchRoot{Username: newRoot})
			forwardFrames(children, childFrames)
		}
		return true
	}

	return true
}

func (m *NetManager) processDistribSearch(ctx context.Context, dc *distribConn, ds *DistribSearch, rawSearchPayload []byte) bool {
	m.adoptParentIfReady(dc)

	m.distribMu.Lock()
	parent := m.distribParent
	children := m.snapshotChildrenLocked()
	m.distribMu.Unlock()

	if parent == nil {
		return true
	}
	if parent != dc {
		return false
	}

	if len(children) > 0 {
		frame := EncodeUint8Frame(CodeDistribSearch, rawSearchPayload)
		for _, ch := range children {
			ch.enqueue(frame)
		}
	}
	if m.handlers.OnFileSearchRequest != nil {
		m.handlers.OnFileSearchRequest(ctx, MsgTypeDistributed, ds.SearchUsername, ds.Token, ds.SearchTerm)
	}
	return true
}

func (m *NetManager) adoptParentIfReady(dc *distribConn) {
	m.distribMu.Lock()
	if m.distribParent != nil {
		m.distribMu.Unlock()
		return
	}
	cand, ok := m.potentialParents[dc.username]
	if !ok || cand.dc != dc || !cand.hasLevel || cand.branchRoot == "" {
		m.distribMu.Unlock()
		return
	}

	m.distribParent = dc
	m.branchLevel = cand.branchLevel + 1
	m.branchRoot = cand.branchRoot
	m.isServerParent = false
	delete(m.distribChildren, dc.username)

	var toClose []*distribConn
	for _, other := range m.potentialParents {
		if other.dc != nil && other.dc != dc {
			toClose = append(toClose, other.dc)
			other.dc = nil
		}
	}

	bl := m.branchLevel
	br := m.branchRoot
	acceptMore := len(m.distribChildren) < m.maxDistribChild
	children := m.snapshotChildrenLocked()
	m.distribMu.Unlock()

	for _, c := range toClose {
		c.close()
	}

	_ = m.sendServerRaw(&HaveNoParent{NoParent: false})
	_ = m.sendServerRaw(&BranchRoot{Username: br})
	_ = m.sendServerRaw(&BranchLevel{Level: uint32(bl)})
	if acceptMore {
		_ = m.sendServerRaw(&AcceptChildren{Accept: true})
	}
	m.log.Debug("slsk: distrib parent adopted", "parent", dc.username, "branch_level", bl, "branch_root", br, "children", len(children))

	lvlBytes, _ := (&DistribBranchLevel{Level: bl}).Pack()
	rootBytes, _ := (&DistribBranchRoot{RootUsername: br}).Pack()
	forwardFrames(children, [][]byte{
		EncodeUint8Frame(CodeDistribBranchLevel, lvlBytes),
		EncodeUint8Frame(CodeDistribBranchRoot, rootBytes),
	})
}

func (m *NetManager) handleServerEmbeddedMessage(ctx context.Context, msg *EmbeddedMessage) {
	if msg.DistribCode != CodeDistribSearch {
		return
	}
	ds, err := unpackDistribSearch(msg.DistribMessage)
	if err != nil || ds.Identifier != DistribSearchIdentifier {
		return
	}

	m.distribMu.Lock()
	if m.distribParent != nil {
		m.distribMu.Unlock()
		return
	}
	becameServerParent := false
	acceptMore := false
	if !m.isServerParent {
		m.isServerParent = true
		becameServerParent = true
		acceptMore = len(m.distribChildren) < m.maxDistribChild
	}
	children := m.snapshotChildrenLocked()
	m.distribMu.Unlock()

	if becameServerParent && acceptMore {
		_ = m.sendServerRaw(&AcceptChildren{Accept: true})
	}
	if becameServerParent {
		m.log.Debug("slsk: promoted to distrib server parent", "accept_children", acceptMore)
	}

	if len(children) > 0 {
		frame := EncodeUint8Frame(CodeDistribSearch, msg.DistribMessage)
		for _, ch := range children {
			ch.enqueue(frame)
		}
	}
	if m.handlers.OnFileSearchRequest != nil {
		m.handlers.OnFileSearchRequest(ctx, MsgTypeDistributed, ds.SearchUsername, ds.Token, ds.SearchTerm)
	}
}

func (m *NetManager) onDistribClosed(dc *distribConn) {
	m.distribMu.Lock()
	wasParent := m.distribParent == dc
	if cand, ok := m.potentialParents[dc.username]; ok && cand.dc == dc {
		cand.dc = nil
	}
	wasChild := false
	var notifyAccept bool
	if cur, ok := m.distribChildren[dc.username]; ok && cur == dc {
		delete(m.distribChildren, dc.username)
		wasChild = true
		notifyAccept = len(m.distribChildren) == m.maxDistribChild-1
	}
	m.distribMu.Unlock()

	if wasParent || wasChild {
		m.log.Debug("slsk: distrib connection closed", "user", dc.username, "was_parent", wasParent, "was_child", wasChild)
	}
	if wasParent && m.State() == StateOnline {
		m.sendHaveNoParent()
	}
	if wasChild && notifyAccept && m.State() == StateOnline {
		_ = m.sendServerRaw(&AcceptChildren{Accept: true})
	}
}

func (m *NetManager) resetDistributed() {
	m.distribMu.Lock()
	parent := m.distribParent
	children := m.snapshotChildrenLocked()
	m.distribParent = nil
	clear(m.distribChildren)
	m.isServerParent = false
	m.distribMu.Unlock()

	if parent != nil {
		parent.close()
	}
	for _, ch := range children {
		ch.close()
	}
	m.sendHaveNoParent()
}

func (m *NetManager) closeAllDistrib() {
	m.distribMu.Lock()
	var all []*distribConn
	if m.distribParent != nil {
		all = append(all, m.distribParent)
		m.distribParent = nil
	}
	for _, cand := range m.potentialParents {
		if cand.dc != nil {
			all = append(all, cand.dc)
		}
	}
	clear(m.potentialParents)
	for _, ch := range m.distribChildren {
		all = append(all, ch)
	}
	clear(m.distribChildren)
	m.isServerParent = false
	m.branchLevel = 0
	m.branchRoot = ""
	m.distribMu.Unlock()

	for _, dc := range all {
		dc.close()
	}
}

func (m *NetManager) snapshotChildrenLocked() []*distribConn {
	if len(m.distribChildren) == 0 {
		return nil
	}
	out := make([]*distribConn, 0, len(m.distribChildren))
	for _, ch := range m.distribChildren {
		out = append(out, ch)
	}
	return out
}

func forwardFrames(children []*distribConn, frames [][]byte) {
	for _, ch := range children {
		for _, f := range frames {
			ch.enqueue(f)
		}
	}
}
