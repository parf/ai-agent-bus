package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

func TestSetupTLSJobFixture(t *testing.T) {
	job := os.Getenv("AB_SETUP_TLS_JOB")
	if job == "" {
		return
	}
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	flag.CommandLine = fs
	flags := []string{"--print-unit", "--owner", "fixture@h", "--exec", "/fixture/agent-busd"}
	if mode := os.Getenv("AB_SETUP_TLS_MODE"); mode != "" {
		flags = append(flags, "--tls", mode)
	}
	defaultDir := os.Getenv("AGENT_BUS_TLS_DIR")
	if defaultDir == "" {
		defaultDir = filepath.Join(filepath.Dir(job), "default-tls")
	}
	var err error
	switch filepath.Ext(job) {
	case ".service":
		os.Args = append([]string{"agent-bus-setup"}, flags...)
		var masks []daemonTLSMask
		if root := os.Getenv("AB_SETUP_TLS_MASK"); root != "" {
			masks = []daemonTLSMask{{root, "PrivateTmp=yes"}}
		}
		err = setupFromUnit(job, defaultDir, masks)
	case ".plist":
		c := tlsFlags(fs, defaultDir)
		fs.Bool("print-unit", false, "")
		fs.String("owner", "", "")
		fs.String("exec", "", "")
		if err = fs.Parse(flags); err == nil {
			l := darwinLayout{account: "_agentbusd-test", home: "/fixture/home", run: "/fixture/run", plist: job, label: "agent-busd"}
			err = darwinSetup(fs, l, "fixture@h", "127.0.0.1:6767", "/fixture/agent-busd", "", true, false, c)
		}
	default:
		t.Fatal("unknown job fixture")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func carryTLSFixture(t *testing.T, dir string) {
	t.Helper()
	cert, key, err := selfSigned([]string{"localhost"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{tlsdir.CertFile: cert, tlsdir.KeyFile: key} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSetupCarriesTLSFromTheInstalledDaemonJob(t *testing.T) {
	t.Setenv("AGENT_BUS_TLS_DIR", "")
	for _, job := range []string{"agent-busd.service", "agent-busd.plist"} {
		if runtime.GOOS == "darwin" && filepath.Ext(job) == ".service" {
			continue
		}
		t.Run(filepath.Ext(job), func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			tls := filepath.Join(dir, "node-tls")
			carryTLSFixture(t, tls)
			path := filepath.Join(dir, job)
			want := "--tls-dir " + tls
			contents := unitFor("/old/agent-busd", "127.0.0.1:6767", "fixture@h", nil, tls)
			if filepath.Ext(job) == ".plist" {
				l := darwinLayout{account: "_agentbusd-test", home: "/fixture/home", run: "/fixture/run", plist: path, label: "agent-busd"}
				contents = l.launchdJob("/old/agent-busd", "127.0.0.1:6767", "fixture@h", tls)
				want = "<string>--tls-dir</string>\n\t\t<string>" + tls + "</string>"
			}
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
			run := func(envDir, mode string) (string, error) {
				c := exec.Command(os.Args[0], "-test.run=^TestSetupTLSJobFixture$")
				c.Env = append(os.Environ(), "AB_SETUP_TLS_JOB="+path, "AB_SETUP_TLS_MODE="+mode, "AB_SETUP_TLS_MASK=", "AGENT_BUS_TLS_DIR="+envDir)
				out, err := c.CombinedOutput()
				return string(out), err
			}
			t.Run("keeps the installed directory", func(t *testing.T) {
				out, err := run("", "")
				if err != nil || !strings.Contains(out, want) {
					t.Fatalf("setup did not keep the installed TLS directory: %v\n%s", err, out)
				}
			})
			t.Run("explicit off wins", func(t *testing.T) {
				out, err := run("", "off")
				if err != nil || strings.Contains(out, "--tls-dir") {
					t.Fatalf("explicit off did not win: %v\n%s", err, out)
				}
			})
			t.Run("explicit directory wins", func(t *testing.T) {
				override := filepath.Join(dir, "explicit-tls")
				carryTLSFixture(t, override)
				out, err := run(override, "")
				if err != nil || !strings.Contains(out, strings.Replace(want, tls, override, 1)) {
					t.Fatalf("explicit directory did not win: %v\n%s", err, out)
				}
			})
			t.Run("unreadable installed directory refuses", func(t *testing.T) {
				if os.Geteuid() == 0 {
					t.Skip("permission refusal needs an unprivileged account")
				}
				if err := os.Chmod(tls, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.Chmod(tls, 0o700); err != nil {
						t.Error(err)
					}
				})
				out, err := run("", "")
				want := fmt.Sprintf("cannot keep TLS: installed daemon TLS directory %q is missing, unreadable, or invalid", tls)
				if err == nil || !strings.Contains(out, want) || !strings.Contains(out, "permission denied") {
					t.Fatalf("setup did not refuse the unreadable installed TLS directory: %v\n%s", err, out)
				}
			})
			if err := os.RemoveAll(tls); err != nil {
				t.Fatal(err)
			}
			t.Run("missing installed directory refuses", func(t *testing.T) {
				out, err := run("", "")
				want := fmt.Sprintf("cannot keep TLS: installed daemon TLS directory %q is missing, unreadable, or invalid", tls)
				if err == nil || !strings.Contains(out, want) || strings.Contains(out, "/fixture/agent-busd") {
					t.Fatalf("setup did not refuse the missing installed TLS directory: %v\n%s", err, out)
				}
				got, err := os.ReadFile(path)
				if err != nil || string(got) != contents {
					t.Fatalf("setup changed the installed job: %v\n%s", err, got)
				}
			})
		})
	}
}

func TestDaemonTLSJobCarriesLiteralPaths(t *testing.T) {
	const sysDir = `/srv/cert store/ops"team%$`
	const macDir = "/srv/cert store/ops & team"
	layout := darwinLayout{account: "_agentbusd-test", home: "/fixture/home", run: "/fixture/run", label: "agent-busd"}
	for _, tc := range []struct {
		name, job, want string
		parse           func([]byte) ([]string, error)
	}{
		{"systemd emitted word", unitFor("/old/agent-busd", "127.0.0.1:6767", "fixture@h", nil, sysDir), sysDir, unitDaemonArgs},
		{"systemd continued and quoted", `[Service]
ExecStart = /old/agent-busd --addr 127.0.0.1:6767 \
# a comment is skipped in a continuation
    '--tls-dir=/srv/cert store'
`, "/srv/cert store", unitDaemonArgs},
		{"launchd XML entities", layout.launchdJob("/old/agent-busd", "127.0.0.1:6767", "fixture@h", macDir), macDir, plistDaemonArgs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := tc.parse([]byte(tc.job))
			if err != nil {
				t.Fatal(err)
			}
			got, err := daemonTLSArg(args)
			if err != nil || got != tc.want {
				t.Fatalf("daemon TLS directory = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestInstalledTLSChoiceDoesNotChangeCustomDirectoryPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tls")
	carryTLSFixture(t, dir)
	c := tlsChoice{dir: dir, carried: true}
	saved := readTLSAsDaemon
	t.Cleanup(func() { readTLSAsDaemon = saved })
	var seen []string
	readTLSAsDaemon = func(account, path string) error {
		if account != "_agentbusd" {
			t.Fatalf("checked TLS access as %q, want _agentbusd", account)
		}
		seen = append(seen, filepath.Base(path))
		return nil
	}
	if _, err := c.install("_agentbusd", io.Discard); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("setup changed the custom TLS directory mode to %#o", st.Mode().Perm())
	}
	if want := []string{tlsdir.CertFile, tlsdir.KeyFile}; !slices.Equal(seen, want) {
		t.Fatalf("checked TLS files %q, want %q", seen, want)
	}
}

func TestInstalledDaemonTLSRefusesAnExplicitEmptyLastValue(t *testing.T) {
	t.Setenv("AGENT_BUS_TLS_DIR", "")
	dir := filepath.Join(t.TempDir(), "default-tls")
	carryTLSFixture(t, dir)
	for _, tc := range []struct {
		name string
		argv string
	}{
		{"empty alone", "--tls-dir="},
		{"empty last", "--tls-dir=/another --tls-dir="},
		{"empty separate argument", `--tls-dir=/another --tls-dir ""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tlsChoice{dir: dir}
			unit := []byte("[Service]\nExecStart=/fixture/agent-busd " + tc.argv + "\n")
			err := c.keepFromJob("/fixture.service", unit, unitDaemonArgs)
			if err == nil || !strings.Contains(err.Error(), "installed --tls-dir is empty") {
				t.Fatalf("setup did not refuse the explicit empty TLS argument: %v (enabled=%v)", err, c.enabled())
			}
		})
	}
	c := tlsChoice{dir: dir}
	unit := []byte("[Service]\nExecStart=/fixture/agent-busd --tls-dir= --tls-dir=" + dir + "\n")
	if err := c.keepFromJob("/fixture.service", unit, unitDaemonArgs); err != nil || !c.carried || c.dir != dir {
		t.Fatalf("later nonempty TLS path was not selected: %v, dir=%q, carried=%v", err, c.dir, c.carried)
	}
}

func TestLaunchdDaemonTLSRefusesNonStringProgramArguments(t *testing.T) {
	for _, item := range []string{"<integer>7</integer>", "<array/>", "<string><integer>7</integer></string>", "text"} {
		t.Run(item, func(t *testing.T) {
			plist := []byte("<plist><dict><key>ProgramArguments</key><array>" +
				"<string>/fixture/agent-busd</string><string>--tls-dir</string>" + item +
				"<string>/fixture/tls</string></array></dict></plist>")
			args, err := plistDaemonArgs(plist)
			if err == nil || !strings.Contains(err.Error(), "ProgramArguments must contain only strings") {
				t.Fatalf("launchd ProgramArguments accepted %s: args=%q, err=%v", item, args, err)
			}
		})
	}
}

func TestInstalledTLSFilesMustBeReadableByTheDaemon(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "site-tls")
	carryTLSFixture(t, dir)
	key := filepath.Join(dir, tlsdir.KeyFile)
	chain := filepath.Join(dir, tlsdir.ChainFile)
	if err := os.WriteFile(chain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	saved := readTLSAsDaemon
	t.Cleanup(func() { readTLSAsDaemon = saved })

	for _, unreadable := range []string{key, chain} {
		t.Run(filepath.Base(unreadable), func(t *testing.T) {
			c := tlsChoice{dir: dir, carried: true}
			readTLSAsDaemon = func(account, path string) error {
				if account != svcAccount {
					t.Fatalf("checked the TLS file as %q, want %q", account, svcAccount)
				}
				if path == unreadable {
					return os.ErrPermission
				}
				return nil
			}
			_, err := c.install(svcAccount, io.Discard)
			if !errors.Is(err, os.ErrPermission) || !strings.Contains(err.Error(), unreadable) ||
				!strings.Contains(err.Error(), svcAccount) {
				t.Fatalf("setup accepted the TLS file the daemon cannot read: path=%q err=%v", unreadable, err)
			}
			st, err := os.Stat(key)
			if err != nil {
				t.Fatal(err)
			}
			if st.Mode().Perm() != 0o600 {
				t.Fatalf("setup changed the custom key to mode %#o", st.Mode().Perm())
			}
		})
	}
}

func TestTLSReadProbeUsesTheDaemonUserAndGroup(t *testing.T) {
	const file = "/fixtures/tls store/key.pem"
	for _, tc := range []struct {
		os, account string
		want        []string
	}{
		{"linux", svcAccount, []string{tool("runuser"), "-u", svcAccount, "-g", svcAccount, "--", tool("test"), "-r", file}},
		{"darwin", "_agentbusd", []string{tool("sudo"), "-n", "-u", "_agentbusd", "-g", "_agentbusd", "--", tool("test"), "-r", file}},
	} {
		if got := daemonTLSReadArgv(tc.os, tc.account, file); !slices.Equal(got, tc.want) {
			t.Errorf("%s daemon readability argv = %q, want %q", tc.os, got, tc.want)
		}
	}
}
