package launcher

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A reset may bring the session to another of the person's accounts
// (docs/06-launchers.md#reset-to-another-account): the new conversation is there, and
// whatever fails on the way puts all of it back.

const mostAccounts = 5

// Mover is a Runtime whose session can go on in another account.
type Mover interface {
	// MayMove says why it cannot go to account, or nil. It changes nothing.
	MayMove(account int) error
	// Move has the next Command start there. After an error nothing has changed, and
	// Moved says only where it is.
	Move(ctx context.Context, account int) (Moved, error)
}

type Moved struct {
	From int
	Home string // of the new account
	Undo func()
}

// configBase is the home of the first account, "" for Claude's default, from
// CLAUDE_CONFIG_DIR as the launcher found it: an inherited ~/.claude2 is what -2 made
// of the default one. chosen says that a flag counts from that very home.
func configBase(configDir, person string, chosen bool) string {
	base := strings.TrimRight(configDir, "/")
	if chosen || accountOf(base) == 1 {
		return base
	}
	if base = base[:len(base)-1]; base == filepath.Join(person, ".claude") {
		return ""
	}
	return base
}

// accountDir is what CLAUDE_CONFIG_DIR says for account, "" for nothing.
func (c *Claude) accountDir(account int) string {
	if account == 1 {
		return c.base
	}
	return ConfigHome(c.base, c.person) + strconv.Itoa(account)
}

func (c *Claude) MayMove(account int) error {
	home, flag := ConfigHome(c.accountDir(account), c.person), ""
	if info, err := os.Stat(home); err == nil && info.IsDir() {
		return nil
	}
	if account > 1 {
		flag = fmt.Sprintf(" -%d", account)
	}
	return fmt.Errorf("account %d has no home at %s; start ab-claude%s there and log in first", account, home, flag)
}

func (c *Claude) Move(ctx context.Context, account int) (Moved, error) {
	if err := c.MayMove(account); err != nil { // the home may have gone since
		return Moved{From: c.account.Number}, err
	}
	home, transcripts, env, was := c.home, c.transcripts, c.env, c.account
	undo := func() { c.home, c.transcripts, c.env, c.account = home, transcripts, env, was }
	c.account = Account{Number: account, ConfigDir: c.accountDir(account)}
	c.home = ConfigHome(c.account.ConfigDir, c.person)
	c.transcripts = ProjectDir(c.home, c.cwd)
	c.env = accountEnv(env, c.account)
	// Without the plugin the new conversation would be deaf.
	if err := c.settle(ctx, c.beside, c.warn); err != nil {
		undo()
		return Moved{From: was.Number}, err
	}
	return Moved{was.Number, c.home, undo}, nil
}

var accountName = regexp.MustCompile(`^claude-[1-5]$`)

// accountEnv is env for another account: Claude's home, and the account's name that
// the person's own scripts read.
func accountEnv(env []string, to Account) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(set string) bool { return strings.HasPrefix(set, "CLAUDE_CONFIG_DIR=") })
	for i, set := range env {
		if name, value, _ := strings.Cut(set, "="); (name == "REALTY_ACCOUNT" || name == "RG_ACCOUNT") && accountName.MatchString(value) {
			env[i] = fmt.Sprintf("%s=claude-%d", name, to.Number)
		}
	}
	if to.ConfigDir != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+to.ConfigDir)
	}
	return env
}

var accountAtEnd = regexp.MustCompile(`, account claude-[1-5]$`)

// accountDescr is a description whose last words name the account, for another one.
func accountDescr(descr string, account int) string {
	return accountAtEnd.ReplaceAllString(descr, fmt.Sprintf(", account claude-%d", account))
}

// mayMove says why the session cannot be reset onto account, or nil.
func (h *Held) mayMove(account int) error {
	if account == 0 {
		return nil
	}
	if h.Mover == nil {
		return errors.New("an account applies to ab-claude only; nothing was reset")
	}
	if err := h.Mover.MayMove(account); err != nil {
		return fmt.Errorf("%w; nothing was reset", err)
	}
	return nil
}

// change brings the session to account: its runtime, the tab, and the description in
// its file and in its record. The file is written with the new conversation, by
// turnTo. undo puts all of it back; an error has done so already.
func (h *Held) change(ctx context.Context, account int) (moved Moved, err error) {
	moved, err = h.Mover.Move(ctx, account)
	if err != nil {
		return moved, err
	}
	h.mu.Lock()
	before := h.env
	h.env = maps.Clone(before)
	h.env["AGENT_BUS_DESCR"] = accountDescr(before["AGENT_BUS_DESCR"], account)
	name := h.name
	h.mu.Unlock()
	h.Account(account)
	manage := func(ctx context.Context, descr string) error {
		_, err := h.Owner.Post(ctx, "/manage", nil, map[string]any{"name": name, "descr": descr})
		return err
	}
	runtime, record := moved.Undo, (*protocol.Record)(nil)
	moved.Undo = func() {
		runtime()
		h.Account(moved.From)
		h.mu.Lock()
		// The rest of the file may have changed: only the description goes back.
		env := maps.Clone(h.env)
		if descr, had := before["AGENT_BUS_DESCR"]; had {
			env["AGENT_BUS_DESCR"] = descr
		} else {
			delete(env, "AGENT_BUS_DESCR")
		}
		h.env = env
		err := WriteSession(h.File(), env)
		h.mu.Unlock()
		if err != nil {
			h.Warn(fmt.Sprintf("the session's file could not be put back: %v", err))
		}
		if record == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second) // also when the launcher is ending
		defer cancel()
		if err := manage(ctx, record.Descr); err != nil {
			h.Warn(fmt.Sprintf("the description could not be put back: %v", err))
		}
	}
	// The record's own one: somebody may have changed it since the start.
	records, err := h.Owner.Records(ctx, protocol.KindAgent, "")
	if err == nil {
		if r := find(records, name); r != nil && accountDescr(r.Descr, account) != r.Descr {
			record = r // from here on: an error does not say that nothing has changed
			err = manage(ctx, accountDescr(r.Descr, account))
		}
	}
	if err != nil {
		moved.Undo()
	}
	return moved, err
}
