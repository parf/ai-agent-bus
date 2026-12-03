package ports

// Upstream holds the daemon's outbound connections to its upstream mounts
// (Plans/R1.0-Release/federation.md#the-mount-record). Core decides which
// mounts exist and are usable; the upstream only connects to those, to each
// one's own address, and to nothing else. Each fetch of a held mount's remote
// listing reaches core through the function the daemon assembles the
// upstream with (core's MountListed), from the upstream's own goroutine and
// never from inside Hold.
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
// token, which goes nowhere but the remote. Gen is the mount record's own
// ID, never handed out again, so a mount deleted and created anew is another
// mount and a listing fetched for the old one is not the new one's. MaxBytes
// caps one listing's body; 0 is the upstream's default.
type Mount struct {
	Prefix, Addr, Pin, Token string
	Gen                      uint32
	MaxBytes                 int
}

// MountState is whether a mount's connection is up.
type MountState string

const (
	MountOnline  MountState = "online"
	MountOffline MountState = "offline"
)

// Listed is one record of a mount's remote listing, as the mount's user may
// see it: its remote name, kind, description and reader count. It is the
// remote's word; core decides what of it is shown, and under which name.
type Listed struct {
	Name, Kind, Descr string
	Readers           int
}
