package main

import (
	"errors"
	"flag"
	"slices"
	"strings"
	"testing"
)

func TestPublishCLIRejectsAmbiguousAndSensitiveFlags(t *testing.T) {
	args := []string{"--part", "first", "--part", "second", "--part", "third", "--config", "dest.json", "--password-stdin"}
	for _, extra := range [][]string{
		{"--abort-part", "2"}, {"--state", "x", "--state", "y"}, {"--state", "x", "--abort-part", "0"},
		{"--state", "x", "--abort-part", "1", "--abort-part", "2"}, {"--state", "x", "--abort-part", "03"},
		{"--approve="}, {"--approve", "not-a-digest"}, {"--approve", strings.Repeat("a", 64), "--approve", strings.Repeat("a", 64)},
		{"--password-stdin=false"}, {"--password-stdin"}, {"--config", "other.json"}, {"--part", "fourth"}, {"--password=synthetic-secret"}, {"--token", "synthetic-secret"}, {"synthetic-secret"},
	} {
		if v, err := publishCommand(slices.Concat(args, extra)); err == nil || v != nil || strings.Contains(err.Error(), "synthetic-secret") {
			t.Error("unsafe arguments accepted or leaked")
		}
	}
	if _, err := publishCommand(args[:len(args)-1]); err == nil {
		t.Error("missing password-stdin accepted")
	}
	if _, err := publishCommand([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Error("help unavailable")
	}
}
