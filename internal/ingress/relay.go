package ingress

import (
	"time"

	"github.com/hedioum/Hedioum-Pool-Tunnel/config"
	"github.com/hedioum/Hedioum-Pool-Tunnel/internal/pool"
)

// EndpointState is how the last dial of one endpoint went.
type EndpointState struct {
	Mimic  string
	Target string
	Worked bool
	Reason string        // why the last dial failed ("" when it worked or never ran)
	RTT    time.Duration // quickest heartbeat seen
}

// UpstreamDialer is the pipe dialer of a relay's upstream foreign: the hub's
// dialer (weighted mimic mix, blocked ports cooled down, randomized heartbeats),
// authenticated with node.AuthToken, the relay key.
type UpstreamDialer struct{ d *endpointDialer }

// NewUpstreamDialer returns the dialer of one upstream.
func NewUpstreamDialer(node config.ForeignNode) *UpstreamDialer {
	d := newEndpointDialer(node)
	d.pings = pingPolicy{wait: func() time.Duration { return relayPingWait() }, failures: relayPingFailures,
		timeout: relayPingTimeout, retry: func() time.Duration { return relayPingRetry() }}
	return &UpstreamDialer{d: d}
}

// Dial is the pool.DialFunc.
func (u *UpstreamDialer) Dial() pool.DialFunc { return u.d.dial }

// Endpoints reports every endpoint of the upstream, in the configured order.
func (u *UpstreamDialer) Endpoints() []EndpointState {
	u.d.mu.Lock()
	defer u.d.mu.Unlock()
	out := make([]EndpointState, 0, len(u.d.node.Endpoints))
	for _, ep := range u.d.node.Endpoints {
		st := EndpointState{Mimic: ep.Mimic, Target: ep.Target}
		if h := u.d.health[ep.Target]; h != nil {
			st.Worked, st.Reason, st.RTT = h.worked, h.reason, h.rtt
		}
		out = append(out, st)
	}
	return out
}
