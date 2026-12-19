package core

import "testing"

// Seeding a new database's daemon Owner and local-account mappings writes
// no audit entry: no caller exists yet (docs/constitution.md#audit-entries, Q479). The
// same start still audits the realm it picks, and a later start writes none.
func TestStartupSeedingWritesNoAuditEntryButTheRealmIsAudited(t *testing.T) {
	b := New()
	j := &audits{}
	b.Journal(j)
	if err := b.EstablishDaemon("owner@h", map[string]string{"local": "owner@h", "other": "owner@h"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.users["owner@h"]; !ok || b.DaemonOwner() != "owner@h" || len(b.activeAccounts) != 2 {
		t.Fatal("fixture: seeding did not create the Owner and its account mappings")
	}
	if len(j.entries) != 0 {
		t.Fatalf("seeding was audited: %+v", j.entries)
	}
	if err := b.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	if len(j.entries) != 1 || j.entries[0].Actor != "(daemon start)" || j.entries[0].Operation != "set realm" {
		t.Fatalf("first-start realm: %+v", j.entries)
	}
	j.entries = nil
	if err := b.EstablishDaemon("owner@h", map[string]string{"local": "owner@h"}); err != nil {
		t.Fatal(err)
	}
	if err := b.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	if len(j.entries) != 0 {
		t.Fatalf("a later start was audited: %+v", j.entries)
	}
}
