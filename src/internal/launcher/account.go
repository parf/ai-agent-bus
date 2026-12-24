package launcher

import (
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Account is one of a person's Claude accounts, each with a configuration home
// of its own.
type Account struct {
	Number int
	// ConfigDir is what CLAUDE_CONFIG_DIR must say; "" is Claude's default home.
	ConfigDir string
	// Chosen says that a flag picked the account, so its home may not exist yet.
	Chosen bool
}

// SelectAccount takes -2 to -5 out of args. The digit is added to the home in
// force: configDir, or .claude in the person's own.
func SelectAccount(args []string, configDir, home string) ([]string, Account, error) {
	rest, flag := []string{}, ""
	for _, arg := range args {
		if !slices.Contains([]string{"-2", "-3", "-4", "-5"}, arg) {
			rest = append(rest, arg)
			continue
		}
		if flag != "" && flag != arg {
			return nil, Account{}, errors.New("select one account at a time")
		}
		flag = arg
	}
	if flag == "" {
		return rest, Account{Number: accountOf(configDir), ConfigDir: configDir}, nil
	}
	dir := ConfigHome(configDir, home)
	return rest, Account{Number: int(flag[1] - '0'), ConfigDir: strings.TrimRight(dir, "/") + flag[1:], Chosen: true}, nil
}

// ConfigHome is where Claude keeps its transcripts, plugins and login.
func ConfigHome(configDir, home string) string {
	if configDir != "" {
		return configDir
	}
	return filepath.Join(home, ".claude")
}

var accountHome = regexp.MustCompile(`(?:^|/)\.claude([2-5])/*$`)

func accountOf(configDir string) int {
	if m := accountHome.FindStringSubmatch(configDir); m != nil {
		return int(m[1][0] - '0')
	}
	return 1
}
