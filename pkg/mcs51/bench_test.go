package mcs51

import "testing"

func hotLoopROM() [0x4000]byte {
	var rom [0x4000]byte
	// 0x0000: LJMP 0x0030
	rom[0x0000], rom[0x0001], rom[0x0002] = 0x02, 0x00, 0x30
	// 0x000B: RETI (Timer 0 ISR)
	rom[0x000B] = 0x32
	// 0x0030: MOV DPTR, #0x0100; MOV R7, #0x40; loop: MOVX A, @DPTR; ADD A, R7; MOVX @DPTR, A; INC DPTR; DJNZ R7, loop; SJMP 0x0030
	prog := []byte{
		0x90, 0x01, 0x00, // MOV DPTR, #0x0100
		0x7F, 0x40, // MOV R7, #0x40
		0xE0,       // MOVX A, @DPTR
		0x2F,       // ADD A, R7
		0xF0,       // MOVX @DPTR, A
		0xA3,       // INC DPTR
		0xDF, 0xFA, // DJNZ R7, -6
		0x80, 0xF3, // SJMP 0x0030
	}
	copy(rom[0x0030:], prog)
	return rom
}

func BenchmarkCPUStepHotLoop(b *testing.B) {
	rom := hotLoopROM()
	cpu := NewCPU(func(pc uint16) byte {
		return rom[pc&0x3FFF]
	})
	cpu.SetCodeWindows(&rom, nil)

	// Configure Timer 0 Mode 1 (16-bit, ET0=1, EA=1), Timer 2 baud-rate generator, and SCON.TI=1 (ES0=0).
	cpu.WriteDirect(SFR_TMOD, 0x11)
	cpu.WriteDirect(SFR_TCON, 0x10)
	cpu.WriteDirect(SFR_RCAP2H, 0xFF)
	cpu.WriteDirect(SFR_RCAP2L, 0xBD)
	cpu.WriteDirect(SFR_T2CON, 0x34)
	cpu.WriteDirect(SFR_SCON, 0x52) // Mode 1, REN=1, TI=1
	cpu.WriteDirect(SFR_IE, 0x82)   // EA=1, ET0=1, ES0=0

	for b.Loop() {
		cpu.Step()
	}
	b.ReportMetric(float64(cpu.Cycles)/float64(b.N), "cycles/op")
}

func BenchmarkCPUStepHotLoopEdgeMap(b *testing.B) {
	rom := hotLoopROM()
	cpu := NewCPU(func(pc uint16) byte {
		return rom[pc&0x3FFF]
	})
	cpu.SetCodeWindows(&rom, nil)
	edgeMap := make([]byte, 65536)
	if err := cpu.SetEdgeMap(edgeMap); err != nil {
		b.Fatal(err)
	}

	cpu.WriteDirect(SFR_TMOD, 0x11)
	cpu.WriteDirect(SFR_TCON, 0x10)
	cpu.WriteDirect(SFR_RCAP2H, 0xFF)
	cpu.WriteDirect(SFR_RCAP2L, 0xBD)
	cpu.WriteDirect(SFR_T2CON, 0x34)
	cpu.WriteDirect(SFR_SCON, 0x52) // Mode 1, REN=1, TI=1
	cpu.WriteDirect(SFR_IE, 0x82)   // EA=1, ET0=1, ES0=0

	for b.Loop() {
		cpu.Step()
	}
	b.ReportMetric(float64(cpu.Cycles)/float64(b.N), "cycles/op")
}
