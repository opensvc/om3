package daemonsubsystem

import "time"

type (
	// Dns defines model for Dns daemon subsystem.
	Dns struct {
		Status

		// Nameservers list of nameservers
		Nameservers []string `json:"nameservers"`

		// RefreshedAt is when the zones of the node first held every
		// instance of the node since the daemon started, zero until then.
		RefreshedAt time.Time `json:"refreshed_at"`

		// CompletedAt is when the zones of the node were first complete
		// since the daemon started: refreshed, and every peer refreshed
		// or given node.rejoin_grace_period. The daemon serves the zones
		// to the nameserver of the node from then on, zero until then.
		CompletedAt time.Time `json:"completed_at"`

		// Primary is the address the daemon serves the zones on, empty
		// while it does not serve them.
		Primary string `json:"primary"`

		// PrimaryError says why the daemon does not serve the zones, as
		// its port held by another program, cluster.dns naming no
		// nameserver or listener.dns_port negative, or, serving them, that its
		// port is not privileged, so any user of the node may bind it
		// while the daemon is down. Empty otherwise.
		PrimaryError string `json:"primary_error,omitempty"`
	}
)

// DeepCopy returns a copy of the dns state sharing nothing with it.
// Nameservers comes out non-nil, see Heartbeat.DeepCopy.
func (c *Dns) DeepCopy() *Dns {
	n := *c
	n.Nameservers = append([]string{}, c.Nameservers...)
	return &n
}
