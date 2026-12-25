package launcher

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// Claude keeps its own copy of the plugin per account, and a session without it is
// deaf. So a start installs it. A release's folder changes with an update, and it
// points Claude to its own; a checkout leaves an installed plugin where it is.

// PluginSource is the folder with the marketplace that belongs to program, one of
// ours, and whether it is a release's; "" when there is none beside it.
func PluginSource(program string) (dir string, release bool) {
	program, err := filepath.EvalSymlinks(program)
	if err != nil {
		return "", false
	}
	dir = filepath.Dir(program)
	if _, err := os.Stat(filepath.Join(dir, ".claude-plugin/marketplace.json")); err != nil {
		return "", false
	}
	_, err = os.Stat(filepath.Join(dir, "go.mod"))
	return dir, errors.Is(err, fs.ErrNotExist)
}

// pluginSteps are the `claude plugin` commands that a start under configHome needs.
func pluginSteps(configHome, source string, release bool) ([][]string, error) {
	known, installed, err := pluginState(configHome)
	if err != nil {
		return nil, err
	}
	stale := release && known != "" && known != source
	if installed && !stale {
		return nil, nil
	}
	if source == "" {
		return nil, fmt.Errorf("the agent-bus plugin is not installed in %s, and there is none beside this program", configHome)
	}
	var steps [][]string
	if stale {
		if installed {
			steps = append(steps, []string{"uninstall", pluginName})
		}
		steps = append(steps, []string{"marketplace", "remove", marketplace})
	}
	if known == "" || stale {
		steps = append(steps, []string{"marketplace", "add", source})
	}
	return append(steps, []string{"install", pluginName, "--scope", "user"}), nil
}

// pluginState is where Claude's marketplace of ours is, or "", and whether the plugin
// is installed. What cannot be understood is an error: nothing is changed then.
func pluginState(configHome string) (known string, installed bool, err error) {
	read := func(file string, into any) error {
		text, err := os.ReadFile(filepath.Join(configHome, "plugins", file))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			if _, err = readObject(text); err == nil {
				err = json.Unmarshal(text, into)
			}
		}
		if err != nil {
			return fmt.Errorf("invalid Claude plugin metadata: %s: %w", file, err)
		}
		return nil
	}
	var places map[string]*struct{ Source struct{ Path string } }
	if err := read("known_marketplaces.json", &places); err != nil {
		return "", false, err
	}
	if place, there := places[marketplace]; there {
		if place == nil || place.Source.Path == "" {
			return "", false, errors.New("invalid Claude plugin metadata: marketplace source path is required")
		}
		known = place.Source.Path
	}
	var have struct {
		Plugins map[string][]map[string]any
	}
	if err := read("installed_plugins.json", &have); err != nil {
		return "", false, err
	}
	return known, len(have.Plugins[pluginName]) > 0, nil
}

// ensurePlugin installs the plugin when it is missing, or is another release's.
func (c *Claude) ensurePlugin(ctx context.Context, source string, release bool, warn func(string)) error {
	if steps, err := pluginSteps(c.home, source, release); len(steps) == 0 || err != nil {
		return err
	}
	unlock, err := lockPlugins(ctx, filepath.Join(c.home, "plugins"))
	if err != nil {
		return err
	}
	defer unlock()
	steps, err := pluginSteps(c.home, source, release) // another start may have done it
	if len(steps) == 0 || err != nil {
		return err
	}
	for _, step := range steps {
		if err := c.plugin(ctx, step); err != nil && (ctx.Err() != nil || step[0] != "uninstall" && step[1] != "remove") { // else it is gone already
			return err
		}
	}
	warn(Good(fmt.Sprintf("installed the %s channel plugin in %s", pluginName, c.home)))
	return nil
}

func (c *Claude) plugin(ctx context.Context, step []string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.program[0], append(append(append([]string{}, c.program[1:]...), "plugin"), step...)...)
	cmd.Env, cmd.Dir, cmd.WaitDelay = c.env, c.cwd, time.Second
	var said, wrong bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &wrong
	err := cmd.Run()
	if err == nil || errors.Is(err, exec.ErrWaitDelay) { // that one: it succeeded, and a child of its own goes on
		return nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return fmt.Errorf("claude plugin %s failed: %w: %s", strings.Join(step, " "), err, endOf(cmp.Or(strings.TrimSpace(wrong.String()), said.String())))
}

// endOf is the end of what a program said, where the reason is.
func endOf(text string) string {
	words := []rune(strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	}), " "))
	return string(words[max(0, len(words)-300):])
}

const pluginLockWait = 3 * time.Minute

// lockPlugins takes the lock that the TypeScript launcher takes too: a file that says
// its holder's pid, the space where that pid counts, and a word of its own.
func lockPlugins(ctx context.Context, dir string) (unlock func(), err error) {
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}
	lock := filepath.Join(dir, ".agent-bus-plugin.lock")
	mine := fmt.Sprintf("%d %s %s", os.Getpid(), pluginSpace(), rand.Text())
	for end := time.Now().Add(pluginLockWait); ; {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
		if err == nil {
			_, err = f.WriteString(mine)
			if err = errors.Join(err, f.Close()); err != nil {
				return nil, errors.Join(err, os.Remove(lock))
			}
			return func() {
				if text, err := os.ReadFile(lock); err == nil && string(text) == mine { // never one that somebody took over
					_ = os.Remove(lock)
				}
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		dropDeadLock(lock)
		if time.Now().After(end) {
			return nil, fmt.Errorf("another launcher holds %s; remove it if none is running", lock)
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func pluginSpace() string {
	if link, err := os.Readlink("/proc/self/ns/pid"); err == nil {
		return link
	}
	return "unknown"
}

var pluginHolder = regexp.MustCompile(`^([1-9][0-9]*) (\S+)`)

// dropDeadLock removes the lock of a launcher that has exited. Of several that wait,
// each renames the file first; one that got another file than it had read puts it
// back, and never over a new one.
func dropDeadLock(lock string) {
	info, err := os.Stat(lock)
	if err != nil {
		return
	}
	seen, err := os.ReadFile(lock)
	if err != nil {
		return
	}
	if m := pluginHolder.FindSubmatch(seen); m != nil {
		pid, err := strconv.Atoi(string(m[1]))
		if err != nil || string(m[2]) != pluginSpace() || !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return // it runs, or nobody can tell from here
		}
	} else if time.Since(info.ModTime()) < 10*time.Second {
		return // made, and not written yet
	}
	taken := fmt.Sprintf("%s.%d.%s", lock, os.Getpid(), rand.Text())
	if os.Rename(lock, taken) != nil {
		return
	}
	if now, err := os.ReadFile(taken); err == nil && string(now) != string(seen) {
		_ = os.Link(taken, lock)
	}
	_ = os.Remove(taken)
}
