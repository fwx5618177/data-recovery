package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestWishCLIRejectsInconsistentFlags(t *testing.T) {
	cases := []string{
		"find --source x --report r",
		"storage --dir a --load --load=false",
		"storage --dir a --text 归档 --days 60",
		"storage --dir a --part a --part b",
		"archive --days 30 --part a --part b --part c --password-stdin --approve junk",
		"verify --part a --part b --part c --password-stdin --password-stdin",
		"restore --part a --part b --part c --output output --password cleartext",
		"recover --source x --report r --review y --approve abc --id file --output z",
	}
	for _, s := range cases {
		if _, err := parseWish(strings.Fields(s)); err == nil {
			t.Error("unexpectedly accepted", s)
		}
	}
}

func TestWishPasswordInput(t *testing.T) {
	o := wishOptions{action: "verify", parts: []string{"a", "b", "c"}}
	for _, input := range []string{"", "短", "abcdefghijkl\nanother\n", strings.Repeat("x", 1025), "abc\x00efghijklmnop"} {
		if _, e := o.run(t.Context(), strings.NewReader(input)); e == nil || !strings.Contains(e.Error(), "密码") {
			t.Error("unexpected input result", e)
		}
	}
}

func TestWishAbortWhileWaitingForPassword(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 1)
	go func() { _, err := readWishPassword(ctx, r); ended <- err }()
	if _, err := w.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-ended:
		if err != context.Canceled {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiting for a password prevented termination")
	}
}
