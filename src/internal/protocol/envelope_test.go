package protocol

import "testing"

func TestIsAnswer(t *testing.T) {
	back := &ReplyTo{Name: "alice@h"}
	for _, tc := range []struct {
		name string
		e    Envelope
		want bool
	}{
		{"a request", Envelope{Body: "x"}, false},
		{"a request with a way back", Envelope{ReplyTo: back}, false},
		{"an answer", Envelope{Re: "m1", Body: "x"}, true},
		{"an empty answer", Envelope{Re: "m1"}, true},
		{"a message about another that wants an answer", Envelope{Re: "m1", ReplyTo: back}, false},
		{"an ack", Envelope{Re: "m1", Receipt: ReceiptAck}, false},
		{"a done", Envelope{Re: "m1", Receipt: ReceiptDone}, false},
	} {
		if got := tc.e.IsAnswer(); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
