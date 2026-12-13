package ext4

import (
	"encoding/binary"
	"testing"
	"time"

	"data-recovery/internal/testutil"
)

func TestInodeBirthTimeRequiresCreationField(t *testing.T) {
	img := buildMinimalExt4Image(t)
	reader := testutil.NewMemReader(img)
	sb, err := ParseSuperblock(reader, 0)
	if err != nil {
		t.Fatal(err)
	}
	gds, err := ReadGroupDescriptors(reader, sb)
	if err != nil {
		t.Fatal(err)
	}
	start := sb.BlockToByteOffset(gds[0].InodeTable) + 11*int64(sb.InodeSize)
	b := img[start : start+int64(sb.InodeSize)]
	le := binary.LittleEndian
	le.PutUint32(b[0x0c:], 1700000000)
	le.PutUint32(b[0x90:], 1800000000)
	// Unclaimed bytes after a legacy inode must never be interpreted as birth.
	if !inodeBirthTime(b).IsZero() {
		t.Fatal("read beyond i_extra_isize")
	}
	le.PutUint16(b[0x80:], 32)
	le.PutUint32(b[0x94:], 12345<<2)
	in, err := NewInodeReader(testutil.NewMemReader(img), sb, gds).ReadInode(12)
	if err != nil {
		t.Fatal(err)
	}
	if !in.BirthTime.Equal(time.Unix(1800000000, 12345)) || in.BirthTime.Equal(in.ChangeTime) {
		t.Fatal(in)
	}
	le.PutUint32(b[0x94:], 1)
	if !inodeBirthTime(b).Equal(time.Unix(1800000000+1<<32, 0)) {
		t.Fatal("lost high epoch bits")
	}
	le.PutUint32(b[0x94:], 1000000000<<2)
	if !inodeBirthTime(b).IsZero() {
		t.Fatal("invalid nanoseconds")
	}
}
