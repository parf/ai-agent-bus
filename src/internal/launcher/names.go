package launcher

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// maxName is the longest name the bus takes.
const maxName = 64

// AutomaticName is the bus name of a session without AGENT_BUS_NAME. It is made
// from where, the session's title or else its folder, and has no realm unless
// realm (AGENT_BUS_REALM) gives one. A session bound under a realm keeps the
// name it was made from while where still leads to it.
func AutomaticName(runtime, where, realm string, bound *Binding) string {
	if realm != "" {
		name, _ := nameIn(runtime, where, slug(realm))
		return name
	}
	if bound != nil {
		if at := strings.LastIndexByte(bound.Base, '@'); at >= 0 {
			// The realm is kept exactly: slug would make another one of "team_".
			if name, fits := nameIn(runtime, where, bound.Base[at+1:]); fits && name == bound.Base {
				return name
			}
		}
	}
	name, _ := nameIn(runtime, where, "")
	return name
}

// nameIn cuts where from the front: the end of a path says which one it is. It
// does not fit when runtime and realm leave no room for any of it.
func nameIn(runtime, where, realm string) (name string, fits bool) {
	if realm != "" {
		realm = "@" + realm
	}
	where = slug(where)
	room := maxName - len("#"+runtime+"/"+realm)
	where = where[min(len(where), max(0, len(where)-room)):]
	return "#" + runtime + "/" + trimEdges(where) + realm, room > 0
}

// NumberedName is base for the first session that wants it, and base with a
// number before the realm for the others.
func NumberedName(base string, number int) string {
	if number == 1 {
		return base
	}
	return beforeRealm(base, "."+strconv.Itoa(number))
}

// ForkName is the name a fork's own is made from: its parent's, marked.
func ForkName(base string) string { return beforeRealm(base, ".job") }

// beforeRealm cuts the name, never the suffix or the realm.
func beforeRealm(base, suffix string) string {
	name, realm := base, ""
	if at := strings.LastIndexByte(base, '@'); at >= 0 {
		name, realm = base[:at], base[at:]
	}
	room := max(0, maxName-len(realm)-len(suffix))
	return name[:min(len(name), room)] + suffix + realm
}

var notInNames = regexp.MustCompile(`[^a-z0-9._-]+`)

// slug is s as part of a name: letters without their accents, other printable
// ASCII as a dash, and nothing of the rest.
func slug(s string) string {
	var ascii strings.Builder
	for _, r := range s {
		if r >= ' ' && r <= '~' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteString(asciiLeft()[r])
		}
	}
	return trimEdges(notInNames.ReplaceAllString(strings.ToLower(ascii.String()), "-"))
}

// trimEdges lets a part of a name begin and end with a letter or a digit.
func trimEdges(s string) string {
	if s = strings.Trim(s, "._-"); s == "" {
		return "x"
	}
	return s
}

//go:embed ascii.txt
var asciiText string

// asciiLeft reads ascii.txt, whose first paragraph says what it is.
var asciiLeft = sync.OnceValue(func() map[rune]string {
	left := map[rune]string{}
	_, rows, _ := strings.Cut(asciiText, "\n\n")
	for row := range strings.Lines(rows) {
		quoted, codes, _ := strings.Cut(strings.TrimSuffix(row, "\n"), "\t")
		ascii, err := strconv.Unquote(quoted)
		if err != nil {
			panic(fmt.Sprintf("ascii.txt: %s: %v", quoted, err))
		}
		for _, code := range strings.Fields(codes) {
			r, err := strconv.ParseInt(code, 16, 32)
			if err != nil {
				panic(fmt.Sprintf("ascii.txt: %v", err))
			}
			left[rune(r)] = ascii
		}
	}
	return left
})
