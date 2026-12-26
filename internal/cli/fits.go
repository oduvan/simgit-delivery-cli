package cli

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

// fits reads an answer into a shape, and refuses one that has another form. An answer that is only
// an error is one of these, whatever its status says: "it worked" must never be said about it. With
// no shape, which is data that is new to this version of the CLI, nothing else can be checked.
func fits(answer json.RawMessage, into any) error {
	answer = bytes.TrimSpace(answer)
	var said map[string]json.RawMessage
	_ = json.Unmarshal(answer, &said)
	delete(said, "code")
	if _, bad := said["error"]; bad && len(said) == 1 {
		return unknown()
	}
	if into == nil {
		return nil
	}
	if json.Unmarshal(answer, into) != nil || string(answer) == "null" || !whole(answer, reflect.TypeOf(into).Elem()) {
		return unknown()
	}
	return nil
}

func unknown() error {
	return &ended{NoServer, "the server answered something this version of the CLI does not know. A newer one may"}
}

// whole says whether an answer has every field that its shape always has.
func whole(answer json.RawMessage, shape reflect.Type) bool {
	if shape == reflect.TypeFor[json.RawMessage]() {
		return true
	}
	switch shape.Kind() {
	case reflect.Pointer:
		return string(answer) == "null" || whole(answer, shape.Elem())
	case reflect.Slice:
		var all []json.RawMessage
		if json.Unmarshal(answer, &all) != nil {
			return false
		}
		for _, one := range all {
			if !whole(one, shape.Elem()) {
				return false
			}
		}
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if json.Unmarshal(answer, &fields) != nil || fields == nil {
			return false
		}
		for i := range shape.NumField() {
			name, more, _ := strings.Cut(shape.Field(i).Tag.Get("json"), ",")
			value, here := fields[name]
			// A field that may be missing has omitempty, or omitzero where an empty list is written.
			if !here && !strings.HasPrefix(more, "omit") || here && !whole(value, shape.Field(i).Type) {
				return false
			}
		}
	default:
		return string(answer) != "null"
	}
	return true
}

// empty is a new value of the shape the table names, to read an answer into, or nothing.
func empty(answer any) any {
	if answer == nil {
		return nil
	}
	return reflect.New(reflect.TypeOf(answer)).Interface()
}
