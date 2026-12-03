//go:build linux || darwin

package askai

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const transcriptRead = 256 << 10
const transcriptLine = 1 << 20

type transcriptBlock struct {
	Type string
	Text string
}

type transcriptRow struct {
	Type        string
	UUID        string
	Parent      string `json:"parentUuid"`
	Session     string `json:"sessionId"`
	IsSidechain bool   `json:"isSidechain"`
	Origin      struct{ Kind string }
	Attachment  struct{ Type string }
	Message     struct {
		Role    string
		Content json.RawMessage
	}
}

func (r transcriptRow) blocks() []transcriptBlock {
	var blocks []transcriptBlock
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		var text string
		if json.Unmarshal(r.Message.Content, &text) == nil {
			return []transcriptBlock{{Type: "text", Text: text}}
		}
	}
	return blocks
}

// Claude serializes channel metadata on the user record's opening tag.
// Match that tag in a standalone user record, then follow its parent chain.
// A terminal prompt breaks the chain; tool-result user records extend it.
func channelRoot(blocks []transcriptBlock, id string) bool {
	if len(blocks) != 1 || blocks[0].Type != "text" {
		return false
	}
	text := strings.TrimSpace(blocks[0].Text)
	tag, _, ok := strings.Cut(text, ">")
	return ok && strings.HasPrefix(tag, "<channel ") &&
		strings.Contains(tag+" ", ` from="ask-ai" `) &&
		strings.Contains(tag+" ", ` reply_id="`+id+`" `)
}

type claudeTurn struct {
	session string
	id      string
	root    string
	lineage map[string]bool
	order   []string
	text    map[string]string
}

func (p *claudeTurn) accept(line []byte) {
	var row transcriptRow
	if len(line) > transcriptLine || json.Unmarshal(line, &row) != nil ||
		row.IsSidechain || row.Session != p.session || row.UUID == "" || len(row.UUID) > 128 {
		return
	}
	if row.Type == "user" && row.Message.Role == "user" && p.root == "" && row.Origin.Kind == "channel" && channelRoot(row.blocks(), p.id) {
		p.root = row.UUID
		p.lineage[row.UUID] = true
		return
	}
	if p.root == "" || row.UUID == p.root || !p.lineage[row.Parent] || len(p.lineage) >= 2048 {
		return
	}
	switch {
	case row.Type == "attachment":
		// Claude inserts context records on the parent chain. Queue commands
		// and unrecognized attachments do not establish turn membership.
		switch row.Attachment.Type {
		case "environment", "model", "session_context", "date", "prompt_snapshot":
			p.lineage[row.UUID] = true
		}
	case row.Type == "user" && row.Message.Role == "user":
		blocks := row.blocks()
		if len(blocks) == 0 {
			return
		}
		for _, block := range blocks {
			if block.Type != "tool_result" {
				return
			}
		}
		p.lineage[row.UUID] = true
	case row.Type == "assistant" && row.Message.Role == "assistant":
		p.lineage[row.UUID] = true
		var text strings.Builder
		for _, block := range row.blocks() {
			if block.Type == "text" {
				text.WriteString(block.Text)
				if text.Len() >= previewLimit {
					break
				}
			}
		}
		if text.Len() > 0 {
			if _, seen := p.text[row.UUID]; !seen {
				if len(p.order) >= 128 {
					return
				}
				p.order = append(p.order, row.UUID)
			}
			p.text[row.UUID] = limitPreview(text.String())
		}
	}
}

func (p *claudeTurn) preview() string {
	var result strings.Builder
	for _, id := range p.order {
		if result.Len() > 0 {
			result.WriteByte('\n')
		}
		result.WriteString(p.text[id])
		if result.Len() >= previewLimit {
			break
		}
	}
	return limitPreview(result.String())
}

// ClaudeProject names the directory under the profile's projects where
// Claude keeps the transcripts of sessions started in workdir: the path with
// every character outside letters and digits turned into a dash.
func ClaudeProject(workdir string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, workdir)
}

// ClaudePreview reads only the dedicated session's root rollout. Missing,
// unrecognized or unattributable output simply leaves the preview empty.
func ClaudePreview(profile, workdir, session string) func(string) func(context.Context, func(string)) {
	name := filepath.Join("projects", ClaudeProject(workdir), session+".jsonl")
	return func(id string) func(context.Context, func(string)) {
		// Take the cursor before delivering the prompt. The client's next
		// transcript write may include a large diagnostic record after it.
		var initial os.FileInfo
		if dir, err := os.OpenRoot(profile); err == nil {
			initial, _ = dir.Lstat(name)
			dir.Close()
		}
		return func(ctx context.Context, publish func(string)) {
			dir, err := os.OpenRoot(profile)
			if err != nil {
				return
			}
			defer dir.Close()
			turn := claudeTurn{session: session, id: id, lineage: make(map[string]bool), text: make(map[string]string)}
			tail := transcriptTail{dir: dir, name: name, info: initial}
			if initial != nil {
				tail.offset = initial.Size()
			}
			tick := time.NewTicker(150 * time.Millisecond)
			defer tick.Stop()
			previous := ""
			for ctx.Err() == nil {
				tail.poll(turn.accept)
				if next := turn.preview(); next != previous {
					previous = next
					publish(next)
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}
	}
}

type transcriptTail struct {
	dir      *os.Root
	name     string
	info     os.FileInfo
	offset   int64
	partial  []byte
	skipping bool
}

func (t *transcriptTail) poll(accept func([]byte)) {
	info, err := t.dir.Lstat(t.name)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	file, err := t.dir.OpenFile(t.name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return
	}
	stat, ok := opened.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || int(stat.Uid) != os.Geteuid() {
		return
	}
	if t.info == nil || !os.SameFile(t.info, opened) || opened.Size() < t.offset {
		t.info = opened
		t.offset = 0
		t.partial = nil
		t.skipping = false
	}
	if available := min(opened.Size()-t.offset, transcriptRead); available > 0 {
		next := make([]byte, available)
		n, err := file.ReadAt(next, t.offset)
		if err != nil && err != io.EOF {
			return
		}
		t.offset += int64(n)
		t.consume(next[:n], accept)
	}
}

func (t *transcriptTail) consume(data []byte, accept func([]byte)) {
	data = append(t.partial, data...)
	for {
		line, rest, ok := bytes.Cut(data, []byte{'\n'})
		if !ok {
			break
		}
		if !t.skipping {
			accept(line)
		}
		t.skipping = false
		data = rest
	}
	if t.skipping || len(data) > transcriptLine {
		t.skipping = true
		t.partial = nil
		return
	}
	t.partial = bytes.Clone(data)
}
