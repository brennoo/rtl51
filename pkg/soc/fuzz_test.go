package soc

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func FuzzParseCPUTag(f *testing.F) {
	eth := make([]byte, 60)
	f.Add(FormatCPUTaggedFrame(eth, 0x0040, 0x8003))
	f.Add(eth)
	f.Add([]byte(nil))

	f.Fuzz(func(t *testing.T, raw []byte) {
		orig := bytes.Clone(raw)
		out, tag, ok := ParseCPUTag(bytes.Clone(raw))
		if !ok {
			if len(raw) >= 22 && binary.BigEndian.Uint16(raw[12:14]) == RTLTagEtherType && raw[14] == RTLTagVersion {
				t.Fatal("ParseCPUTag returned ok=false on valid tag header")
			}
			return
		}
		if len(out) != len(orig)-8 {
			t.Fatalf("len(eth) = %d, want %d", len(out), len(orig)-8)
		}
		portWord := tag.PortMask
		if tag.Allow {
			portWord |= 0x8000
		}
		retagged := FormatCPUTaggedFrame(out, tag.Flags, portWord)
		out2, tag2, ok2 := ParseCPUTag(retagged)
		if !ok2 || tag2 != tag || !bytes.Equal(out2, out) {
			t.Fatalf("round-trip mismatch: ok=%v tag=%+v want=%+v", ok2, tag2, tag)
		}
	})
}

func FuzzComputeChecksums(f *testing.F) {
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	f.Add(makeUDPIPv4Frame(src, dst, 16))
	f.Add([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 2, 0, 0, 0, 0, 1, 0x81, 0x00, 0x00, 0x0A, 0x08, 0x00})
	f.Add([]byte(nil))

	f.Fuzz(func(t *testing.T, frame []byte) {
		if len(frame) > 2048 {
			return
		}
		buf := bytes.Clone(frame)
		ComputeChecksums(buf)
	})
}

func FuzzWriteTXRingDMA(f *testing.F) {
	f.Add(uint16(0), uint16(0), 0, uint16(0), 64)
	f.Add(uint16(510), uint16(510), 510*8, uint16(0xFFFC), 32)
	f.Add(uint16(0), uint16(5), 400*8, uint16(0x100), 128)

	f.Fuzz(func(t *testing.T, txSlot, txHead uint16, ringOff int, addr uint16, count int) {
		var ring [4096]byte
		var xdata [65536]byte
		const slots = uint16(len(ring) / 8)
		txSlot %= slots
		txHead %= slots
		if ringOff < 0 {
			ringOff = -ringOff
		}
		ringOff &= 0x7FFF
		if count < 0 {
			count = 0
		}
		count = min(count, 255*8)

		newHead, _ := WriteTXRingDMA(ring[:], txSlot, txHead, ringOff, xdata[:], addr, count)
		if newHead >= slots {
			t.Fatalf("newHead = %d >= %d", newHead, slots)
		}
	})
}

func FuzzFlashController(f *testing.F) {
	f.Add([]byte{0x18, 0x06, 0x00, 0, 0, 0, 0x09, 0x02, 0x00, 0x10, 0x00, 0x42})
	f.Add([]byte{0x18, 0x99, 0x00, 0, 0, 0, 0x04, 0x00, 0x5A, 0x08, 0, 0})

	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 600 {
			return
		}
		fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x20000)})
		tracker := NewUnsupportedTracker(nil)
		fc.Unsupported = tracker
		cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
		fc.AttachSFRs(cpu)

		for i := 0; i+6 <= len(ops); i += 6 {
			cpu.SetRawSFR(SFR_FLASH_TCONF, ops[i])
			cpu.SetRawSFR(SFR_FLASH_CMD, ops[i+1])
			cpu.SetRawSFR(SFR_FLASH_CMD_R, ops[i+2])
			cpu.SetRawSFR(SFR_FLASH_DUMMYCYCLES, ops[i+3])
			cpu.SetRawSFR(SFR_FLASH_ADDR0, ops[i+4])
			cpu.SetRawSFR(SFR_FLASH_ADDR8, ops[i+5])
			cpu.SetRawSFR(SFR_FLASH_DATA0, ops[i+1]^ops[i+4])
			cpu.WriteDirect(SFR_FLASH_EXEC, 0x04)
			if cpu.ReadDirect(SFR_FLASH_EXEC)&0x05 != 0 {
				t.Fatal("SFR_FLASH_EXEC BUSY or GO remained set")
			}
		}
	})
}
