package mcs51

import "testing"

func FuzzCPUStep(f *testing.F) {
	f.Add([]byte{0x00, 0x74, 0x55, 0x24, 0x01, 0x80, 0xFE})
	f.Add([]byte{0xD2, 0xAF, 0xD2, 0xA8, 0x75, 0x87, 0x01, 0x00})
	f.Add([]byte{0xE0, 0xF0, 0xE2, 0xF2, 0xA5}) // MOVX + reserved 0xA5 opcode

	f.Fuzz(func(t *testing.T, code []byte) {
		if len(code) > 4096 {
			return
		}
		cpu := NewCPU(func(pc uint16) byte {
			if int(pc) < len(code) {
				return code[pc]
			}
			return 0
		})
		for range 64 {
			prevCycles := cpu.Cycles
			dt := cpu.Step()
			if dt == 0 || cpu.Cycles < prevCycles+uint64(dt) {
				t.Fatalf("non-monotonic step: dt=%d prev=%d cur=%d", dt, prevCycles, cpu.Cycles)
			}
		}
	})
}
