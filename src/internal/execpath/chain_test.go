package execpath

import (
	"io/fs"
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
			err := checkProgramDirFor(tc.goos, tc.dir+"/tool/bin", caller, brewOwner, stat, groupStat)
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
