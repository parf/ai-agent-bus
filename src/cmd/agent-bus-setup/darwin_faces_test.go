package main

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fakeFaces is darwinFaceSet under a test directory, with a release to
// install from, launchd and the system commands recorded, the ports free and
// every face answering at once.
func fakeFaces(t *testing.T) (darwinFacesLayout, string, *[]string) {
	t.Helper()
	_, ran := fakeDarwin(t)
	// t.TempDir's own directory follows the umask; the chain check reads
	// every mode up to root, so the fixture pins them whatever the umask.
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	fl := darwinFaceSet
	fl.account = "_agentbusweb-test"
	fl.home = filepath.Join(root, "var/agent-bus/web")
	for _, d := range []string{filepath.Join(root, "var"), filepath.Dir(fl.home)} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fl.jobs = filepath.Join(root, "LaunchDaemons")
	if err := os.MkdirAll(fl.jobs, 0o755); err != nil {
		t.Fatal(err)
	}
	fl.faces = append([]darwinFace(nil), darwinFaceSet.faces...)
	for i := range fl.faces {
		fl.faces[i].probe = func(int) error { return nil }
	}
	release := filepath.Join(root, "release")
	if err := os.MkdirAll(filepath.Join(release, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	ts := filepath.Join(release, "agent-bus-ts")
	if err := os.WriteFile(ts, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	savedHeld, savedChain := darwinPortHeld, darwinHomeChain
	darwinPortHeld = func(int) (bool, error) { return false, nil }
	// The real chain check, with the test directory as root and this test's
	// account as its owner.
	darwinHomeChain = func(dir string) error { return rootOwnedChain(dir, root, uint32(os.Getuid())) }
	t.Cleanup(func() { darwinPortHeld, darwinHomeChain = savedHeld, savedChain })
	return fl, ts, ran
}

const testSharedSocket = "/usr/local/var/run/agent-bus/bus.sock"

// A face's job is the release's compiled binary as the role account, on its
// loopback port and the shared socket, with nothing from the installer.
func TestDarwinFaceJobsRunTheReleaseBinaryAsTheRoleAccountOnLoopback(t *testing.T) {
	fl, ts, _ := fakeFaces(t)
	web := filepath.Join(filepath.Dir(ts), "web")
	for _, f := range fl.faces {
		job := fl.job(f, ts, web, testSharedSocket)
		if err := xml.Unmarshal([]byte(job), new(struct{})); err != nil {
			t.Fatalf("%s: not XML: %v\n%s", f.label, err, job)
		}
		for _, want := range []string{
			"<key>Label</key>\n\t<string>" + f.label + "</string>",
			"<array>\n\t\t<string>" + ts + "</string>\n\t\t<string>" + f.verb + "</string>\n\t</array>",
			"<key>UserName</key>\n\t<string>" + fl.account + "</string>",
			"<key>GroupName</key>\n\t<string>" + fl.account + "</string>",
			"<key>WorkingDirectory</key>\n\t<string>" + web + "</string>",
			"<key>AGENT_BUS_ADDR</key>\n\t\t<string>" + testSharedSocket + "</string>",
			"<key>" + f.env + "</key>\n\t\t<string>127.0.0.1:" + strconv.Itoa(f.port) + "</string>",
			"<key>HOME</key>\n\t\t<string>" + fl.home + "</string>",
			"<key>Umask</key>\n\t<integer>63</integer>",
		} {
			if !strings.Contains(job, want) {
				t.Fatalf("%s: no %q in:\n%s", f.label, want, job)
			}
		}
		for _, never := range []string{"root", "/usr/bin/bun", "/Users/", "0.0.0.0", "user-"} {
			if strings.Contains(job, never) {
				t.Fatalf("%s: %q in:\n%s", f.label, never, job)
			}
		}
	}
	if fl.faces[0].port != 6780 || fl.faces[1].port != 6782 || darwinFaceSet.account != "_agentbusweb" {
		t.Fatalf("faces moved: %+v, account %s", fl.faces, darwinFaceSet.account)
	}
}

// Installing twice leaves one job per label: each is unloaded before it is
// loaded again, from a linted plist, and the daemon's job is never touched.
func TestDarwinFacesInstallAgainKeepsOneJobPerLabel(t *testing.T) {
	fl, ts, ran := fakeFaces(t)
	for i := 0; i < 2; i++ {
		if err := fl.installFaces(ts, testSharedSocket); err != nil {
			t.Fatal(err)
		}
	}
	all := strings.Join(*ran, "\n")
	for _, f := range fl.faces {
		plist := fl.plist(f)
		if n := strings.Count(all, "launchctl bootstrap system "+plist); n != 2 {
			t.Fatalf("%s bootstrapped %d times in two installs:\n%s", f.label, n, all)
		}
		for _, run := range strings.Split(all, "launchctl bootstrap system "+plist)[:2] {
			if !strings.Contains(run, "launchctl bootout system/"+f.label) {
				t.Fatalf("%s loaded without unloading the old job first:\n%s", f.label, all)
			}
		}
		if !strings.Contains(all, "plutil -lint -s "+filepath.Join(fl.jobs, ".agent-bus-job-")) {
			t.Fatalf("%s's job was not linted:\n%s", f.label, all)
		}
		left, err := filepath.Glob(filepath.Join(fl.jobs, ".agent-bus-job-*.plist"))
		if err != nil || len(left) != 0 {
			t.Fatalf("staged files left behind: %v, %v", left, err)
		}
	}
	entries, _ := os.ReadDir(fl.jobs)
	if len(entries) != 2 {
		t.Fatalf("jobs: %v", entries)
	}
	if strings.Contains(all, "agent-busd") || strings.Contains(all, "runner") {
		t.Fatalf("the daemon's or a runner's job was touched:\n%s", all)
	}
	if info, err := os.Stat(fl.home); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("home: %v %v", info, err)
	}

}

// A port another process holds is named, that face is not started, and the
// other face still is.
func TestDarwinFacesNameAForeignListenerAndStartTheOther(t *testing.T) {
	fl, ts, ran := fakeFaces(t)
	darwinPortHeld = func(port int) (bool, error) { return port == 6780, nil }
	err := fl.installFaces(ts, testSharedSocket)
	if err == nil || !strings.Contains(err.Error(), "the Web Face was not started: port 6780 is held by another process") {
		t.Fatalf("err = %v", err)
	}
	all := strings.Join(*ran, "\n")
	if strings.Contains(all, "bootstrap system "+fl.plist(fl.faces[0])) {
		t.Fatalf("the Web Face was started beside a foreign listener:\n%s", all)
	}
	if !strings.Contains(all, "bootstrap system "+fl.plist(fl.faces[1])) {
		t.Fatalf("the admin MCP was not started:\n%s", all)
	}
}

// A job launchd refuses is named by face and label.
func TestDarwinFacesNameAFailedBootstrap(t *testing.T) {
	fl, ts, _ := fakeFaces(t)
	recorded := daemonLaunchctl
	daemonLaunchctl = func(ctx context.Context, args ...string) error {
		if args[0] == "bootstrap" && strings.HasSuffix(args[2], "agent-bus-admin-mcp.plist") {
			return errors.New("Bootstrap failed: 125: Domain does not support specified action")
		}
		return recorded(ctx, args...)
	}
	err := fl.installFaces(ts, testSharedSocket)
	if err == nil || !strings.Contains(err.Error(), "the admin MCP (agent-bus-admin-mcp) did not start") || strings.Contains(err.Error(), "Web Face") {
		t.Fatalf("err = %v", err)
	}
}

// A face that never answers is named with its log.
func TestDarwinFacesNameAFaceThatDoesNotAnswer(t *testing.T) {
	fl, ts, _ := fakeFaces(t)
	saved := darwinFaceWait
	darwinFaceWait = 0
	t.Cleanup(func() { darwinFaceWait = saved })
	fl.faces[0].probe = func(int) error { return errors.New("connection refused") }
	err := fl.installFaces(ts, testSharedSocket)
	if err == nil || !strings.Contains(err.Error(), "the Web Face (agent-bus-web) did not answer on 127.0.0.1:6780") || !strings.Contains(err.Error(), filepath.Join(fl.home, "agent-bus-web.log")) {
		t.Fatalf("err = %v", err)
	}
}

// Without the release's compiled faces nothing is installed and the gap is named.
func TestDarwinFacesNeedTheReleaseBinary(t *testing.T) {
	fl, ts, ran := fakeFaces(t)
	os.Remove(ts)
	err := fl.installFaces(ts, testSharedSocket)
	if err == nil || !strings.Contains(err.Error(), "agent-bus-ts") || len(*ran) != 0 {
		t.Fatalf("err = %v, ran %v", err, *ran)
	}
}

// Removal unloads and deletes both jobs and leaves the daemon, the runner,
// the account and its home.
func TestDarwinFacesRemovalTouchesOnlyTheFaces(t *testing.T) {
	fl, ts, ran := fakeFaces(t)
	if err := fl.installFaces(ts, testSharedSocket); err != nil {
		t.Fatal(err)
	}
	daemonJob := filepath.Join(fl.jobs, "agent-busd.plist")
	if err := os.WriteFile(daemonJob, []byte("daemon"), 0o644); err != nil {
		t.Fatal(err)
	}
	*ran = nil
	if err := fl.removeFaces(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*ran, "\n")
	for _, f := range fl.faces {
		if !strings.Contains(all, "launchctl bootout system/"+f.label) {
			t.Fatalf("%s not unloaded:\n%s", f.label, all)
		}
		if _, err := os.Stat(fl.plist(f)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s's job is still there", f.label)
		}
	}
	if strings.Contains(all, "agent-busd") || strings.Contains(all, "runner") || strings.Contains(all, "dscl") {
		t.Fatalf("removal touched more than the faces:\n%s", all)
	}
	if _, err := os.Stat(daemonJob); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fl.home); err != nil {
		t.Fatal(err)
	}
	if err := fl.removeFaces(); err != nil {
		t.Fatalf("removing again: %v", err)
	}
}

// The dry run lists the faces' steps and writes nothing.
func TestDarwinDryRunListsTheFacesAndWritesNothing(t *testing.T) {
	l, ran := fakeDarwin(t)
	for _, present := range []string{l.account, darwinFaceSet.account} {
		t.Run(present, func(t *testing.T) {
			saved := darwinLookupUser
			darwinLookupUser = func(name string) (*user.User, error) {
				if name == present {
					return &user.User{Username: name}, nil
				}
				return nil, user.UnknownUserError(name)
			}
			t.Cleanup(func() { darwinLookupUser = saved })
			steps := strings.Join(l.steps(&tlsChoice{}, mustName(t, "ann@node.example"), "", true), "\n")
			for _, want := range []string{"agent-bus-web.plist", "agent-bus-admin-mcp.plist", "127.0.0.1:6780", "127.0.0.1:6782"} {
				if !strings.Contains(steps, want) {
					t.Fatalf("no %q in the steps:\n%s", want, steps)
				}
			}
			for _, account := range []string{l.account, darwinFaceSet.account} {
				keep := strings.Contains(steps, "keep existing hidden role account "+account)
				create := strings.Contains(steps, "create the hidden role account "+account)
				if keep == create || keep != (account == present) {
					t.Fatalf("wrong account step for %s (existing role is %s):\n%s", account, present, steps)
				}
			}
		})
	}
	if len(*ran) != 0 {
		t.Fatalf("listing the steps ran %v", *ran)
	}
}

// setup asks each face on loopback only: no proxy from its environment, no
// redirect followed; the admin MCP counts as up only when it refuses a
// request with no token.
func TestDarwinFaceProbesAskOnlyLoopback(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://192.0.2.1:9")
	t.Setenv("http_proxy", "http://192.0.2.1:9")
	status := http.StatusOK
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if status == http.StatusFound {
			w.Header().Set("Location", "http://127.0.0.1:1/healthz")
		}
		w.WriteHeader(status)
	}))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv.Listener = l
	srv.Start()
	defer srv.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if err := probeWebFace(port); err != nil {
		t.Fatalf("web face up: %v", err)
	}
	if err := probeAdminMCP(port); err == nil {
		t.Fatal("an admin MCP that answers 200 with no token counted as up")
	}
	status = http.StatusUnauthorized
	if err := probeAdminMCP(port); err != nil {
		t.Fatalf("admin MCP up: %v", err)
	}
	status = http.StatusFound
	if err := probeWebFace(port); err == nil {
		t.Fatal("a redirect counted as the web face")
	}
}

// The faces take every visitor's sign-in and bearer: an --exec daemon, such as
// a checkout's, gets none, even with agent-bus-ts beside it.
func TestDarwinFacesNeverComeFromExec(t *testing.T) {
	fl, ts, _ := fakeFaces(t)
	l, ran := fakeDarwin(t) // records from here on
	if err := l.installFaces(filepath.Join(filepath.Dir(ts), "agent-busd"), true, fl); err != nil {
		t.Fatal(err)
	}
	if len(*ran) != 0 {
		t.Fatalf("an --exec install ran %v", *ran)
	}
	steps := strings.Join(l.steps(&tlsChoice{}, mustName(t, "ann@node.example"), "", false), "\n")
	if !strings.Contains(steps, "install no Web Face or admin MCP: "+darwinExecFaces) || strings.Contains(steps, "agent-bus-web.plist") {
		t.Fatalf("an --exec dry run:\n%s", steps)
	}
}

// Root writes the home's owner and mode only along a chain no other account
// can change, and only to a real directory.
func TestDarwinFacesRefuseALinkedOrForeignHome(t *testing.T) {
	t.Run("the home is a link", func(t *testing.T) {
		fl, ts, ran := fakeFaces(t)
		if err := os.MkdirAll(filepath.Dir(fl.home), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), fl.home); err != nil {
			t.Fatal(err)
		}
		err := fl.installFaces(ts, testSharedSocket)
		if err == nil || !strings.Contains(err.Error(), "must be a directory, not a link") || strings.Contains(strings.Join(*ran, "\n"), "chown") {
			t.Fatalf("err = %v, ran %v", err, *ran)
		}
	})
	t.Run("an ancestor is a link", func(t *testing.T) {
		fl, ts, ran := fakeFaces(t)
		parent := filepath.Dir(fl.home)
		if err := os.Remove(parent); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), parent); err != nil {
			t.Fatal(err)
		}
		err := fl.installFaces(ts, testSharedSocket)
		if err == nil || !strings.Contains(err.Error(), parent+" is not a directory but a link") || strings.Contains(strings.Join(*ran, "\n"), "chown") {
			t.Fatalf("err = %v, ran %v", err, *ran)
		}
	})
	t.Run("a missing parent under a redirected ancestor", func(t *testing.T) {
		fl, ts, ran := fakeFaces(t)
		parent := filepath.Dir(fl.home)
		above := filepath.Dir(parent)
		if err := os.Remove(parent); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(above); err != nil {
			t.Fatal(err)
		}
		elsewhere := t.TempDir()
		if err := os.Chmod(elsewhere, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, above); err != nil {
			t.Fatal(err)
		}
		err := fl.installFaces(ts, testSharedSocket)
		if left, _ := os.ReadDir(elsewhere); len(left) != 0 {
			t.Fatalf("setup wrote through the link: %v", left)
		}
		if info, err := os.Stat(elsewhere); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("setup changed the mode through the link: %v %v", info.Mode(), err)
		}
		if err == nil || !strings.Contains(err.Error(), above+" is not a directory but a link") || strings.Contains(strings.Join(*ran, "\n"), "chown") {
			t.Fatalf("err = %v, ran %v", err, *ran)
		}
	})
	t.Run("an ancestor others can write", func(t *testing.T) {
		fl, ts, ran := fakeFaces(t)
		parent := filepath.Dir(fl.home)
		if err := os.Chmod(parent, 0o775); err != nil {
			t.Fatal(err)
		}
		err := fl.installFaces(ts, testSharedSocket)
		if err == nil || !strings.Contains(err.Error(), parent+" can be changed by an account other than root") || strings.Contains(strings.Join(*ran, "\n"), "chown") {
			t.Fatalf("err = %v, ran %v", err, *ran)
		}
	})
}

// A face's job holds no credential: its environment is these names alone,
// and setup leaves nothing in the role home, so every daemon call carries
// its own caller's token and that caller's authority alone.
func TestDarwinFaceJobsCarryNoCredential(t *testing.T) {
	fl, ts, _ := fakeFaces(t)
	if err := fl.installFaces(ts, testSharedSocket); err != nil {
		t.Fatal(err)
	}
	for _, f := range fl.faces {
		job, _ := os.ReadFile(fl.plist(f))
		env := string(job)[strings.Index(string(job), "<key>EnvironmentVariables</key>"):]
		env = env[:strings.Index(env, "</dict>")]
		var keys []string
		for _, part := range strings.Split(env, "<key>")[2:] {
			keys = append(keys, part[:strings.Index(part, "</key>")])
		}
		if got, want := strings.Join(keys, " "), "AGENT_BUS_ADDR "+f.env+" BUN_RUNTIME_TRANSPILER_CACHE_PATH HOME PATH"; got != want {
			t.Fatalf("%s's environment is %s, want %s", f.label, got, want)
		}
		if strings.Contains(strings.ToLower(string(job)), "token") || strings.Contains(string(job), "Secret") {
			t.Fatalf("%s carries a credential:\n%s", f.label, job)
		}
	}
	if left, _ := os.ReadDir(fl.home); len(left) != 0 {
		t.Fatalf("setup left %v in the role home", left)
	}
}
