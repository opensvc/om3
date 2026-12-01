package hbctrl

import (
	"sync"
	"time"
)

// rxTimeouts are the timeouts of the receiving watchers, by stream and peer:
// a peer is stale once its receiving streams all are, so the longest of them
// is the delay after which a peer not heard from is held stale, as dropped
// past node.maintenance_grace_period more when it announced its maintenance.
var rxTimeouts = struct {
	sync.Mutex
	m map[string]time.Duration
}{m: make(map[string]time.Duration)}

func rxTimeoutKey(hbID, peerNode string) string {
	return hbID + " " + peerNode
}

func setRxTimeout(hbID, peerNode string, timeout time.Duration) {
	rxTimeouts.Lock()
	defer rxTimeouts.Unlock()
	rxTimeouts.m[rxTimeoutKey(hbID, peerNode)] = timeout
}

func delRxTimeout(hbID, peerNode string) {
	rxTimeouts.Lock()
	defer rxTimeouts.Unlock()
	delete(rxTimeouts.m, rxTimeoutKey(hbID, peerNode))
}

// StaleAfter returns the longest timeout of the receiving heartbeat streams:
// the delay without a beat after which the heartbeats hold a peer stale. It
// is zero while no receiving stream runs.
func StaleAfter() time.Duration {
	rxTimeouts.Lock()
	defer rxTimeouts.Unlock()
	var d time.Duration
	for _, timeout := range rxTimeouts.m {
		d = max(d, timeout)
	}
	return d
}
