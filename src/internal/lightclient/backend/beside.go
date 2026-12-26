package backend

import (
	"slices"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// Codex starts a connector for each conversation of a session: for a helper too, and
// for the one after /fork. One of them reads the session's inbox, the one in
// b.sessions. The others stand beside it in b.beside, in the order in which they came,
// with every tool and without the inbox. When the one that reads ends, the first
// beside it reads. The session sees no difference: a message goes to its launcher,
// whichever connector took it, and the launcher knows each by its id.

// besideMost ends a list that would grow without an end if a runtime started connector
// after connector; nobody has as many conversations open in one session.
const besideMost = 64

// standsBeside says whether s gets its session's name while reader has it. It is asked
// wherever that matters: any other runtime's second connector is refused or takes the
// name over.
func standsBeside(reader, s link.Attach) bool {
	return s.Runtime == "codex" && sameSession(reader, s)
}

// all are the connectors that have a name, the one that reads its inbox first. The
// caller holds b.mu.
func (b *Backend) all(of identity) (all []*Session) {
	if s := b.sessions[of]; s != nil {
		all = append(all, s)
	}
	return append(all, b.beside[of]...)
}

// join puts s beside the others of its session. The caller holds b.mu.
func (b *Backend) join(s *Session) error {
	switch beside := b.beside[s.id]; {
	case b.all(s.id)[0].parting: // it reads its session's file anew each time it tries
		return refuse(link.CodeInUse, "%s is leaving its name, for another one or for good; attach again", s.id.name)
	case len(beside) >= besideMost:
		return refuse(link.CodeInUse, "%s has %d connectors already", s.id.name, len(beside)+1)
	default:
		b.beside[s.id] = append(beside, s)
		return nil
	}
}

// reads makes s the one that reads its name's inbox, and gives it what an earlier one
// had in hand. The caller holds b.mu.
func (b *Backend) reads(s *Session) {
	b.sessions[s.id] = s
	b.passOn(s)
	close(s.turn) // before a planned stop says enough: s may have a message in hand now
	if b.draining {
		s.enough()
	}
}

// leaves takes s, which has ended, out of its session. If it read the inbox, the first
// one beside it does now, unless all of them are leaving the name. The caller holds b.mu.
func (b *Backend) leaves(s *Session) {
	beside := b.beside[s.id]
	if b.sessions[s.id] != s {
		beside = slices.DeleteFunc(beside, func(o *Session) bool { return o == s })
	} else if delete(b.sessions, s.id); len(beside) > 0 && !s.parting {
		beside[0].client.Follow(s.client)
		b.reads(beside[0])
		beside = beside[1:]
	}
	if b.beside[s.id] = beside; len(beside) == 0 {
		delete(b.beside, s.id)
	}
}

// part returns all connectors of s's session, which are to leave its name together:
// from now on none of them begins to read, and no other one is let in, until the last
// of them has ended. It returns nothing if s has ended.
func (b *Backend) part(s *Session) []*Session {
	b.mu.Lock()
	defer b.mu.Unlock()
	all := b.all(s.id)
	if !slices.Contains(all, s) {
		return nil
	}
	for _, o := range all {
		if !o.parting {
			o.parting = true
			close(o.leaving)
		}
	}
	return all
}

// hadTurn says whether s reads its session's inbox, or did until it ended.
func (s *Session) hadTurn() bool {
	select {
	case <-s.turn:
		return true
	default:
		return false
	}
}

// reader is the connector that reads the inbox of s's session: s, or the one that it
// stands beside.
func (s *Session) reader() (r *Session) {
	s.withReader(func(it *Session) { r = it })
	return r
}

// Reader gives f the client of the connector that reads the session's inbox. Until f
// returns, no other one takes its place.
func (s *Session) Reader(f func(Client)) {
	s.withReader(func(r *Session) { f(r.client) })
}

func (s *Session) withReader(f func(*Session)) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	s = s.latest()
	if r := s.b.sessions[s.id]; r != nil && standsBeside(r.attach, s.attach) {
		f(r)
	} else {
		f(s)
	}
}
