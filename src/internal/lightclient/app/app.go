// Package app is the light client's backend put together: the one process that
// serves every Claude session of an account and a release. It only joins the
// parts, and each part of a session gets that same session's bus client, name
// and directory.
package app

import (
	"context"
	"os"

	"github.com/parf/ai-agent-bus/internal/egress"
	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	"github.com/parf/ai-agent-bus/internal/lightclient/delivery"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/lightclient/tools/session"
	"github.com/parf/ai-agent-bus/internal/lightclient/tools/stores"
)

// Run is the backend process of this account, started by a connector in place.
// It returns once no session has been there for a while, or after a planned
// stop. What it logs goes to stderr, which its connector made a private file.
func Run(place link.Place) error {
	place, err := chosen(place)
	if err != nil {
		return err
	}
	return backend.New(backend.Options{Place: place, Open: delivery.Open, Face: face, Log: os.Stderr}).Run(context.Background())
}

// chosen is DefaultPlace when no place is given: a connector of a release up to
// 1.1.31 waits there, says nothing of it, and may start this newer program after
// an update.
func chosen(place link.Place) (link.Place, error) {
	if place.Dir == "" {
		return link.DefaultPlace()
	}
	return place, nil
}

// face joins the parts of one session. Nothing in it is shared with another
// session or kept for the next one.
func face(s *backend.Session) backend.Face {
	a, d := s.Attach(), delivery.New(s)
	route, _ := egress.Parse(a.Route.Reveal()) // it was read before, for the session's bus
	server, err := mcp.New(mcp.Options{
		Name: d.Name(), TabLabel: a.TabLabel, Handed: link.Handed(a.Runtime),
		Tools:     append(session.Tools(s, d), stores.Tools(d.Bus(), d.Name(), a.BigfileDir, s.Leaving())...),
		Resources: stores.NewResources(d.Bus(), route),
		Refuse:    d.Refusal, Log: s.Logf,
	})
	if err != nil {
		panic(err) // a tool list that is wrong is wrong for every session, and no test passes
	}
	return d.Face(server)
}
