package soc

import (
	"bytes"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

type fakeBackend32 struct {
	regs map[uint16]uint32
	sds  map[uint16]uint16
	smi  map[uint32]uint16
}

func (b *fakeBackend32) ReadReg(reg uint16) uint32         { return b.regs[reg] }
func (b *fakeBackend32) WriteReg(reg uint16, val uint32)   { b.regs[reg] = val }
func (b *fakeBackend32) ReadSDS(page, reg byte) uint16     { return b.sds[uint16(page)<<8|uint16(reg)] }
func (b *fakeBackend32) WriteSDS(page, reg byte, v uint16) { b.sds[uint16(page)<<8|uint16(reg)] = v }
func (b *fakeBackend32) ReadSMI(phy, dev uint8, reg uint16) uint16 {
	return b.smi[uint32(phy)<<24|uint32(dev)<<16|uint32(reg)]
}
func (b *fakeBackend32) WriteSMI(phyMask uint16, dev uint8, reg, v uint16) {
	for p := range uint8(16) {
		if phyMask>>p&1 != 0 {
			b.smi[uint32(p)<<24|uint32(dev)<<16|uint32(reg)] = v
		}
	}
}

type fakeBackend16 struct {
	regs map[uint16]uint16
}

func (b *fakeBackend16) ReadReg16(reg uint16) uint16       { return b.regs[reg] }
func (b *fakeBackend16) WriteReg16(reg uint16, val uint16) { b.regs[reg] = val }

func TestAttachRegBus32(t *testing.T) {
	b := &fakeBackend32{
		regs: map[uint16]uint32{0x1234: 0xAABBCCDD},
		sds:  make(map[uint16]uint16),
		smi:  make(map[uint32]uint16),
	}
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachRegBus32(cpu, b)

	// 32-bit ReadReg
	cpu.SetRawSFR(SFR_REG_ADDRH, 0x12)
	cpu.SetRawSFR(SFR_REG_ADDRL, 0x34)
	cpu.WriteDirect(SFR_EXEC_GO, ExecReadReg)
	if cpu.RawSFR(SFR_EXEC_GO) != 0 || cpu.ReadDirect(SFR_EXEC_STATUS) != 0 {
		t.Fatal("EXEC_GO or EXEC_STATUS non-zero after ReadReg")
	}
	got32 := uint32(cpu.RawSFR(SFR_DATA_24))<<24 | uint32(cpu.RawSFR(SFR_DATA_16))<<16 |
		uint32(cpu.RawSFR(SFR_DATA_8))<<8 | uint32(cpu.RawSFR(SFR_DATA_0))
	if got32 != 0xAABBCCDD {
		t.Fatalf("ReadReg(0x1234) = 0x%08X, want 0xAABBCCDD", got32)
	}

	// 32-bit WriteReg
	cpu.SetRawSFR(SFR_REG_ADDRH, 0x56)
	cpu.SetRawSFR(SFR_REG_ADDRL, 0x78)
	cpu.SetRawSFR(SFR_DATA_24, 0x11)
	cpu.SetRawSFR(SFR_DATA_16, 0x22)
	cpu.SetRawSFR(SFR_DATA_8, 0x33)
	cpu.SetRawSFR(SFR_DATA_0, 0x44)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteReg)
	if b.regs[0x5678] != 0x11223344 {
		t.Fatalf("WriteReg(0x5678) = 0x%08X, want 0x11223344", b.regs[0x5678])
	}

	// SDS write/read leaves 0xA4:0xA5 untouched.
	cpu.SetRawSFR(SFR_DATA_24, 0xDE)
	cpu.SetRawSFR(SFR_DATA_16, 0xAD)
	cpu.SetRawSFR(SFR_SDS_PAGE, 0x05)
	cpu.SetRawSFR(SFR_SDS_REG, 0x12)
	cpu.SetRawSFR(SFR_DATA_8, 0xCA)
	cpu.SetRawSFR(SFR_DATA_0, 0xFE)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteSDS)
	cpu.SetRawSFR(SFR_DATA_8, 0x00)
	cpu.SetRawSFR(SFR_DATA_0, 0x00)
	cpu.WriteDirect(SFR_EXEC_GO, ExecReadSDS)
	if got := uint16(cpu.RawSFR(SFR_DATA_8))<<8 | uint16(cpu.RawSFR(SFR_DATA_0)); got != 0xCAFE {
		t.Fatalf("ReadSDS = 0x%04X, want 0xCAFE", got)
	}
	if cpu.RawSFR(SFR_DATA_24) != 0xDE || cpu.RawSFR(SFR_DATA_16) != 0xAD {
		t.Fatal("ReadSDS clobbered 0xA4:0xA5")
	}

	// SMI write with port 8 bit in SFR_SMI_DEV bit 0 and read via DATA_16 & 0x1F.
	cpu.SetRawSFR(SFR_SMI_DEV, 31<<3|1) // MMD 31, port 8 bit set
	cpu.SetRawSFR(SFR_SMI_PHYMASK, 0x00)
	cpu.SetRawSFR(SFR_SMI_REG_H, 0xA6)
	cpu.SetRawSFR(SFR_SMI_REG_L, 0x10)
	cpu.SetRawSFR(SFR_DATA_8, 0x28)
	cpu.SetRawSFR(SFR_DATA_0, 0x58)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteSMI)

	cpu.SetRawSFR(SFR_DATA_24, 0x77)
	cpu.SetRawSFR(SFR_DATA_16, 8) // PHY 8
	cpu.SetRawSFR(SFR_DATA_8, 0)
	cpu.SetRawSFR(SFR_DATA_0, 0)
	cpu.WriteDirect(SFR_EXEC_GO, ExecReadSMI)
	if got := uint16(cpu.RawSFR(SFR_DATA_8))<<8 | uint16(cpu.RawSFR(SFR_DATA_0)); got != 0x2858 {
		t.Fatalf("ReadSMI(phy 8) = 0x%04X, want 0x2858", got)
	}
	if cpu.RawSFR(SFR_DATA_24) != 0x77 || cpu.RawSFR(SFR_DATA_16) != 8 {
		t.Fatal("ReadSMI clobbered 0xA4:0xA5")
	}
}

func TestAttachSplitRegBus16(t *testing.T) {
	b := &fakeBackend16{
		regs: map[uint16]uint16{0x1300: 0x6367},
	}
	var code [32]byte
	// SETB 0xA0 sets SFR_EXEC_GO bit 0 -> ReadDirect(0xA0) | 0x01 writes ExecReadReg (0x01)!
	copy(code[0:], []byte{
		0x75, SFR_REG_ADDRH, 0x13,
		0x75, SFR_REG_ADDRL, 0x00,
		0xD2, 0xA0, // SETB SFR_EXEC_GO.0 -> ExecReadReg
		0x80, 0xFE,
	})
	cpu := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
	AttachSplitRegBus16(cpu, b)

	// Preload write staging (0xA4:0xA5) and verify ExecReadReg preserves it.
	cpu.SetRawSFR(SFR_REG_WR_H, 0xBE)
	cpu.SetRawSFR(SFR_REG_WR_L, 0xEF)
	cpu.Step() // MOV 0xA2, #0x13
	cpu.Step() // MOV 0xA3, #0x00
	cpu.Step() // SETB 0xA0
	if got := uint16(cpu.RawSFR(SFR_REG_RD_H))<<8 | uint16(cpu.RawSFR(SFR_REG_RD_L)); got != 0x6367 {
		t.Fatalf("SETB ReadReg16(0x1300) = 0x%04X, want 0x6367", got)
	}
	if cpu.RawSFR(SFR_REG_WR_H) != 0xBE || cpu.RawSFR(SFR_REG_WR_L) != 0xEF {
		t.Fatal("ExecReadReg modified write staging 0xA4:0xA5")
	}
	if cpu.RawSFR(SFR_EXEC_GO) != 0 || cpu.ReadDirect(SFR_EXEC_STATUS) != 0 {
		t.Fatal("EXEC_GO or EXEC_STATUS non-zero after SETB ReadReg16")
	}

	// ExecWriteReg reads 0xA4:0xA5 and leaves read staging (0xA6:0xA7) untouched.
	cpu.SetRawSFR(SFR_REG_ADDRH, 0x13)
	cpu.SetRawSFR(SFR_REG_ADDRL, 0xC2)
	cpu.SetRawSFR(SFR_REG_WR_H, 0x02)
	cpu.SetRawSFR(SFR_REG_WR_L, 0x49)
	cpu.WriteDirect(SFR_EXEC_GO, ExecWriteReg)
	if b.regs[0x13C2] != 0x0249 {
		t.Fatalf("WriteReg16(0x13C2) = 0x%04X, want 0x0249", b.regs[0x13C2])
	}
	if cpu.RawSFR(SFR_REG_RD_H) != 0x63 || cpu.RawSFR(SFR_REG_RD_L) != 0x67 {
		t.Fatal("ExecWriteReg modified read staging 0xA6:0xA7")
	}
}

func TestRegBusTracing32And16(t *testing.T) {
	t.Run("regbus32", func(t *testing.T) {
		var buf bytes.Buffer
		tr := NewTracer(&buf, TraceReg|TracePHY, TraceText)
		b := &fakeLiveTracerBackend32{
			fakeBackend32: fakeBackend32{
				regs: map[uint16]uint32{0x0024: 0x12345678},
				sds:  make(map[uint16]uint16),
				smi:  make(map[uint32]uint16),
			},
			tracer: tr,
		}
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		AttachRegBus32(cpu, b)

		cpu.SetRawSFR(SFR_REG_ADDRH, 0x00)
		cpu.SetRawSFR(SFR_REG_ADDRL, 0x24)
		cpu.WriteDirect(SFR_EXEC_GO, ExecReadReg)
		cpu.SetRawSFR(SFR_SDS_PAGE, 0x02)
		cpu.SetRawSFR(SFR_SDS_REG, 0x05)
		cpu.SetRawSFR(SFR_DATA_8, 0xAA)
		cpu.SetRawSFR(SFR_DATA_0, 0xBB)
		cpu.WriteDirect(SFR_EXEC_GO, ExecWriteSDS)

		out := buf.String()
		if !strings.Contains(out, "[reg]") || !strings.Contains(out, "read reg32 addr=0x24 val=0x12345678") {
			t.Fatalf("missing TraceReg output: %q", out)
		}
		if !strings.Contains(out, "[phy]") || !strings.Contains(out, "write sds addr=0x205 val=0xAABB") {
			t.Fatalf("missing TracePHY output: %q", out)
		}
	})

	t.Run("split_regbus16", func(t *testing.T) {
		var buf bytes.Buffer
		tr := NewTracer(&buf, TraceReg, TraceText)
		b := &fakeLiveTracerBackend16{
			fakeBackend16: fakeBackend16{
				regs: map[uint16]uint16{0x1300: 0x6367},
			},
			tracer: tr,
		}
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		AttachSplitRegBus16(cpu, b)

		cpu.SetRawSFR(SFR_REG_ADDRH, 0x13)
		cpu.SetRawSFR(SFR_REG_ADDRL, 0x00)
		cpu.WriteDirect(SFR_EXEC_GO, ExecReadReg)
		cpu.SetRawSFR(SFR_REG_WR_H, 0x02)
		cpu.SetRawSFR(SFR_REG_WR_L, 0x49)
		cpu.WriteDirect(SFR_EXEC_GO, ExecWriteReg)

		out := buf.String()
		if !strings.Contains(out, "read reg16 addr=0x1300 val=0x6367") ||
			!strings.Contains(out, "write reg16 addr=0x1300 val=0x249") {
			t.Fatalf("unexpected 16-bit reg trace output: %q", out)
		}
	})
}

type fakeLiveTracerBackend32 struct {
	fakeBackend32
	tracer *Tracer
}

func (b *fakeLiveTracerBackend32) Tracer() *Tracer { return b.tracer }

type fakeLiveTracerBackend16 struct {
	fakeBackend16
	tracer *Tracer
}

func (b *fakeLiveTracerBackend16) Tracer() *Tracer { return b.tracer }

func TestRegBusLiveTracerSource(t *testing.T) {
	b32 := &fakeLiveTracerBackend32{
		fakeBackend32: fakeBackend32{regs: map[uint16]uint32{0x0004: 0x83730000}},
	}
	cpu32 := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachRegBus32(cpu32, b32) // attached before any tracer is set

	var buf32 bytes.Buffer
	tr32 := NewTracer(&buf32, TraceReg, TraceText)
	b32.tracer = tr32
	cpu32.SetRawSFR(SFR_REG_ADDRH, 0x00)
	cpu32.SetRawSFR(SFR_REG_ADDRL, 0x04)
	cpu32.WriteDirect(SFR_EXEC_GO, ExecReadReg)
	if !strings.Contains(buf32.String(), "read reg32 addr=0x4 val=0x83730000") {
		t.Fatalf("live 32-bit tracer missed read: %q", buf32.String())
	}
	b32.tracer = nil
	buf32.Reset()
	cpu32.WriteDirect(SFR_EXEC_GO, ExecReadReg)
	if buf32.Len() != 0 {
		t.Fatalf("live 32-bit tracer still emitted after clear: %q", buf32.String())
	}

	b16 := &fakeLiveTracerBackend16{
		fakeBackend16: fakeBackend16{regs: map[uint16]uint16{0x1300: 0x6367}},
	}
	cpu16 := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachSplitRegBus16(cpu16, b16)

	var buf16 bytes.Buffer
	b16.tracer = NewTracer(&buf16, TraceReg, TraceText)
	cpu16.SetRawSFR(SFR_REG_ADDRH, 0x13)
	cpu16.SetRawSFR(SFR_REG_ADDRL, 0x00)
	cpu16.WriteDirect(SFR_EXEC_GO, ExecReadReg)
	if !strings.Contains(buf16.String(), "read reg16 addr=0x1300 val=0x6367") {
		t.Fatalf("live 16-bit tracer missed read: %q", buf16.String())
	}
}

type fakeUnsupportedBackend32 struct {
	regs map[uint16]uint32
	rep  UnsupportedReporter
}

func (b *fakeUnsupportedBackend32) ReadReg(reg uint16) uint32        { return b.regs[reg] }
func (b *fakeUnsupportedBackend32) WriteReg(reg uint16, val uint32)  { b.regs[reg] = val }
func (b *fakeUnsupportedBackend32) Unsupported() UnsupportedReporter { return b.rep }

type fakeUnsupportedBackend16 struct {
	fakeBackend16
	rep UnsupportedReporter
}

func (b *fakeUnsupportedBackend16) Unsupported() UnsupportedReporter { return b.rep }

func TestRegBusUnknownCommandReporting(t *testing.T) {
	tracker := NewUnsupportedTracker(nil)
	cpu32 := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachRegBus32(cpu32, &fakeUnsupportedBackend32{regs: map[uint16]uint32{}, rep: tracker})

	// Reads of missing SDS/SMI backends must report UnsupportedRead and leave EnablingLen at 0.
	cpu32.WriteDirect(SFR_EXEC_GO, ExecReadSDS)
	cpu32.WriteDirect(SFR_EXEC_GO, ExecReadSMI)
	cpu32.WriteDirect(SFR_EXEC_GO, 0x00)
	if tracker.EnablingLen() != 0 {
		t.Fatalf("reads/cmd=0 tripped EnablingLen: %+v", tracker.Snapshot())
	}
	cpu32.WriteDirect(SFR_EXEC_GO, ExecWriteSDS)
	cpu32.WriteDirect(SFR_EXEC_GO, ExecWriteSMI)
	cpu32.WriteDirect(SFR_EXEC_GO, 0x7F)

	cpu16 := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachSplitRegBus16(cpu16, &fakeUnsupportedBackend16{fakeBackend16: fakeBackend16{regs: map[uint16]uint16{}}, rep: tracker})
	cpu16.WriteDirect(SFR_EXEC_GO, 0x00)
	cpu16.WriteDirect(SFR_EXEC_GO, 0x55)

	got := make(map[string]bool)
	for _, ev := range tracker.Snapshot() {
		got[string(ev.Kind)+":"+ev.Subsystem+":"+ev.Key] = true
	}
	want := []string{
		"read:regbus:unsupported-sds",
		"enabling:regbus:unsupported-sds",
		"read:regbus:unsupported-smi",
		"enabling:regbus:unsupported-smi",
		"benign-write:regbus:exec-cmd-zero",
		"enabling:regbus:unknown-cmd-reg32",
		"enabling:regbus:unknown-cmd-reg16",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, wk := range want {
		if !got[wk] {
			t.Fatalf("missing event %q; snapshot=%+v", wk, tracker.Snapshot())
		}
	}

	// Zero-allocation fast path when backend has no reporter or returns nil.
	cpu32Nil := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachRegBus32(cpu32Nil, &fakeUnsupportedBackend32{regs: map[uint16]uint32{}})
	cpu16Nil := mcs51.NewCPU(func(uint16) byte { return 0 })
	AttachSplitRegBus16(cpu16Nil, &fakeUnsupportedBackend16{fakeBackend16: fakeBackend16{regs: map[uint16]uint16{}}})
	allocs := testing.AllocsPerRun(50, func() {
		cpu32Nil.WriteDirect(SFR_EXEC_GO, ExecReadSDS)
		cpu32Nil.WriteDirect(SFR_EXEC_GO, ExecWriteSDS)
		cpu32Nil.WriteDirect(SFR_EXEC_GO, ExecReadSMI)
		cpu32Nil.WriteDirect(SFR_EXEC_GO, ExecWriteSMI)
		cpu32Nil.WriteDirect(SFR_EXEC_GO, 0x00)
		cpu32Nil.WriteDirect(SFR_EXEC_GO, 0x7F)
		cpu16Nil.WriteDirect(SFR_EXEC_GO, 0x00)
		cpu16Nil.WriteDirect(SFR_EXEC_GO, 0x55)
	})
	if allocs != 0 {
		t.Fatalf("regbus unknown commands with nil reporter allocated %v", allocs)
	}
}
