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

func FuzzTimersAndInterrupts(f *testing.F) {
	// Seed 1: Timer 0 Mode 3 (TMOD=0x23) with Timer 1 running independently without TF1.
	f.Add(byte(0x23), byte(0x50), byte(0x18), byte(0x00), byte(0x82), byte(0x00), byte(0x00), byte(0x00), byte(0x00),
		[]byte{0xFE, 0xFF, 0xFE, 0x00}, []byte{0, 0, 0, 0, 0, 0, 0, 0, 1, 0x02, 0, 0})
	// Seed 2: Timer Mode 2 boundary reloads (TH0=0xFF, TH1=0x00) and Mode 0/1 rollovers.
	f.Add(byte(0x22), byte(0x50), byte(0x38), byte(0x04), byte(0xAA), byte(0x02), byte(0x00), byte(0x00), byte(0x00),
		[]byte{0xFF, 0xFF, 0xFF, 0x00}, []byte{0, 0, 0, 0, 1, 0x00, 0, 0, 1, 0x10, 0, 0})
	// Seed 3: Extended interrupts (EIE/EIP/EXIF), 2-level priority preemption, and PCON.IDL.
	f.Add(byte(0x11), byte(0x55), byte(0x01), byte(0x04), byte(0x8B), byte(0x02), byte(0x0F), byte(0x08), byte(0x01),
		[]byte{0xFC, 0xFF, 0xFD, 0xFF}, []byte{0, 0, 1, 0x90, 0, 0, 2, 0, 0, 0})
	// Seed 4: Hardwired SFR writes + Reset().
	f.Add(byte(0x00), byte(0x00), byte(0x01), byte(0x00), byte(0x00), byte(0xFF), byte(0xFF), byte(0xFF), byte(0x02),
		[]byte{0x00, 0x00, 0x00, 0x00}, []byte{1, 0x02, 1, 0xFF, 1, 0x80, 1, 0x55, 3, 0, 0, 0})

	rom := make([]byte, 256)
	// LJMP 0x0070 at reset vector; RETI at every DW8051 interrupt vector; LJMP 0x0070 loop at 0x00F0.
	rom[0x00] = 0x02
	rom[0x01] = 0x00
	rom[0x02] = 0x70
	for _, vec := range []uint16{0x0003, 0x000B, 0x0013, 0x001B, 0x0023, 0x002B, 0x0033, 0x003B, 0x0043, 0x004B, 0x0053, 0x005B, 0x0063} {
		rom[vec] = 0x32
	}
	rom[0xF0] = 0x02
	rom[0xF1] = 0x00
	rom[0xF2] = 0x70

	watchedSFRs := [...]byte{
		SFR_TMOD, SFR_TCON, SFR_CKCON, SFR_T2CON,
		SFR_IE, SFR_IP, SFR_EIE, SFR_EIP, SFR_EXIF,
		SFR_PCON, SFR_DPS, SFR_SPC_FNC, SFR_SCON, SFR_SCON1, SFR_SBUF1, SFR_EICON,
		SFR_TL0, SFR_TH0, SFR_TL1, SFR_TH1,
	}

	assertHardwired := func(t *testing.T, cpu *CPU) {
		t.Helper()
		if got := cpu.ReadDirect(SFR_PCON); got&0x30 != 0x30 {
			t.Fatalf("PCON bits 5:4 not hardwired 1: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_EXIF); got&0x0F != 0x08 {
			t.Fatalf("EXIF low nibble invariant violated: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_IP); got&0x80 != 0x80 {
			t.Fatalf("IP bit 7 not hardwired 1: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_EIE); got&0xE0 != 0xE0 {
			t.Fatalf("EIE bits 7:5 not hardwired 1: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_EIP); got&0xE0 != 0xE0 {
			t.Fatalf("EIP bits 7:5 not hardwired 1: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_DPS); got&0xFE != 0 {
			t.Fatalf("DPS bits 7:1 not hardwired 0: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_SPC_FNC); got&0xFE != 0 {
			t.Fatalf("SPC_FNC bits 7:1 not hardwired 0: 0x%02X", got)
		}
		if got := cpu.ReadDirect(SFR_EICON); got&0x47 != 0x40 {
			t.Fatalf("EICON hardwired bits violated: 0x%02X", got)
		}
	}

	f.Fuzz(func(t *testing.T, tmod, tcon, ckcon, t2con, ie, ip, eie, eip, pcon byte, regs []byte, ops []byte) {
		if len(regs) > 16 || len(ops) > 256 {
			return
		}
		cpu := newFlatCPU(rom)
		cpu.OnUnsupported = func(key, detail string) {
			if key == "" || detail == "" {
				t.Fatalf("empty OnUnsupported event: key=%q detail=%q", key, detail)
			}
		}

		cpu.WriteDirect(SFR_TMOD, tmod)
		cpu.WriteDirect(SFR_TCON, tcon)
		cpu.WriteDirect(SFR_CKCON, ckcon)
		cpu.WriteDirect(SFR_T2CON, t2con)
		cpu.WriteDirect(SFR_IE, ie)
		cpu.WriteDirect(SFR_IP, ip)
		cpu.WriteDirect(SFR_EIE, eie)
		cpu.WriteDirect(SFR_EIP, eip)
		if len(regs) >= 4 {
			cpu.WriteDirect(SFR_TL0, regs[0])
			cpu.WriteDirect(SFR_TH0, regs[1])
			cpu.WriteDirect(SFR_TL1, regs[2])
			cpu.WriteDirect(SFR_TH1, regs[3])
		}
		if len(regs) >= 8 {
			cpu.WriteDirect(SFR_RCAP2L, regs[4])
			cpu.WriteDirect(SFR_RCAP2H, regs[5])
			cpu.WriteDirect(SFR_TL2, regs[6])
			cpu.WriteDirect(SFR_TH2, regs[7])
		}
		if len(regs) >= 9 {
			cpu.WriteDirect(SFR_EXIF, regs[8])
		}
		cpu.WriteDirect(SFR_PCON, pcon)
		assertHardwired(t, cpu)

		for i := 0; i+1 < len(ops); i += 2 {
			kind := ops[i] & 3
			arg := ops[i+1]
			switch kind {
			case 0:
				t0Mode3NoTF1 := (cpu.RawSFR(SFR_TMOD)&0x03) == 3 &&
					(cpu.RawSFR(SFR_TCON)&0x40) == 0 &&
					(cpu.RawSFR(SFR_TCON)&0x80) == 0
				prevCycles := cpu.Cycles
				dt := cpu.Step()
				if dt == 0 || cpu.Cycles < prevCycles+uint64(dt) {
					t.Fatalf("non-monotonic step: dt=%d prev=%d cur=%d", dt, prevCycles, cpu.Cycles)
				}
				if t0Mode3NoTF1 && (cpu.RawSFR(SFR_TCON)&0x80) != 0 {
					t.Fatalf("Timer 1 set TF1 while Timer 0 was in Mode 3: TMOD=0x%02X TCON=0x%02X",
						cpu.RawSFR(SFR_TMOD), cpu.RawSFR(SFR_TCON))
				}
			case 1:
				addr := watchedSFRs[int(ops[i]>>2)%len(watchedSFRs)]
				cpu.WriteDirect(addr, arg)
			case 2:
				cpu.WriteDirect(SFR_IE, 0)
				cpu.WriteDirect(SFR_EICON, cpu.ReadDirect(SFR_EICON)&^eiconEPFI)
				cpu.WriteDirect(SFR_PCON, 0x01)
				cpu.Step()
				if cpu.ReadDirect(SFR_PCON)&0x01 == 0 {
					t.Fatalf("exited Idle Mode with EA=0: PCON=0x%02X IE=0x%02X EXIF=0x%02X TCON=0x%02X",
						cpu.ReadDirect(SFR_PCON), cpu.ReadDirect(SFR_IE), cpu.ReadDirect(SFR_EXIF), cpu.ReadDirect(SFR_TCON))
				}
			case 3:
				cpu.Reset()
				if cpu.OnUnsupported == nil {
					t.Fatal("Reset cleared OnUnsupported")
				}
			}
			assertHardwired(t, cpu)
		}
	})
}
