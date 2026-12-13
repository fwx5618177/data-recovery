package ntfs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"

	"data-recovery/internal/testutil"
)

type stalledJournal struct{ *testutil.MemReader }

func (s stalledJournal) ReadAt([]byte, int64) (int, error) { return 0, nil }

func TestUSNPhysicalRangeAndIO(t *testing.T) {
	boot := &BootSector{BytesPerSector: 512, SectorsPerCluster: 1, MFTCluster: 1, MFTOffset: 1536}
	entry := &MFTEntry{FileName: "$UsnJrnl", ParentEntry: 11, AlternateStreams: []ADSStream{{Name: "$J", Size: 512*100 + 6, DataRuns: []DataRun{{Sparse: true, ClusterCount: 100}, {ClusterOffset: 2, ClusterCount: 1}}}}}
	raw := make([]byte, 3072)
	copy(raw[2048:], "ABCDEF")
	reader := testutil.NewMemReader(raw)
	got, err := ReadUSNJournalStream(reader, boot, entry, 2048)
	if err != nil || !bytes.Equal(got, []byte("ABCDEF")) {
		t.Fatal(got, err)
	}
	got, err = ReadUSNJournalStream(reader, boot, entry, 3)
	if err != nil || string(got) != "ABC" {
		t.Fatal(got, err)
	}
	if _, err := ReadUSNJournalStream(stalledJournal{reader}, boot, entry, 3); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	entry.AlternateStreams[0].DataRuns[1].ClusterOffset = math.MaxInt64
	if _, err := ReadUSNJournalStream(reader, boot, entry, 3); err == nil {
		t.Fatal("invalid cluster not rejected")
	}
}

func TestNonResidentRunOffsetInAttributeHeader(t *testing.T) {
	attr := make([]byte, 96)
	binary.LittleEndian.PutUint16(attr[0x20:], 64)
	copy(attr[64:], []byte{0x11, 2, 3, 0})
	entry := &MFTEntry{}
	NewScanner(nil).handleDataAttr(attr, 0, 1, len(attr), entry)
	if len(entry.DataRuns) != 1 || entry.DataRuns[0].ClusterOffset != 3 || entry.DataRuns[0].ClusterCount != 2 {
		t.Fatalf("runs=%v", entry.DataRuns)
	}
	binary.LittleEndian.PutUint16(attr[0x20:], 97)
	if _, err := attributeRuns(attr, 0, len(attr)); err == nil {
		t.Fatal("accepted runlist outside attribute")
	}
}

func TestMixedUSNLayouts(t *testing.T) {
	u16, u32, u64 := binary.LittleEndian.PutUint16, binary.LittleEndian.PutUint32, binary.LittleEndian.PutUint64
	v3 := make([]byte, 80)
	u32(v3, 80)
	u16(v3[4:], 3)
	v3[23], v3[39] = 0xab, 0xcd
	u64(v3[40:], 123)
	u64(v3[48:], 133485408000000000)
	u32(v3[56:], UsnReasonFileDelete|UsnReasonClose)
	u32(v3[68:], 32)
	u16(v3[72:], 2)
	u16(v3[74:], 76)
	u16(v3[76:], '图')
	other := bytes.Clone(v3)
	other[23] = 1
	v4 := make([]byte, 96)
	u32(v4, 96)
	u16(v4[4:], 4)
	v4[23] = 0xab
	u64(v4[40:], 99)
	u32(v4[48:], UsnReasonDataOverwrite)
	u32(v4[56:], 1)
	u16(v4[60:], 2)
	u16(v4[62:], 16)
	u64(v4[64:], 2048)
	u64(v4[72:], 512)
	u64(v4[80:], 4096)
	u64(v4[88:], 1024)
	v2 := buildUSNRecordV2(3, 11, UsnReasonFileDelete, "a.txt")
	raw := bytes.Join([][]byte{v2, v4, v3, other, v3}, nil)
	records, err := ParseUSNJournal(raw)
	if err != nil || len(records) != 5 {
		t.Fatal(records, err)
	}
	r := records[1]
	if r.MajorVersion != 4 || r.Usn != 99 || r.RemainingExtents != 1 || len(r.Extents) != 2 || r.Extents[1] != (USNExtent{4096, 1024}) || r.FileName != "" || !r.TimeStamp.IsZero() {
		t.Fatalf("invalid V4: %+v", r)
	}
	r = records[2]
	if r.FileName != "图" || r.FileAttributes != 32 || r.Usn != 123 || r.TimeStamp.Year() != 2024 || r.MFTEntryNumber() != -1 || r.FileID128[15] != 0xab || r.ParentID128[15] != 0xcd {
		t.Fatalf("invalid V3: %+v", r)
	}
	events, stats := DeletedEvents(raw)
	if len(events) != 3 || events[1].FileID128 != "000000000000000000000000000000ab" || events[1].ParentID128 != "000000000000000000000000000000cd" || events[1].ParentMFT != -1 || stats.V2 != 1 || stats.V3 != 3 || stats.V4 != 1 || stats.Extents != 2 || stats.Invalid != 0 {
		t.Fatal(events, stats)
	}
}

func TestUSNRejectsUnknownAndBadLayouts(t *testing.T) {
	bad := buildUSNRecordV2(1, 1, UsnReasonFileDelete, "x")
	bad[58] = 4 // pointing into the header
	unknown := bytes.Clone(bad)
	unknown[4] = 9
	shortV3 := bytes.Clone(bad)
	shortV3[4] = 3
	noExtents := bytes.Clone(bad)
	noExtents[4] = 4
	binary.LittleEndian.PutUint16(noExtents[60:], 65535)
	binary.LittleEndian.PutUint16(noExtents[62:], 16)
	valid := buildUSNRecordV2(1, 1, UsnReasonFileDelete, "y")
	got, stats := DeletedEvents(bytes.Join([][]byte{bad, unknown, shortV3, noExtents, valid}, nil))
	if len(got) != 1 || got[0].FileName != "y" || stats.Invalid != 3 || stats.Unsupported[9] != 1 {
		t.Fatal(got, stats)
	}
}
