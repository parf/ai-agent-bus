package main

import (
	"bytes"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func runRename(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := renameRecord(args, &out, &errs)
	return code, out.String() + errs.String()
}

// A dry run prints the run and writes nothing; the run then writes the same
// changes, list entries included, and the daemon loads the result.
func TestRenameRecordMovesAnAgentAndTheEntriesNamingIt(t *testing.T) {
	path := bareDB(t)
	before := names(t, path)
	code, out := runRename(t, "--db="+path, "--socket=", "--dry-run", "#voyage@parf.us=#nc-voyage@parf.us")
	if code != 0 || !strings.Contains(out, "record #voyage@parf.us: #voyage@parf.us -> #nc-voyage@parf.us") || !strings.Contains(out, "dry run, nothing was written") {
		t.Fatalf("%d %s", code, out)
	}
	if names(t, path) != before {
		t.Fatal("a dry run wrote")
	}
	code, out = runRename(t, "--db="+path, "--socket=", "#voyage@parf.us=#nc-voyage@parf.us")
	if code != 0 || !strings.Contains(out, "record #mdhouse@parf.us allow: #voyage@parf.us(write) -> #nc-voyage@parf.us(write)") || !strings.Contains(out, "the daemon loads the result") {
		t.Fatalf("%d %s", code, out)
	}
	if got := names(t, path); !strings.Contains(got, "#nc-voyage@parf.us ") || strings.Contains(got, "#voyage@parf.us") {
		t.Fatal(got)
	}
}

func TestRenameRecordRefusesWhileTheDaemonAnswersAndBadArguments(t *testing.T) {
	path := bareDB(t)
	sock := filepath.Join(t.TempDir(), "bus.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	before := names(t, path)
	if code, out := runRename(t, "--db="+path, "--socket="+sock, "#voyage@parf.us=#nc-voyage@parf.us"); code != 1 || !strings.Contains(out, "a daemon answers on "+sock) {
		t.Fatalf("%d %s", code, out)
	}
	for _, args := range [][]string{{}, {"#voyage@parf.us"}, {"=#x"}, {"#voyage@parf.us=#a", "#voyage@parf.us=#b"}} {
		if code, out := runRename(t, append([]string{"--db=" + path, "--socket="}, args...)...); code != 2 {
			t.Errorf("%v: %d %s", args, code, out)
		}
	}
	if code, out := runRename(t, "--db="+path, "--socket=", "#voyage@parf.us=#mdhouse@parf.us"); code != 1 || !strings.Contains(out, "taken: record #mdhouse@parf.us holds #mdhouse@parf.us") {
		t.Fatalf("%d %s", code, out)
	}
	if names(t, path) != before {
		t.Fatal("a refused run wrote")
	}
}
