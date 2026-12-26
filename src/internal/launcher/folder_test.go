package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A link stands for the other spelling, which most Linux file systems do not have.
func TestTheFolderIsCalledAsTheSystemSpellsIt(t *testing.T) {
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own, typed, other := filepath.Join(top, "Projects"), filepath.Join(top, "projects-typed"), filepath.Join(top, "Other")
	if err := errors.Join(os.Mkdir(own, 0o700), os.Mkdir(other, 0o700), os.Symlink(own, typed)); err != nil {
		t.Fatal(err)
	}
	defer func(any bool, was func() (string, error)) { anySpelling, systemsOwn = any, was }(anySpelling, systemsOwn)
	for _, c := range []struct {
		what   string
		any    bool
		system string
		fails  error
		want   string
	}{
		{"the system's spelling", true, own, nil, own},
		{"another folder", true, other, nil, typed},
		{"a folder that is gone", true, filepath.Join(top, "gone"), nil, typed},
		{"no answer", true, "", os.ErrPermission, typed},
		{"not on a Mac", false, own, nil, typed},
	} {
		anySpelling, systemsOwn = c.any, func() (string, error) { return c.system, c.fails }
		if got := asSpelled(typed); got != c.want {
			t.Errorf("%s: %s, not %s", c.what, got, c.want)
		}
	}
	// Both ways in which a launcher takes its folder.
	t.Chdir(own)
	anySpelling, systemsOwn = true, func() (string, error) { return typed, nil }
	c := &Claim{Cwd: own}
	if _, err := c.Begin(nil, nil); err != nil || c.Cwd != typed {
		t.Errorf("Begin: %s, %v", c.Cwd, err)
	}
	if got, err := Enter("."); err != nil || got != typed || os.Getenv("PWD") != typed {
		t.Errorf("Enter: %s, %v, PWD %s", got, err, os.Getenv("PWD"))
	}
}

// On the Mac itself, where the system answers.
func TestAFolderTypedInLowerCase(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only a Mac's spelling is asked for")
	}
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own, typed := filepath.Join(top, "Projects"), filepath.Join(top, "projects")
	if err := os.Mkdir(own, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(typed); err != nil {
		t.Skip("this folder tells upper from lower case")
	}
	t.Chdir(typed)
	c := &Claim{Cwd: typed}
	if _, err := c.Begin(nil, nil); err != nil || c.Cwd != own {
		t.Errorf("Begin: %s, %v", c.Cwd, err)
	}
	if got, err := Enter("../projects"); err != nil || got != own {
		t.Errorf("Enter: %s, %v", got, err)
	}
}
