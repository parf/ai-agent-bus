package ports

// Upstream holds the daemon's outbound connections to its upstream mounts
// (Plans/R1.0-Release/federation.md#the-mount-record). Core decides which
// mounts exist and are usable; the upstream only connects to those, to each
// one's own address, and to nothing else.
type Upstream interface {
	// Hold replaces the set of mounts to keep connected: a new or changed
	// mount is dialled, and one no longer in the set is closed and stays
	// closed. It returns at once and never calls back into core, which calls
	// it holding its lock.
	Hold([]Mount)
	// State is a held mount's connection, by prefix; offline for any other.
	State(prefix string) MountState
}

// Mount is one usable mount: its prefix, the remote's https:// address, the
// pinned fingerprint or "" for the system's roots, and the remote user's
// token, which goes nowhere but the remote.
type Mount struct {
	Prefix, Addr, Pin, Token string
}

// MountState is whether a mount's connection is up.
type MountState string

const (
	MountOnline  MountState = "online"
	MountOffline MountState = "offline"
)
