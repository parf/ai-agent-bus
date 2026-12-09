package protocol

import "testing"

func TestBareStripsOnlyAnAgentsOwnRealm(t *testing.T) {
	for _, c := range []struct{ name, realm, want string }{
		{"#voyage@parf.us", "parf.us", "#voyage"},
		{"#telegram/work.2@parf.us", "parf.us", "#telegram/work.2"},
		{"#mail/parf+alerts@comfi.com@parf.us", "parf.us", "#mail/parf+alerts@comfi.com@parf.us"},
		{"#imap/parf@comfi.com@h", "h", "#imap/parf@comfi.com@h"},
		{"#voyage", "parf.us", "#voyage"},
		{"#voyage@other.org", "parf.us", "#voyage@other.org"},
		{"#remote:voyage@parf.us", "parf.us", "#remote:voyage@parf.us"},
		{"#voyage@parf.us", "", "#voyage@parf.us"},
		{"alice@parf.us", "parf.us", "alice@parf.us"},
		{"@support@parf.us", "parf.us", "@support@parf.us"},
		{"#voyage@xparf.us", "parf.us", "#voyage@xparf.us"},
		{"#Bad Name@parf.us", "parf.us", "#Bad Name@parf.us"},
	} {
		if got := Bare(c.name, c.realm); got != c.want {
			t.Errorf("Bare(%q, %q) = %q, want %q", c.name, c.realm, got, c.want)
		}
	}
	if got := WithoutRealm("svc/x@parf.us", "parf.us"); got != "svc/x" {
		t.Errorf("WithoutRealm of a service = %q", got)
	}
}
