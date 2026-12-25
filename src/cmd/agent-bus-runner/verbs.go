package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/agentmeta"
	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

type runnerVerb struct {
	name      string
	managing  bool // body calls require the runner's Owner or a Maintainer
	wholeBody bool // the trimmed body must equal the verb
	call      func(*runner, protocol.Envelope, string)
	ask       func(*runner, protocol.Envelope) string
}

// runnerVerbs describes calls to the runner itself. A name may have both a
// body handler and an ask handler. It appears only once in the inventory.
var runnerVerbs = []runnerVerb{
	{name: "status", wholeBody: true, call: (*runner).answerRunnerStatus, ask: func(r *runner, _ protocol.Envelope) string { return statusLine(r.status()) }},
	{name: "reload", managing: true, wholeBody: true, call: (*runner).answerReload},
	{name: "start", managing: true, call: (*runner).answerControl},
	{name: "stop", managing: true, call: (*runner).answerControl},
	{name: "restart", managing: true, call: (*runner).answerControl},
	{name: "enable", managing: true, call: (*runner).answerControl},
	{name: "disable", managing: true, call: (*runner).answerControl},
	{name: "logs", managing: true, call: (*runner).answerLogs},
	{name: "read", managing: true, call: (*runner).answerReadFile},
	{name: "write", managing: true, call: (*runner).answerWriteFile},
	{name: "create", managing: true, call: (*runner).answerInstanceChange},
	{name: "delete", managing: true, call: (*runner).answerInstanceChange},
	{name: "install", managing: true, call: (*runner).install},
	{name: "remove", managing: true, call: (*runner).answerRemove},
	{name: "backup", managing: true, call: (*runner).answerBackup},
	// Ask AI has its own authorization and runs outside the control worker.
	{name: askai.Verb, call: func(r *runner, e protocol.Envelope, _ string) { go r.answerAskAI(e) }},
	{name: "help", ask: func(r *runner, e protocol.Envelope) string { return r.help(r.mayManage(e)) }},
	{name: "help-config", ask: func(*runner, protocol.Envelope) string { return "none" }},
	{name: "help-secret", ask: func(*runner, protocol.Envelope) string { return "none" }},
	{name: "image", ask: func(*runner, protocol.Envelope) string { return runnerPicture.Base64() }},
	{name: "mcp", ask: func(*runner, protocol.Envelope) string { return `{"tools":[]}` }},
}

func runnerAsksLine() string {
	var extras []string
	for _, verb := range runnerVerbs {
		if verb.ask != nil && verb.name != protocol.AskHelp {
			extras = append(extras, verb.name)
		}
	}
	return agentmeta.AsksLine(extras)
}

func findRunnerVerb(name string) runnerVerb {
	for _, verb := range runnerVerbs {
		if verb.name == name {
			return verb
		}
	}
	return runnerVerb{}
}

// bodyVerbList names the body calls a caller may make, in table order:
// every verb with a body handler except Ask AI's internal protocol.
func bodyVerbList() string {
	var names []string
	for _, verb := range runnerVerbs {
		if verb.call != nil && verb.name != askai.Verb {
			names = append(names, verb.name)
		}
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// handle answers one call. A receipt or an answer is news, not a call, and is
// not answered.
func (r *runner) handle(e protocol.Envelope) {
	if e.Receipt != "" {
		return
	}
	if e.IsAnswer() {
		fmt.Fprintf(r.say, "%s: %s from %s is an answer; not run\n", r.name, e.ID, e.From)
		return
	}
	if e.Ask != "" {
		verb := findRunnerVerb(e.Ask)
		if verb.ask == nil {
			r.answer(e, "unsupported: "+e.Ask)
			return
		}
		body := verb.ask(r, e)
		if e.Ask == protocol.AskHelp {
			body = runnerAsksLine() + "\n" + body
		}
		r.answer(e, body)
		return
	}
	body := strings.TrimSpace(e.Body)
	verb := findRunnerVerb(verbOf(body))
	if verb.managing && !r.mayManage(e) {
		r.answer(e, fmt.Sprintf("error: %s is for the runner's Owner and Maintainers: it reaches the host's files and their secrets", verb.name))
		return
	}
	if verb.call == nil || (verb.wholeBody && body != verb.name) {
		r.answer(e, fmt.Sprintf("error: %s answers %s, not %q", r.name, bodyVerbList(), body))
		return
	}
	verb.call(r, e, body)
}

func (r *runner) answerRunnerStatus(e protocol.Envelope, _ string) {
	r.answer(e, string(mustJSON(r.status())))
}

func (r *runner) answerReload(e protocol.Envelope, _ string) {
	r.queueCall(e, controlJob{run: func() {
		parent := r.ctx
		if parent == nil {
			parent = context.Background()
		}
		var cancel context.CancelFunc = func() {}
		if !e.Deadline.IsZero() {
			parent, cancel = context.WithDeadline(parent, e.Deadline)
		}
		// The worker moves on once the reload is applied; the wait for
		// replacement readers answers this call on its own.
		applied := make(chan struct{})
		go func() {
			defer cancel()
			r.answer(e, string(mustJSON(r.reloadStatusThen(parent, 15*time.Second, func() { close(applied) }))))
		}()
		<-applied
	}, refuse: func(reason string) { r.answer(e, "error: "+reason) }})
}

func (r *runner) answerRemove(e protocol.Envelope, body string) {
	r.queueCall(e, r.messageJob(e, func() string {
		args := strings.Fields(body)
		if len(args) != 2 {
			return "error: remove takes one package: remove <agent>"
		}
		if err := r.removePackage(args[1]); err != nil {
			return "error: " + err.Error()
		}
		r.supersede(args[1], "remove")
		return string(mustJSON(r.status())) + "\nkept work data, tokens and bus records"
	}))
}

func (r *runner) answerReadFile(e protocol.Envelope, body string) {
	f, err := r.readFile(strings.TrimSpace(strings.TrimPrefix(body, "read")))
	if err != nil {
		r.answer(e, "error: "+err.Error())
		return
	}
	r.answer(e, string(mustJSON(f)))
}

func (r *runner) answerWriteFile(e protocol.Envelope, _ string) {
	r.queueCall(e, r.messageJob(e, func() string {
		// The content is everything after the first line, exactly as sent.
		first, content, _ := strings.Cut(strings.TrimLeft(e.Body, " \t\r\n"), "\n")
		if err := r.writeHostFile(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(first), "write")), content); err != nil {
			return "error: " + err.Error()
		}
		return string(mustJSON(r.status()))
	}))
}

func (r *runner) answerBackup(e protocol.Envelope, body string) {
	r.queueCall(e, r.messageJob(e, func() string {
		if body != "backup" {
			return "error: backup takes nothing"
		}
		ctx := r.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		out, err := r.backup(ctx)
		if err != nil {
			return "error: " + err.Error()
		}
		return out
	}))
}

func (r *runner) answerInstanceChange(e protocol.Envelope, body string) {
	r.queueCall(e, r.messageJob(e, func() string {
		args := strings.Fields(body)
		var err error
		switch {
		case len(args) != 2:
			err = fmt.Errorf("%s takes one instance: %s <agent>/<instance>", args[0], args[0])
		case args[0] == "create":
			err = r.createInstance(args[1])
		default:
			err = r.deleteInstance(args[1])
		}
		if err != nil {
			return "error: " + err.Error()
		}
		return string(mustJSON(r.status()))
	}))
}

func (r *runner) answerControl(e protocol.Envelope, body string) {
	r.queueCall(e, r.messageJob(e, func() string {
		args := strings.Fields(body)
		if len(args) != 2 {
			return fmt.Sprintf("error: %s takes one agent: %s <agent>", args[0], args[0])
		}
		if err := r.control(args[0], args[1]); err != nil {
			return "error: " + err.Error()
		}
		if args[0] == "stop" {
			if key, err := r.keyOf(args[1]); err == nil {
				r.supersede(key, "stop")
			}
		}
		return string(mustJSON(r.status()))
	}))
}
