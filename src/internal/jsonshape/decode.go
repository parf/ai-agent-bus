// Package jsonshape validates canonical JSON object members before decoding.
package jsonshape

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
)

// Request schemas accept only their exact member names and types, once each.
// Map keys and RawMessage remain opaque caller data.
// Decode accepts exact member spellings once each; map keys and raw JSON stay opaque.
func Decode(r io.Reader, out any) error {
	dec := json.NewDecoder(r)
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("expected one JSON body")
	}
	if err := checkMembers(json.NewDecoder(bytes.NewReader(raw)), reflect.TypeOf(out)); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

var rawJSONType = reflect.TypeOf(json.RawMessage{})

func checkMembers(dec *json.Decoder, t reflect.Type) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if opaque(t) {
		return dec.Decode(new(json.RawMessage))
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return nil
	}
	if t.Kind() == reflect.Map {
		if tok != json.Delim('{') {
			return fmt.Errorf("expected JSON object")
		}
		seen := map[string]bool{}
		for dec.More() {
			token, err := dec.Token()
			if err != nil {
				return err
			}
			key := token.(string)
			if seen[key] {
				return fmt.Errorf("duplicate field %q", key)
			}
			seen[key] = true
			if err := checkMembers(dec, t.Elem()); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	if t.Kind() != reflect.Struct {
		if tok != json.Delim('[') {
			return fmt.Errorf("expected JSON array")
		}
		for dec.More() {
			if err := checkMembers(dec, t.Elem()); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	if tok != json.Delim('{') {
		return fmt.Errorf("expected JSON object")
	}
	fields := reflect.VisibleFields(t)
	seen := map[int]bool{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		if strings.EqualFold(key, "personal") || strings.EqualFold(key, "reading") {
			return fmt.Errorf("unsupported field %q", key)
		}
		match := -1
		// Only the declared spelling is accepted.
		for i, f := range fields {
			if name, ok := memberName(f); ok && key == name {
				match = i
				break
			}
		}
		if match < 0 {
			return fmt.Errorf("unknown field %q", key)
		}
		if seen[match] {
			return fmt.Errorf("duplicate field %q", key)
		}
		seen[match] = true
		if err := checkMembers(dec, fields[match].Type); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

// memberName is the one spelling Decode accepts for a struct field, and
// whether the field is a member at all: unexported fields, untagged embedded
// structs (whose fields are members instead) and "-" are not.
func memberName(f reflect.StructField) (string, bool) {
	name := strings.Split(f.Tag.Get("json"), ",")[0]
	if f.PkgPath != "" || (f.Anonymous && name == "") || name == "-" {
		return "", false
	}
	if name == "" {
		name = strings.ToLower(f.Name)
	}
	return name, true
}

// opaque is a type Decode does not look inside: one that decodes itself,
// bytes, raw JSON, or a scalar. checkMembers stops at the same types.
func opaque(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()) ||
		(t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8) || t == rawJSONType ||
		(t.Kind() != reflect.Struct && t.Kind() != reflect.Slice && t.Kind() != reflect.Array && t.Kind() != reflect.Map)
}

// Members is every member path Decode checks for a request of type t, a
// struct or a pointer to one, in declaration order. A member whose value is
// an object Decode looks inside (a struct, or a list or map of them) is
// followed by its own members as "parent.child"; a map's values add "*" for
// the key, which stays the caller's. An opaque member is a path alone.
func Members(t reflect.Type) []string { return members(t, "") }

func members(t reflect.Type, prefix string) []string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var out []string
	for _, f := range reflect.VisibleFields(t) {
		name, ok := memberName(f)
		if !ok {
			continue
		}
		path := prefix + name
		out = append(out, path)
		out = append(out, inside(f.Type, path)...)
	}
	return out
}

// inside is the member paths within a value of type t at path.
func inside(t reflect.Type, path string) []string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case opaque(t):
		return nil
	case t.Kind() == reflect.Struct:
		return members(t, path+".")
	case t.Kind() == reflect.Map:
		return inside(t.Elem(), path+".*")
	default:
		return inside(t.Elem(), path)
	}
}
