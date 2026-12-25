package delivery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A message is a frame, an empty line, then the body. The frame is ours and
// comes first; every body line starts with mark, so a line without it is never
// the sender's (docs/06-launchers.md#message-layout).
const (
	mark  = "> "
	field = " · "
)

// message is an envelope with its time as the bus wrote it: the runtime is
// shown that very text.
type message struct {
	protocol.Envelope
	At string `json:"at"`
}

var (
	plain = regexp.MustCompile(`^[A-Za-z0-9._:@#/+=-]+$`)
	busID = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// escape writes a character as \uXXXX, one for each of its UTF-16 units.
func escape(b *strings.Builder, r rune) {
	if hi, lo := utf16.EncodeRune(r); r > 0xffff {
		fmt.Fprintf(b, `\u%04x\u%04x`, hi, lo)
		return
	}
	fmt.Fprintf(b, `\u%04x`, r)
}

func escaped(s string, which func(rune) bool) string {
	var b strings.Builder
	for _, r := range s {
		if which(r) {
			escape(&b, r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// hidden says whether a body shows this character as an escape: a control, a
// line break other than LF, or a mark that turns text around. LF and tab stay,
// so code still reads.
func hidden(r rune) bool {
	return r < ' ' && r != '\n' && r != '\t' || r >= 0x7f && r <= 0x9f || r == 0x61c || r == 0x200e || r == 0x200f ||
		r >= 0x2028 && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

// ascii is a value as one line of printable ASCII, for a field with bounds of
// its own.
func ascii(s string) string {
	return escaped(s, func(r rune) bool { return r < ' ' || r > '~' || r == '"' || r == '\\' })
}

func quoted(s string) string { return `"` + ascii(s) + `"` }

// Label is a name, role, topic, tag or id as one field of one line: bare when
// it is a plain token, or else in quotes, where only printable ASCII stands for
// itself.
func Label(s string) string {
	if plain.MatchString(s) {
		return s
	}
	return quoted(s)
}

func marked(body string) string {
	body = escaped(strings.ReplaceAll(body, "\r\n", "\n"), hidden)
	return mark + strings.ReplaceAll(body, "\n", "\n"+mark)
}

// labelled is one "word value" field, or nothing when there is no value.
func labelled(word, value string) string {
	if value == "" {
		return ""
	}
	return word + " " + Label(value)
}

func joined(sep string, parts ...string) string {
	some := parts[:0]
	for _, p := range parts {
		if p != "" {
			some = append(some, p)
		}
	}
	return strings.Join(some, sep)
}

// moment is a time to the millisecond, cut and never rounded.
func moment(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// Describe is a message as a tool shows it. How to answer it is not in it: that
// is ab_reply's to know.
func Describe(e protocol.Envelope) string { return describe(e, "") }

func describe(e protocol.Envelope, route string) string {
	roles := make([]string, len(e.Roles))
	for i, r := range e.Roles {
		roles[i] = Label(r)
	}
	held := ""
	if len(roles) > 0 {
		held = "roles " + strings.Join(roles, ", ")
	}
	deadline := ""
	if e.Receipt == "" && e.Deadline.UnixMilli() > 0 { // the bus writes none as year 1
		deadline = "deadline " + moment(e.Deadline)
	}
	first := joined(field, "from "+Label(e.From), held, "id "+Label(e.ID), labelled("topic", e.Topic), labelled("tag", e.Tag))
	return joined("\n", first, route, deadline) + "\n\n" + content(e)
}

var asks = map[string]string{
	protocol.AskHelpJSON:   "asks for the whole agent description as JSON: agent fields, methods, Configuration keys and environment key declarations. Never send secret values.",
	protocol.AskHelpConfig: "asks for Configuration keys, types and descriptions. Answer from your package metadata.",
	protocol.AskHelpSecret: "asks for environment key names, comments and whether required. Never send values.",
	protocol.AskHelp:       "asks what you can do. Answer it with a description for an AI reader: what you are for, what you can do for this sender, and how to ask you.",
	protocol.AskMCP:        `asks for your MCP tools. Answer with a JSON tools/list result, {"tools": [...]}, or {"tools": []} if you have none.`,
}

// content is a body, or a sentence of ours for a message that has none.
func content(e protocol.Envelope) string {
	from := Label(e.From)
	if e.Receipt != "" {
		what := "your message"
		if busID.MatchString(e.Re) {
			what = e.Re
		} else if e.Re != "" {
			what = quoted(e.Re)
		}
		if e.Receipt == protocol.ReceiptDone {
			return fmt.Sprintf("receipt: done — %s finished %s and sent no answer. Nothing further is coming; do not wait for it.", from, what)
		}
		return fmt.Sprintf("receipt: ack — %s received %s. Not an answer; the answer is still to come.", from, what)
	}
	if says := asks[e.Ask]; says != "" {
		return fmt.Sprintf("ask: %s — %s %s", e.Ask, from, says)
	}
	return marked(e.Body)
}

// pushed is a message as the session is given it without asking: with the whole
// route of its answer spelled out, since the session has only this text.
func pushed(e protocol.Envelope) string {
	return "Message from agent-bus peer " + Label(e.From) + ":\n\n" + routed(e)
}

func routed(e protocol.Envelope) string {
	route := ""
	if e.Receipt == "" {
		to := busclient.RouteOf(e)
		route = joined(field, "Reply to "+Label(to.From), labelled("topic", to.Topic), labelled("tag", to.Tag))
	}
	return describe(e, route)
}

// handed is a message for a launcher that hands it to the conversation itself, as
// for Codex and OpenCode: launcher.Message. Its text is today's launchers'
// (sidecarMessage in src/mcp/messages.ts), and each field is one line.
func (m message) handed(again bool) []byte {
	text := routed(m.Envelope)
	if again {
		text = maybeShown + text
	}
	return encode(struct {
		ID   string `json:"message_id"`
		From string `json:"from"`
		Text string `json:"text"`
	}{ascii(m.ID), Label(m.From), text})
}

// notification is what Claude Code takes from a channel. It shows the fields of
// Meta in the order they are written, so their order is part of the text.
type notification struct {
	Method string `json:"method"`
	Params struct {
		Content string `json:"content"`
		Meta    struct {
			ID      string `json:"message_id"`
			From    string `json:"from"`
			Topic   string `json:"topic,omitempty"`
			Tag     string `json:"tag,omitempty"`
			Roles   string `json:"roles,omitempty"`
			Receipt string `json:"receipt,omitempty"`
			Re      string `json:"re,omitempty"`
			Ask     string `json:"ask,omitempty"`
			At      string `json:"at"`
		} `json:"meta"`
	} `json:"params"`
	Version string `json:"jsonrpc"`
}

// maybeShown is the first line of a message that an earlier connector of the session
// had in hand when it ended.
const maybeShown = "This message may have been shown already; ignore it if you've seen it.\n\n"

func (m message) notification(again bool) []byte {
	n := notification{Method: "notifications/claude/channel", Version: "2.0"}
	n.Params.Content = pushed(m.Envelope)
	if again {
		n.Params.Content = maybeShown + n.Params.Content
	}
	meta := &n.Params.Meta
	meta.ID, meta.From, meta.Topic, meta.Tag, meta.Re = m.ID, ascii(m.From), ascii(m.Topic), ascii(m.Tag), ascii(m.Re)
	meta.Roles, meta.Receipt, meta.Ask, meta.At = strings.Join(m.Roles, ","), m.Receipt, m.Ask, m.At
	return encode(n)
}

// encode writes a value that can always be written as one line of JSON, with <,
// > and & as they are.
func encode(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
