package mcp

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

// SayJSON answers with what the daemon said, spelled as today's face spells it:
// compact, its keys in their order, every digit of an integer kept and no
// character escaped that JSON lets stand. No answer at all is null.
func SayJSON(raw json.RawMessage) (Result, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Say("null"), nil
	}
	var b strings.Builder
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := respell(&b, d); err != nil {
		return Result{}, err
	}
	return Say(b.String()), nil
}

func respell(b *strings.Builder, d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch v := t.(type) {
	case json.Delim:
		b.WriteRune(rune(v))
		for i := 0; d.More(); i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			if v == '{' {
				k, err := d.Token()
				if err != nil {
					return err
				}
				quote(b, k.(string))
				b.WriteByte(':')
			}
			if err := respell(b, d); err != nil {
				return err
			}
		}
		end, err := d.Token()
		if err != nil {
			return err
		}
		b.WriteRune(rune(end.(json.Delim)))
	case string:
		quote(b, v)
	case json.Number:
		b.WriteString(number(string(v)))
	case bool:
		b.WriteString(strconv.FormatBool(v))
	default:
		b.WriteString("null")
	}
	return nil
}

// number keeps an integer as it is and writes a fraction the short way.
func number(n string) string {
	if n == "-0" {
		return "0"
	}
	if !strings.ContainsAny(n, ".eE") {
		return n
	}
	f, err := strconv.ParseFloat(n, 64)
	if err != nil {
		return "null"
	}
	short, _ := json.Marshal(f)
	return string(short)
}

func quote(b *strings.Builder, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r >= ' ':
			b.WriteRune(r)
		case strings.ContainsRune("\b\f\n\r\t", r):
			b.WriteByte('\\')
			b.WriteByte("btn_fr"[r-'\b'])
		default:
			b.WriteString(`\u00`)
			b.WriteByte(hex[r>>4])
			b.WriteByte(hex[r&15])
		}
	}
	b.WriteByte('"')
}
