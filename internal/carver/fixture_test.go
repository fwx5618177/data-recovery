package carver

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"testing"
)

// Most binary fixture builders are pure functions without a testing.T.
// A malformed fixture should fail at construction, before testing the parser.
func mustWriteFixture(buf *bytes.Buffer, order binary.ByteOrder, value any) {
	if err := binary.Write(buf, order, value); err != nil {
		panic(fmt.Errorf("写入测试数据 %T 失败: %w", value, err))
	}
}

func fillRandomFixture(t testing.TB, buf []byte) {
	t.Helper()
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("生成随机测试数据失败: %v", err)
	}
}
