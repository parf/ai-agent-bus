package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
		err = setupFromUnit(job, defaultDir)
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
				c.Env = append(os.Environ(), "AB_SETUP_TLS_JOB="+path, "AB_SETUP_TLS_MODE="+mode, "AGENT_BUS_TLS_DIR="+envDir)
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
	if _, err := c.install("", io.Discard); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("setup changed the custom TLS directory mode to %#o", st.Mode().Perm())
	}
}
