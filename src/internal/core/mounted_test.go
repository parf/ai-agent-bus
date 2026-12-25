package core

import (
	"errors"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// A mounted name is created only by its mount: every local path that creates
// a record or a User refuses one, for any caller, the daemon Owner included,
// and leaves nothing behind (Plans/R1.0-Release/federation.md#names). Each
// path first creates the same shape of name without the prefix, so a refusal
// is the ":" and nothing else.
func TestEveryLocalCreatePathRefusesAMountedName(t *testing.T) {
	const owner = "owner@h"
	// A fresh daemon's owner seed becomes its first User and record, from
	// setup (EstablishDaemon) and from an embedded API (EstablishDaemonOwner).
	for path, establish := range map[string]func(*Bus, string) error{
		"establish daemon":       func(b *Bus, seed string) error { return b.EstablishDaemon(seed, nil) },
		"establish daemon owner": (*Bus).EstablishDaemonOwner,
	} {
		for seed, refused := range map[string]bool{owner: false, "g:" + owner: true} {
			fresh := New()
			if err := fresh.Persistence(memory.NewState()); err != nil {
				t.Fatal(err)
			}
			err := establish(fresh, seed)
			if refused != errors.Is(err, ErrBadName) || !refused && err != nil {
				t.Fatalf("%s with the seed %s: %v", path, seed, err)
			}
			if _, made := fresh.users[seed]; made == refused {
				t.Fatalf("%s with the seed %s: user made %v", path, seed, made)
			}
			if _, made := fresh.records[seed]; made == refused {
				t.Fatalf("%s with the seed %s: record made %v", path, seed, made)
			}
		}
	}

	b, _, _ := transferBus(t, owner)
	register := []struct {
		path   string
		create func(protocol.Record) error
	}{
		{"register", func(r protocol.Record) error { _, err := b.Register(r); return err }},
		{"register-new", func(r protocol.Record) error { _, err := b.RegisterNew(r); return err }},
		{"register-issuing", func(r protocol.Record) error { _, _, err := b.RegisterIssuing(r, true, nil, nil); return err }},
	}
	for _, via := range register {
		for _, shape := range []struct {
			local, mounted string
			r              protocol.Record
		}{
			{"#x-" + via.path + "@h", "#g:x-" + via.path + "@h", protocol.Record{Kind: protocol.KindAgent}},
			{"svc-" + via.path + "@h", "g:svc-" + via.path + "@h", protocol.Record{Kind: protocol.KindService, Addr: "h:1", Proto: "https"}},
			{"jobs-" + via.path + "@h", "g:jobs-" + via.path + "@h", protocol.Record{Kind: protocol.KindQueue}},
		} {
			local, mounted := shape.r, shape.r
			local.Name, local.Owner = shape.local, owner
			mounted.Name, mounted.Owner = shape.mounted, owner
			if err := via.create(local); err != nil {
				t.Fatalf("%s: the local %s was refused: %v", via.path, local.Name, err)
			}
			if err := via.create(mounted); !errors.Is(err, ErrBadName) {
				t.Fatalf("%s: %s was created or refused for another reason: %v", via.path, mounted.Name, err)
			}
		}
	}

	config := []byte(`{"k":"v"}`)
	if _, err := b.Configure("#configured@h", owner, config); err != nil {
		t.Fatalf("configure created no local agent: %v", err)
	}
	if _, err := b.Configure("#g:configured@h", owner, config); !errors.Is(err, ErrBadName) {
		t.Fatalf("configure created a mounted agent: %v", err)
	}

	if _, err := b.SetUser(owner, protocol.User{Name: "carol@h"}, true); err != nil {
		t.Fatalf("the local user was refused: %v", err)
	}
	if _, err := b.SetUser(owner, protocol.User{Name: "g:carol@h"}, true); !errors.Is(err, ErrBadName) {
		t.Fatalf("a mounted user was created: %v", err)
	}

	for _, group := range []string{"@ops@h", "@owner@h/ops"} {
		if err := b.SetGroup(owner, group, nil); err != nil {
			t.Fatalf("the local group %s was refused: %v", group, err)
		}
	}
	for _, group := range []string{"@g:ops@h", "@g:owner@h/ops", "@owner@h/g:ops"} {
		if err := b.SetGroup(owner, group, nil); !errors.Is(err, ErrBadName) {
			t.Fatalf("the group %s was created: %v", group, err)
		}
	}

	for name, data := range map[string]RecordBackup{
		"#g:restored@h": {Format: 1, Records: []protocol.Record{{Name: "#g:restored@h", Kind: protocol.KindAgent, Owner: owner}}},
		"g:dave@h":      {Format: 1, Users: []protocol.User{{Name: "g:dave@h", Status: protocol.StatusActive}}},
	} {
		if _, err := b.ImportRecords(owner, data, ImportChoices{}); err == nil {
			t.Fatalf("import created %s", name)
		}
	}
	if _, err := b.ImportRecords(owner, RecordBackup{Format: 1, Records: []protocol.Record{{Name: "#restored@h", Kind: protocol.KindAgent, Owner: owner}}}, ImportChoices{}); err != nil {
		t.Fatalf("import refused the local record: %v", err)
	}

	for name := range b.records {
		if localName(name) != nil {
			t.Errorf("%s exists", name)
		}
	}
	for name := range b.users {
		if localName(name) != nil {
			t.Errorf("user %s exists", name)
		}
	}
}
