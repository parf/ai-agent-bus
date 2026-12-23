package main

import (
	"net/http"
	"os"
	"sync"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

type clientKey struct {
	client      *http.Client
	base, token string
}

// protocolChecks keeps one client for each identity this process has had, so
// that each daemon is asked for its protocol once.
var protocolChecks = struct {
	sync.Mutex
	entries map[clientKey]*busclient.Client
}{entries: make(map[clientKey]*busclient.Client)}

// daemon is the client of whoever this process is now. On your own socket
// there is nothing to say: the socket tells who is calling. Everywhere else the
// token does. See docs/02-access.md#what-a-call-carries. A newcomer has no
// credential yet: enrolment is how they get one, so it is the one call made
// without, its protocol check included.
func daemon(enrolling bool) (*busclient.Client, error) {
	token := os.Getenv("AGENT_BUS_TOKEN")
	if token == "" && !enrolling {
		if err := requireLocalAccount(); err != nil {
			return nil, err
		}
	}
	client, base := transport()
	key := clientKey{client, base, token}
	protocolChecks.Lock()
	defer protocolChecks.Unlock()
	c := protocolChecks.entries[key]
	if c == nil {
		var err error
		if c, err = busclient.New(busclient.Options{Token: token, Tokenless: true, HTTP: client, Base: base}); err != nil {
			return nil, err
		}
		protocolChecks.entries[key] = c
	}
	return c, nil
}

func protocolRefusal(data []byte, code int) []byte { return busclient.HideInternal(data, code) }
