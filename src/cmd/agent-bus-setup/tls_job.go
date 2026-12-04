package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func readDaemonJob(path string) ([]byte, error) {
	job, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return job, err
}

// An explicit setup choice or environment override wins over the installed
// job. Otherwise the flag in the job is the daemon's TLS configuration.
func (c *tlsChoice) keepFromJob(path string, job []byte, arguments func([]byte) ([]string, error)) error {
	if c.mode != "" || os.Getenv("AGENT_BUS_TLS_DIR") != "" || job == nil {
		return nil
	}
	args, err := arguments(job)
	if err != nil {
		return fmt.Errorf("cannot read installed daemon TLS settings from %s: %w", path, err)
	}
	dir, err := daemonTLSArg(args)
	if err != nil {
		return fmt.Errorf("cannot read installed daemon TLS settings from %s: %w", path, err)
	}
	if dir != "" {
		c.dir, c.carried = dir, true
	}
	return nil
}

func daemonTLSArg(args []string) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	var dir string
	var specified bool
	for i := 1; i < len(args) && args[i] != "--"; i++ {
		key, value, assigned := strings.Cut(args[i], "=")
		if key != "--tls-dir" && key != "-tls-dir" {
			continue
		}
		if !assigned {
			i++
			if i == len(args) || strings.HasPrefix(args[i], "--") {
				return "", errors.New("--tls-dir has no directory")
			}
			value = args[i]
		}
		dir, specified = value, true
	}
	if specified && dir == "" {
		return "", errors.New("installed --tls-dir is empty; pass --tls off or choose a TLS directory explicitly")
	}
	if dir != "" && (!filepath.IsAbs(dir) || strings.ContainsRune(dir, 0)) {
		return "", errors.New("--tls-dir must name an absolute directory")
	}
	return dir, nil
}

func plistDaemonArgs(job []byte) ([]string, error) {
	var plist struct {
		XMLName xml.Name `xml:"plist"`
		Dict    *struct {
			Entries []struct {
				XMLName xml.Name
				Text    string `xml:",chardata"`
				Items   []struct {
					XMLName xml.Name
					Text    string     `xml:",chardata"`
					Nested  []struct{} `xml:",any"`
				} `xml:",any"`
			} `xml:",any"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal(job, &plist); err != nil {
		return nil, err
	}
	if plist.Dict == nil {
		return nil, errors.New("expected a launchd property list dictionary")
	}
	var args []string
	var seen bool
	for i, entry := range plist.Dict.Entries {
		if entry.XMLName.Local != "key" || entry.Text != "ProgramArguments" {
			continue
		}
		if seen || i+1 == len(plist.Dict.Entries) || plist.Dict.Entries[i+1].XMLName.Local != "array" {
			return nil, errors.New("expected one ProgramArguments array")
		}
		seen = true
		array := plist.Dict.Entries[i+1]
		if strings.TrimSpace(array.Text) != "" {
			return nil, errors.New("ProgramArguments must contain only strings")
		}
		for _, item := range array.Items {
			if item.XMLName.Local != "string" || item.XMLName.Space != "" || len(item.Nested) != 0 {
				return nil, errors.New("ProgramArguments must contain only strings")
			}
			args = append(args, item.Text)
		}
	}
	return args, nil
}

// A setup-managed systemd unit starts agent-busd directly in [Service].
// Carry literal arguments and refuse syntax whose value depends on systemd
// substitutions instead of guessing a directory.
func unitDaemonArgs(job []byte) ([]string, error) {
	var service bool
	var continued strings.Builder
	var args []string
	for _, line := range strings.Split(strings.TrimPrefix(string(job), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if head, ok := strings.CutSuffix(line, "\\"); ok {
			continued.WriteString(head)
			continued.WriteByte(' ')
			continue
		}
		if continued.Len() != 0 {
			continued.WriteString(line)
			line = continued.String()
			continued.Reset()
		}
		if strings.HasPrefix(line, "[") {
			service = line == "[Service]"
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !service || !ok || strings.TrimSpace(key) != "ExecStart" {
			continue
		}
		if strings.TrimSpace(value) == "" {
			args = nil
			continue
		}
		if args != nil {
			return nil, errors.New("more than one daemon ExecStart")
		}
		var err error
		args, err = literalSystemdArgs(value)
		if err != nil {
			return nil, err
		}
	}
	if continued.Len() != 0 {
		return nil, errors.New("unterminated unit continuation")
	}
	return args, nil
}

const unitSpace = " \t\r\n\v\f"

func literalSystemdArgs(line string) ([]string, error) {
	var args []string
	for line = strings.TrimLeft(line, unitSpace); line != ""; line = strings.TrimLeft(line, unitSpace) {
		var word strings.Builder
		var quote byte
		if line[0] == '"' || line[0] == '\'' {
			quote, line = line[0], line[1:]
		}
		for line != "" {
			ch := line[0]
			if ch == quote && quote != 0 {
				line = line[1:]
				quote = 0
				if line != "" && !strings.ContainsRune(unitSpace, rune(line[0])) {
					return nil, errors.New("invalid quoting in daemon ExecStart")
				}
				break
			}
			if quote == 0 && strings.ContainsRune(unitSpace, rune(ch)) {
				break
			}
			if ch == '\\' {
				if strings.HasPrefix(line, `\s`) {
					word.WriteByte(' ')
					line = line[2:]
				} else if strings.HasPrefix(line, `\'`) {
					word.WriteByte('\'')
					line = line[2:]
				} else {
					value, multibyte, rest, err := strconv.UnquoteChar(line, '"')
					if err != nil {
						return nil, errors.New("invalid escape in daemon ExecStart")
					}
					if multibyte {
						word.WriteRune(value)
					} else {
						word.WriteByte(byte(value))
					}
					line = rest
				}
				continue
			}
			word.WriteByte(ch)
			line = line[1:]
		}
		if quote != 0 {
			return nil, errors.New("unterminated quote in daemon ExecStart")
		}
		var literal strings.Builder
		arg := word.String()
		for i := 0; i < len(arg); i++ {
			ch := arg[i]
			if ch == '$' || ch == '%' {
				i++
				if i == len(arg) || arg[i] != ch {
					return nil, errors.New("substitution in daemon ExecStart requires an explicit TLS choice")
				}
			}
			literal.WriteByte(ch)
		}
		args = append(args, literal.String())
	}
	return args, nil
}

func unitTLSArgument(dir string) string {
	dir = strings.NewReplacer("%", "%%", "$", "$$").Replace(dir)
	if strings.ContainsAny(dir, unitSpace+`"'\`) {
		return strconv.Quote(dir)
	}
	return dir
}
