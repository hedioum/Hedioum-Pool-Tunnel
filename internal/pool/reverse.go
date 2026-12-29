package pool

import (
	"errors"

	"github.com/hashicorp/yamux"
)

func (hm *HubManager) IsReverse(alias string) bool {
	node, err := hm.lookup(alias)
	return err == nil && node.tcp.dialer == nil
}

// RetireReverseTCP marks one TCP pipe for normal graceful retirement. Only one
// operator-requested retirement can be in flight for a node at a time.
func (hm *HubManager) RetireReverseTCP(alias string) error {
	node, err := hm.lookup(alias)
	if err != nil {
		return err
	}
	if node.tcp.dialer != nil {
		return errors.New("node does not have a reverse pool")
	}
	np := node.tcp
	np.mu.Lock()
	defer np.mu.Unlock()
	var oldest *YamuxSession
	for _, s := range np.sessions {
		if s.IsClosed() {
			continue
		}
		if s.IsDraining() {
			return errors.New("a reverse TCP pipe is already draining")
		}
		if s.IsActive() && (oldest == nil || s.Age() > oldest.Age()) {
			oldest = s
		}
	}
	if oldest == nil {
		return errors.New("no active reverse TCP pipe")
	}
	oldest.SetDraining()
	return nil
}

// AdoptReverse admits an inbound pipe to a pool with no outgoing dialer.
// The returned channel closes when the pipe stops taking new streams.
func (hm *HubManager) AdoptReverse(alias string, session *yamux.Session) (<-chan struct{}, error) {
	node, err := hm.lookup(alias)
	if err != nil {
		return nil, err
	}
	if node.tcp.dialer != nil {
		return nil, errors.New("pool is not a reverse pool")
	}
	// Lock UDP first so two simultaneous arrivals cannot both claim its last slot.
	node.udp.mu.Lock()
	defer node.udp.mu.Unlock()
	target := node.udp
	if target.activeCountLocked() >= udpMinConns {
		target = node.tcp
		target.mu.Lock()
		defer target.mu.Unlock()
	}
	if target.stopped() || target.activeCountLocked() >= target.maxConnections ||
		(len(target.sessions) >= maxTotalFactor*target.maxConnections && !target.evictOldestDrainingLocked()) {
		return nil, errors.New("reverse pool has no free slots")
	}
	pipe := NewYamuxSession(session, target.baseLimitMbps, target.jitterMbps, "tls", target.lifecycle)
	pipe.reverseRetiring = make(chan struct{})
	target.sessions = append(target.sessions, pipe)
	return pipe.reverseRetiring, nil
}
