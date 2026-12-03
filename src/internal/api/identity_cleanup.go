package api

import (
	"net/http"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func (s *Server) removeIdentity(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in removeIdentityRequest
	if s.read(w, r, &in) {
		s.reply(w, nil, s.bus.RemoveOwnerless(caller.String(), in.Name, s.tokens.Forget))
	}
}

// removeIdentityRequest is the body removeIdentity decodes: a named type, so the capability
// list's drift check reads its members (capability_fields_test.go).
type removeIdentityRequest struct{ Name string }
