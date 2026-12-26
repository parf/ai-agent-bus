package launcher

import (
	"cmp"
	"errors"
	"os"
	"os/user"
	"path/filepath"
)

// Home is the person's home, for the start of a launcher: HOME, or where that is
// missing or no whole path, as under cron and in some containers, the account's. That
// one becomes HOME, for the search for the bus and for all that this program starts.
func Home() (string, error) {
	home, err := os.UserHomeDir()
	if err == nil && filepath.IsAbs(home) {
		return home, nil
	}
	if account, unknown := user.Current(); unknown == nil && filepath.IsAbs(account.HomeDir) {
		return account.HomeDir, os.Setenv("HOME", account.HomeDir)
	}
	return "", cmp.Or(err, errors.New("HOME is no whole path: "+home))
}
