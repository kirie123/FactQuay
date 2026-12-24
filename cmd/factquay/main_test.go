package main

import (
	"slices"
	"strings"
	"testing"
)

func TestDispatch(t *testing.T) {
	for command, operator := range map[string]bool{"": true, "init t team": true, "rotate": true, "issue": true, "migrate": true, "--help": false, "mcp": false, "records find candidates": false, "admin add": false, "unknown": false} {
		t.Run(command, func(t *testing.T) {
			args := strings.Fields(command)
			calls := 0
			check := func(in []string, privileged bool) {
				calls++
				if !slices.Equal(in, args) || privileged != operator {
					t.Fatal("incorrect command routing")
				}
			}
			code := run(args, func(in []string) { check(in, true) }, func(in []string) int { check(in, false); return 7 })
			if calls != 1 || operator && code != 0 || !operator && code != 7 {
				t.Fatal("dispatch did not preserve exit status")
			}
		})
	}
}
