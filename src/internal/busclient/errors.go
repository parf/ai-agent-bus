package busclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Unreachable is a call that never got an answer from the daemon: nothing
// listening, the connection cut, the body cut short. A refusal is not one.
type Unreachable struct{ Err error }

func (u Unreachable) Error() string { return u.Err.Error() }
func (u Unreachable) Unwrap() error { return u.Err }

// Refusal is the daemon saying no.
type Refusal struct {
	Status int
	Kind   string // the daemon's own word for it, or empty
	Text   string // for a person
	Body   string // the whole answer
}

func (r *Refusal) Error() string { return r.Text }

// SecondReader says that the inbox is already read by somebody else.
func (r *Refusal) SecondReader() bool { return r.Kind == "second-reader" }

// Credential says that the daemon did not take the token.
func (r *Refusal) Credential() bool { return r.Status == http.StatusUnauthorized }

// Away says whether a failure is the daemon being unreachable rather than the
// daemon saying no. A proxy or forward answering for a daemon it cannot reach
// says so with 502, 503 or 504.
func Away(err error) bool {
	var u Unreachable
	var r *Refusal
	return errors.As(err, &u) || errors.As(err, &r) && AwayStatus(r.Status)
}

func AwayStatus(code int) bool {
	return code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout
}

// OutcomeUnknown is a change whose answer was lost: it may have been made. It
// must not be repeated without looking.
type OutcomeUnknown struct{ Err error }

func (o OutcomeUnknown) Error() string {
	return "delivery outcome unknown, do not automatically resend: " + o.Err.Error()
}
func (o OutcomeUnknown) Unwrap() error { return o.Err }

func (c *Client) refusal(data []byte, code int) *Refusal {
	body := c.clean(strings.TrimSpace(string(data)))
	r := &Refusal{Status: code, Text: body, Body: body}
	var said struct{ Error, Kind string }
	if json.Unmarshal([]byte(body), &said) == nil {
		r.Kind = said.Kind
		if said.Error != "" {
			r.Text = said.Error
		}
	}
	if r.Text == "" {
		r.Text = http.StatusText(code)
	}
	return r
}

// hidden is an error whose text held the token. It still answers errors.Is, and
// it does not give out the error it stands for, which has the token in it.
type hidden struct {
	text string
	err  error
}

func (h hidden) Error() string        { return h.text }
func (h hidden) Is(target error) bool { return errors.Is(h.err, target) }

// failed is err without the token, and as before for one without it.
func (c *Client) failed(err error) error {
	if err == nil || c.clean(err.Error()) == err.Error() {
		return err
	}
	var u Unreachable
	safe := hidden{c.clean(err.Error()), err}
	if errors.As(err, &u) {
		return Unreachable{safe}
	}
	return safe
}
