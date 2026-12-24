package api

import (
	"regexp"
)

type M map[string]any

func (m M) Str(k string) string { v, _ := m[k].(string); return v }

var safeID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

func ValidID(id string) bool { return safeID.MatchString(id) }
