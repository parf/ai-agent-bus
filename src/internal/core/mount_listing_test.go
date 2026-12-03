package core

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// S4: a held mount's remote listing shows here as #g:*, through core's
// MountListed alone (Plans/R1.0-Release/federation.md#when-a-mounted-name-appears-and-goes).

// listedBus is mountBus with mount/g held and its connection up.
func listedBus(t *testing.T) (*Bus, *fakeUpstream, ports.Mount, *reports) {
	t.Helper()
	b := mountBus(t)
	j := &reports{}
	b.Journal(j)
	up := &fakeUpstream{}
	up.set("g", true)
	b.Upstream(up)
	held := up.held(t)
	if len(held) != 1 {
		t.Fatalf("mount/g is not held: %+v", held)
	}
	return b, up, held[0], j
}

// readers is what a caller's listing says of name: its reader count, and
// whether it is listed at all.
func readers(b *Bus, caller, name string) (int, bool) {
	for _, r := range b.List(caller, "") {
		if r.Name == name {
			if r.Readers == nil {
				return -1, true
			}
			return *r.Readers, true
		}
	}
	return 0, false
}

var remoteListing = []ports.Listed{
	{Name: "#mail@a", Kind: protocol.KindAgent, Descr: "remote mail", Readers: 2},
	{Name: "jobs@a", Kind: protocol.KindQueue},
	{Name: "alice@a", Kind: protocol.KindUser, Readers: 1},
	{Name: "@ops@a", Kind: protocol.KindGroup},
	{Name: "db@a", Kind: protocol.KindService},
	{Name: "news@a", Kind: "sentinel-kind"},
}

// A5 and A6: each remote agent and queue gets its local record under the
// prefix, owned by the mount's Owner and private: a local User without a
// grant does not see it, and a grant opens exactly that record. Nothing is
// created under the remote's own name.
func TestAListingCreatesPrivateMountedRecords(t *testing.T) {
	b, _, m, _ := listedBus(t)
	b.MountListed(m, remoteListing)
	for _, name := range []string{"#mail@a", "jobs@a", "g:alice@a", "alice@a", "g:db@a", "db@a", "g:news@a"} {
		if _, ok := b.records[name]; ok {
			t.Errorf("the listing created %s", name)
		}
	}
	for name, kind := range map[string]string{"#g:mail@a": protocol.KindAgent, "g:jobs@a": protocol.KindQueue} {
		r, ok := b.records[name]
		if !ok {
			t.Fatalf("%s was not created", name)
		}
		if r.Kind != kind || r.Owner != "boss" || len(r.Allow) != 0 {
			t.Errorf("%s is kind %s, owner %s, allow %v; want %s, boss, private", name, r.Kind, r.Owner, r.Allow, kind)
		}
	}
	if n, ok := readers(b, "boss", "#g:mail@a"); !ok || n != 2 {
		t.Errorf("the mount's Owner sees #g:mail@a with %d readers (listed %v), want 2", n, ok)
	}
	if _, ok := readers(b, "ann", "#g:mail@a"); ok {
		t.Error("a local User with no grant sees #g:mail@a")
	}
	if _, ok := b.Lookup("ann", "#g:mail@a"); ok {
		t.Error("a local User with no grant looks up #g:mail@a")
	}
	allow := []string{"ann"}
	if _, err := b.Manage("boss", Management{Name: "#g:mail@a", Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	if _, ok := readers(b, "ann", "#g:mail@a"); !ok {
		t.Error("the grant does not open #g:mail@a to ann")
	}
	if _, ok := readers(b, "ann", "g:jobs@a"); ok {
		t.Error("a grant on #g:mail@a opens g:jobs@a")
	}
	// A later listing keeps the grant: the record is not created again.
	b.MountListed(m, remoteListing)
	if r := b.records["#g:mail@a"]; len(r.Allow) != 1 {
		t.Errorf("a second listing replaced the record: allow %v", r.Allow)
	}
}

// Remote users and groups are not shown yet, and neither are services,
// pub/subs and resources: each kind is journalled once, by count, never by
// the remote's words.
func TestAListingSaysWhatItDoesNotShow(t *testing.T) {
	b, _, m, j := listedBus(t)
	b.MountListed(m, remoteListing)
	b.MountListed(m, remoteListing)
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, want := range []string{
		"mount g does not show 1 remote user records",
		"mount g does not show 1 remote group records",
		"mount g does not show 1 remote service records",
		"mount g does not show 1 remote records of a kind this bus does not know",
	} {
		n := 0
		for _, line := range j.lines {
			if strings.Contains(line, want) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%q journalled %d times, want once: %q", want, n, j.lines)
		}
	}
	for _, line := range j.lines {
		for _, remote := range []string{"alice", "ops", "db@a", "sentinel-kind", "news"} {
			if strings.Contains(line, remote) {
				t.Errorf("the journal repeats the remote's %q: %q", remote, line)
			}
		}
	}
}

// A mounted record is shown offline, readers 0, whenever its listing cannot
// vouch for it: the connection is down, the listing no longer names it, or
// the mount is no longer held. It is kept, with its grants.
func TestAMountedRecordIsOfflineWhenItsMountCannotVouchForIt(t *testing.T) {
	b, up, m, _ := listedBus(t)
	b.MountListed(m, remoteListing)
	if n, _ := readers(b, "boss", "#g:mail@a"); n != 2 {
		t.Fatalf("online with 2 remote readers shows %d", n)
	}
	up.set("g", false)
	if n, _ := readers(b, "boss", "#g:mail@a"); n != 0 {
		t.Errorf("with the connection down, #g:mail@a shows %d readers", n)
	}
	up.set("g", true)
	b.MountListed(m, remoteListing[1:])
	if n, ok := readers(b, "boss", "#g:mail@a"); !ok || n != 0 {
		t.Errorf("gone from the listing, #g:mail@a shows %d readers (listed %v), want kept with 0", n, ok)
	}
	b.MountListed(m, remoteListing)
	inactive := protocol.StatusInactive
	if _, err := b.Manage("boss", Management{Name: "mount/g", Status: &inactive}); err != nil {
		t.Fatal(err)
	}
	if n, ok := readers(b, "boss", "#g:mail@a"); !ok || n != 0 {
		t.Errorf("with mount/g not held, #g:mail@a shows %d readers (listed %v), want kept with 0", n, ok)
	}
}

// A6: only the held mount's own listing creates a mounted name. One from a
// mount not held, or held as another, creates nothing.
func TestOnlyTheHeldMountsListingCreatesItsNames(t *testing.T) {
	b, _, m, _ := listedBus(t)
	stale := m
	stale.Token = "sentinel-old"
	other := m
	other.Prefix = "h"
	b.MountListed(stale, remoteListing)
	b.MountListed(other, remoteListing)
	for name := range b.records {
		if strings.Contains(name, ":") {
			t.Errorf("a listing from a mount not held created %s", name)
		}
	}
}

// A remote name too long under the prefix is shown only through its alias in
// the mount's Configuration; without one it is hidden, and the journal says
// how many. A name the remote spells wrongly, or one already mounted there,
// is not shown.
func TestALongRemoteNameIsShownOnlyThroughItsAlias(t *testing.T) {
	b, up, _, j := listedBus(t)
	// 63 characters there, 65 here: the remote may hold it, and it is too
	// long under the prefix.
	long := "#" + strings.Repeat("x", 48) + "@realm.example"
	listing := []ports.Listed{
		{Name: long, Kind: protocol.KindAgent},
		{Name: "#h:chained@a", Kind: protocol.KindAgent},
		{Name: "mail@a", Kind: protocol.KindAgent},
	}
	b.MountListed(up.held(t)[0], listing)
	for name := range b.records {
		if strings.Contains(name, ":") {
			t.Errorf("created %s", name)
		}
	}
	if !j.has("mount g hides 1 remote names over 64 characters with no alias") || !j.has("mount g skips 2 remote names it cannot show") {
		t.Errorf("the journal does not say what is hidden: %q", j.lines)
	}
	cfg, _ := json.Marshal(map[string]any{"aliases": map[string]string{long: "#g:cs1"}})
	if _, err := b.Configure("mount/g", "boss", cfg); err != nil {
		t.Fatal(err)
	}
	b.MountListed(up.held(t)[0], listing)
	if r, ok := b.records["#g:cs1"]; !ok || r.Owner != "boss" {
		t.Errorf("the alias does not show the long name as #g:cs1: %+v", r)
	}
}

// A remote queue named mount/x is shown as g:mount/x, a mounted queue and
// never a mount: it is not held, and no line calls it an unusable mount.
func TestAMountedQueueNamedLikeAMountIsNoMount(t *testing.T) {
	b, up, m, j := listedBus(t)
	b.MountListed(m, []ports.Listed{{Name: "mount/x@a", Kind: protocol.KindQueue}})
	if r, ok := b.records["g:mount/x@a"]; !ok || r.Kind != protocol.KindQueue {
		t.Fatalf("g:mount/x@a is not a mounted queue: %+v", r)
	}
	if got := up.held(t); len(got) != 1 || got[0].Prefix != "g" {
		t.Errorf("the mounted queue changed what is held: %+v", got)
	}
	if j.has("not used as a mount") {
		t.Errorf("the mounted queue is called an unusable mount: %q", j.lines)
	}
}

// M1, M2: configure, secret and credential issue on a mounted name are
// refused by the name alone, the same for its Owner and for anybody, whether
// or not the record exists; and no credential is accepted for one.
func TestAMountedNameTakesNoLocalConfigurationSecretOrCredential(t *testing.T) {
	b, _, m, _ := listedBus(t)
	b.MountListed(m, remoteListing)
	before := b.records["#g:mail@a"]
	minted := false
	mint := func(string, ports.CredentialPair) (string, error) { minted = true; return "sentinel-token", nil }
	verbs := map[string]func(caller, name string) error{
		"configure": func(c, n string) error { _, err := b.Configure(n, c, json.RawMessage(`{}`)); return err },
		"secret":    func(c, n string) error { _, err := b.SetSecret(n, c, "K=v"); return err },
		"issue":     func(c, n string) error { _, err := b.IssueFor(c, n, mint); return err },
	}
	for verb, call := range verbs {
		var said []string
		for _, caller := range []string{"boss", "ann"} {
			for _, name := range []string{"#g:mail@a", "#g:nothing@a"} {
				err := call(caller, name)
				if !errors.Is(err, ErrBadName) || !strings.Contains(err.Error(), "is a mounted name") {
					t.Errorf("%s %s by %s: %v, want the mounted-name refusal", verb, name, caller, err)
					continue
				}
				said = append(said, strings.ReplaceAll(err.Error(), name, "NAME"))
			}
		}
		for _, s := range said {
			if s != said[0] {
				t.Errorf("%s answers differently by owner or existence: %q", verb, said)
				break
			}
		}
	}
	if minted {
		t.Error("a credential was minted for a mounted name")
	}
	if r := b.records["#g:mail@a"]; string(r.Config) != string(before.Config) || r.Secret != "" {
		t.Errorf("the mounted record's private values changed: config %s, secret %q", r.Config, r.Secret)
	}
	// The pair a token for #g:mail@a would carry: its Owner's and its own ID.
	pair := ports.CredentialPair{UserID: b.users["boss"].ID, AgentID: b.records["#g:mail@a"].ID}
	if err := b.CheckCredential("#g:mail@a", pair); !errors.Is(err, ErrStaleCredential) {
		t.Errorf("a credential for a mounted name is not refused: %v", err)
	}
}

// M3: a record export leaves mounted records out, since the listing brings
// them back, and the journal says how many; its import restores the mount
// alone, and an import that carries a mounted record is still refused.
func TestARecordExportLeavesMountedRecordsOut(t *testing.T) {
	b, _, m, j := listedBus(t)
	b.MountListed(m, remoteListing)
	data, names, err := b.ExportRecords("boss", RecordSelection{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.Contains(n, ":") {
			t.Errorf("the export names %s", n)
		}
	}
	mountIn := false
	for _, r := range data.Records {
		if strings.Contains(r.Name, ":") {
			t.Errorf("the export carries %s", r.Name)
		}
		mountIn = mountIn || r.Name == "mount/g"
	}
	if !mountIn {
		t.Error("the export leaves out mount/g itself")
	}
	if !j.has("the record export left out 2 mounted records") {
		t.Errorf("the journal does not say how many were left out: %q", j.lines)
	}
	target, _, _ := transferBus(t, "boss")
	if _, err := target.ImportRecords("boss", data, ImportChoices{KeepExisting: []string{"all"}}); err != nil {
		t.Fatalf("the export does not import: %v", err)
	}
	if _, ok := target.records["mount/g"]; !ok {
		t.Error("the import did not restore mount/g")
	}
	for name := range target.records {
		if strings.Contains(name, ":") {
			t.Errorf("the import created %s", name)
		}
	}
	data.Records = append(data.Records, b.records["#g:mail@a"])
	fresh, _, _ := transferBus(t, "boss")
	if _, err := fresh.ImportRecords("boss", data, ImportChoices{KeepExisting: []string{"all"}}); err == nil {
		t.Error("an import carrying a mounted record was accepted")
	}
}

// A mounted name takes no grant, membership or maintenance: it is a target
// and never a local caller, so any of them would mean nothing, and no export
// carries a reference to one. Its Personal records' grants and all import on
// a fresh node.
func TestAMountedNameTakesNoGrantMembershipOrMaintenance(t *testing.T) {
	b, _, m, _ := listedBus(t)
	b.MountListed(m, remoteListing)
	allow := []string{"#g:mail@a"}
	if _, err := b.Manage("boss", Management{Name: "#helper", Allow: &allow}); !errors.Is(err, ErrBadName) {
		t.Errorf("a grant to a mounted name: %v", err)
	}
	if _, err := b.Register(protocol.Record{Name: "#other", Owner: "boss", Allow: []string{"g:jobs@a(reader)"}}); !errors.Is(err, ErrBadName) {
		t.Errorf("a record registered with a grant to a mounted name: %v", err)
	}
	if err := b.SetGroup("boss", "@crew", []string{"ann", "#g:mail@a"}); !errors.Is(err, ErrBadName) {
		t.Errorf("a group with a mounted member: %v", err)
	}
	if err := b.SetGroup("boss", "@crew", []string{"ann"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("boss", Management{Name: "@crew", Add: &ListDelta{Allow: []string{"#g:mail@a"}}}); !errors.Is(err, ErrBadName) {
		t.Errorf("a mounted member added: %v", err)
	}
	maint := protocol.MaintainerList{"#g:mail@a"}
	if _, err := b.Manage("boss", Management{Name: "#helper", Maintainers: &maint}); !errors.Is(err, ErrBadName) {
		t.Errorf("a mounted maintainer: %v", err)
	}
	// A mounted group's name is refused as such, before any group lookup.
	group := []string{"@g:ops@a"}
	if _, err := b.Manage("boss", Management{Name: "#helper", Allow: &group}); err == nil || !strings.Contains(err.Error(), "never a local caller") {
		t.Errorf("a grant to a mounted group: %v", err)
	}
	groupMaint := protocol.MaintainerList{"@g:ops@a"}
	if _, err := b.Manage("boss", Management{Name: "#helper", Maintainers: &groupMaint}); err == nil || !strings.Contains(err.Error(), "never a local caller") {
		t.Errorf("a mounted group as maintainer: %v", err)
	}
	if _, err := b.Manage("boss", Management{Name: "#helper", Add: &ListDelta{Maintainers: []string{"g:jobs@a"}}}); !errors.Is(err, ErrBadName) {
		t.Errorf("a mounted maintainer added: %v", err)
	}
	if _, err := b.Register(protocol.Record{Name: "#notes", Owner: "boss", Tags: []string{"personal"}, Allow: []string{"#helper"}}); err != nil {
		t.Fatal(err)
	}
	data, _, err := b.ExportRecords("boss", RecordSelection{})
	if err != nil {
		t.Fatal(err)
	}
	fresh := func() *Bus {
		target, _, _ := transferBus(t, "boss")
		if _, err := target.SetUser("boss", protocol.User{Name: "ann", Status: protocol.StatusActive}, true); err != nil {
			t.Fatal(err)
		}
		return target
	}
	target := fresh()
	if _, err := target.ImportRecords("boss", data, ImportChoices{KeepExisting: []string{"all"}}); err != nil {
		t.Fatalf("the export does not import on a fresh node: %v", err)
	}
	if r := target.records["@crew"]; len(r.Allow) != 1 || r.Allow[0] != "ann" {
		t.Errorf("@crew imported as %v", r.Allow)
	}
	if r := target.records["#notes"]; len(r.Allow) != 1 || r.Allow[0] != "#helper" {
		t.Errorf("the Personal #notes imported with grants %v", r.Allow)
	}
	for i := range data.Records {
		if data.Records[i].Name == "#notes" {
			data.Records[i].Allow = []string{"#g:mail@a"}
		}
	}
	if _, err := fresh().ImportRecords("boss", data, ImportChoices{KeepExisting: []string{"all"}}); err == nil {
		t.Error("an import carrying a grant to a mounted name was accepted")
	}
}

// A reference to a mounted name stored before writes refused one survives a
// restart, since a load never refuses; a full export leaves each out, direct
// and role grants and maintainers alike, says how many beside the records it
// leaves out, and imports on a fresh node.
func TestARecordExportLeavesStoredReferencesToMountedNamesOut(t *testing.T) {
	b, _, m, _ := listedBus(t)
	b.MountListed(m, remoteListing)
	b.mu.Lock()
	r := b.records["#helper"]
	r.Allow = []string{"#g:mail@a", "g:jobs@a(reader)", "ann"}
	r.Maintainers = protocol.MaintainerList{"#g:mail@a", "mia"}
	b.setRecord("#helper", r)
	if err := b.commit(); err != nil {
		b.mu.Unlock()
		t.Fatal(err)
	}
	b.mu.Unlock()
	st, ok := b.store.(*memory.State)
	if !ok {
		t.Fatalf("the store is %T", b.store)
	}
	saved, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	back := New()
	j := &reports{}
	back.Journal(j)
	if err := back.Restore(saved); err != nil {
		t.Fatal(err)
	}
	if err := back.Persistence(st); err != nil {
		t.Fatal(err)
	}
	if r := back.records["#helper"]; len(r.Allow) != 3 || len(r.Maintainers) != 2 {
		t.Fatalf("the restart did not keep the stored references: allow %v, maintainers %v; ignored %v, journal %q", r.Allow, r.Maintainers, back.ignored, j.lines)
	}
	data, _, err := back.ExportRecords("boss", RecordSelection{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range data.Records {
		if r.Name != "#helper" {
			continue
		}
		if !reflect.DeepEqual(r.Allow, []string{"ann"}) || !reflect.DeepEqual(r.Maintainers, protocol.MaintainerList{"mia"}) {
			t.Errorf("the export carries allow %v, maintainers %v", r.Allow, r.Maintainers)
		}
	}
	if !j.has("the record export left out 2 mounted records and 3 references to mounted names") {
		t.Errorf("the journal does not count the references: %q", j.lines)
	}
	target, _, _ := transferBus(t, "boss")
	for _, u := range []string{"ann", "mia"} {
		if _, err := target.SetUser("boss", protocol.User{Name: u, Status: protocol.StatusActive}, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := target.ImportRecords("boss", data, ImportChoices{KeepExisting: []string{"all"}}); err != nil {
		t.Fatalf("the export does not import on a fresh node: %v", err)
	}
	if r := target.records["#helper"]; !reflect.DeepEqual(r.Allow, []string{"ann"}) {
		t.Errorf("#helper imported with allow %v", r.Allow)
	}
}
