package api

import (
	"strings"
	"testing"
)

func TestValidID(t *testing.T) {
	for id, ok := range map[string]bool{"": false, ".": false, "x/y": false, "a-b_0": true, "../admin": false, strings.Repeat("x", 128): true, strings.Repeat("x", 129): false, "x\n": false} {
		if ValidID(id) != ok {
			t.Errorf("wrong validity for %q", id)
		}
	}
}

func TestStringField(t *testing.T) {
	m := M{"text": "sample", "nonstring": true}
	if m.Str("text") != "sample" || m.Str("absent") != "" || m.Str("nonstring") != "" {
		t.Fatal("unexpected field conversion")
	}
}
