package main

import (
	"strings"
	"testing"
)

func TestShortFlags(t *testing.T) {
	seen := map[string]string{}
	for long, short := range shortFlags {
		if len(short) != 1 {
			t.Errorf("short form of --%s is %q, want one letter", long, short)
		}
		if short == "h" {
			t.Errorf("--%s uses -h, which is help", long)
		}
		if other, dup := seen[short]; dup {
			t.Errorf("-%s is used by both --%s and --%s", short, other, long)
		}
		seen[short] = long
		if !strings.Contains(usage, "-"+short+" --"+long) {
			t.Errorf("-%s --%s is not documented in the help text", short, long)
		}
	}
}
