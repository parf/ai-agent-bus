package execpath

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckProgramDirHomebrewAdminGroup(t *testing.T) {
	const (
		brewOwner = 501
		caller    = 502
		adminGID  = 80
		cellar    = "/opt/homebrew/Cellar"
	)
	for _, tc := range []struct {
		name, goos, dir string
		owner, gid      int
		mode            fs.FileMode
		allowed         bool
	}{
		{"stock_cellar", "darwin", cellar, brewOwner, adminGID, 0775, true},
		{"stock_intel_cellar", "darwin", "/usr/local/Cellar", brewOwner, adminGID, 0775, true},
		{"stock_prefix", "darwin", "/opt/homebrew", brewOwner, adminGID, 0775, true},
		{"outside_prefix", "darwin", "/opt/homebrewed/Cellar", brewOwner, adminGID, 0775, false},
		{"wrong_owner", "darwin", cellar, caller, adminGID, 0775, false},
		{"linux", "linux", cellar, brewOwner, adminGID, 0775, false},
		{"other_gid", "darwin", cellar, brewOwner, adminGID + 1, 0775, false},
		{"other_write", "darwin", cellar, brewOwner, adminGID, 0777, false},
		{"plain_0755", "darwin", cellar, brewOwner, adminGID + 1, 0755, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groupStat := func(path string) (int, int, fs.FileMode, error) {
				switch path {
				case tc.dir:
					return tc.owner, tc.gid, fs.ModeDir | tc.mode, nil
				case "/opt/homebrew/bin", "/usr/local/bin":
					return brewOwner, adminGID, fs.ModeDir | 0755, nil
				default:
					return 0, 0, fs.ModeDir | 0755, nil
				}
			}
			stat := func(path string) (int, fs.FileMode, error) {
				owner, _, mode, err := groupStat(path)
				return owner, mode, err
			}
			err := checkHomebrewProgramDirFor(tc.goos, tc.dir+"/tool/bin", caller, brewOwner, stat, groupStat)
			if tc.allowed {
				if err != nil {
					t.Fatalf("trusted directory %s refused: %v", tc.dir, err)
				}
			} else if want := tc.dir + " is writable by group or others"; err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected refusal naming %q, got %v", want, err)
			}
		})
	}
}

func TestHomebrewOwnerVerifiesItsDirectoryChain(t *testing.T) {
	const prefix, bin, owner = "/opt/homebrew", "/opt/homebrew/bin", 501
	for _, tc := range []struct {
		name, symlink, want string
		ancestorOwner       int
		ancestorMode        fs.FileMode
	}{
		{"stock", "", "", 0, 0755},
		{"symlinked_bin", bin, bin + " is not a directory", 0, 0755},
		{"symlinked_prefix", prefix, prefix + " is not a directory", 0, 0755},
		{"writable_ancestor", "", "/opt is writable by group or others", 0, 0775},
		{"foreign_ancestor", "", "/opt is owned by uid 501", owner, 0755},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			real := filepath.Join(root, "real")
			if err := os.Mkdir(real, 0775); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, "link")
			if err := os.Symlink(real, link); err != nil {
				t.Fatal(err)
			}
			lstat := func(path string) (int, int, fs.FileMode, error) {
				switch path {
				case tc.symlink:
					_, _, mode, err := lstatProgramWithGroup(link)
					return owner, macAdminGID, mode.Type() | 0775, err
				case prefix, bin:
					return owner, macAdminGID, fs.ModeDir | 0775, nil
				case "/opt":
					return tc.ancestorOwner, macAdminGID, fs.ModeDir | tc.ancestorMode, nil
				default:
					return 0, 0, fs.ModeDir | 0755, nil
				}
			}
			got, err := homebrewOwner("darwin", prefix+"/Cellar/tmux/1/bin/tmux", lstat)
			if tc.want == "" {
				if got != owner || err != nil {
					t.Fatalf("stock Homebrew owner = %d, %v; want %d", got, err, owner)
				}
			} else if got != -1 || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected no owner and refusal naming %q, got uid %d, %v", tc.want, got, err)
			}
		})
	}
}

func TestHomebrewDirectoryMetadataMustAgree(t *testing.T) {
	const cellar, owner = "/opt/homebrew/Cellar", 501
	for _, tc := range []struct {
		name  string
		owner int
		mode  fs.FileMode
	}{
		{"owner_changed", 502, fs.ModeDir | 0775},
		{"mode_changed", owner, fs.ModeDir | 0755},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lstat := func(path string) (int, int, fs.FileMode, error) {
				switch path {
				case cellar:
					return tc.owner, macAdminGID, tc.mode, nil
				case "/opt/homebrew", "/opt/homebrew/bin":
					return owner, macAdminGID, fs.ModeDir | 0755, nil
				default:
					return 0, 0, fs.ModeDir | 0755, nil
				}
			}
			stat := func(path string) (int, fs.FileMode, error) {
				if path == cellar {
					return owner, fs.ModeDir | 0775, nil
				}
				return programOwnerMode(path, lstat)
			}
			err := checkHomebrewProgramDirFor("darwin", cellar, owner, -1, stat, lstat)
			if want := cellar + " is writable by group or others"; err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected refusal naming %q, got %v", want, err)
			}
		})
	}
}

func TestStrictDirectoryCheckRefusesMacAdminGroup(t *testing.T) {
	const bin = "/usr/local/bin"
	lstat := func(path string) (int, int, fs.FileMode, error) {
		mode := fs.ModeDir | 0755
		if path == bin {
			mode = fs.ModeDir | 0775
		}
		return 0, macAdminGID, mode, nil
	}
	stat := func(path string) (int, fs.FileMode, error) {
		return programOwnerMode(path, lstat)
	}
	if err := checkHomebrewProgramDirFor("darwin", bin, 0, -1, stat, lstat); err != nil {
		t.Fatalf("Homebrew opt-in refused root:admin bin: %v", err)
	}
	if err := CheckProgramDir(bin, 0, stat); err == nil || !strings.Contains(err.Error(), bin+" is writable by group or others") {
		t.Fatalf("strict check accepted root:admin mode 0775 bin or gave the wrong error: %v", err)
	}
}
