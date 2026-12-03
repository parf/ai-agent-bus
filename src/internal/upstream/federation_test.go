package upstream

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// daemonBus is a bus with its daemon Owner, as agent-busd starts one, and
// the token store that issues its credentials.
func daemonBus(t *testing.T, owner string) (*core.Bus, *auth.Tokens) {
	t.Helper()
	b, tokens, _ := daemonStore(t, owner)
	return b, tokens
}

// daemonStore is daemonBus with the state it keeps, its key-value store
// included.
func daemonStore(t *testing.T, owner string) (*core.Bus, *auth.Tokens, *memory.State) {
	t.Helper()
	s := memory.NewState()
	b := core.New()
	if err := b.Persistence(s); err != nil {
		t.Fatal(err)
	}
	if err := b.EstablishDaemonOwner(owner); err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.Load(s.Tokens())
	if err != nil {
		t.Fatal(err)
	}
	b.BindCredentials(tokens)
	return b, tokens, s
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// Two daemons on loopback TLS: a remote, with a user for the mount, and this
// bus, which mounts it as g. The local listing shows #g:* for each remote
// agent and queue that user may see, and nothing else from the remote; the
// remote's readers come with it; a listed address is never dialled; and a
// local User with no grant sees none of it.
func TestAMountShowsWhatItsRemoteUserMaySee(t *testing.T) {
	remote, remoteTokens := daemonBus(t, "owner@r")
	must[protocol.User](t)(remote.SetUser("owner@r", protocol.User{Name: "mnt@r", Status: protocol.StatusActive}, true))
	elsewhere := newRemote(t, "sentinel-x")
	for _, r := range []protocol.Record{
		{Name: "#mail@r", Kind: protocol.KindAgent, Owner: "owner@r", Descr: "remote mail", Allow: []string{"mnt@r"}},
		{Name: "jobs@r", Kind: protocol.KindQueue, Owner: "owner@r", Allow: []string{"mnt@r"}},
		{Name: "#secret@r", Kind: protocol.KindAgent, Owner: "owner@r"},
		{Name: "db@r", Kind: protocol.KindService, Owner: "owner@r", Addr: elsewhere.URL, Proto: "https", Allow: []string{"mnt@r"}},
	} {
		must[protocol.Record](t)(remote.Register(r))
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _, _ = remote.Consume(ctx, "#mail@r", "", "", false, false) }()
	daemon := api.New(remote, remoteTokens, "owner@r")
	defer daemon.Close()
	srv := httptest.NewUnstartedServer(daemon.Handler())
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	token := must[string](t)(remoteTokens.Issue("mnt@r"))

	local, _ := daemonBus(t, "boss")
	must[protocol.User](t)(local.SetUser("boss", protocol.User{Name: "ann", Status: protocol.StatusActive}, true))
	must[protocol.Record](t)(local.Register(protocol.Record{Name: "mount/g", Owner: "boss", Kind: protocol.KindService, Addr: srv.URL, Proto: "agent-bus"}))
	cfg, _ := json.Marshal(map[string]string{"pin": tlsdir.FingerprintDER(srv.Certificate().Raw)})
	must[protocol.Record](t)(local.Configure("mount/g", "boss", cfg))
	must[protocol.Record](t)(local.SetSecret("mount/g", "boss", "MOUNT_TOKEN="+token))
	j := &journal{}
	o := fast(j, nil)
	o.Listed = local.MountListed
	mounts := New(o)
	defer mounts.Close()
	local.Upstream(mounts)

	shown := func(caller string) map[string]protocol.Record {
		out := map[string]protocol.Record{}
		for _, r := range local.List(caller, "") {
			if r.Name != "mount/g" && mountedOn(r.Name) {
				out[r.Name] = r
			}
		}
		return out
	}
	eventually(t, "#g:mail@r listed with its reader", func() bool {
		r, ok := shown("boss")["#g:mail@r"]
		return ok && r.Readers != nil && *r.Readers == 1
	})
	got := shown("boss")
	if len(got) != 2 || got["g:jobs@r"].Kind != protocol.KindQueue || got["#g:mail@r"].Descr != "remote mail" || got["#g:mail@r"].Owner != "boss" {
		t.Errorf("the mount shows %v, want #g:mail@r and g:jobs@r alone, owned by boss", got)
	}
	if n := len(shown("ann")); n != 0 {
		t.Errorf("a local User with no grant sees %d mounted records", n)
	}
	if n := elsewhere.ln.accepts.Load(); n != 0 {
		t.Errorf("a listed service's address got %d connections", n)
	}
	if mounts.State("g") != ports.MountOnline {
		t.Error("the mount is not online")
	}
	j.noToken(t, token)
}

func mountedOn(name string) bool {
	n, err := protocol.ParseName(name)
	return err == nil && n.Mount == "g"
}
