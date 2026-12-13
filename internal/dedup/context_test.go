package dedup

import (
	"context"
	"errors"
	"testing"
)

func TestDedupCancelable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := AverageHashBytes(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := SimilarityGroupContext(ctx, []AverageHash{10, 11}, 5); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
