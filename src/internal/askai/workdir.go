package askai

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// GuideMarker opens every guide agent-bus writes in Ask AI's folder. A file
// without it is the person's own and is never replaced.
const GuideMarker = "<!-- agent-bus writes this file at each install and Ask AI start; remove this line to keep your own edits -->"

// GuideFiles are the guides Claude Code (CLAUDE.md) and Codex (AGENTS.md)
// read in the folder they start in.
var GuideFiles = []string{"CLAUDE.md", "AGENTS.md"}

const onlineDocs = "https://github.com/parf/ai-agent-bus/tree/main/docs"

// Guide is what Ask AI's folder tells its runtime about agent-bus: pointers
// only, so the docs stay the one home of every fact.
func Guide(releaseRoot string) []byte {
	var b bytes.Buffer
	fmt.Fprintln(&b, GuideMarker)
	fmt.Fprintln(&b, "# agent-bus")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "This folder is Ask AI's working directory. You help the person use agent-bus, the bus their agents and services talk through.")
	fmt.Fprintln(&b)
	if docs := filepath.Join(releaseRoot, "docs"); releaseRoot != "" && exists(filepath.Join(docs, "00-overview.md")) {
		fmt.Fprintf(&b, "- Documentation: %s, starting at 00-overview.md.\n", docs)
	} else {
		fmt.Fprintf(&b, "- Documentation: %s, starting at 00-overview.md.\n", onlineDocs)
	}
	for _, name := range []string{"AI-SETUP.md", "INSTALL.md"} {
		if path := filepath.Join(releaseRoot, name); releaseRoot != "" && exists(path) {
			fmt.Fprintf(&b, "- %s: %s\n", name, path)
		}
	}
	fmt.Fprintln(&b, "- To say, show or post something in the person's Ask AI panel when they ask for it here, use the `post_to_panel` tool of the `agent-bus-ask-ai-client` MCP server, when this session has it.")
	fmt.Fprintln(&b, "- Commands: `agent-bus --help`, and `agent-bus <command> --help` for one command.")
	return b.Bytes()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// WriteGuides writes the guides in work, replacing only files agent-bus wrote:
// a file that does not open with GuideMarker is left as it is.
func WriteGuides(work, releaseRoot string) error {
	body := Guide(releaseRoot)
	var errs []error
	for _, name := range GuideFiles {
		path := filepath.Join(work, name)
		old, err := os.ReadFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			errs = append(errs, err)
			continue
		case !bytes.HasPrefix(old, []byte(GuideMarker)):
			continue // the person's own file
		case bytes.Equal(old, body):
			continue
		}
		if _, err := replaceIfUnchanged(path, old, body); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
		}
	}
	return errors.Join(errs...)
}

// PrepareWorkDir readies Ask AI for a login at install time, as that login:
// its folder, the guides in it, and Claude's first-run answers for it. Each
// start does the same again, so a failure here only delays it to the start.
func PrepareWorkDir(home, releaseRoot string) error {
	work := WorkDir(home)
	if err := os.MkdirAll(work, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(work, 0o700); err != nil {
		return err
	}
	return errors.Join(WriteGuides(work, releaseRoot), PrepareClaudeConfig(append(os.Environ(), "HOME="+home), work))
}

// ReleaseRoot is the installation a program runs from: its own folder in a
// release, or the checkout above a build folder, whichever holds the docs.
func ReleaseRoot(exe string) string {
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	if !exists(filepath.Join(dir, "docs")) && exists(filepath.Join(filepath.Dir(dir), "docs")) {
		return filepath.Dir(dir)
	}
	return dir
}
