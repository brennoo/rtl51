package soc

import (
	"bytes"
	"crypto/sha256"
	"slices"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func socDigest(fn func(interface{ Write([]byte) (int, error) })) [32]byte {
	h := sha256.New()
	fn(h)
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func TestCodeBankerSnapshotRestore(t *testing.T) {
	data := bytes.Repeat([]byte{0xAA}, 0x20000)
	fc := NewFlashController(FlashMedia{Data: data})
	b := NewCodeBanker(fc)
	b.CommonCode[10] = 0x12
	snap := b.Snapshot()
	want := socDigest(func(w interface{ Write([]byte) (int, error) }) {
		h := sha256.New()
		b.WriteStateHash(h)
		_, _ = w.Write(h.Sum(nil))
	})

	if err := b.Restore(nil); err == nil {
		t.Fatal("Restore(nil) succeeded, want error")
	}
	other := NewCodeBanker(NewFlashController(FlashMedia{Data: make([]byte, 0x80000)}))
	if err := other.Restore(snap); err == nil {
		t.Fatal("Restore with mismatched flashAddrMask succeeded, want error")
	}

	b.CommonCode[10] = 0x99
	if err := b.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	got := socDigest(func(w interface{ Write([]byte) (int, error) }) {
		h := sha256.New()
		b.WriteStateHash(h)
		_, _ = w.Write(h.Sum(nil))
	})
	if got != want {
		t.Fatalf("CodeBanker digest mismatch: got %x, want %x", got, want)
	}
	if b.CommonCode[10] != 0x12 {
		t.Fatalf("CommonCode[10] = 0x%02X, want 0x12", b.CommonCode[10])
	}
}

func TestFlashSnapshotRestoreDirtyPagesAndCrossSnapshot(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x10000) // 16 pages
	raw[0] = 0x11
	fc := NewFlashController(FlashMedia{Data: raw})
	cpu := mcs51.NewCPU(nil)
	fc.AttachSFRs(cpu)

	// Populate PageErased cache for page 2 (erased) and page 0 (programmed).
	if !fc.PageErased(2) || fc.PageErased(0) {
		t.Fatal("unexpected initial PageErased state")
	}
	// Mark dirty before snapshot via markPagesModified, then ensure Snapshot clears it.
	fc.markPagesModified(0x3000, 4)
	if got := fc.DirtyPages(); !slices.Equal(got, []int{3}) {
		t.Fatalf("DirtyPages before snapshot = %v, want [3]", got)
	}

	snap1 := fc.Snapshot()
	if got := fc.DirtyPages(); got != nil {
		t.Fatalf("DirtyPages after Snapshot = %v, want nil", got)
	}
	dataPtr := &fc.Data[0]

	h1 := sha256.New()
	fc.WriteStateHash(h1)
	want1 := h1.Sum(nil)

	// Program 1 byte on page 2 via controller (invalidates PageErased cache + marks page 2 dirty).
	fc.StatusReg = sr1WEL
	cpu.SetRawSFR(SFR_FLASH_TCONF, 0x09)
	cpu.SetRawSFR(SFR_FLASH_CMD, SPICmdPageProgram)
	cpu.SetRawSFR(SFR_FLASH_ADDR0, 0x00)
	cpu.SetRawSFR(SFR_FLASH_ADDR8, 0x20)
	cpu.SetRawSFR(SFR_FLASH_ADDR16, 0x00)
	cpu.SetRawSFR(SFR_FLASH_DATA0, 0x5A)
	cpu.WriteDirect(SFR_FLASH_EXEC, 0x04)

	if fc.PageErased(2) {
		t.Fatal("expected page 2 to be programmed after PageProgram")
	}
	if got := fc.DirtyPages(); !slices.Equal(got, []int{2}) {
		t.Fatalf("DirtyPages = %v, want [2]", got)
	}

	// Capture second snapshot with page 2 programmed and custom JEDECID/SecReg.
	fc.SecReg[1][7] = 0x42
	fc.JEDECID = new([3]byte{0xEF, 0x40, 0x15})
	snap2 := fc.Snapshot()
	h2 := sha256.New()
	fc.WriteStateHash(h2)
	want2 := h2.Sum(nil)

	// Restore snap1 (different baseSnapID -> full in-place copy).
	if err := fc.Restore(snap1); err != nil {
		t.Fatalf("Restore(snap1): %v", err)
	}
	if &fc.Data[0] != dataPtr {
		t.Fatal("Restore replaced FlashController.Data backing array")
	}
	if fc.DirtyPages() != nil {
		t.Fatalf("DirtyPages after Restore = %v, want nil", fc.DirtyPages())
	}
	if !fc.PageErased(2) {
		t.Fatal("expected page 2 to be erased again after Restore(snap1)")
	}
	got1 := sha256.New()
	fc.WriteStateHash(got1)
	if !bytes.Equal(got1.Sum(nil), want1) {
		t.Fatal("hash mismatch after Restore(snap1)")
	}

	// Restore snap2 (different baseSnapID -> full in-place copy) and verify JEDECID restored.
	if err := fc.Restore(snap2); err != nil {
		t.Fatalf("Restore(snap2): %v", err)
	}
	if &fc.Data[0] != dataPtr {
		t.Fatal("Restore(snap2) replaced FlashController.Data backing array")
	}
	got2 := sha256.New()
	fc.WriteStateHash(got2)
	if !bytes.Equal(got2.Sum(nil), want2) {
		t.Fatal("hash mismatch after Restore(snap2)")
	}

	// Mutate page 5 and verify O(dirty) restore on same baseSnapID.
	fc.Data[0x5010] = 0x00
	fc.markPagesModified(0x5010, 1)
	if got := fc.DirtyPages(); !slices.Equal(got, []int{5}) {
		t.Fatalf("DirtyPages = %v, want [5]", got)
	}
	if err := fc.Restore(snap2); err != nil {
		t.Fatalf("Restore(snap2) dirty: %v", err)
	}
	if fc.Data[0x5010] != 0xFF || fc.DirtyPages() != nil {
		t.Fatalf("O(dirty) restore failed: byte=0x%02X dirty=%v", fc.Data[0x5010], fc.DirtyPages())
	}

	// Error cases leave state untouched.
	if err := fc.Restore(nil); err == nil {
		t.Fatal("Restore(nil) succeeded, want error")
	}
	small := NewFlashController(FlashMedia{Data: make([]byte, 0x1000)})
	if err := small.Restore(snap2); err == nil {
		t.Fatal("Restore with length mismatch succeeded, want error")
	}
}

func TestUARTSnapshotRestore(t *testing.T) {
	// Edge case: rxReadyCycle > 0 with empty rxBuf and rxActive == false.
	u := NewUARTConsole(nil)
	cpu := mcs51.NewCPU(nil)
	u.AttachCPU(cpu)
	cpu.SetRawSFR(mcs51.SFR_SCON, sconRI)
	cpu.WriteDirect(mcs51.SFR_SCON, 0x00) // clears RI, may set rxReadyCycle
	u.rxReadyCycle = 555
	snapIdle := u.Snapshot()
	hIdle := sha256.New()
	u.WriteStateHash(hIdle)
	wantIdle := hIdle.Sum(nil)

	u.Send([]byte("hello"))
	if err := u.Restore(snapIdle); err != nil {
		t.Fatalf("Restore(snapIdle): %v", err)
	}
	gotIdle := sha256.New()
	u.WriteStateHash(gotIdle)
	if !bytes.Equal(gotIdle.Sum(nil), wantIdle) {
		t.Fatal("UART hash mismatch for rxReadyCycle>0 with empty rxBuf")
	}

	u.Send([]byte("abc"))
	snapBuf := u.Snapshot()
	hBuf := sha256.New()
	u.WriteStateHash(hBuf)
	wantBuf := hBuf.Sum(nil)
	u.Reset(cpu)
	if err := u.Restore(snapBuf); err != nil {
		t.Fatalf("Restore(snapBuf): %v", err)
	}
	gotBuf := sha256.New()
	u.WriteStateHash(gotBuf)
	if !bytes.Equal(gotBuf.Sum(nil), wantBuf) {
		t.Fatal("UART hash mismatch for buffered RX")
	}
	if err := u.Restore(nil); err == nil {
		t.Fatal("Restore(nil) succeeded, want error")
	}
}

func TestPortMuxSnapshotRestore(t *testing.T) {
	pm := NewPortMux(4, 3)
	att0 := pm.Attach(0)
	att0.RXDrops.Store(7)
	pm.EnqueueIngress(0, []byte{1, 2, 3, 4})
	pm.ingressDrops[0] = 3
	pm.egressDrops[1] = 5
	pm.cpuMAC.Store(1<<48 | 0x020000000001)
	var sinkCalls int
	pm.SetEgressSink(func(uint8, []byte) { sinkCalls++ })

	snap := pm.Snapshot()
	h1 := sha256.New()
	pm.WriteStateHash(h1)
	want := h1.Sum(nil)

	// Push stale frames into att0.RX and mutate everything.
	att0.RX <- []byte{9, 9}
	att0.RXDrops.Store(99)
	pm.Detach(0)
	pm.Attach(1)
	pm.ingress = nil
	pm.ingressCounts[0] = 0
	pm.ingressDrops[0] = 0
	pm.egressDrops[1] = 0
	pm.cpuMAC.Store(0)

	// Re-attach port 0 with stale frame to test drain loop on existing attachment.
	att0b := pm.Attach(0)
	att0b.RX <- []byte{8, 8}

	if err := pm.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if len(att0b.RX) != 0 {
		t.Fatalf("att0b.RX len = %d after Restore, want 0 (drained)", len(att0b.RX))
	}
	if att0b.RXDrops.Load() != 7 {
		t.Fatalf("att0b.RXDrops = %d, want 7", att0b.RXDrops.Load())
	}
	if pm.Attachment(1) != nil {
		t.Fatal("port 1 should be detached after Restore")
	}
	h2 := sha256.New()
	pm.WriteStateHash(h2)
	if !bytes.Equal(h2.Sum(nil), want) {
		t.Fatal("PortMux hash mismatch after Restore")
	}
	// Verify egressSink preserved.
	pm.DeliverPort(0, []byte{0xAA})
	if sinkCalls != 1 {
		t.Fatalf("egressSink calls = %d, want 1", sinkCalls)
	}
	if err := pm.Restore(nil); err == nil {
		t.Fatal("Restore(nil) succeeded, want error")
	}
	other := NewPortMux(6, 5)
	if err := other.Restore(snap); err == nil {
		t.Fatal("Restore with geometry mismatch succeeded, want error")
	}
}

func TestNICSnapshotRestore(t *testing.T) {
	nic := NewNICCore(NICConfig{
		RXRingBytes:    256,
		TXRingBytes:    256,
		TXBaseSlot:     32,
		DescLenOffset:  4,
		MinRXTaggedLen: 68,
		RXIntBit:       0x02,
	})
	nic.InjectRXFrameWithReason(make([]byte, 60), 1, 0)
	nic.SetRingBounds(128, 0, 16) // nil/0-len txRing
	snapNilTX := nic.Snapshot()
	h1 := sha256.New()
	nic.WriteStateHash(h1)
	want1 := h1.Sum(nil)

	nic.Reset()
	nic.InjectRXFrameWithReason(make([]byte, 60), 2, 0)
	nic.txResyncs = 42
	nic.rxSeq = 99
	snapResized := nic.Snapshot()
	h2 := sha256.New()
	nic.WriteStateHash(h2)
	want2 := h2.Sum(nil)

	if err := nic.Restore(snapNilTX); err != nil {
		t.Fatalf("Restore(snapNilTX): %v", err)
	}
	if nic.txRing != nil || nic.TXSlots() != 0 {
		t.Fatalf("expected nil txRing/0 slots, got len=%d slots=%d", len(nic.txRing), nic.TXSlots())
	}
	got1 := sha256.New()
	nic.WriteStateHash(got1)
	if !bytes.Equal(got1.Sum(nil), want1) {
		t.Fatal("NIC hash mismatch after Restore(snapNilTX)")
	}

	if err := nic.Restore(snapResized); err != nil {
		t.Fatalf("Restore(snapResized): %v", err)
	}
	got2 := sha256.New()
	nic.WriteStateHash(got2)
	if !bytes.Equal(got2.Sum(nil), want2) {
		t.Fatal("NIC hash mismatch after Restore(snapResized)")
	}
	if err := nic.Restore(nil); err == nil {
		t.Fatal("Restore(nil) succeeded, want error")
	}
}
