package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/display"
	"github.com/parf/ai-agent-bus/internal/store/sqlite"
)

// bareNames is `agent-busd bare-names`: the offline migration that gives this
// node's own-realm names their bare spelling (Plans/R1.2/short-names.md#shape).
// It runs only with the daemon stopped, and only on the names it is given.
func bareNames(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-busd bare-names", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketDefault, _ := api.DefaultSocketPath()
	db := fs.String("db", env("AGENT_BUS_DB", defaultDB()), "the stopped daemon's SQLite database")
	sock := fs.String("socket", env("AGENT_BUS_SOCKET", socketDefault), "the daemon's socket: a daemon answering there refuses the run")
	var only values
	fs.Var(&only, "only", "a name to move, either spelling; repeat for more")
	onlyFile := fs.String("only-file", "", "a file of names to move, one per line; a line starting \"# \" is a comment")
	all := fs.Bool("all", false, "move every own-realm name, for a node with nothing to keep")
	dry := fs.Bool("dry-run", false, "print every change and write nothing; with no names, list the candidates")
	if err := display.ParseFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "bare-names: %v\n", err)
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "bare-names: unexpected arguments: %v\n", fs.Args())
		return 2
	}
	names := map[string]bool{}
	for _, n := range only {
		names[strings.TrimSpace(n)] = true
	}
	if *onlyFile != "" {
		if err := readNames(*onlyFile, names); err != nil {
			fmt.Fprintf(stderr, "bare-names: %v\n", err)
			return 1
		}
	}
	if *all && len(names) != 0 {
		fmt.Fprintln(stderr, "bare-names: --all moves every name; give it alone, or name the names")
		return 2
	}
	listing := !*all && len(names) == 0
	if listing && !*dry {
		fmt.Fprintln(stderr, "bare-names: name the names to move with --only or --only-file, or --all; --dry-run alone lists the candidates")
		return 2
	}
	readOnly := *dry || listing
	// A run that writes needs the daemon stopped: one answering on its socket
	// refuses it, and the database's own lock refuses a daemon on another one.
	// A dry run opens read-only, so it may read a copy while the daemon runs.
	if !readOnly && daemonAnswers("bare-names", *sock, stderr) {
		return 1
	}
	st, err := sqlite.OpenCurrent(*db, readOnly)
	if err != nil {
		fmt.Fprintf(stderr, "bare-names: %v\n", err)
		return 1
	}
	closed := false
	defer func() {
		if !closed {
			st.Close()
		}
	}()
	rep, err := st.BareNames(sqlite.BarePlan{Daemon: core.DaemonAgent, Only: names, All: *all, DryRun: readOnly})
	if rep.Realm != "" {
		fmt.Fprintf(stdout, "realm %s\n", rep.Realm)
	}
	for _, c := range rep.Collisions {
		fmt.Fprintf(stdout, "taken: %s\n", c)
	}
	if err != nil {
		fmt.Fprintf(stderr, "bare-names: %v\n", err)
		return 1
	}
	if listing {
		for _, n := range rep.Candidates {
			fmt.Fprintln(stdout, n)
		}
		fmt.Fprintf(stdout, "%d records could move; nothing was written\n", len(rep.Candidates))
		return 0
	}
	closed = true
	return reportRun("bare-names", rep, *dry, st, *db, stdout, stderr)
}

// reportRun prints what an offline run changed, or would, and after a run
// that wrote checks that the daemon loads the result. It closes st.
func reportRun(cmd string, rep sqlite.BareReport, dry bool, st *sqlite.Store, db string, stdout, stderr io.Writer) int {
	closed := false
	defer func() {
		if !closed {
			st.Close()
		}
	}()
	sort.SliceStable(rep.Changes, func(i, j int) bool { return rep.Changes[i].Where < rep.Changes[j].Where })
	for _, c := range rep.Changes {
		if c.Rows != 0 {
			fmt.Fprintf(stdout, "%s: %s -> %s (%d rows)\n", c.Where, c.From, c.To, c.Rows)
		} else {
			fmt.Fprintf(stdout, "%s: %s -> %s\n", c.Where, c.From, c.To)
		}
	}
	for _, n := range rep.Unused {
		fmt.Fprintf(stdout, "not found, nothing moved: %s\n", n)
	}
	for _, n := range rep.Dangling {
		fmt.Fprintf(stdout, "dangling, unchanged: %s names no record\n", n)
	}
	for _, m := range rep.Mentions {
		fmt.Fprintf(stdout, "free text, unchanged: %s\n", m)
	}
	if dry {
		fmt.Fprintf(stdout, "%d changes; dry run, nothing was written\n", len(rep.Changes))
		return 0
	}
	fmt.Fprintf(stdout, "%d changes written\n", len(rep.Changes))
	// The daemon's own start, minus serving: what it would refuse is said now.
	// The daemon takes the database alone, so the check opens it afresh.
	closed = true
	if err := st.Close(); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", cmd, err)
		return 1
	}
	if err := servable(db); err != nil {
		fmt.Fprintf(stderr, "%s: the daemon would refuse the result: %v; restore the backup taken before the run\n", cmd, err)
		return 1
	}
	fmt.Fprintln(stdout, "the daemon loads the result")
	return 0
}

// daemonAnswers says, and tells stderr, that a daemon answers on sock: a run
// that writes needs it stopped.
func daemonAnswers(cmd, sock string, stderr io.Writer) bool {
	if sock == "" {
		return false
	}
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	fmt.Fprintf(stderr, "%s: a daemon answers on %s; stop it first\n", cmd, sock)
	return true
}

func readNames(path string, into map[string]bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// A name starts with #, so a comment is a line starting "# ".
		line := strings.TrimSpace(sc.Text())
		if line != "" && line != "#" && !strings.HasPrefix(line, "# ") {
			into[line] = true
		}
	}
	return sc.Err()
}

// servable checks the store as the daemon's start does: the supervisor's
// pass over records, credentials and local accounts, then the bus's restore
// of every record and User.
func servable(path string) error {
	if _, err := supervisorAccounts(config{db: path}); err != nil {
		return err
	}
	st, err := sqlite.OpenCurrent(path, true)
	if err != nil {
		return err
	}
	defer st.Close()
	snap, err := st.Load()
	if err != nil {
		return err
	}
	return core.New().Restore(snap)
}
