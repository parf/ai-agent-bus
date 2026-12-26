package launcher

import (
	"os"
	"os/user"
	"testing"
)

func TestHome(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ what, home, want string }{
		{"set", "/somebody/else", "/somebody/else"}, {"empty", "", account.HomeDir}, {"relative", "here", account.HomeDir}, {"missing", "", account.HomeDir},
	} {
		t.Setenv("HOME", c.home)
		if c.what == "missing" {
			os.Unsetenv("HOME")
		}
		if got, err := Home(); got != c.want || err != nil || os.Getenv("HOME") != c.want {
			t.Errorf("%s: %q, %v, and HOME is %q", c.what, got, err, os.Getenv("HOME"))
		}
	}
}
