package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/display"
	"github.com/parf/ai-agent-bus/internal/store/sqlite"
)

// renameRecord is `agent-busd rename-record '<old>=<new>' ...`: an offline
// rename of agent records, each with every stored name pointing at it, by the
// same writer as bare-names (docs/administration.md#rename-an-agent-record).
func renameRecord(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-busd rename-record", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketDefault, _ := api.DefaultSocketPath()
	db := fs.String("db", env("AGENT_BUS_DB", defaultDB()), "the stopped daemon's SQLite database")
	sock := fs.String("socket", env("AGENT_BUS_SOCKET", socketDefault), "the daemon's socket: a daemon answering there refuses the run")
	dry := fs.Bool("dry-run", false, "print every change and write nothing")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: agent-busd rename-record [--db=<path>] [--socket=<path>] [--dry-run] '<old>=<new>' ...")
		fs.PrintDefaults()
	}
	if err := display.ParseFlags(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintf(stderr, "rename-record: %v\n", err)
		return 2
	}
	if fs.NArg() == 0 {
		fmt.Fprintln(stderr, "rename-record: name each agent record to rename as '<old>=<new>', exact names as stored")
		return 2
	}
	moves := map[string]string{}
	for _, a := range fs.Args() {
		old, to, ok := strings.Cut(a, "=")
		old, to = strings.TrimSpace(old), strings.TrimSpace(to)
		if !ok || old == "" || to == "" {
			fmt.Fprintf(stderr, "rename-record: %q is not '<old>=<new>'\n", a)
			return 2
		}
		if _, twice := moves[old]; twice {
			fmt.Fprintf(stderr, "rename-record: %s is given twice\n", old)
			return 2
		}
		moves[old] = to
	}
	if !*dry && daemonAnswers("rename-record", *sock, stderr) {
		return 1
	}
	st, err := sqlite.OpenCurrent(*db, *dry)
	if err != nil {
		fmt.Fprintf(stderr, "rename-record: %v\n", err)
		return 1
	}
	rep, err := st.RenameRecords(sqlite.RenamePlan{Daemon: core.DaemonAgent, Moves: moves, DryRun: *dry})
	for _, c := range rep.Collisions {
		fmt.Fprintf(stdout, "taken: %s\n", c)
	}
	if err != nil {
		st.Close()
		fmt.Fprintf(stderr, "rename-record: %v\n", err)
		return 1
	}
	return reportRun("rename-record", rep, *dry, st, *db, stdout, stderr)
}
