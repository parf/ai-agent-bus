package launcher

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Session is one Claude conversation of a directory.
type Session struct {
	ID    string
	Title string // the person's own title; "" without one
	File  string // its transcript; "" when it has none yet
}

// ProjectDir is where Claude keeps the transcripts of a working directory. Its
// name has one dash for each UTF-16 unit that is no ASCII letter or digit.
func ProjectDir(configHome, cwd string) string {
	var name strings.Builder
	for _, r := range cwd {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			name.WriteRune(r)
		case r > 0xffff:
			name.WriteString("--")
		default:
			name.WriteByte('-')
		}
	}
	return filepath.Join(configHome, "projects", name.String())
}

var transcript = regexp.MustCompile(`^[0-9a-f-]{36}\.jsonl$`)

// Sessions lists a directory's conversations, the newest first.
func Sessions(configHome, cwd string) ([]Session, error) {
	dir := ProjectDir(configHome, cwd)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type dated struct {
		Session
		at time.Time
	}
	var found []dated
	for _, entry := range entries {
		if !transcript.MatchString(entry.Name()) {
			continue
		}
		file := filepath.Join(dir, entry.Name())
		st, err := os.Stat(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue // removed since the listing
		}
		if err != nil {
			return nil, err
		}
		title, err := title(file)
		if err != nil {
			return nil, err
		}
		found = append(found, dated{Session{strings.TrimSuffix(entry.Name(), ".jsonl"), title, file}, st.ModTime()})
	}
	slices.SortStableFunc(found, func(a, b dated) int { return b.at.Compare(a.at) })
	sessions := make([]Session, len(found))
	for i, f := range found {
		sessions[i] = f.Session
	}
	return sessions, nil
}

// title reads a transcript's last custom title.
func title(file string) (string, error) {
	t := titleRead{file: file}
	err := t.more()
	return t.title, err
}

// titleRead is a transcript read so far.
type titleRead struct {
	file, title string
	at          int64 // behind the last whole line
}

// more reads on. Nothing else of the conversation is kept, and a line that Claude
// is still writing is left for the next time.
func (t *titleRead) more() error {
	f, err := os.Open(t.file)
	if errors.Is(err, fs.ErrNotExist) {
		t.title, t.at = "", 0
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return err
	} else if st.Size() < t.at { // another file by now
		t.title, t.at = "", 0
	}
	if _, err := f.Seek(t.at, io.SeekStart); err != nil {
		return err
	}
	in := bufio.NewReaderSize(f, 64<<10)
	var line []byte // one buffer for all lines: some hold megabytes
	for {
		part, err := in.ReadSlice('\n')
		line = append(line, part...)
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		}
		t.at += int64(len(line))
		if bytes.Contains(line, []byte(`"custom-title"`)) {
			// A map, because a struct's fields would also match another case.
			var row map[string]any
			if json.Unmarshal(line, &row) == nil && row["type"] == "custom-title" {
				if s, ok := row["customTitle"].(string); ok {
					t.title = s
				}
			}
		}
		line = line[:0]
	}
}

// startArgs resumes a session by its ID, or starts one under it when it has no
// transcript. Never --continue: that opens the directory's newest one, which
// may be another name's.
func (s Session) startArgs() []string {
	if s.File != "" {
		if _, err := os.Stat(s.File); err == nil {
			return []string{"--resume", s.ID}
		}
	}
	return []string{"--session-id", s.ID}
}
