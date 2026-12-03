package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

const heldAckPath = "/fixture/held-ack"

type heldAck struct {
	Ack   protocol.Envelope `json:"ack"`
	Reply protocol.Envelope `json:"reply"`
}

// replyFirst stages two real daemon reads so a single-reader SDK can observe
// the same delivery order as a concurrent reader whose ACK response is delayed.
// The ACK stays here until the test checks it after the call returns.
func replyFirst(daemon http.Handler, topic string) http.Handler {
	var mu sync.Mutex
	var held *heldAck
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case heldAckPath:
			mu.Lock()
			defer mu.Unlock()
			if held == nil {
				http.Error(w, "fixture did not stage an ACK and reply", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(held)
		case "/consume":
			first := httptest.NewRecorder()
			daemon.ServeHTTP(first, r)
			var ack protocol.Envelope
			if first.Code != http.StatusOK || json.Unmarshal(first.Body.Bytes(), &ack) != nil || ack.Receipt != "ack" || ack.Topic != topic {
				writeRecorded(w, first)
				return
			}
			second := httptest.NewRecorder()
			read := r.Clone(r.Context())
			q := read.URL.Query()
			q.Set("inbox", ack.To)
			q.Set("topic", ack.Topic)
			q.Set("tag", ack.Tag)
			q.Set("wait", "2s")
			read.URL.RawQuery = q.Encode()
			daemon.ServeHTTP(second, read)
			var reply protocol.Envelope
			if second.Code != http.StatusOK || json.Unmarshal(second.Body.Bytes(), &reply) != nil ||
				ack.Re == "" || ack.ID == "" || reply.Re != ack.Re || reply.Receipt != "" || reply.ID == "" {
				http.Error(w, fmt.Sprintf("fixture did not take the correlated reply after ACK %s", ack.ID), http.StatusBadGateway)
				return
			}
			mu.Lock()
			held = &heldAck{Ack: ack, Reply: reply}
			mu.Unlock()
			writeRecorded(w, second)
		default:
			daemon.ServeHTTP(w, r)
		}
	})
}

func writeRecorded(w http.ResponseWriter, response *httptest.ResponseRecorder) {
	for key, values := range response.Header() {
		w.Header()[key] = values
	}
	w.WriteHeader(response.Code)
	_, _ = w.Write(response.Body.Bytes())
}
