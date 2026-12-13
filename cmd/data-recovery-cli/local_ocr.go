package main

import (
	"context"

	"data-recovery/internal/ocr"
)

func localOCRDirectory(ctx context.Context, dir, term string, langs []string) (any, error) {
	hits, err := ocr.SearchDirectoryStrict(ctx, dir, term, langs)
	if err != nil {
		return nil, err
	}
	return hits, nil
}
