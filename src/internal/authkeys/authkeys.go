// Package authkeys reads and writes the daemon account's authorized_keys:
// one line per principal, each restricted to a forced command naming it
// (docs/07-setup.md#ssh-admin). The admin program and the daemon both write
// the file, so the format and the locking live here once.
package authkeys

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// ErrKey is text that is not one ssh-ed25519 public key.
var ErrKey = errors.New("not an ssh-ed25519 public key")

// Ed25519 reads one public key as `ssh-ed25519 <base64> [comment]` and
// answers it rebuilt as `ssh-ed25519 <base64>`: nothing of the input but the
// key itself reaches the file, so no option, second line or quote can.
func Ed25519(text string) (string, error) {
	text = strings.TrimSpace(text)
	if strings.ContainsAny(text, "\r\n") {
		return "", fmt.Errorf("%w: one line, one key", ErrKey)
	}
	f := strings.Fields(text)
	if len(f) < 2 || f[0] != "ssh-ed25519" {
		return "", fmt.Errorf("%w: one begins ssh-ed25519", ErrKey)
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return "", fmt.Errorf("%w: the key is not base64", ErrKey)
	}
	// The wire form: a string naming the type, then the 32-byte key.
	kind, rest, ok := sshString(blob)
	if !ok || string(kind) != "ssh-ed25519" {
		return "", fmt.Errorf("%w: the key's own type is not ssh-ed25519", ErrKey)
	}
	key, rest, ok := sshString(rest)
	if !ok || len(key) != 32 || len(rest) != 0 {
		return "", fmt.Errorf("%w: the key is not 32 bytes", ErrKey)
	}
	return "ssh-ed25519 " + f[1], nil
}

func sshString(b []byte) (s, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(len(b)-4) < uint64(n) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

// SingleKey accepts one host-side public-key line, preserving all supported
// key types. Only outer paste whitespace is removed; embedded lines cannot
// become a second unrestricted authorized_keys entry.
func SingleKey(text string) (string, error) {
	key := strings.TrimSpace(text)
	if strings.ContainsAny(key, "\r\n\x00") || (!strings.HasPrefix(key, "ssh-") && !strings.HasPrefix(key, "ecdsa-") && !strings.HasPrefix(key, "sk-")) {
		return "", errors.New("is not a public key: expected one key on one line")
	}
	return key, nil
}

// ErrProgram is a forced-command program path that cannot be read back: one holding whitespace.
var ErrProgram = errors.New("the program path holds whitespace, so the line could not be read back to revoke it")

// Programs are the forced-command programs a line may name: the credential wrapper and the admin
// program, as `user add` and the daemon write them. A command that runs anything else is not ours.
var Programs = []string{"agent-bus-token", "agent-bus-admin"}

// ErrProgramName is a forced-command program Whose would not read back as ours.
var ErrProgramName = errors.New("the forced-command program must be an absolute path named agent-bus-token or agent-bus-admin, so the line can be read back to revoke it")

// CheckProgram is nil for a forced-command program Line may write and Whose reads back.
func CheckProgram(program string) error {
	if strings.IndexFunc(program, unicode.IsSpace) >= 0 {
		return fmt.Errorf("%w: %q", ErrProgram, program)
	}
	if !filepath.IsAbs(program) || !slices.Contains(Programs, filepath.Base(program)) {
		return fmt.Errorf("%w: %q", ErrProgramName, program)
	}
	return nil
}

// Line refuses any key that could add a second authorized_keys entry, and a program path that
// Whose could not take apart again.
func Line(program, name, key string) (string, error) {
	if err := CheckProgram(program); err != nil {
		return "", err
	}
	key, err := SingleKey(key)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("restrict,command=%q %s", program+" "+name, key), nil
}

// Whose reads a line back: the name it is for, and the program it reaches. A line of ours is exactly
// `<absolute program> <name>`: the program is one of Programs and the name is canonical. Any other
// command (more fields, a relative or foreign program, a path or option as the name) has no owner. A
// line written under a program path with whitespace before Line refused one reads as anonymous.
func Whose(line string) (name, program string) {
	command, ok := commandOption(line)
	if !ok {
		return "", ""
	}
	fields := strings.Fields(command)
	if len(fields) != 2 || !filepath.IsAbs(fields[0]) || !slices.Contains(Programs, filepath.Base(fields[0])) {
		return "", ""
	}
	if parsed, err := protocol.ParseName(fields[1]); err != nil || parsed.String() != fields[1] {
		return "", ""
	}
	return fields[1], filepath.Base(fields[0])
}

// MatchesPublicKey compares the canonical key of a managed line, including
// its owner and forced program, while ignoring any comment after the key.
func MatchesPublicKey(line, name, program, key string) bool {
	owner, forced := Whose(line)
	if owner != name || forced != program {
		return false
	}
	line = strings.TrimLeft(line, " \t")
	publicKey, err := CanonicalPublicKey(strings.TrimSpace(strings.TrimPrefix(line, optionsField(line))))
	return err == nil && publicKey == strings.TrimSpace(key)
}

// commandOption is the value of the line's command="..." option, read only
// from its options field: text after the key, a comment included, is never
// an option, so it cannot make a line look like someone's.
func commandOption(line string) (string, bool) {
	opts := optionsField(line)
	for len(opts) > 0 {
		if len(opts) > len(`command="`) && strings.EqualFold(opts[:len(`command="`)], `command="`) {
			rest := opts[len(`command="`):]
			for i := 0; i < len(rest); i++ {
				if escapedQuote(rest, i) {
					i++
				} else if rest[i] == '"' {
					return rest[:i], true
				}
			}
			return "", false
		}
		// Skip to the next option: past a comma outside quotes.
		quoted, next := false, len(opts)
		for i := 0; i < len(opts); i++ {
			if c := opts[i]; escapedQuote(opts, i) {
				i++
			} else if c == '"' {
				quoted = !quoted
			} else if c == ',' && !quoted {
				next = i + 1
				break
			}
		}
		opts = opts[next:]
	}
	return "", false
}

// escapedQuote is whether s[i] starts \", the one escape OpenSSH reads in an
// options field (misc.c opt_dequote, sshkey_advance_past_options); any other
// backslash is itself.
func escapedQuote(s string, i int) bool {
	return s[i] == '\\' && i+1 < len(s) && s[i+1] == '"'
}

// optionsField is a line's leading options, up to the first space or tab
// outside double quotes; a line that starts with its key type, and a
// comment line, have none.
func optionsField(line string) string {
	line = strings.TrimLeft(line, " \t")
	if strings.HasPrefix(line, "#") {
		return ""
	}
	quoted := false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case escapedQuote(line, i):
			i++
		case c == '"':
			quoted = !quoted
		case (c == ' ' || c == '\t') && !quoted:
			if field := line[:i]; !keyType(field) {
				return field
			}
			return ""
		}
	}
	return ""
}

// keyType is whether a field names an OpenSSH public key type.
func keyType(field string) bool {
	return strings.HasPrefix(field, "ssh-") || strings.HasPrefix(field, "ecdsa-") || strings.HasPrefix(field, "sk-")
}

// Without is lines minus name's.
func Without(lines []string, name string) []string {
	kept := lines[:0:0]
	for _, l := range lines {
		if who, _ := Whose(l); who == name {
			continue
		}
		kept = append(kept, l)
	}
	return kept
}

// Read is the file's lines; an absent file has none.
func Read(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var lines []string
	s := bufio.NewScanner(bytes.NewReader(b))
	for s.Scan() {
		lines = append(lines, s.Text())
	}
	return lines, s.Err()
}

// Write replaces the file with lines, in the modes sshd insists on: it
// refuses a looser file or directory and says so only in its own log.
func Write(path string, lines []string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	var body strings.Builder
	for _, l := range lines {
		body.WriteString(l + "\n")
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(body.String()), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Update reads, edits and writes the file under an exclusive lock, so two
// writers never lose each other's lines.
func Update(path string, edit func([]string) ([]string, error)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	lines, err := Read(path)
	if err != nil {
		return err
	}
	next, err := edit(lines)
	if err != nil {
		return err
	}
	return Write(path, next)
}
