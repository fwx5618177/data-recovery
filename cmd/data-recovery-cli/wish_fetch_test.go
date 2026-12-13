package main

import (
	"errors"
	"flag"
	"slices"
	"strings"
	"testing"
)

func TestFetchCLIRejectsUnreviewedOrAmbiguousParameters(t *testing.T) {
	args := []string{"--receipt", "receipt.json", "--config", "dav.json", "--output", "new-dir"}
	for _, extra := range [][]string{
		{"--approve="}, {"--approve", strings.Repeat("a", 64)}, {"--password-stdin"}, {"--password-stdin=false"},
		{"--number", "0"}, {"--number", "3"}, {"--number", "1", "--number", "1"}, {"--number", "-1", "--number", "2"},
		{"--number", "1", "--number", "4"}, {"--url", "https://other.example/secret"}, {"--password=secret"},
		{"--config", "other.json"}, {"--output", "path"}, {"--receipt", "other.json"}, {"secret"},
	} {
		if v, err := fetchCommand(slices.Concat(args, extra)); err == nil || v != nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "参数无效") {
			t.Error("unsafe arguments accepted or leaked")
		}
	}
	if _, err := fetchCommand([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Error("help unavailable")
	}
}
