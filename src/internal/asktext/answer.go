// Package asktext assembles the completed parts of a native Ask AI answer.
package asktext

import (
	"strings"
	"unicode/utf8"
)

const UnknownDelivery = "Delivery could not be confirmed. Check the attached Ask AI session before resending."

// Bound keeps the panel's byte limit without splitting a character.
func Bound(text string) string {
	const limit = 16000
	if len(text) <= limit {
		return text
	}
	end := limit
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

// Answer keeps parts in start order. A repeated start during catch-up
// leaves the completed text alone.
type Answer struct {
	index map[string]int
	parts []string
}

func (a *Answer) Has(id string) bool {
	_, ok := a.index[id]
	return ok
}

func (a *Answer) Update(id, text string, complete bool) {
	i, ok := a.index[id]
	if !ok {
		if len(a.parts) >= 128 {
			return
		}
		if a.index == nil {
			a.index = make(map[string]int)
		}
		i = len(a.parts)
		a.index[id] = i
		a.parts = append(a.parts, "")
	}
	if complete {
		a.parts[i] = Bound(text)
	}
}

func (a *Answer) Whole() string {
	var parts []string
	for _, text := range a.parts {
		if text != "" {
			parts = append(parts, text)
		}
	}
	return Bound(strings.Join(parts, "\n\n"))
}
