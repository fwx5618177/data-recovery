package main

import (
	"strings"
	"testing"
)

func TestAllAdvertisedCommandsExplainUsage(t *testing.T) {
	for _, n := range commandNames {
		if s, ok := commandHelp(n, []string{"--help"}); !ok || !strings.Contains(s, n) {
			t.Errorf("no help for %s", n)
		}
	}
	for _, n := range wishNames {
		if s, ok := commandHelp("wish", []string{n, "--help"}); !ok || !strings.Contains(s, "wish "+n+" ") {
			t.Errorf("no help for wish %s", n)
		}
	}
	if _, ok := commandHelp("wish", []string{"nonsense", "-h"}); ok {
		t.Fatal("unknown wish accepted")
	}
}
