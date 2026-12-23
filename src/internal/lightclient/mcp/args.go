package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

// Args are a call's arguments as the model wrote them.
type Args map[string]json.RawMessage

// BadArgs is an argument the tool cannot take. Nothing was asked of the bus.
type BadArgs struct{ Text string }

func (b BadArgs) Error() string { return b.Text }

func (a Args) absent(key string) bool { v, ok := a[key]; return !ok || string(v) == "null" }

func (a Args) text(key string) (string, bool) {
	var v string
	if a.absent(key) || json.Unmarshal(a[key], &v) != nil {
		return "", false
	}
	return v, true
}

// Need is a text that must be there and say something.
func (a Args) Need(key string) (string, error) {
	v, ok := a.text(key)
	if !ok || strings.TrimSpace(v) == "" {
		return "", BadArgs{key + " is required and must be a non-empty string"}
	}
	return v, nil
}

// Needs is Need for several, in order.
func (a Args) Needs(keys ...string) ([]string, error) {
	out := make([]string, len(keys))
	for i, k := range keys {
		v, err := a.Need(k)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// Maybe is a text, or empty when it was not given.
func (a Args) Maybe(key string) (string, error) {
	if a.absent(key) {
		return "", nil
	}
	v, ok := a.text(key)
	if !ok {
		return "", BadArgs{key + " must be a string"}
	}
	return v, nil
}

// NonEmpty is Maybe for a text that says something when it is given.
func (a Args) NonEmpty(key string) (string, error) {
	if a.absent(key) {
		return "", nil
	}
	v, ok := a.text(key)
	if !ok || strings.TrimSpace(v) == "" {
		return "", BadArgs{key + " must be a non-empty string when present"}
	}
	return v, nil
}

// True says whether the argument is true itself, and nothing like it.
func (a Args) True(key string) bool { return string(a[key]) == "true" }

// Raw is an argument as it was written, every digit kept, or nil without one.
func (a Args) Raw(key string) json.RawMessage { return a[key] }

// Result is what a tool answers. Content holds Text, or another block MCP knows.
type Result struct {
	Content    []any `json:"content"`
	Structured any   `json:"structuredContent,omitempty"`
	IsError    bool  `json:"isError,omitempty"`
}

type Text string

func (t Text) MarshalJSON() ([]byte, error) {
	return encode(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"text", string(t)}), nil
}

func Say(text string) Result  { return Result{Content: []any{Text(text)}} }
func Fail(text string) Result { return Result{Content: []any{Text(text)}, IsError: true} }

// ErrorText is an error as the model is told it: a refusal of the bus with its
// status and kind.
func ErrorText(err error) string {
	var bad BadArgs
	var no *busclient.Refusal
	switch {
	case errors.As(err, &bad):
		return bad.Text
	case errors.As(err, &no) && no.Kind != "":
		return fmt.Sprintf("bus said %d (%s): %s", no.Status, no.Kind, no.Text)
	case errors.As(err, &no):
		return fmt.Sprintf("bus said %d: %s", no.Status, no.Text)
	}
	return "Error: " + err.Error()
}
