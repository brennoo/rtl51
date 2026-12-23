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
		out, tag, ok := parseCPUTag(bytes.Clone(raw))
		if !ok {
			if len(raw) >= 22 && binary.BigEndian.Uint16(raw[12:14]) == RTLTagEtherType && raw[14] == RTLTagVersion {
				t.Fatal("parseCPUTag returned ok=false on valid tag header")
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
		out2, tag2, ok2 := parseCPUTag(retagged)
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

		newHead, _ := writeTXRingDMA(ring[:], txSlot, txHead, ringOff, xdata[:], addr, count)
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

func FuzzNICCoreDMARings(f *testing.F) {
	f.Add(false, uint8(68), []byte{
		0, 2, 42, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x02, 0, 0, 0, 0, 1, 0x08, 0x06,
		1, 0, 0, 0, 32,
		2, 0, 0, 0, 0,
		3, 0, 24, 0, 0,
		4, 0, 0, 0, 0,
	})
	f.Add(true, uint8(72), []byte{
		0, 1, 14, 0x01, 0x80, 0xC2, 0, 0, 0, 0x02, 0, 0, 0, 0, 2, 0x00, 0x26,
		3, 0x07, 28, 0, 0x40,
		4, 0, 0, 0, 0,
		5, 0, 0, 0, 0,
	})

	f.Fuzz(func(t *testing.T, be bool, minLen uint8, ops []byte) {
		if len(ops) > 1024 {
			return
		}
		lenOff := 4
		if be {
			lenOff = 6
		}
		n := NewNICCore(NICConfig{
			RXRingBytes:      0x400,
			TXRingBytes:      0x400,
			DescLenOffset:    lenOff,
			DescLenBigEndian: be,
			MinRXTaggedLen:   max(14, int(minLen%128)),
			RXIntBit:         0x80,
		})
		var xdata [65536]byte

		for i := 0; i+5 <= len(ops); {
			op := ops[i] % 6
			switch op {
			case 0: // InjectRXFrameWithReason
				srcPort := ops[i+1] & 0x0F
				flen := int(ops[i+2]) % 160
				if i+3+flen > len(ops) {
					flen = len(ops) - (i + 3)
				}
				n.InjectRXFrameWithReason(ops[i+3:i+3+flen], srcPort, 0)
				i += 3 + flen
			case 1: // ReadRXDMA
				ringOff := int(binary.LittleEndian.Uint16(ops[i+1:i+3])) & 0x0FFF
				addr := binary.LittleEndian.Uint16(ops[i+3 : i+5])
				count := int(ops[i+1]) * 4
				n.ReadRXDMA(ringOff, xdata[:], addr, count)
				i += 5
			case 2: // ConsumeRX
				n.ConsumeRX()
				n.ClearIntStatus(0x80)
				i += 5
			case 3: // WriteTXDMA
				offload := ops[i+1]
				frameLen := max(14, int(ops[i+2])%256)
				addr := binary.LittleEndian.Uint16(ops[i+3 : i+5])
				hdrOff := int(addr)
				if hdrOff+lenOff+2 <= len(xdata) {
					xdata[hdrOff+1] = offload
					if be {
						binary.BigEndian.PutUint16(xdata[hdrOff+lenOff:], uint16(frameLen))
					} else {
						binary.LittleEndian.PutUint16(xdata[hdrOff+lenOff:], uint16(frameLen))
					}
				}
				ringOff := int(n.TXSlot()) * 8
				n.WriteTXDMA(ringOff, xdata[:], addr, 8+frameLen)
				i += 5
			case 4: // DrainTX
				_ = n.DrainTX()
				i += 5
			default: // Reset
				n.Reset()
				i += 5
			}
			if q := n.RXQueueLen(); q > MaxNICRXQueueDepth {
				t.Fatalf("RXQueueLen = %d > %d", q, MaxNICRXQueueDepth)
			}
			if slot := n.TXSlot(); slot >= n.TXSlots() {
				t.Fatalf("TXSlot = %d >= %d", slot, n.TXSlots())
			}
		}
	})
}
