// agent-bus-admin is what edits the things the agent-busd account owns. It is
// the operator's program: an ordinary user runs agent-bus token, which is a
// strict subset of this one. See docs/07-setup.md#the-programs.
//
// It runs as that account or not at all — when it is somebody else it re-runs
// itself under sudo rather than explaining how.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/parf/ai-agent-bus/internal/authkeys"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/display"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
	"github.com/parf/ai-agent-bus/internal/version"
)

// The account and its home, which this program edits and nothing else does.
// See docs/07-setup.md#the-two-accounts.
const (
	// Somewhere other than the install: a second one, or a test.
	homeEnv = "AGENT_BUS_HOME"
	// The installed daemon's socket (the unit's --socket). An AGENT_BUS_ADDR
	// naming anything else is a different daemon, which becoming the
	// installed account would silently trade for this one.
	installedSocket = api.SystemRuntimeDir + "/bus.sock"
)

// invoked is the path this program was run as, symlinks kept: through
// /usr/local/bin that follows the live release, where os.Executable names
// one release directory that a later deploy prunes (docs/07-setup.md#install).
func invoked() (string, error) {
	if name := os.Args[0]; strings.Contains(name, "/") {
		return filepath.Abs(name)
	} else if p, err := exec.LookPath(name); err == nil {
		return filepath.Abs(p)
	}
	return os.Executable()
}

// switchRefusal says why this run must not become the installed account:
// sudo drops AGENT_BUS_ADDR, so a caller aimed at another daemon would edit
// the installed one instead, with nothing to tell it so.
func switchRefusal(addr string) error {
	if addr != "" && addr != installedSocket {
		return fmt.Errorf("AGENT_BUS_ADDR is %s, not the installed daemon; set %s to that daemon's home, or unset AGENT_BUS_ADDR to administer the installed one", addr, homeEnv)
	}
	return nil
}

// usage opens with the program and its version, like every agent-bus program.
var usage = "agent-bus-admin " + version.String + display.ManText(usageText) + "\n\n" + display.Footer()

const adminGlobals = "\n\nGLOBAL OPTIONS\n  --help  Show program help; use alone\n  --version  Print version and build; use alone"

const usageText = ` — manage this node · ` + display.Homepage + `

USAGE
  agent-bus-admin <command> [<args>]
  agent-bus-admin --help | --version

DESCRIPTION
  Run this node: enrol people and their SSH keys, map local accounts, hand
  out credentials and back up records. Keys added here reach only a forced
  command: token retrieval, or administration with --admin, no shell.

MAIN COMMANDS
  user add <name> <key.pub|-> [--admin] — add an SSH key
  user import-local <name> <account> — copy a person name from a local account
  user add-local <name> <account> — add a keyless user with a login socket
  user list — list enrolled users
  user remove <name> — remove SSH access
  account list — show local account mappings
  account set <account> <name> — map a local account
  account remove <account> — remove a local mapping
  token <name> — get a credential or TLS pin
  tls — show the public TLS certificate and fingerprint
  export [--include=<selector>] [--exclude=<selector>] [--out=<path>|-] — export encrypted permanent records
  import <archive> [--dry-run] [--keep-existing=<selector>] — import permanent records

OPTIONS
  --include=<selector> — include names or tags; repeatable (export)
  --exclude=<selector> — exclude names or tags; wins over include (export)
  --out=<path|-> — client output instead of the default daemon backup directory
  --info=<path> — sidecar path; only with --out=-
  --dry-run — validate import without changes
  --keep-existing=<selector|all> — explicitly keep matching existing identities
  --replace=<selector|all> — replace matching existing records
  --replace-users=<selector|all> — replace matching existing users
  --replace-tokens=<selector|all> — replace matching existing credential bytes
  --rename-realm=<from>=<to> — rewrite typed identities; repeatable
  --admin — grant SSH administration (user add only)
  --rotate — rotate a credential (token only)
  --key=file — SSH private key (token or import)
  --fingerprint — print the TLS certificate pin (token only)
` + adminGlobals + `

NAMES
  Names are bus principals; a key reaches only its forced command.

ENVIRONMENT
  AGENT_BUS_HOME — alternate node home
  AGENT_BUS_ADDR — must name the installed socket unless HOME is set

EXIT STATUS
  0 — success
  1 — invalid input, refusal or operation failure

EXAMPLES
  agent-bus-admin user list
  agent-bus-admin tls

SEE ALSO
  ` + display.SourceURL + `/docs/07-setup.md#ssh-admin`

func main() {
	if version.Print() {
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--help" {
		fmt.Println(usage)
		return
	}
	if help := commandHelp(os.Args[1:]); help != "" {
		fmt.Println(help)
		return
	}
	if err := admin(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func admin() error {
	args, entitled, err := adminRequest(os.Args[1:], os.Getenv("SSH_ORIGINAL_COMMAND"))
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	if err := canonicalAdminArgs(args); err != nil {
		return err
	}
	// The served certificate is public; describing it needs no account.
	if args[0] == "tls" {
		cert, err := tlsdir.LoadCert(tlsdir.Installed())
		if err != nil {
			return fmt.Errorf("this node serves no TLS certificate: %w", err)
		}
		fmt.Print(tlsdir.Describe(cert))
		return nil
	}
	if args[0] == "export" || args[0] == "import" {
		if entitled != "" {
			return fmt.Errorf("record transfer requires the original caller's local login socket")
		}
		return recordTransfer(args[0], args[1:])
	}
	if err := beTheAccount(); err != nil {
		return err
	}
	return runAdmin(args, entitled)
}

// Validate retired spellings before any account handover or host reads.
func canonicalAdminArgs(args []string) error {
	if len(args) == 0 {
		return nil
	}
	if args[0] == "tls" && len(args) != 1 {
		return fmt.Errorf("tls takes no arguments")
	}
	if len(args) > 1 && (args[0] == "user" || args[0] == "account") {
		if args[1] == "rm" || args[0] == "user" && args[1] == "delete" {
			return fmt.Errorf("use %s remove", args[0])
		}
		if args[1] == "list" && len(args) != 2 {
			return fmt.Errorf("%s list takes no arguments", args[0])
		}
	}
	return nil
}

func runAdmin(args []string, entitled string) error {
	switch args[0] {
	case "user":
		return userVerb(args[1:])
	case "token":
		if entitled != "" {
			// Keep the trusted argv name and the untrusted SSH request separate.
			// The token helper checks the requested name against this entitlement.
			return handOver("agent-bus", []string{"token", entitled})
		}
		return handOver("agent-bus", append([]string{"token"}, args[1:]...))
	case "account":
		return accountVerb(args[1:])
	default:
		return fmt.Errorf("no such verb %q\n\n%s", args[0], usage)
	}
}

func adminRequest(args []string, original string) ([]string, string, error) {
	if len(args) == 0 || isVerb(args[0]) {
		if original != "" {
			return nil, "", fmt.Errorf("SSH administration requires an entitled principal")
		}
		return args, "", nil
	}
	if len(args) != 1 {
		return nil, "", fmt.Errorf("forced command requires one entitled principal")
	}
	n, err := protocol.ParseName(args[0])
	if err != nil {
		return nil, "", err
	}
	request := strings.Fields(original)
	if len(request) == 0 {
		return nil, "", fmt.Errorf("request token or an administration verb\n\n%s", usage)
	}
	return request, n.String(), nil
}

func isVerb(s string) bool {
	return s == "user" || s == "token" || s == "account" || s == "tls" || s == "export" || s == "import"
}

func accountVerb(args []string) error {
	if len(args) == 1 && args[0] == "list" {
		out, code, err := call("GET", "/accounts", nil)
		if err != nil {
			return err
		}
		if code >= 400 {
			return fmt.Errorf("the daemon refused the account map (%s)", http.StatusText(code))
		}
		var view protocol.AccountMappings
		if err := json.Unmarshal(out, &view); err != nil {
			return err
		}
		for _, mapping := range view.Mappings {
			fmt.Printf("%s\t%s\n", mapping.Account, mapping.Principal)
		}
		if view.RestartRequired {
			fmt.Println("restart required")
		}
		return nil
	}
	change := map[string]any{}
	switch {
	case len(args) == 3 && args[0] == "set":
		change["account"], change["principal"] = args[1], args[2]
	case len(args) == 2 && args[0] == "remove":
		change["account"], change["remove"] = args[1], true
	default:
		return fmt.Errorf("account wants list, set <local-account> <user[@realm]>, or remove <local-account>\n\n%s", usage)
	}
	out, code, err := call("POST", "/account", change)
	if err != nil {
		return err
	}
	if code >= 400 {
		return fmt.Errorf("the daemon refused the account-map change (%s): %s", http.StatusText(code), strings.TrimSpace(string(out)))
	}
	var view protocol.AccountMappings
	if err := json.Unmarshal(out, &view); err != nil {
		return err
	}
	if view.RestartRequired {
		fmt.Println(api.RestartForSockets)
	} else {
		fmt.Println("account map unchanged")
	}
	return nil
}

// beTheAccount re-runs this program as the account that owns the files, when
// it is not already. Nothing here is root's: the account's own files are the
// account's to edit.
func beTheAccount() error {
	// A home stated in the environment is not the install's, so there is no
	// account to be: whoever runs it is editing files they already own.
	if os.Getenv(homeEnv) != "" {
		return nil
	}
	u, err := user.Lookup(svcAccount)
	if err != nil {
		return fmt.Errorf("no %s account: run agent-bus-setup first", svcAccount)
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil || uid == os.Getuid() {
		return nil
	}
	if err := switchRefusal(os.Getenv("AGENT_BUS_ADDR")); err != nil {
		return err
	}
	self, err := invoked()
	if err != nil {
		return err
	}
	cmd := exec.Command("sudo", append([]string{"-u", svcAccount, self}, os.Args[1:]...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sudo -u %s %s: %w", svcAccount, filepath.Base(self), err)
	}
	os.Exit(0)
	return nil
}

// handOver runs the sibling CLI for a verb they share, so there is one
// implementation of it and an operator's line is a superset rather than a
// second path. See docs/07-setup.md#the-programs.
func handOver(what string, args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(self), what), args...)
	cmd.Env = os.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func userVerb(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	switch args[0] {
	case "add":
		return userAdd(args[1:])
	case "import-local":
		return userImportLocal(args[1:], user.Lookup)
	case "add-local":
		return userAddLocal(args[1:], user.Lookup)
	case "list":
		if len(args) != 1 {
			return fmt.Errorf("user list takes no arguments")
		}
		return userList()
	case "remove":
		return userRemove(args[1:])
	}
	return fmt.Errorf("no such user verb %q\n\n%s", args[0], usage)
}

// userImportLocal is the trusted Linux profile adapter. The caller supplies
// an account to look up, never a person name to believe: os/user is the source
// of that value. An existing explicit profile wins over a later import.
func userImportLocal(args []string, lookup func(string) (*user.User, error)) error {
	if len(args) != 2 {
		return fmt.Errorf("user import-local wants a bus name and one local account")
	}
	n, err := protocol.ParseName(args[0])
	if err != nil {
		return err
	}
	local, err := lookup(args[1])
	if err != nil {
		return fmt.Errorf("look up local account %s: %w", args[1], err)
	}
	personName := strings.TrimSpace(local.Name)
	if personName == "" {
		fmt.Printf("%s has no person name in the local account database\n", args[1])
		return nil
	}
	out, code, err := call("GET", "/users", nil)
	if err != nil {
		return fmt.Errorf("read profiles: %w", err)
	}
	if code >= 400 {
		return fmt.Errorf("the daemon refused the user list (%s)", http.StatusText(code))
	}
	var users []protocol.User
	if err := json.Unmarshal(out, &users); err != nil {
		return err
	}
	for _, profile := range users {
		if profile.Name != n.String() {
			continue
		}
		if profile.PersonName != "" {
			fmt.Printf("%s keeps its existing person name\n", n)
			return nil
		}
		profile.PersonName = personName
		if _, code, err := call("POST", "/user", profile); err != nil {
			return fmt.Errorf("import %s's person name: %w", n, err)
		} else if code >= 400 {
			return fmt.Errorf("the daemon refused %s's person name (%s)", n, http.StatusText(code))
		}
		fmt.Printf("%s's person name came from local account %s\n", n, args[1])
		return nil
	}
	return fmt.Errorf("%s is not a registered user", n)
}

// userAddLocal creates a User with no key, whose only way in is the socket of
// the local account mapped to it. The account
// must exist on this host, since a mapping for nobody serves nobody. Both
// halves are idempotent: an existing user and an unchanged mapping are not
// failures, so setup may run it on every install.
func userAddLocal(args []string, lookup func(string) (*user.User, error)) error {
	if len(args) != 2 {
		return fmt.Errorf("user add-local wants a bus name and one local account")
	}
	n, err := protocol.ParseName(args[0])
	if err != nil {
		return err
	}
	if _, err := lookup(args[1]); err != nil {
		return fmt.Errorf("look up local account %s: %w", args[1], err)
	}
	if err := provision(n, false); err != nil {
		return err
	}
	return accountVerb([]string{"set", args[1], n.String()})
}

func readKey(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

func userAdd(args []string) error {
	var name, keyFile string
	admin := false
	for _, a := range args {
		switch {
		case a == "--admin":
			admin = true
		case a == "-" && keyFile == "":
			keyFile = a
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("no such option %q", a)
		case name == "":
			name = a
		case keyFile == "":
			keyFile = a
		default:
			return fmt.Errorf("user add wants a name and one key file")
		}
	}
	if name == "" || keyFile == "" {
		return fmt.Errorf("user add wants a name and one key file\n\n%s", usage)
	}
	n, err := protocol.ParseName(name)
	if err != nil {
		return err
	}
	// `-` is the key on stdin, because whoever holds the file is not always
	// whoever may open it: this program runs as agent-busd, and a key in a
	// person's home is exactly what that account cannot read. Same spelling
	// as `config <name> -`.
	raw, err := readKey(keyFile)
	if err != nil {
		return err
	}
	from := keyFile
	if keyFile == "-" {
		from = "the key on stdin"
	}
	key, err := authkeys.SingleKey(string(raw))
	if err != nil {
		return fmt.Errorf("%s %w", from, err)
	}
	self, err := invoked()
	if err != nil {
		return err
	}
	forced := filepath.Join(filepath.Dir(self), "agent-bus-token")
	if admin {
		forced = self
	}
	// One line per name: adding somebody twice replaces what was there
	// rather than leaving two keys, one of which nobody meant. The daemon
	// writes this file too, so the edit holds its lock.
	var before []string
	if err := authkeys.Update(keysPath(), func(lines []string) ([]string, error) {
		before = append([]string(nil), lines...)
		line, err := authkeys.Line(forced, n.String(), key)
		if err != nil {
			return nil, err
		}
		return append(authkeys.Without(lines, n.String()), line), nil
	}); err != nil {
		return err
	}
	// The key is written first because it is the half that can be taken back:
	// a user is never deleted (docs/01-identity-and-authority.md#user-states), so the
	// irreversible half goes last and the reversible one is undone when it
	// refuses. Either both, or neither.
	if err := provision(n, admin); err != nil {
		undo := authkeys.Update(keysPath(), func(lines []string) ([]string, error) {
			kept := authkeys.Without(lines, n.String())
			for _, l := range before {
				if who, _ := authkeys.Whose(l); who == n.String() {
					kept = append(kept, l)
				}
			}
			return kept, nil
		})
		if undo != nil {
			return fmt.Errorf("%w\n\nthe key for %s is written and could not be taken back out (%v): remove it with `agent-bus-admin user remove %s`", err, n, undo, n)
		}
		return err
	}
	fmt.Println(credentialHint(n.String()))
	if admin {
		fmt.Printf("%s is an administrator\n", n)
	}
	return nil
}

// provision makes the daemon know the name, which is what turns the line just
// written into a way in. Strict issuing refuses a name the daemon holds
// nothing for ([Q57](docs/decisions.md#settled)), so the `token` verb the key
// is forced into answers a fresh install with a refusal and nobody can be
// onboarded — writing `authorized_keys` and stopping was never the whole of
// adding somebody.
//
// The daemon has to be up. The alternative is to write the intent down and act
// on it at the next start, which puts onboarding in two places and needs a
// stored form nobody has asked for; a key that works before the name exists is
// the state this closes, so an unreachable daemon refuses rather than half-adds.
// See docs/07-setup.md#ssh-admin.
func provision(n protocol.Name, admin bool) error {
	// Already known is not a failure: adding a second key for somebody who is
	// already here is the same operation as adding their first.
	if _, code, err := call("POST", "/user", map[string]any{"name": n.String(), "create": true}); err != nil {
		return fmt.Errorf("%s is not added: the daemon did not answer (%w).\nStart it and run this again — a key that reaches the token command before the name exists cannot get a credential", n, err)
	} else if code >= 400 && code != http.StatusPreconditionFailed {
		return fmt.Errorf("%s is not added: the daemon refused to create it (%s)", n, http.StatusText(code))
	}
	if !admin {
		return nil
	}
	// Authority is granted only where it was asked for, and it is granted by
	// membership rather than by a field: `Administrator` is derived by the daemon
	// and never accepted as a claim. SetGroup replaces the list, so the
	// current one is read and added to.
	members, err := administrators()
	if err != nil {
		return fmt.Errorf("%s is added but is not an administrator: %w", n, err)
	}
	for _, m := range members {
		if m == n.String() {
			return nil
		}
	}
	if _, code, err := call("POST", "/group", map[string]any{"name": core.AdministratorsGroup, "members": append(members, n.String())}); err != nil {
		return fmt.Errorf("%s is added but is not an administrator: %w", n, err)
	} else if code >= 400 {
		return fmt.Errorf("%s is added but is not an administrator: the daemon refused (%s)", n, http.StatusText(code))
	}
	return nil
}

func administrators() ([]string, error) {
	out, code, err := call("GET", "/groups", nil)
	if err != nil {
		return nil, err
	}
	if code >= 400 {
		return nil, fmt.Errorf("the daemon refused the group list (%s)", http.StatusText(code))
	}
	var groups map[string][]string
	if err := json.Unmarshal(out, &groups); err != nil {
		return nil, err
	}
	return groups[core.AdministratorsGroup], nil
}

// call reaches the daemon on this account's own socket, which is the
// credential: running as the account that owns the install is what makes this
// the owner's call. See docs/02-access.md#local-socket.
func call(method, path string, body any) ([]byte, int, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		r = bytes.NewReader(b)
	}
	addr := os.Getenv("AGENT_BUS_ADDR")
	if err := api.ExplicitSocketMissing(addr); err != nil {
		return nil, 0, err
	}
	if addr == "" {
		addr = api.ClientSocket()
	}
	client, base := api.Dial(addr)
	req, err := http.NewRequest(method, base+path, r)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	return out, resp.StatusCode, err
}

func userList() error {
	lines, err := keysFile()
	if err != nil {
		return err
	}
	for _, l := range lines {
		name, what := whose(l)
		if name == "" {
			continue
		}
		fmt.Printf("%s\t%s\n", name, what)
	}
	return nil
}

func userRemove(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("user remove wants one name")
	}
	n, err := protocol.ParseName(args[0])
	if err != nil {
		return err
	}
	had := false
	if err := authkeys.Update(keysPath(), func(lines []string) ([]string, error) {
		kept := authkeys.Without(lines, n.String())
		had = len(kept) != len(lines)
		return kept, nil
	}); err != nil {
		return err
	}
	if !had {
		return fmt.Errorf("%s has no key here", n)
	}
	fmt.Printf("%s can no longer reach this node over ssh\n", n)
	return nil
}

// whose reads back what userAdd wrote: the name a line is for, and which
// program it reaches.
func whose(line string) (name, program string) { return authkeys.Whose(line) }

// home is the account's, and the file is sshd's — this program does not
// invent a format of its own for something that has one.
func home() string {
	if h := os.Getenv(homeEnv); h != "" {
		return h
	}
	if u, err := user.Lookup(svcAccount); err == nil && u.HomeDir != "" {
		return u.HomeDir
	}
	return defaultAccountHome
}

func keysPath() string { return filepath.Join(home(), ".ssh", "authorized_keys") }

func keysFile() ([]string, error) { return authkeys.Read(keysPath()) }

// Direct help is local; SSH_ORIGINAL_COMMAND still goes only through adminRequest.
func commandHelp(args []string) string {
	if len(args) == 0 {
		return ""
	}
	command := ""
	if args[0] == "help" {
		command = strings.Join(args[1:], " ")
	} else if args[len(args)-1] == "--help" {
		command = strings.Join(args[:len(args)-1], " ")
	} else {
		return ""
	}
	if command == "" {
		return usage
	}
	var lines []string
	for _, line := range strings.Split(usageText, "\n") {
		if strings.HasPrefix(line, "  "+command+" ") {
			synopsis := strings.TrimSpace(strings.SplitN(line, " — ", 2)[0])
			lines = append(lines, "  agent-bus-admin "+synopsis)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	detail := adminDetails[command]
	out := "USAGE\n" + strings.Join(lines, "\n") + "\n\nDESCRIPTION\n  " + detail.description
	if command == "token" {
		out += "\n\nOPTIONS\n  --rotate  Rotate the credential\n  --key=file  SSH private key (default $HOME/.ssh/id_ed25519)\n  --fingerprint  Print the TLS pin"
	}
	if command == "user" || command == "user add" {
		out += "\n\nOPTIONS\n  --admin  Grant SSH administration (user add only)"
	}
	if command == "export" {
		out += "\n\nOPTIONS\n  --include=<name:NAME|tag:TAG>  Include matching records; repeatable or comma-separated\n  --exclude=<name:NAME|tag:TAG>  Exclude matching records; repeatable; exclude wins\n  --out=<path|->  Client path or stdout; default is the daemon backup directory\n  --info=<path>  Public sidecar path; requires --out=-"
	}
	if command == "import" {
		out += "\n\nOPTIONS\n  --key=<file>  SSH private key (default $HOME/.ssh/id_ed25519)\n  --dry-run  Validate without changes\n  --keep-existing=<selector|all>  Keep matching existing records and users\n  --replace=<selector|all>  Replace matching existing records\n  --replace-users=<selector|all>  Replace matching existing users\n  --replace-tokens=<selector|all>  Replace matching credential bytes\n  --rename-realm=<from>=<to>  Rewrite typed identities; repeatable; empty source is =<to>"
	}
	if command != "token" && command != "user" && command != "user add" && command != "export" && command != "import" {
		out += "\n\nOPTIONS\n  None."
	}
	out += adminGlobals
	out += "\n\nEXAMPLES\n  " + strings.ReplaceAll(detail.examples, "\n", "\n  ")
	return display.ManText(out + "\n\nSEE ALSO\n  " + display.SourceURL + "/docs/07-setup.md#ssh-admin")
}
