package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
)

// A second run finds its inactive sample already made and declared down. A
// down record refuses every edit but its status, so the run must leave it alone.
func TestSamplesRerunLeavesTheDownSampleAlone(t *testing.T) {
	oldUsers, oldGroups, oldRecords, oldSends := sampleUsers, sampleGroups, sampleRecords, sampleSends
	t.Cleanup(func() {
		sampleUsers, sampleGroups, sampleRecords, sampleSends = oldUsers, oldGroups, oldRecords, oldSends
	})
	down := sampleRecord{name: "death-star-ii@endor", kind: "service", owner: "vader@empire", descr: "Not yet operational",
		addr: "death-star-ii.endor:1138", protocol: "superlaser", allow: []string{"@empire"}, inactive: true}
	sampleUsers, sampleGroups, sampleRecords, sampleSends = nil, nil, []sampleRecord{down}, nil

	dir := shortSocketDir(t)
	socket := filepath.Join(dir, "bus.sock")
	listener, err := listenTestUnix(t, socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_BUS_ADDR", socket)
	var mu sync.Mutex
	var writes []string
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["name"] == down.name {
				mu.Lock()
				writes = append(writes, r.URL.Path)
				mu.Unlock()
				// As the daemon answers any edit of a down record but its status.
				http.Error(w, `{"error":"that record is down","kind":"down"}`, http.StatusConflict)
				return
			}
			_, _ = w.Write([]byte(`{}`))
			return
		}
		switch r.URL.Path {
		case "/lookup":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": down.name, "kind": down.kind, "owner": down.owner,
				"descr": down.descr, "status": "down"})
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	if err := addSamples(); err != nil {
		t.Fatalf("a rerun over the down sample failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) > 0 {
		t.Fatalf("a rerun edited the down sample: %v", writes)
	}
}
