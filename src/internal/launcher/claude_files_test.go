package launcher

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// config is a scratch file; none of these tests knows a real home.
func config(t *testing.T, text string) string {
	file := filepath.Join(t.TempDir(), ".claude.json")
	if text != "" {
		write(t, file, text)
	}
	return file
}

func text(t *testing.T, file string) string {
	t.Helper()
	have, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(have)
}

func TestAFolderIsTrusted(t *testing.T) {
	const trust = "{\n      \"hasTrustDialogAccepted\": true\n    }"
	for _, c := range []struct {
		what, before, after string
		trusted             bool
		err                 error
	}{
		{"others stay, in their order and as written", `{"z":1e999,"a":12345678901234567890,"projects":{"/x":{"n":"<é>"},"/w":{"h":["y"],"hasTrustDialogAccepted":false}},"q":[]}`,
			"{\n  \"z\": 1e999,\n  \"a\": 12345678901234567890,\n  \"projects\": {\n    \"/x\": {\n      \"n\": \"<é>\"\n    },\n    \"/w\": {\n      \"h\": [\n        \"y\"\n      ],\n      \"hasTrustDialogAccepted\": true\n    }\n  },\n  \"q\": []\n}", true, nil},
		{"no projects", `{}`, "{\n  \"projects\": {\n    \"/w\": " + trust + "\n  }\n}", true, nil},
		{"a login's onboarding", `{"oauthAccount":{"id":7},"projects":{"/w":{"hasTrustDialogAccepted":true}}}`,
			"{\n  \"oauthAccount\": {\n    \"id\": 7\n  },\n  \"projects\": {\n    \"/w\": " + trust + "\n  },\n  \"hasCompletedOnboarding\": true\n}", false, nil},
		{"nothing to do", `{"projects":{"/w":{"hasTrustDialogAccepted":true}}}`, `{"projects":{"/w":{"hasTrustDialogAccepted":true}}}`, false, nil},
		{"a list", `[]`, `[]`, false, errNoObject},
		{"half a file", `{"a":1`, `{"a":1`, false, errNoObject},
		{"projects of another shape", `{"projects":[]}`, `{"projects":[]}`, false, errNoObject},
		{"no file", "", "", false, fs.ErrNotExist},
	} {
		file := config(t, c.before)
		trusted, err := trustFolder(file, "/w", nil)
		if trusted != c.trusted || !errors.Is(err, c.err) || c.err == nil && err != nil {
			t.Errorf("%s: %v, %v", c.what, trusted, err)
		}
		if c.before == "" {
			if _, err := os.Stat(file); err == nil {
				t.Errorf("%s: a file was made", c.what)
			}
			continue
		}
		if got := text(t, file); got != c.after {
			t.Errorf("%s: %s\nwant %s", c.what, got, c.after)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".*")); len(left) != 1 {
			t.Errorf("%s: %q are left", c.what, left)
		}
	}
}

// A running session writes the same file at the worst moment: its change stays.
func TestAParallelChangeIsNotLost(t *testing.T) {
	file := config(t, `{"a":1}`)
	times := 0
	trusted, err := trustFolder(file, "/w", func() {
		if times++; times == 1 {
			write(t, file, `{"a":2,"theirs":true}`)
		}
	})
	want := "{\n  \"a\": 2,\n  \"theirs\": true,\n  \"projects\": {\n    \"/w\": {\n      \"hasTrustDialogAccepted\": true\n    }\n  }\n}"
	if got := text(t, file); !trusted || err != nil || times != 2 || got != want {
		t.Errorf("%v, %v, %d times: %s", trusted, err, times, got)
	}

	n := 0
	file = config(t, `{}`)
	trusted, err = trustFolder(file, "/w", func() { n++; write(t, file, `{"n":`+strings.Repeat("1", n)+`}`) })
	if trusted || !errors.Is(err, errBusy) || text(t, file) != `{"n":111}` {
		t.Errorf("a file that keeps changing: %v, %v, %s", trusted, err, text(t, file))
	}

	// The same for a file that somebody else makes first.
	file = filepath.Join(t.TempDir(), "settings.json")
	times = 0
	err = skipAutoModeNotice(file, func() {
		if times++; times == 1 {
			write(t, file, `{"theme":"dark"}`)
		}
	})
	if got := text(t, file); err != nil || got != "{\n  \"theme\": \"dark\",\n  \"skipAutoPermissionPrompt\": true\n}" {
		t.Errorf("%v: %s", err, got)
	}
}

func TestTheAutoModeNotice(t *testing.T) {
	dir := t.TempDir()
	real, link := filepath.Join(dir, "real/settings.json"), filepath.Join(dir, "settings.json")
	write(t, real, `{}`)
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := skipAutoModeNotice(link, nil); err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(link); err != nil || to != real || text(t, real) != "{\n  \"skipAutoPermissionPrompt\": true\n}" {
		t.Errorf("a linked file: %q, %v, %s", to, err, text(t, real))
	}
	fresh := filepath.Join(dir, "fresh.json")
	if err := skipAutoModeNotice(fresh, nil); err != nil || text(t, fresh) != text(t, real) {
		t.Errorf("a new file: %v", err)
	}
	if info, err := os.Stat(fresh); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("a new file: %v, %v", info.Mode(), err)
	}
	if err := skipAutoModeNotice(filepath.Join(dir, "none/settings.json"), nil); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("without its folder: %v", err)
	}
}
