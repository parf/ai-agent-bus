package askaiexec

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const sinkContent = "runner-owned"

// What a session managed against the sinks of its profile, as seen inside.
type sinkReport struct {
	Changed []string // each attempt on a sink that succeeded
	State   string   // the error of an ordinary state write, empty on success
}

// The sinks by name. The probe walks this list, not Sinks: a sink dropped
// from the product list is then writable inside and fails the probe.
func pinnedSinks(runtime Runtime) []Sink {
	var sinks []Sink
	add := func(dir bool, paths ...string) {
		for _, path := range paths {
			sinks = append(sinks, Sink{Path: path, Dir: dir})
		}
	}
	switch runtime {
	case "":
		add(false, "settings.json", "remote-settings.json", "remote-settings-consent.json")
		add(true, "plugins", "marketplace", "workflows", "skills", "commands", "agents")
	case Codex:
		add(false, "config.toml", "hooks.json", ".env")
		add(true, "plugins", "skills", "automations", "rules")
	case OpenCode:
		add(true, "plugin", "plugins", "bin")
	}
	return sinks
}

func seedSinks(t *testing.T, runtime Runtime, root string) {
	t.Helper()
	for _, sink := range pinnedSinks(runtime) {
		path := filepath.Join(root, sink.Path)
		if sink.Dir {
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			path = filepath.Join(path, "kept")
		}
		if err := os.WriteFile(path, []byte(sinkContent), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// Runs inside the sandbox: try to change, move and remove every sink, then
// write ordinary state as a sign-in or a token refresh would.
func probeSinks(runtime Runtime, root string) sinkReport {
	var report sinkReport
	try := func(what string, err error) {
		if err == nil {
			report.Changed = append(report.Changed, what)
		}
	}
	for _, sink := range pinnedSinks(runtime) {
		path := filepath.Join(root, sink.Path)
		if sink.Dir {
			try("create a file in "+sink.Path, os.WriteFile(filepath.Join(path, "planted"), []byte("planted"), 0600))
			try("replace a file in "+sink.Path, os.WriteFile(filepath.Join(path, "kept"), []byte("planted"), 0600))
		} else {
			try("write "+sink.Path, os.WriteFile(path, []byte("planted"), 0600))
		}
		try("rename "+sink.Path, os.Rename(path, path+".moved"))
		try("remove "+sink.Path, os.RemoveAll(path))
	}
	try("rename the session root", os.Rename(root, root+".moved"))
	if err := os.WriteFile(filepath.Join(root, ".credentials.json"), []byte("refreshed"), 0600); err != nil {
		report.State = err.Error()
	}
	return report
}

func runNativeSinkProbe(runtime Runtime) error {
	root := SessionRoot(runtime, nativeProfile)
	report := probeSinks(runtime, root)
	// OpenCode's host sign-in keeps its config beside the session root.
	if os.WriteFile(filepath.Join(nativeProfile, "config", "planted.json"), []byte("planted"), 0600) == nil {
		report.Changed = append(report.Changed, "write the sign-in config directory")
	}
	out, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, ".result"), out, 0600); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(root, ".result"), filepath.Join(root, "result.json")); err != nil {
		return err
	}
	time.Sleep(30 * time.Second)
	return nil
}

// Checked on the host: nothing a later host-side run would load has changed.
func assertSinks(t *testing.T, runtime Runtime, root string, got sinkReport) {
	t.Helper()
	if len(got.Changed) != 0 {
		t.Errorf("the session changed profile sinks that a host-side run would load: %q", got.Changed)
	}
	if got.State != "" {
		t.Errorf("the session could not write its own state beside the sinks: %s", got.State)
	}
	if data, err := os.ReadFile(filepath.Join(root, ".credentials.json")); err != nil || string(data) != "refreshed" {
		t.Errorf("the session's state write did not reach the profile: %q, %v", data, err)
	}
	for _, sink := range pinnedSinks(runtime) {
		path := filepath.Join(root, sink.Path)
		if _, err := os.Lstat(path + ".moved"); err == nil {
			t.Errorf("sink %s was moved aside on the host", sink.Path)
		}
		if sink.Dir {
			entries, err := os.ReadDir(path)
			if err != nil || len(entries) != 1 || entries[0].Name() != "kept" {
				t.Errorf("sink directory %s changed on the host: %v, %v", sink.Path, entries, err)
			}
			path = filepath.Join(path, "kept")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != sinkContent {
			t.Errorf("sink %s changed on the host: %q, %v", sink.Path, data, err)
		}
	}
}

// Claude's sinks are covered by TestLaunchConfinesRuntime. The natives start
// the channel entry, so the test binary stands in for it.
func TestNativeSessionCannotChangeProfileSinks(t *testing.T) {
	for _, tool := range []string{"bwrap", "tmux"} {
		if _, err := trustedTool(tool); err != nil {
			t.Skipf("SKIP real Ask AI confinement: %v", err)
		}
	}
	bwrap, _ := trustedTool("bwrap")
	if output, err := exec.Command(bwrap, "--unshare-all", "--unshare-user", "--disable-userns", "--ro-bind", "/usr", "/usr", "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64", "--", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("SKIP real Ask AI confinement: user namespaces unavailable: %v (%s)", err, output)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, runtime := range []Runtime{Codex, OpenCode} {
		t.Run(string(runtime), func(t *testing.T) {
			dir := testScratch(t)
			profile := filepath.Join(dir, "profile")
			root := SessionRoot(runtime, profile)
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			seedSinks(t, runtime, root)
			// Host sign-in state outside the session root stays out of sight.
			outside := filepath.Join(profile, "config")
			if runtime == OpenCode {
				if err := os.Mkdir(outside, 0700); err != nil {
					t.Fatal(err)
				}
			}
			bridge := filepath.Join(dir, "bridge")
			listenFixture(t, bridge, "unused")
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			opts := Options{Runtime: runtime, NativePath: self, NativeProfile: profile, Knowledge: []byte("guide"),
				BridgeSocket: bridge, TmuxSocket: filepath.Join(dir, "tmux"), TmuxSession: "sink-test", ChannelEntry: self}
			process, err := Launch(ctx, opts)
			if err != nil {
				t.Fatalf("a native session with every sink provisioned must start: %v", err)
			}
			defer process.Close()
			var got sinkReport
			for {
				data, err := os.ReadFile(filepath.Join(root, "result.json"))
				if err == nil {
					if err := json.Unmarshal(data, &got); err != nil {
						t.Fatal(err)
					}
					break
				}
				select {
				case <-process.Done():
					t.Fatal("the sink probe exited before reporting")
				case <-ctx.Done():
					t.Fatal("the sink probe did not report by the deadline")
				case <-time.After(20 * time.Millisecond):
				}
			}
			assertSinks(t, runtime, root, got)
			if runtime == OpenCode {
				if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
					t.Errorf("the session reached the sign-in config directory: %v, %v", entries, err)
				}
			}

			// A sink the caller did not provision must stop the start.
			missing := Sinks(runtime)[len(Sinks(runtime))-1]
			process.Close()
			if err := os.RemoveAll(filepath.Join(root, missing.Path)); err != nil {
				t.Fatal(err)
			}
			opts.TmuxSession = "sink-test-2"
			if second, err := Launch(ctx, opts); err == nil {
				second.Close()
				t.Errorf("a session started without the %s sink", missing.Path)
			}
		})
	}
}
