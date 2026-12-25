package mcp

import (
	_ "embed"
	"encoding/json"
	"strings"
)

// catalogue.json is a copy of what today's face offers, written by
// src/mcp/light-catalogue.ts and never by hand. src/mcp/face.test.ts fails when
// the two differ.
//
//go:embed catalogue.json
var embedded []byte

type entry struct {
	name string
	raw  json.RawMessage
}

var catalogue = func() (c struct {
	Texts struct{ Instructions, Channel, Tab string }
	tools []entry
}) {
	var file struct {
		Instructions struct{ Instructions, Channel, Tab string } `json:"instructions"`
		Tools        []json.RawMessage                           `json:"tools"`
	}
	if err := json.Unmarshal(embedded, &file); err != nil {
		panic("catalogue.json: " + err.Error())
	}
	c.Texts = file.Instructions
	for _, raw := range file.Tools {
		var t struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &t) != nil || t.Name == "" {
			panic("catalogue.json: a tool without a name")
		}
		c.tools = append(c.tools, entry{t.Name, encode(raw)})
	}
	return c
}()

// Names are the catalogue's tools, in the order they are listed.
func Names() []string {
	names := make([]string, len(catalogue.tools))
	for i, t := range catalogue.tools {
		names[i] = t.name
	}
	return names
}

func instructions(name, label string, channel bool) string {
	t := catalogue.Texts
	text := strings.ReplaceAll(t.Instructions, "{{name}}", name)
	if channel {
		text += " " + t.Channel
	}
	if label != "" {
		text += " " + strings.ReplaceAll(t.Tab, "{{label}}", label)
	}
	return text
}
