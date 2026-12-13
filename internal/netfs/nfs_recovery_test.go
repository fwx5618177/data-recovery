package netfs

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

// Only local in-memory pipes. Exercise the actual XDR decoder and RPC
// deadlines, including a server omitting both optional READDIRPLUS fields.
func fakeNFSSession(t *testing.T, reply func(uint32, *xdrWriter)) *NFSSession {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	rpc := &rpcClient{conn: client}
	s := &NFSSession{nfs: &NFSClient{rpc: rpc}, rootFHs: map[string][]byte{"/demo": {1}}}
	go func() {
		defer server.Close()
		for {
			request, err := readFullRecord(server)
			if err != nil || len(request) < 24 {
				return
			}
			var w xdrWriter
			w.writeUint32(binary.BigEndian.Uint32(request))
			w.writeUint32(rpcMsgReply)
			for range 4 {
				w.writeUint32(0)
			}
			reply(binary.BigEndian.Uint32(request[20:]), &w)
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], 0x80000000|uint32(len(w.Bytes())))
			if _, err = server.Write(header[:]); err != nil {
				return
			}
			if _, err = server.Write(w.Bytes()); err != nil {
				return
			}
		}
	}()
	return s
}

func respondNFS(proc uint32, w *xdrWriter) {
	w.writeUint32(0)
	switch proc {
	case nfsProcReaddirplus:
		w.writeUint32(0)
		w.writeUint64(0)
		w.writeUint32(1)
		w.writeUint64(5)
		w.writeString("report.csv")
		w.writeUint64(2)
		w.writeUint32(0) // optional attributes absent
		w.writeUint32(0) // optional handle absent
		w.writeUint32(0)
		w.writeUint32(1)
	case nfsProcLookup:
		w.writeOpaque([]byte{5})
		w.writeUint32(0)
		w.writeUint32(0)
	case nfsProcGetattr:
		w.writeUint32(1)
		for range 4 {
			w.writeUint32(0)
		}
		w.writeUint64(6)
		w.writeUint64(6)
		w.writeUint64(0)
		w.writeUint64(0)
		w.writeUint64(5)
		for range 3 {
			w.writeUint32(12)
			w.writeUint32(0)
		}
	case nfsProcRead:
		w.writeUint32(0)
		w.writeUint32(6)
		w.writeUint32(1)
		w.writeOpaque([]byte("report"))
	}
}

func TestNFSRecoveryAfterIdleAndOmittedDirectoryFields(t *testing.T) {
	s := fakeNFSSession(t, respondNFS)
	ctx, stop := context.WithCancel(t.Context())
	var entries []NFSDirEntryReport
	err := s.WalkExport(ctx, "/demo", NFSScanConfig{}, func(v NFSDirEntryReport) { entries = append(entries, v) })
	stop()
	if err != nil || len(entries) != 1 || entries[0].Size != 6 || len(entries[0].Handle) != 1 || entries[0].Handle[0] != 5 {
		t.Fatalf("unrecoverable entry %+v %v", entries, err)
	}
	// Simulate returning to the completed scan after the old connection
	// deadline elapsed. Each new RPC must have its own deadline.
	if err = s.nfs.rpc.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := s.OpenFileReader(t.Context(), entries[0].Handle, entries[0].Size)
	data := make([]byte, 6)
	if _, err = reader.ReadAt(data, 0); err != nil || string(data) != "report" {
		t.Fatalf("read after idle %q %v", data, err)
	}
}

func TestNFSRefusesIncompleteScan(t *testing.T) {
	for _, fail := range []uint32{nfsProcReaddirplus, nfsProcLookup, nfsProcGetattr} {
		s := fakeNFSSession(t, func(proc uint32, w *xdrWriter) {
			if proc == fail {
				w.writeUint32(NFS3ERR_ACCES)
				w.writeUint32(0)
				return
			}
			respondNFS(proc, w)
		})
		n := 0
		if err := s.WalkExport(t.Context(), "/demo", NFSScanConfig{}, func(NFSDirEntryReport) { n++ }); err == nil || n != 0 {
			t.Fatalf("proc %d published %d incomplete files, err=%v", fail, n, err)
		}
	}
}

func TestNFSCountMismatch(t *testing.T) {
	s := fakeNFSSession(t, func(proc uint32, w *xdrWriter) {
		w.writeUint32(0)
		w.writeUint32(0)
		w.writeUint32(7)
		w.writeUint32(1)
		w.writeOpaque([]byte("report"))
	})
	if _, err := io.ReadAll(io.NewSectionReader(s.OpenFileReader(t.Context(), []byte{1}, 6), 0, 6)); err == nil {
		t.Fatal("mismatched count accepted")
	}
}

func TestNFSCancelWhileWaitingForReply(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	s := &NFSClient{rpc: &rpcClient{conn: client}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.Getattr(ctx, []byte{1})
		done <- err
	}()
	if _, err := readFullRecord(server); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected cancellation result %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not interrupt blocked NAS read")
	}
}
