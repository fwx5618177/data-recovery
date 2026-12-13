package main

import (
	"errors"
	"flag"
	"slices"
	"testing"
)

func TestContentCommandRequiresReviewedIDs(t *testing.T) {
	base := []string{"--source", "image", "--report", "scan.json", "--review", "review.json", "--approve", "digest", "--term", "年报", "--id", "item"}
	for _, extra := range [][]string{{"--id", "item"}, {"--term", "年报"}, {"--output", "directory"}, {"--source", "other"}, {"positional"}, {"--ocr", "--ocr=false"}, {"--ocr=yes"}, {"--ocr=1"}} {
		if v, err := contentCommand(slices.Concat(base, extra)); err == nil || v != nil {
			t.Fatal(extra, v, err)
		}
	}
	for i := 0; i < len(base); i += 2 {
		if _, err := contentCommand(slices.Concat(base[:i], base[i+2:])); err == nil {
			t.Fatal(i)
		}
	}
	if _, err := contentCommand([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
}
