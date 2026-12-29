package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/asktext"
	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/runtimeserver"
)

// The panel stays with the thread the terminal opened. Unlike an ordinary
// launcher it has no bus identity and never follows a switch of threads.
type panel struct {
	*Runtime
	config launcher.AskConfig
	// Like the active turn, these belong to Runtime.mu.
	pending *prompt
	held    []event
}

type prompt struct {
	client, turn string
	matched      bool
	text         asktext.Answer
	final        string
	finish       func(string, error)
}

type event struct {
	method string
	notification
}

func NewAskRuntime(c launcher.AskConfig) launcher.AskRuntime {
	return &panel{Runtime: NewRuntime(c.Program[0], c.Dir, Args{}, nil, c.Env, c.Warn), config: c}
}

func (p *panel) Open(ctx context.Context, place launcher.Place) error {
	folder, err := os.MkdirTemp("", "ab-codex-")
	if err != nil {
		return err
	}
	p.folder, p.rebind, p.mark = folder, place.Rebind, place.State
	socket := filepath.Join(folder, "s")
	c := p.config
	command := slices.Concat(c.Program, []string{"app-server", "-c", free[0], "-c", free[1]}, c.CodexArgs, []string{"-c", trust(c.Dir), "--listen", "unix://" + socket})
	p.server, err = runtimeserver.Start(ctx, runtimeserver.Options{Name: "Codex App Server", Command: command, Dir: c.Dir, Env: c.ServerEnv, Log: filepath.Join(c.RunDir, "app-server.log"), Socket: socket})
	if err != nil {
		return err
	}
	if p.client, err = dial(ctx, socket, p.toldPanel, true); err != nil {
		return p.server.Failed(err)
	}
	return nil
}

func (p *panel) Command(session launcher.Session, settings []string, first bool) (*exec.Cmd, error) {
	id, _, _ := p.now()
	c := p.config
	args := Terminal(c.Program[0], p.server.URL, c.Dir, id, true, nil)
	cmd := exec.Command(c.Program[0], slices.Concat(c.Program[1:], args[1:])...)
	cmd.Dir, cmd.Env = c.Dir, slices.Concat(c.Env, settings)
	return cmd, nil
}

// The TUI opens a new thread, which has no rollout to resume yet.
func (p *panel) Ready(ctx context.Context) (string, error) {
	for {
		loaded, err := get[struct{ Data []string }](ctx, p.client, askWait, "thread/loaded/list", struct{}{})
		if err != nil {
			return "", err
		}
		for _, id := range loaded.Data {
			got, err := get[struct{ Thread thread }](ctx, p.client, askWait, "thread/read", map[string]string{"threadId": id})
			if err != nil {
				return "", err
			}
			if !p.takes(got.Thread) {
				continue
			}
			if err := p.rebind(id); err != nil {
				return "", err
			}
			p.keep(id)
			return id, nil
		}
		select {
		case <-ctx.Done():
			return "", errors.New("Ask AI found no Codex session within 20 seconds.")
		case <-time.After(lookEvery):
		}
	}
}

func (p *panel) Ask(ctx context.Context, m launcher.Message, finish func(string, error)) error {
	p.mu.Lock()
	id, active, watch := p.id, p.turn, p.watched
	job := &prompt{client: "agent-bus:" + m.ID, turn: active, finish: finish}
	p.pending = job
	p.mu.Unlock()

	method, params := turnRequest(id, active, m)
	// A stop can arrive before the first user item. Record the server's
	// turn ID for it, but only the user item can open the answer boundary.
	reply, err := get[struct {
		Turn   turn
		TurnID string
	}](ctx, p.client, askWait, method, params)
	if err == nil {
		p.mu.Lock()
		if p.pending == job && job.turn == "" {
			job.turn = cmp.Or(reply.Turn.ID, reply.TurnID)
		}
		p.mu.Unlock()
	}
	if err == nil && !watch {
		err = p.subscribe(ctx, id)
	}
	if err != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.pending != job {
			return nil // already answered by the stream
		}
		p.pending, p.held = nil, nil
		return launcher.ErrUnknown
	}
	return nil
}

type turnPage struct{ Data []snapshot }

type snapshot struct {
	turn
	Items []turnItem
}

// Resume subscribes before we can read the snapshot. Apply events received
// in that interval over it, except for turns that have already ended.
func (p *panel) subscribe(ctx context.Context, id string) error {
	p.mu.Lock()
	p.held = []event{}
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		err := p.client.ask(ctx, openWait, "thread/resume", map[string]any{"threadId": id, "excludeTurns": true}, nil)
		if err == nil {
			var page turnPage
			page, err = get[turnPage](ctx, p.client, openWait, "thread/turns/list", map[string]any{"threadId": id, "limit": 5, "sortDirection": "desc", "itemsView": "full"})
			if err == nil {
				p.catchUp(page.Data)
				return nil
			}
		}
		var no *Refused
		if !errors.As(err, &no) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (p *panel) catchUp(turns []snapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watched = true
	ended := map[string]bool{}
	for _, t := range slices.Backward(turns) {
		if t.Status == "inProgress" {
			p.turn = t.ID
		} else {
			ended[t.ID] = true
		}
		if j := p.pending; j == nil || j.turn != "" && j.turn != t.ID {
			continue
		}
		for _, item := range t.Items {
			if item.Type == "userMessage" || item.Type == "agentMessage" {
				p.item(t.ID, item, true)
				if item.Type == "agentMessage" {
					p.item(t.ID, item, false)
				}
			}
		}
		if ended[t.ID] {
			p.complete(t.turn)
		}
	}
	for _, e := range p.held {
		if !ended[cmp.Or(e.TurnID, e.Turn.ID)] {
			p.apply(e)
		}
	}
	p.held = nil
}

func (p *panel) toldPanel(method string, params json.RawMessage) {
	e := event{method: method}
	if json.Unmarshal(params, &e.notification) != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if e.ThreadID == "" || e.ThreadID != p.id || method == "thread/started" {
		return
	}
	if p.held != nil {
		p.held = append(p.held, e)
		return
	}
	p.apply(e)
}

func (p *panel) apply(e event) {
	p.observe(e.method, e.notification)
	switch e.method {
	case "item/started", "item/completed":
		p.item(e.TurnID, e.Item, e.method == "item/started")
	case "turn/completed":
		p.complete(e.Turn)
	}
}

func (p *panel) item(id string, item turnItem, start bool) {
	j := p.pending
	if j == nil || id == "" || j.turn != "" && j.turn != id {
		return
	}
	if start && item.Type == "userMessage" {
		if item.ClientID == j.client {
			j.turn, j.matched = id, true
		} else if j.matched {
			p.finish("")
		}
		return
	}
	if !j.matched || item.Type != "agentMessage" || item.ID == "" {
		return
	}
	if start {
		j.text.Update(item.ID, "", false)
	} else if j.text.Has(item.ID) {
		j.text.Update(item.ID, item.Text, true)
		if item.Phase == "final_answer" {
			j.final = asktext.Bound(item.Text)
		}
	}
}

func (p *panel) complete(t turn) {
	j := p.pending
	if j == nil || j.turn != t.ID || t.ID == "" {
		return
	}
	if t.Status == "completed" && j.matched {
		p.finish(cmp.Or(j.final, j.text.Whole()))
	} else {
		p.finish("")
	}
}

func (p *panel) finish(answer string) {
	j := p.pending
	p.pending = nil
	var err error
	if strings.TrimSpace(answer) == "" {
		err = launcher.ErrUnknown
	}
	go j.finish(answer, err)
}

func (p *panel) Compact(ctx context.Context) error {
	id, _, active := p.now()
	if active != "" {
		return errors.New("The Codex session is already active.")
	}
	return p.client.ask(ctx, askWait, "thread/compact/start", map[string]string{"threadId": id}, nil)
}

// An interrupt acknowledgement is not the end of a turn. Wait for its
// completion event or an idle thread. Never interrupt a later TUI turn.
func (p *panel) Stop(ctx context.Context, question string) error {
	p.mu.Lock()
	j, id := p.pending, p.id
	if j == nil || j.client != "agent-bus:"+question {
		p.mu.Unlock()
		return launcher.ErrUnknown
	}
	target := j.turn
	p.mu.Unlock()
	if target == "" {
		return launcher.ErrUnknown
	}
	sent := false
	for {
		state, err := get[struct{ Thread thread }](ctx, p.client, askWait, "thread/read", map[string]string{"threadId": id})
		if err != nil {
			return err
		}
		running, err := p.running(ctx, id)
		if err != nil {
			return err
		}
		p.mu.Lock()
		if p.pending != j {
			p.mu.Unlock()
			return launcher.ErrUnknown
		}
		if status := state.Thread.Status.Type; len(running) == 0 && (status == "idle" || status == "notLoaded") {
			if p.turn == target {
				p.turn = ""
			}
			p.pending = nil
			p.mu.Unlock()
			return nil
		}
		p.mu.Unlock()
		if !sent && slices.Contains(running, target) {
			if err := p.client.ask(ctx, askWait, "turn/interrupt", map[string]string{"threadId": id, "turnId": target}, nil); err != nil {
				return err
			}
			sent = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

var toolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Only the panel answers server requests. Its own non-file bus tools
// were pre-approved. A request for the person cannot wait on the panel.
func panelResponse(id json.RawMessage, method string, params json.RawMessage) map[string]any {
	out := map[string]any{"id": id}
	if method != "mcpServer/elicitation/request" {
		out["error"] = map[string]any{"code": -32601, "message": "agent-bus does not implement " + method}
		return out
	}
	var request struct {
		ServerName string
		Meta       struct {
			Kind string `json:"codex_approval_kind"`
			Tool string `json:"tool_name"`
		} `json:"_meta"`
	}
	valid := json.Unmarshal(params, &request) == nil
	action := "decline"
	tool := request.Meta.Tool
	if valid && request.ServerName == "agent-bus" && request.Meta.Kind == "mcp_tool_call" && toolName.MatchString(tool) && tool != "ab_bigfile_put" && tool != "ab_bigfile_get" {
		action = "accept"
	}
	out["result"] = map[string]any{"action": action, "content": struct{}{}}
	return out
}
