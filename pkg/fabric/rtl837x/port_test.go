package rtl837x

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

func TestPowerOnLinkState(t *testing.T) {
	for _, chipID := range []uint32{chip8373, chip8372} {
		a := NewASIC(chipID)
		if got := a.Regs[RegLinksSts]; got != 0x02000200 {
			t.Fatalf("chip 0x%08X: RegLinksSts = 0x%08X, want 0x02000200", chipID, got)
		}
		if got := a.Regs[RegLinks]; got != 0 {
			t.Fatalf("chip 0x%08X: RegLinks = 0x%08X, want 0", chipID, got)
		}
		if got := a.Regs[RegLinks89]; got != linkSpeed10G<<4 {
			t.Fatalf("chip 0x%08X: RegLinks89 = 0x%08X, want 0x%08X", chipID, got, linkSpeed10G<<4)
		}
		if got := a.Regs[RegLinksDuplex]; got != 1<<CPUPort {
			t.Fatalf("chip 0x%08X: RegLinksDuplex = 0x%08X, want 0x%08X", chipID, got, uint32(1<<CPUPort))
		}
		if got := a.Regs[RegLinksPause]; got != 1<<CPUPort {
			t.Fatalf("chip 0x%08X: RegLinksPause = 0x%08X, want 0x%08X", chipID, got, uint32(1<<CPUPort))
		}
		if got := a.Regs[RegLinksRXPause]; got != 1<<CPUPort {
			t.Fatalf("chip 0x%08X: RegLinksRXPause = 0x%08X, want 0x%08X", chipID, got, uint32(1<<CPUPort))
		}
	}

	// Absent ports 0..2 on RTL8372 never come up even after Attach + PHY writes.
	a72 := NewASIC(chip8372)
	for _, p := range []uint8{0, 1, 2} {
		a72.SetPortAttached(p, true)
		a72.writePHY(uint32(p), 7, 0x0000, 0x1200)
		a72.writePHY(uint32(p), 7, 0x0010, 0x0DE0)
		if a72.Regs[RegLinksSts]&(1<<p|1<<(16+p)) != 0 {
			t.Fatalf("RTL8372 absent port %d came up: RegLinksSts=0x%08X", p, a72.Regs[RegLinksSts])
		}
		if a72.Regs[RegLinks]&(0xF<<(4*p)) != 0 || a72.Regs[RegLinksDuplex]&(1<<p) != 0 || a72.Regs[RegLinksPause]&(1<<p|1<<(16+p)) != 0 || a72.Regs[RegLinksRXPause]&(1<<p) != 0 {
			t.Fatalf("RTL8372 absent port %d polluted status regs", p)
		}
	}
}

func TestCopperPHYConfigReflection(t *testing.T) {
	a := NewASIC(chip8373)
	a.WriteReg(RegSMIPortMask, 0xFF)
	const p = uint8(1)
	a.SetPortAttached(p, true)

	checkPort := func(wantUp bool, wantSpd uint32, wantFull, wantFlow bool) {
		t.Helper()
		bit := uint32(1) << p
		up := a.Regs[RegLinksSts]&(bit|bit<<16) == (bit | bit<<16)
		if up != wantUp {
			t.Fatalf("link up = %v, want %v (RegLinksSts=0x%08X)", up, wantUp, a.Regs[RegLinksSts])
		}
		if !wantUp {
			if a.Regs[RegLinksSts]&(bit|bit<<16) != 0 || a.Regs[RegLinks]>>(4*p)&0xF != 0 || a.Regs[RegLinksDuplex]&bit != 0 || a.Regs[RegLinksPause]&(bit|bit<<16) != 0 || a.Regs[RegLinksRXPause]&bit != 0 {
				t.Fatalf("link-down port %d left stale bits: Sts=0x%08X Links=0x%08X Duplex=0x%08X TXPause=0x%08X RXPause=0x%08X",
					p, a.Regs[RegLinksSts], a.Regs[RegLinks], a.Regs[RegLinksDuplex], a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
			}
			return
		}
		if got := (a.Regs[RegLinks] >> (4 * p)) & 0xF; got != wantSpd {
			t.Fatalf("speed nibble = 0x%X, want 0x%X", got, wantSpd)
		}
		if got := a.Regs[RegLinksDuplex]&bit != 0; got != wantFull {
			t.Fatalf("fullDuplex = %v, want %v", got, wantFull)
		}
		wantPause := uint32(0)
		if wantFlow {
			wantPause = bit
		}
		if got := a.Regs[RegLinksPause] & (bit | bit<<16); got != wantPause {
			t.Fatalf("TX pause bits = 0x%08X, want 0x%08X", got, wantPause)
		}
		if got := a.Regs[RegLinksRXPause] & bit; got != wantPause {
			t.Fatalf("RX pause bits = 0x%08X, want 0x%08X", got, wantPause)
		}
	}

	// Default attached copper port: 2.5G Full, flow off.
	checkPort(true, linkSpeed2500M, true, false)

	// Admin disable via MMD 31 reg 0xA610 bit 11 drops link and clears AdminEnabledMask.
	a.writePHY(uint32(p), 31, 0xA610, 0x2858)
	if a.AdminEnabledMask()>>p&1 != 0 {
		t.Fatalf("port %d still in AdminEnabledMask after power-down", p)
	}
	checkPort(false, 0, false, false)

	// Admin re-enable restores link.
	a.writePHY(uint32(p), 31, 0xA610, 0x2058)
	if a.AdminEnabledMask()>>p&1 == 0 {
		t.Fatalf("port %d missing from AdminEnabledMask after power-up", p)
	}
	checkPort(true, linkSpeed2500M, true, false)

	// AN with flow control on.
	a.writePHY(uint32(p), 7, 0x0000, 0x1200)
	a.writePHY(uint32(p), 7, 0x0020, 0x0080)
	a.writePHY(uint32(p), 31, 0xA412, 0x0200)
	a.writePHY(uint32(p), 7, 0x0010, 0x0DE0)
	checkPort(true, linkSpeed2500M, true, true)

	// Forced 10M/Half, 10M/Full, 100M/Half, 100M/Full (AN disabled clears pause status even if anAdv retains 0x0C00).
	a.writePHY(uint32(p), 7, 0x0000, 0x0000)
	a.writePHY(uint32(p), 1, 0x0000, 0x0000)
	a.writePHY(uint32(p), 31, 0xA400, 0x0000)
	checkPort(true, linkSpeed10M, false, false)

	a.writePHY(uint32(p), 31, 0xA400, 0x0100)
	checkPort(true, linkSpeed10M, true, false)

	a.writePHY(uint32(p), 1, 0x0000, 0x2000)
	a.writePHY(uint32(p), 31, 0xA400, 0x0000)
	checkPort(true, linkSpeed100M, false, false)

	a.writePHY(uint32(p), 31, 0xA400, 0x0100)
	checkPort(true, linkSpeed100M, true, false)

	// AN restricted to 1000M Full with flow off, then sym/asym/both pause.
	a.writePHY(uint32(p), 7, 0x0020, 0x0000)
	a.writePHY(uint32(p), 31, 0xA412, 0x0200)
	a.writePHY(uint32(p), 7, 0x0010, 0x0000)
	a.writePHY(uint32(p), 7, 0x0000, 0x1200)
	checkPort(true, linkSpeed1000M, true, false)

	a.writePHY(uint32(p), 7, 0x0010, 0x0400)
	checkPort(true, linkSpeed1000M, true, true)

	a.writePHY(uint32(p), 7, 0x0010, 0x0C00)
	checkPort(true, linkSpeed1000M, true, true)

	// Asymmetric pause alone (0x0800) enables TX pause only in 0x63FC while keeping 0x63FC[25:16] and 0x6400 RX pause clear.
	a.writePHY(uint32(p), 7, 0x0010, 0x0800)
	bit := uint32(1) << p
	if got := a.Regs[RegLinksPause] & (bit | bit<<16); got != bit {
		t.Fatalf("asymmetric TX pause bits = 0x%08X, want TX-only 0x%08X", got, bit)
	}
	if got := a.Regs[RegLinksRXPause] & bit; got != 0 {
		t.Fatalf("asymmetric RX pause bits = 0x%08X, want 0", got)
	}

	// RTL8372 port 3 supports 5G/10GBASE-T while ports 4..7 cap at 2.5G even if 0x1180 is broadcast.
	a72 := NewASIC(chip8372)
	a72.WriteReg(RegSMIPortMask, 0xF8)
	a72.WriteReg(RegSDSModeSel, 0x034D) // SDS 0 = USXGMII (0x0D), SDS 1 = 10G (0x1A)
	a72.SetPortAttached(3, true)
	a72.SetPortAttached(4, true)
	a72.writePHY(3, 7, 0x0000, 0x1200)
	a72.writePHY(3, 7, 0x0020, 0x1180)
	a72.writePHY(4, 7, 0x0000, 0x1200)
	a72.writePHY(4, 7, 0x0020, 0x1180)
	if got := (a72.Regs[RegLinks] >> (4 * 3)) & 0xF; got != linkSpeed10G {
		t.Fatalf("RTL8372 port 3 10GBASE-T speed = 0x%X, want 0x%X", got, linkSpeed10G)
	}
	if got := (a72.Regs[RegLinks] >> (4 * 4)) & 0xF; got != linkSpeed2500M {
		t.Fatalf("RTL8372 port 4 2.5G PHY speed = 0x%X, want 0x%X", got, linkSpeed2500M)
	}
	a72.writePHY(3, 7, 0x0020, 0x0100) // 5G only
	if got := (a72.Regs[RegLinks] >> (4 * 3)) & 0xF; got != linkSpeed5G {
		t.Fatalf("RTL8372 port 3 5G speed = 0x%X, want 0x%X", got, linkSpeed5G)
	}
}

func TestSFPSerDesConfigReflection(t *testing.T) {
	// RTL8372 dual-SFP board: port 3 = SDS 0, port 8 = SDS 1, copper PHYs on 4..7 (0xF0).
	a := NewASIC(chip8372)
	a.WriteReg(RegSMIPortMask, 0xF0)
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|sdsMode10GBaseR<<5)
	a.SetPortAttached(3, true)
	a.SetPortAttached(8, true)

	writeSDS := func(sdsID, page, reg uint32, val uint16) {
		a.WriteReg(RegSDSIndacsWD, uint32(val))
		a.WriteReg(RegSDSIndacsCmd, 0xC000|(reg<<7)|(page<<1)|sdsID)
	}

	if got := a.Regs[RegLinks] >> (4 * 3) & 0xF; got != linkSpeed10G {
		t.Fatalf("SDS 0 initial speed = 0x%X, want 10G", got)
	}
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed10G {
		t.Fatalf("SDS 1 initial speed = 0x%X, want 10G", got)
	}

	// Disable SDS 1 (port 8), keep SDS 0 (port 3) at 10G.
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|sdsModeOff<<5)
	if a.AdminEnabledMask()>>8&1 != 0 || a.Regs[RegLinksSts]&(1<<8|1<<24) != 0 {
		t.Fatalf("port 8 not disabled: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}
	if a.AdminEnabledMask()>>3&1 == 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != (1<<3|1<<19) {
		t.Fatalf("port 3 unexpectedly affected: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}

	// Switch SDS 1 through 100M/1000M/2500M/10G and toggle flow control in each mode.
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|sdsMode100BaseFX<<5)
	writeSDS(1, 0x02, 0x04, 0x0C00)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed100M {
		t.Fatalf("SDS 1 100BASE-FX speed = 0x%X, want 0x%X", got, linkSpeed100M)
	}
	if a.Regs[RegLinksPause]&(1<<8|1<<24) != (1<<8) || a.Regs[RegLinksRXPause]&(1<<8) != (1<<8) {
		t.Fatalf("SDS 1 100M flow control not set: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}

	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|sdsMode1000BaseX<<5)
	writeSDS(1, 0x02, 0x04, 0x0180)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed1000M {
		t.Fatalf("SDS 1 1000BASE-X speed = 0x%X, want 0x%X", got, linkSpeed1000M)
	}
	if a.Regs[RegLinksPause]&(1<<8|1<<24) != (1<<8) || a.Regs[RegLinksRXPause]&(1<<8) != (1<<8) {
		t.Fatalf("SDS 1 1000M flow control not set: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}

	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|sdsMode2500BaseX<<5)
	writeSDS(1, 0x02, 0x04, 0x0000)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed2500M {
		t.Fatalf("SDS 1 2500BASE-X speed = 0x%X, want 0x%X", got, linkSpeed2500M)
	}
	if a.Regs[RegLinksPause]&(1<<8|1<<24) != 0 || a.Regs[RegLinksRXPause]&(1<<8) != 0 {
		t.Fatalf("SDS 1 2500M flow control not cleared: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}

	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|sdsMode10GBaseR<<5)
	writeSDS(1, 0x1F, 0x0B, 0x000F)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed10G {
		t.Fatalf("SDS 1 10GBASE-R speed = 0x%X, want 0x%X", got, linkSpeed10G)
	}
	if a.Regs[RegLinksPause]&(1<<8|1<<24) != (1<<8) || a.Regs[RegLinksRXPause]&(1<<8) != (1<<8) {
		t.Fatalf("SDS 1 10G flow control not set: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}

	// Disable SDS 0 (port 3).
	a.WriteReg(RegSDSModeSel, sdsModeOff|sdsMode10GBaseR<<5)
	if a.AdminEnabledMask()>>3&1 != 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != 0 {
		t.Fatalf("port 3 not disabled via SDS 0: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}

	// On a 5GT+1SFP board (SWTG115AS), RegSMIPortMask has bit 3 set and SDS 0 is off (0x1F);
	// port 3 is a copper PHY and must remain admin-enabled.
	a5 := NewASIC(chip8372)
	a5.WriteReg(RegSMIPortMask, 0xF8)
	a5.WriteReg(RegSDSModeSel, 0x0020035F)
	a5.SetPortAttached(3, true)
	if a5.AdminEnabledMask()>>3&1 == 0 || a5.Regs[RegLinksSts]&(1<<3|1<<19) != (1<<3|1<<19) {
		t.Fatalf("RTL8372 copper port 3 disabled by unused SDS 0: mask=0x%03X sts=0x%08X", a5.AdminEnabledMask(), a5.Regs[RegLinksSts])
	}
}

func TestSFRSMIDevDecoding(t *testing.T) {
	a := NewASIC(chip8373)
	code := []byte{0x75, soc.SFR_EXEC_GO, soc.ExecWriteSMI, 0x75, soc.SFR_EXEC_GO, soc.ExecReadSMI} // MOV 0xA0, #cmd
	cpu := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
	a.AttachSFRs(cpu)
	a.SetPortAttached(2, true)

	// Firmware encodes Clause 45 MMD in soc.SFR_SMI_DEV bits 7:3 (e.g. 0xFA -> MMD 31, 0x3A -> MMD 7).
	cpu.SetRawSFR(soc.SFR_SMI_DEV, 0xFA) // MMD 31
	cpu.SetRawSFR(soc.SFR_SMI_REG_H, 0xA6)
	cpu.SetRawSFR(soc.SFR_SMI_REG_L, 0x10)
	cpu.SetRawSFR(soc.SFR_SMI_PHYMASK, 1<<2)
	cpu.SetRawSFR(soc.SFR_DATA_8, 0x28)
	cpu.SetRawSFR(soc.SFR_DATA_0, 0x58)
	cpu.Step()

	if got := a.PHYRegs[(2<<24)|(31<<16)|0xA610]; got != 0x2858 {
		t.Fatalf("MMD 31 reg 0xA610 = 0x%04X, want 0x2858", got)
	}
	if a.AdminEnabledMask()>>2&1 != 0 {
		t.Fatalf("port 2 not disabled after SMI write to MMD 31 0xA610")
	}

	// Reading MMD 7 reg 0x0010 must not collide with MMD 31.
	a.PHYRegs[(2<<24)|(7<<16)|0x0010] = 0x0DE0
	cpu.SetRawSFR(soc.SFR_SMI_DEV, 0x3A) // MMD 7
	cpu.SetRawSFR(soc.SFR_SMI_REG_H, 0x00)
	cpu.SetRawSFR(soc.SFR_SMI_REG_L, 0x10)
	cpu.SetRawSFR(soc.SFR_DATA_16, 2)
	cpu.Step()
	got := uint16(cpu.RawSFR(soc.SFR_DATA_8))<<8 | uint16(cpu.RawSFR(soc.SFR_DATA_0))
	if got != 0x0DE0 {
		t.Fatalf("MMD 7 read = 0x%04X, want 0x0DE0", got)
	}

	// Port 8 is selected via soc.SFR_SMI_DEV bit 0 (not stale soc.SFR_DATA_24 bit 0) [SDK/RP].
	codePort8 := []byte{0x75, soc.SFR_EXEC_GO, soc.ExecWriteSMI, 0x75, soc.SFR_EXEC_GO, soc.ExecWriteSMI}
	cpu8 := mcs51.NewCPU(func(pc uint16) byte { return codePort8[pc] })
	a.AttachSFRs(cpu8)
	cpu8.SetRawSFR(soc.SFR_SMI_REG_H, 0x00)
	cpu8.SetRawSFR(soc.SFR_SMI_REG_L, 0x20)
	// Stale soc.SFR_DATA_24=0x01 with soc.SFR_SMI_DEV bit 0 clear must NOT write to port 8.
	cpu8.SetRawSFR(soc.SFR_DATA_24, 0x01)
	cpu8.SetRawSFR(soc.SFR_SMI_DEV, 0x3A) // MMD 7, port 8 bit clear
	cpu8.SetRawSFR(soc.SFR_SMI_PHYMASK, 1<<3)
	cpu8.SetRawSFR(soc.SFR_DATA_8, 0x12)
	cpu8.SetRawSFR(soc.SFR_DATA_0, 0x34)
	cpu8.Step()
	if got := a.PHYRegs[(3<<24)|(7<<16)|0x0020]; got != 0x1234 {
		t.Fatalf("port 3 MMD 7 reg 0x0020 = 0x%04X, want 0x1234", got)
	}
	if got := a.PHYRegs[(8<<24)|(7<<16)|0x0020]; got != 0 {
		t.Fatalf("stale soc.SFR_DATA_24 leaked into port 8: reg 0x0020 = 0x%04X, want 0", got)
	}
	// Setting soc.SFR_SMI_DEV bit 0 targets port 8.
	cpu8.SetRawSFR(soc.SFR_DATA_24, 0x00)
	cpu8.SetRawSFR(soc.SFR_SMI_DEV, 0x3B) // MMD 7, port 8 bit set
	cpu8.SetRawSFR(soc.SFR_SMI_PHYMASK, 0x00)
	cpu8.SetRawSFR(soc.SFR_DATA_8, 0x56)
	cpu8.SetRawSFR(soc.SFR_DATA_0, 0x78)
	cpu8.Step()
	if got := a.PHYRegs[(8<<24)|(7<<16)|0x0020]; got != 0x5678 {
		t.Fatalf("port 8 MMD 7 reg 0x0020 = 0x%04X, want 0x5678", got)
	}
}

func TestSimulatedPeerSpeed(t *testing.T) {
	a := NewASIC(chip8373)
	a.WriteReg(RegSMIPortMask, 0xFF)
	a.SetPortAttached(1, true)
	a.writePHY(1, 7, 0x0000, 0x1200)
	a.writePHY(1, 7, 0x0020, 0x0080)
	a.writePHY(1, 31, 0xA412, 0x0200)
	a.writePHY(1, 7, 0x0010, 0x01E0)

	// Auto port with 1000M peer negotiates 1000M Full.
	a.SetPortPeerSpeed(1, soc.Speed1000M)
	if got := (a.Regs[RegLinks] >> 4) & 0xF; got != linkSpeed1000M {
		t.Fatalf("Auto + 1G peer speed = 0x%X, want 1000M", got)
	}

	// Restricting advertisement to 2.5G only while peer is 1G drops link (AN mismatch).
	a.writePHY(1, 31, 0xA412, 0x0000)
	a.writePHY(1, 7, 0x0010, 0x0000)
	if a.Regs[RegLinksSts]&(1<<1|1<<17) != 0 {
		t.Fatalf("AN mismatch did not drop link: RegLinksSts=0x%08X", a.Regs[RegLinksSts])
	}

	// Raising peer speed back to auto brings 2.5G link up.
	a.SetPortPeerSpeed(1, soc.SpeedAuto)
	if got := (a.Regs[RegLinks] >> 4) & 0xF; got != linkSpeed2500M {
		t.Fatalf("2.5G + auto peer speed = 0x%X, want 2.5G", got)
	}

	// SFP port in 10G/Auto mode reflects simulated peer speed.
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR<<5)
	a.SetPortAttached(8, true)
	a.SetPortPeerSpeed(8, soc.Speed2500M)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed2500M {
		t.Fatalf("SFP port 8 with 2.5G peer = 0x%X, want 2.5G", got)
	}
}

func TestSwitchAdminDisabledDropsTraffic(t *testing.T) {
	sw, a := newVendorSwitch(t, chip8373)
	sw.MAC = macSw
	for p := range uint8(CPUPort) {
		a.SetPortAttached(p, true)
	}
	a.WriteReg(RegSMIPortMask, 0xFF)
	a.Regs[RegTrkMbrCtrl] = 1<<1 | 1<<2
	a.Regs[RegTrkHashCtrl] = 0x7E
	enableRLDP(a)

	// Admin-disable port 1 via PHY power-down.
	a.writePHY(1, 31, 0xA610, 0x2858)

	// Ingress frames (normal + BPDU) on disabled port 1 are dropped and never learned.
	if out := sw.Ingress(1, eth(bcast, macA, -1, 0x0806)); out != nil {
		t.Fatalf("disabled port 1 forwarded broadcast: %v", out)
	}
	if out := sw.Ingress(1, eth(rma(0x00), macA, -1, 0x0026, 0x42, 0x42, 0x03)); out != nil {
		t.Fatalf("disabled port 1 trapped BPDU: %v", out)
	}
	if i, _ := lookup(a, macA, 1); i >= 0 {
		t.Fatalf("disabled port 1 learned MAC at slot %d", i)
	}

	// Floods from another port exclude disabled port 1.
	if got := egressMask(sw.Ingress(4, eth(bcast, macB, -1, 0x0806))); got&(1<<1) != 0 {
		t.Fatalf("broadcast egressed disabled port 1: 0x%03X", got)
	}

	// Known unicast pointing to disabled port 1 drops (and LAG selects only enabled port 2).
	recC := EncodeL2Unicast(macC, 1, 1, true, 7)
	a.putL2(a.freeL2SlotFor(recC[0], recC[1]), recC)
	if got := egressMask(sw.Ingress(4, eth(macC, macB, -1, 0x0800))); got != 1<<2 {
		t.Fatalf("LAG unicast to disabled port 1 = 0x%03X, want port 2 only", got)
	}
	a.Regs[RegTrkMbrCtrl] = 0
	if out := sw.Ingress(4, eth(macC, macB, -1, 0x0800)); out != nil {
		t.Fatalf("direct unicast egressed disabled port 1: %v", out)
	}

	// CPU TX (ALLOW=0, ALLOW=1, untagged) never egresses disabled port 1.
	if out := sw.CPUTX(eth(rma(0x02), macSw, -1, 0x8809), soc.CPUTag{PortMask: 1 << 1}, true); out != nil {
		t.Fatalf("CPU TX ALLOW=0 egressed disabled port 1: %v", out)
	}
	if got := egressMask(sw.CPUTX(eth(bcast, macSw, -1, 0x0806), soc.CPUTag{Allow: true, PortMask: 1<<1 | 1<<2}, true)); got != 1<<2 {
		t.Fatalf("CPU TX ALLOW=1 = 0x%03X, want port 2 only", got)
	}
	if got := egressMask(sw.CPUTX(eth(bcast, macSw, -1, 0x0806), soc.CPUTag{}, false)); got&(1<<1) != 0 {
		t.Fatalf("untagged CPU TX egressed disabled port 1: 0x%03X", got)
	}

	// RLDP probes skip disabled port 1.
	if got := egressMask(sw.RLDPTick()); got&(1<<1) != 0 {
		t.Fatalf("RLDP probe sent on disabled port 1: 0x%03X", got)
	}

	// Re-enabling port 1 restores ingress and egress.
	a.writePHY(1, 31, 0xA610, 0x2058)
	if out := sw.Ingress(1, eth(bcast, macA, -1, 0x0806)); out == nil {
		t.Fatalf("re-enabled port 1 still dropping ingress")
	}
	if got := egressMask(sw.Ingress(4, eth(macC, macB, -1, 0x0800))); got != 1<<1 {
		t.Fatalf("unicast to re-enabled port 1 = 0x%03X, want port 1", got)
	}
}

func writeSDSIndacs(a *ASIC, sdsID, page, reg uint32, val uint16) {
	a.WriteReg(RegSDSIndacsWD, uint32(val))
	a.WriteReg(RegSDSIndacsCmd, 0xC000|(reg<<7)|(page<<1)|sdsID)
}

func readSDSIndacs(a *ASIC, sdsID, page, reg uint32) uint16 {
	a.WriteReg(RegSDSIndacsCmd, 0x8000|(reg<<7)|(page<<1)|sdsID)
	return uint16(a.Regs[RegSDSIndacsRD])
}

func TestSerDesStatusTracksAttachmentAndPowerDown(t *testing.T) {
	a := NewASIC(chip8372)
	programVendorRegs(a)
	sw := NewSwitch(a)
	a.WriteReg(RegSMIPortMask, 0xF0)
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsMode10GBaseR<<5))

	checkSDSRegs := func(sdsID uint32, want1G, want10G, wantSig uint16) {
		t.Helper()
		checks := []struct {
			name string
			page uint32
			reg  uint32
			want uint16
		}{
			{"1G(0x01:0x1D)", sds1GStatusPage, sds1GStatusReg, want1G},
			{"10G(0x05:0x00)", sds10GStatusPage, sds10GStatusReg, want10G},
			{"Sig(0x1F:0x15)", sdsSigStatusPage, sdsSigStatusReg, wantSig},
		}
		for _, c := range checks {
			if got := a.ReadSDS(byte((c.page<<1)|sdsID), byte(c.reg)); got != c.want {
				t.Fatalf("SDS %d ReadSDS %s = 0x%04X, want 0x%04X", sdsID, c.name, got, c.want)
			}
			if got := readSDSIndacs(a, sdsID, c.page, c.reg); got != c.want {
				t.Fatalf("SDS %d Indacs %s = 0x%04X, want 0x%04X", sdsID, c.name, got, c.want)
			}
		}
	}

	// Power-on detached state: no link/sync/signal and RXIDLE=1.
	checkSDSRegs(0, 0, 0, sdsSigRXIdle)
	checkSDSRegs(1, 0, 0, sdsSigRXIdle)

	// Attaching ports 3 and 8 across 1G/2.5G modes sets 0x01:0x1D (not 0x05:0x00); 10G/USXGMII/QXGMII sets 0x05:0x00 (not 0x01:0x1D).
	for _, tc := range []struct {
		name    string
		reg7B20 uint32
		want1G  uint16
		want10G uint16
	}{
		{"1000BASE-X", sdsMode1000BaseX | (sdsMode1000BaseX << 5), sds1GLinkUpVal, 0},
		{"2500BASE-X", sdsMode2500BaseX | (sdsMode2500BaseX << 5), sds1GLinkUpVal, 0},
		{"SGMII", sdsModeSGMII | (sdsModeSGMII << 5), sds1GLinkUpVal, 0},
		{"HSGMII", sdsModeHSGMII | (sdsModeHSGMII << 5), sds1GLinkUpVal, 0},
		{"100BASE-FX", sdsMode100BaseFX | (sdsMode100BaseFX << 5), sds1GLinkUpVal, 0},
		{"10GBASE-R", sdsMode10GBaseR | (sdsMode10GBaseR << 5), 0, sds10GLinkUpVal},
		{"QXGMII", sdsModeUSXGMII | (sdsSubModeQXGMII << sds0SubModeShift) | (sdsModeUSXGMII << 5) | (sdsSubModeQXGMII << sds1SubModeShift), 0, sds10GLinkUpVal},
	} {
		a.WriteReg(RegSDSModeSel, tc.reg7B20)
		a.SetPortAttached(3, true)
		a.SetPortAttached(8, true)
		checkSDSRegs(0, tc.want1G, tc.want10G, sdsSigNSQ)
		checkSDSRegs(1, tc.want1G, tc.want10G, sdsSigNSQ)

		a.SetPortAttached(3, false)
		a.SetPortAttached(8, false)
		checkSDSRegs(0, 0, 0, sdsSigRXIdle)
		checkSDSRegs(1, 0, 0, sdsSigRXIdle)
	}

	// sdsModeOff (0x1F) while attached drops link and status registers.
	a.SetPortAttached(3, true)
	a.SetPortAttached(8, true)
	a.SetPortAttached(4, true)
	a.WriteReg(RegSDSModeSel, sdsModeOff|(sdsMode10GBaseR<<5))
	checkSDSRegs(0, 0, 0, sdsSigRXIdle)
	checkSDSRegs(1, 0, sds10GLinkUpVal, sdsSigNSQ)

	// Writes to RO status registers snap back to live state via syncSDSStatus.
	a.WriteSDS(byte((sds1GStatusPage<<1)|1), byte(sds1GStatusReg), 0xFFFF)
	checkSDSRegs(1, 0, sds10GLinkUpVal, sdsSigNSQ)

	// Restore SDS 0 and exercise page 0x20 reg 0x00 force bits via WriteSDS and RegSDSIndacsCmd.
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsMode10GBaseR<<5))
	checkSDSRegs(0, 0, sds10GLinkUpVal, sdsSigNSQ)

	// Forced RX off via WriteSDS drops port 8 link, status, AdminEnabledMask, and traffic.
	a.WriteSDS(byte((sdsPowerCtrlPage<<1)|1), byte(sdsPowerCtrlReg), 0x0010)
	if a.AdminEnabledMask()>>8&1 != 0 || a.Regs[RegLinksSts]&(1<<8|1<<24) != 0 {
		t.Fatalf("SDS 1 forced RX off did not drop link: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}
	checkSDSRegs(1, 0, 0, sdsSigRXIdle)
	if out := sw.Ingress(8, eth(bcast, macA, -1, 0x0806)); out != nil {
		t.Fatalf("forced RX off port 8 forwarded ingress: %v", out)
	}

	// Forced RX on restores port 8.
	a.WriteSDS(byte((sdsPowerCtrlPage<<1)|1), byte(sdsPowerCtrlReg), 0x0030)
	if a.AdminEnabledMask()>>8&1 == 0 || a.Regs[RegLinksSts]&(1<<8|1<<24) != (1<<8|1<<24) {
		t.Fatalf("SDS 1 forced RX on did not restore link: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}
	checkSDSRegs(1, 0, sds10GLinkUpVal, sdsSigNSQ)

	// Forced PD via RegSDSIndacsCmd drops port 3; forced PU restores it.
	writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x00C0)
	if a.AdminEnabledMask()>>3&1 != 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != 0 {
		t.Fatalf("SDS 0 forced PD did not drop link: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}
	checkSDSRegs(0, 0, 0, sdsSigRXIdle)
	writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0040)
	checkSDSRegs(0, 0, sds10GLinkUpVal, sdsSigNSQ)

	// Forced clock off via RegSDSIndacsCmd drops port 8; forced clock on and release (0x0000) restore it.
	writeSDSIndacs(a, 1, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0400)
	if a.AdminEnabledMask()>>8&1 != 0 || a.Regs[RegLinksSts]&(1<<8|1<<24) != 0 {
		t.Fatalf("SDS 1 forced clock off did not drop link: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}
	checkSDSRegs(1, 0, 0, sdsSigRXIdle)
	writeSDSIndacs(a, 1, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0C00)
	checkSDSRegs(1, 0, sds10GLinkUpVal, sdsSigNSQ)
	writeSDSIndacs(a, 1, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0000)
	checkSDSRegs(1, 0, sds10GLinkUpVal, sdsSigNSQ)
	if out := sw.Ingress(8, eth(bcast, macA, -1, 0x0806)); out == nil {
		t.Fatalf("port 8 did not resume traffic after power-down release")
	}
}

func TestSerDesSGMIIHSGMIIQXGMIIModes(t *testing.T) {
	a := NewASIC(chip8372)
	a.WriteReg(RegSMIPortMask, 0xF0)
	a.SetPortAttached(8, true)

	// SGMII (0x02): defaults to 1000M, honors 10/100/1000M peer speeds, caps 2500M at 1000M, and uses 0x02:0x04 flow control.
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsModeSGMII<<5))
	writeSDSIndacs(a, 1, 0x02, 0x04, 0x0180)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed1000M {
		t.Fatalf("SGMII auto speed = 0x%X, want 1000M", got)
	}
	if a.Regs[RegLinksPause]&(1<<8) == 0 || a.Regs[RegLinksRXPause]&(1<<8) == 0 {
		t.Fatalf("SGMII flow control not set: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}
	for _, tc := range []struct {
		peer soc.PortSpeed
		want uint32
	}{
		{soc.Speed10M, linkSpeed10M},
		{soc.Speed100M, linkSpeed100M},
		{soc.Speed1000M, linkSpeed1000M},
		{soc.Speed2500M, linkSpeed1000M},
	} {
		a.SetPortPeerSpeed(8, tc.peer)
		if got := a.Regs[RegLinks89] & 0xF; got != tc.want {
			t.Fatalf("SGMII peer %v speed = 0x%X, want 0x%X", tc.peer, got, tc.want)
		}
	}

	// HSGMII (0x12): resolves to 2500M and uses 0x02:0x04 flow control.
	a.SetPortPeerSpeed(8, soc.SpeedAuto)
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsModeHSGMII<<5))
	writeSDSIndacs(a, 1, 0x02, 0x04, 0x0000)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed2500M {
		t.Fatalf("HSGMII speed = 0x%X, want 2500M", got)
	}
	if a.Regs[RegLinksPause]&(1<<8) != 0 || a.Regs[RegLinksRXPause]&(1<<8) != 0 {
		t.Fatalf("HSGMII flow control not cleared: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}
	writeSDSIndacs(a, 1, 0x02, 0x04, 0x0180)
	if a.Regs[RegLinksPause]&(1<<8) == 0 || a.Regs[RegLinksRXPause]&(1<<8) == 0 {
		t.Fatalf("HSGMII flow control not set: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}

	// QXGMII (mode 0x0D + submode 0x02 in bits [20:16]): auto -> 2500M, 1G peer -> 1000M, 10G peer capped at 2500M.
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsModeUSXGMII<<5)|(sdsSubModeQXGMII<<sds1SubModeShift))
	writeSDSIndacs(a, 1, 0x1F, 0x0B, 0x000C)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed2500M {
		t.Fatalf("QXGMII auto speed = 0x%X, want 2500M", got)
	}
	if a.Regs[RegLinksPause]&(1<<8) == 0 || a.Regs[RegLinksRXPause]&(1<<8) == 0 {
		t.Fatalf("QXGMII flow control not set: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}
	a.SetPortPeerSpeed(8, soc.Speed1000M)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed1000M {
		t.Fatalf("QXGMII 1G peer speed = 0x%X, want 1000M", got)
	}
	a.SetPortPeerSpeed(8, soc.Speed10G)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed2500M {
		t.Fatalf("QXGMII 10G peer speed = 0x%X, want 2500M cap", got)
	}

	// USXGMII (mode 0x0D + submode 0x00): auto -> 10G, 5G peer -> 5G.
	a.SetPortPeerSpeed(8, soc.SpeedAuto)
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsModeUSXGMII<<5)|(sdsSubModeUSXGMII<<sds1SubModeShift))
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed10G {
		t.Fatalf("USXGMII auto speed = 0x%X, want 10G", got)
	}
	a.SetPortPeerSpeed(8, soc.Speed5G)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed5G {
		t.Fatalf("USXGMII 5G peer speed = 0x%X, want 5G", got)
	}

	// QXGMII on lane 0 (RTL8372 port 3, submode 0x02 in bits [14:10]) must take the SerDes path,
	// while USXGMII (submode 0x00) on lane 0 continues to take the copper PHY path.
	a.SetPortAttached(3, true)
	a.WriteReg(RegSDSModeSel, sdsModeUSXGMII|(sdsSubModeQXGMII<<sds0SubModeShift)|(sdsMode10GBaseR<<5))
	if _, isSDS := a.portSDSID(3); !isSDS {
		t.Fatal("lane 0 QXGMII took copper PHY path instead of SerDes")
	}
	writeSDSIndacs(a, 0, 0x1F, 0x0B, 0x000C)
	if got := (a.Regs[RegLinks] >> (4 * 3)) & 0xF; got != linkSpeed2500M {
		t.Fatalf("lane 0 QXGMII auto speed = 0x%X, want 2500M", got)
	}
	if a.Regs[RegLinksPause]&(1<<3) == 0 || a.Regs[RegLinksRXPause]&(1<<3) == 0 {
		t.Fatalf("lane 0 QXGMII flow control not set: TX=0x%08X RX=0x%08X", a.Regs[RegLinksPause], a.Regs[RegLinksRXPause])
	}
	a.SetPortPeerSpeed(3, soc.Speed1000M)
	if got := (a.Regs[RegLinks] >> (4 * 3)) & 0xF; got != linkSpeed1000M {
		t.Fatalf("lane 0 QXGMII 1G peer speed = 0x%X, want 1000M", got)
	}
	a.SetPortPeerSpeed(3, soc.Speed10G)
	if got := (a.Regs[RegLinks] >> (4 * 3)) & 0xF; got != linkSpeed2500M {
		t.Fatalf("lane 0 QXGMII 10G peer speed = 0x%X, want 2500M cap", got)
	}
	a.WriteReg(RegSDSModeSel, sdsModeUSXGMII|(sdsSubModeUSXGMII<<sds0SubModeShift)|(sdsMode10GBaseR<<5))
	if _, isSDS := a.portSDSID(3); isSDS {
		t.Fatal("lane 0 USXGMII took SerDes path instead of copper PHY")
	}
}

func TestExternalRTL8221BSelectBits(t *testing.T) {
	a := NewASIC(chip8372)
	a.WriteReg(RegSMIPortMask, 0xF0)
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsMode10GBaseR<<5))
	a.SetPortAttached(3, true)
	a.SetPortAttached(8, true)

	// Without bits 21/22, both ports 3 and 8 are SerDes SFP ports.
	if got := a.ReadSMI(3, 1, 3); got != phyIDInternal {
		t.Fatalf("default port 3 PHY ID = 0x%04X, want 0x%04X", got, phyIDInternal)
	}
	if got := a.ReadSMI(8, 1, 3); got != phyIDInternal {
		t.Fatalf("default port 8 PHY ID = 0x%04X, want 0x%04X", got, phyIDInternal)
	}
	if _, ok := a.readSFP(sfpAddrID, 3, 0); !ok {
		t.Fatal("port 3 SFP I2C did not answer before bit 21 set")
	}

	// Bit 21 selects external RTL8221B on port 3 without affecting port 8.
	a.WriteReg(RegSDSModeSel, sds0ExtPHYBit|sdsMode10GBaseR|(sdsMode10GBaseR<<5))
	for _, dev := range []uint8{1, 3, 7, 30} {
		if got := a.ReadSMI(3, dev, 2); got != phyOUIRealtek {
			t.Fatalf("port 3 MMD %d OUI = 0x%04X, want 0x%04X", dev, got, phyOUIRealtek)
		}
		if got := a.ReadSMI(3, dev, 3); got != phyIDRTL8221B {
			t.Fatalf("port 3 MMD %d PHY ID = 0x%04X, want 0x%04X", dev, got, phyIDRTL8221B)
		}
	}
	// Non-ID MMDs (e.g., dev 0, dev 2, dev 31) must not be overridden with RTL8221B ID.
	a.writePHY(3, 31, 3, 0x1357)
	if got := a.ReadSMI(3, 31, 3); got != 0x1357 {
		t.Fatalf("port 3 MMD 31 reg 3 = 0x%04X, want 0x1357 (not overridden)", got)
	}
	if got := a.ReadSMI(3, 0, 2); got != 0 {
		t.Fatalf("port 3 MMD 0 reg 2 = 0x%04X, want 0", got)
	}
	if got := a.ReadSMI(8, 1, 3); got != phyIDInternal {
		t.Fatalf("port 8 PHY ID = 0x%04X after bit 21 only, want 0x%04X", got, phyIDInternal)
	}
	if _, ok := a.readSFP(sfpAddrID, 3, 0); ok {
		t.Fatal("port 3 SFP I2C answered while external RTL8221B selected")
	}
	if got := a.ReadSMI(3, 31, 0xA434); got == 0 {
		t.Fatal("port 3 PHYSR (0xA434) returned 0 with external RTL8221B selected")
	}
	// External RTL8221B caps at 2.5G even if 10G is advertised.
	a.writePHY(3, 7, 0x0000, 0x1200)
	a.writePHY(3, 7, 0x0020, 0x1180)
	if got := (a.Regs[RegLinks] >> (4 * 3)) & 0xF; got != linkSpeed2500M {
		t.Fatalf("port 3 RTL8221B speed = 0x%X, want 2.5G", got)
	}
	// sdsModeOff (0x1F) on SDS 0 with bit 21 set (e.g. SWTG115AS 0x0020035F) keeps external RTL8221B port 3 up.
	a.WriteReg(RegSDSModeSel, sds0ExtPHYBit|sdsModeOff|(sdsMode10GBaseR<<5))
	if a.AdminEnabledMask()>>3&1 == 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != (1<<3|1<<19) {
		t.Fatalf("port 3 RTL8221B disabled by sdsModeOff: mask=0x%03X sts=0x%08X", a.AdminEnabledMask(), a.Regs[RegLinksSts])
	}
	// SerDes forced power-down (page 0x20 reg 0x00) still drops external RTL8221B link and PHYSR.
	for _, pdVal := range []uint16{0x0010, 0x00C0, 0x0400} {
		writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, pdVal)
		if a.AdminEnabledMask()>>3&1 != 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != 0 {
			t.Fatalf("SDS 0 forced PD 0x%04X did not drop ext PHY port 3: mask=0x%03X sts=0x%08X", pdVal, a.AdminEnabledMask(), a.Regs[RegLinksSts])
		}
		if got := a.ReadSMI(3, 31, 0xA434); got != 0 {
			t.Fatalf("SDS 0 forced PD 0x%04X left ext PHY port 3 PHYSR = 0x%04X, want 0", pdVal, got)
		}
	}
	writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0000)
	if a.AdminEnabledMask()>>3&1 == 0 || a.ReadSMI(3, 31, 0xA434) == 0 {
		t.Fatalf("ext PHY port 3 did not recover after SDS 0 PD release")
	}

	// Bit 22 selects external RTL8221B on port 8.
	a.WriteReg(RegSDSModeSel, sds0ExtPHYBit|sds1ExtPHYBit|sdsMode10GBaseR|(sdsMode10GBaseR<<5))
	if got := a.ReadSMI(8, 1, 3); got != phyIDRTL8221B {
		t.Fatalf("port 8 MMD 1 PHY ID = 0x%04X, want 0x%04X", got, phyIDRTL8221B)
	}
	if _, ok := a.readSFP(sfpAddrID, 4, 0); ok {
		t.Fatal("port 8 SFP I2C answered while external RTL8221B selected")
	}
	a.writePHY(8, 7, 0x0000, 0x1200)
	a.writePHY(8, 7, 0x0020, 0x1180)
	if got := a.Regs[RegLinks89] & 0xF; got != linkSpeed2500M {
		t.Fatalf("port 8 RTL8221B speed = 0x%X, want 2.5G", got)
	}
	if got := a.ReadSMI(8, 31, 0xA434); got != 0x021C {
		t.Fatalf("port 8 RTL8221B PHYSR = 0x%04X, want 0x021C", got)
	}
	writeSDSIndacs(a, 1, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x00C0)
	if a.AdminEnabledMask()>>8&1 != 0 || a.Regs[RegLinksSts]&(1<<8|1<<24) != 0 || a.ReadSMI(8, 31, 0xA434) != 0 {
		t.Fatalf("SDS 1 forced PD did not drop ext PHY port 8: mask=0x%03X sts=0x%08X physr=0x%04X",
			a.AdminEnabledMask(), a.Regs[RegLinksSts], a.ReadSMI(8, 31, 0xA434))
	}
	writeSDSIndacs(a, 1, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0000)
	if a.AdminEnabledMask()>>8&1 == 0 || a.ReadSMI(8, 31, 0xA434) != 0x021C {
		t.Fatalf("ext PHY port 8 did not recover after SDS 1 PD release")
	}

	// Clearing bits 21 and 22 reverts ports 3 and 8 back to SerDes SFP ports.
	a.WriteReg(RegSDSModeSel, sdsMode10GBaseR|(sdsMode10GBaseR<<5))
	if got := a.ReadSMI(3, 1, 3); got != phyIDInternal {
		t.Fatalf("restored port 3 PHY ID = 0x%04X, want 0x%04X", got, phyIDInternal)
	}
	if got := a.ReadSMI(8, 1, 3); got != phyIDInternal {
		t.Fatalf("restored port 8 PHY ID = 0x%04X, want 0x%04X", got, phyIDInternal)
	}
	if got := a.ReadSMI(8, 31, 0xA434); got != 0 {
		t.Fatalf("restored SerDes port 8 PHYSR = 0x%04X, want 0", got)
	}

	// RTL8372 port 3 in USXGMII mode (bit 21 clear, SMI port 3 bit clear) depends on SDS 0 transport,
	// so SDS 0 forced power-down must drop link, AdminEnabledMask, PHYSR, and SDS 0 status.
	a.WriteReg(RegSMIPortMask, 0xF0)
	a.WriteReg(RegSDSModeSel, sdsModeUSXGMII|(sdsMode10GBaseR<<5))
	if a.AdminEnabledMask()>>3&1 == 0 || a.ReadSMI(3, 31, 0xA434) == 0 {
		t.Fatalf("USXGMII port 3 not up before forced PD: mask=0x%03X physr=0x%04X",
			a.AdminEnabledMask(), a.ReadSMI(3, 31, 0xA434))
	}
	writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x00C0)
	if a.AdminEnabledMask()>>3&1 != 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != 0 || a.ReadSMI(3, 31, 0xA434) != 0 {
		t.Fatalf("USXGMII port 3 stayed up under SDS 0 forced PD: mask=0x%03X sts=0x%08X physr=0x%04X",
			a.AdminEnabledMask(), a.Regs[RegLinksSts], a.ReadSMI(3, 31, 0xA434))
	}
	if got := readSDSIndacs(a, 0, sds10GStatusPage, sds10GStatusReg); got != 0 {
		t.Fatalf("SDS 0 10G status = 0x%04X under forced PD, want 0", got)
	}
	if got := readSDSIndacs(a, 0, sdsSigStatusPage, sdsSigStatusReg); got != sdsSigRXIdle {
		t.Fatalf("SDS 0 sig status = 0x%04X under forced PD, want 0x%04X", got, sdsSigRXIdle)
	}
	writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0000)
	if a.AdminEnabledMask()>>3&1 == 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != (1<<3|1<<19) || a.ReadSMI(3, 31, 0xA434) == 0 {
		t.Fatalf("USXGMII port 3 did not recover after SDS 0 PD release: mask=0x%03X sts=0x%08X physr=0x%04X",
			a.AdminEnabledMask(), a.Regs[RegLinksSts], a.ReadSMI(3, 31, 0xA434))
	}
	if got := readSDSIndacs(a, 0, sds10GStatusPage, sds10GStatusReg); got != sds10GLinkUpVal {
		t.Fatalf("SDS 0 10G status = 0x%04X after PD release, want 0x%04X", got, sds10GLinkUpVal)
	}
	if got := readSDSIndacs(a, 0, sdsSigStatusPage, sdsSigStatusReg); got != sdsSigNSQ {
		t.Fatalf("SDS 0 sig status = 0x%04X after PD release, want 0x%04X", got, sdsSigNSQ)
	}

	// Legacy SMI-direct copper port (RegSMIPortMask bit set, bit 21 clear) must NOT be affected
	// by SDS 0 forced power-down regardless of whether SDS 0 mode is off or stale USXGMII.
	a.WriteReg(RegSMIPortMask, 0xF8)
	for _, sds0Mode := range []uint32{sdsModeOff, sdsModeUSXGMII} {
		a.WriteReg(RegSDSModeSel, sds0Mode|(sdsMode10GBaseR<<5))
		writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x00C0)
		if a.AdminEnabledMask()>>3&1 == 0 || a.Regs[RegLinksSts]&(1<<3|1<<19) != (1<<3|1<<19) {
			t.Fatalf("legacy SMI copper port 3 (sds0Mode=0x%02X) dropped by SDS 0 forced PD: mask=0x%03X sts=0x%08X",
				sds0Mode, a.AdminEnabledMask(), a.Regs[RegLinksSts])
		}
		writeSDSIndacs(a, 0, sdsPowerCtrlPage, sdsPowerCtrlReg, 0x0000)
	}
}

func TestPHYStatusRegister0xA434(t *testing.T) {
	a := NewASIC(chip8372)
	a.WriteReg(RegSMIPortMask, 0xF8)
	a.WriteReg(RegSDSModeSel, sdsModeUSXGMII|(sdsMode10GBaseR<<5))

	// Absent port 0, detached port 4, and SerDes port 8 all read 0.
	a.SetPortAttached(0, true)
	a.SetPortAttached(8, true)
	for _, p := range []uint8{0, 4, 8} {
		if got := a.ReadSMI(p, 31, 0xA434); got != 0 {
			t.Fatalf("port %d PHYSR = 0x%04X, want 0", p, got)
		}
	}

	a.SetPortAttached(4, true)
	a.SetPortAttached(3, true)

	// Forced speeds and duplexes on port 4.
	a.writePHY(4, 7, 0x0000, 0x0000)
	for _, tc := range []struct {
		name string
		pma  uint16
		bmcr uint16
		want uint16
	}{
		{"10M Half", 0x0000, 0x0000, 0x0004},
		{"10M Full", 0x0000, 0x0100, 0x000C},
		{"100M Half", 0x2000, 0x0000, 0x0014},
		{"100M Full", 0x2000, 0x0100, 0x001C},
	} {
		a.writePHY(4, 1, 0x0000, tc.pma)
		a.writePHY(4, 31, 0xA400, tc.bmcr)
		if got := a.ReadSMI(4, 31, 0xA434); got != tc.want {
			t.Fatalf("%s PHYSR = 0x%04X, want 0x%04X", tc.name, got, tc.want)
		}
	}

	// Half-duplex ignores ANAR pause bits even if retained.
	a.writePHY(4, 7, 0x0010, 0x0C00)
	a.writePHY(4, 1, 0x0000, 0x2000)
	a.writePHY(4, 31, 0xA400, 0x0000)
	if got := a.ReadSMI(4, 31, 0xA434); got != 0x0014 {
		t.Fatalf("100M Half with stale ANAR pause PHYSR = 0x%04X, want 0x0014", got)
	}

	// Auto-negotiated 1000M / 2.5G and pause variants on port 4.
	a.writePHY(4, 7, 0x0000, 0x1200)
	a.writePHY(4, 7, 0x0020, 0x0000)
	a.writePHY(4, 31, 0xA412, 0x0200)
	a.writePHY(4, 7, 0x0010, 0x0000)
	if got := a.ReadSMI(4, 31, 0xA434); got != 0x002C {
		t.Fatalf("1000M Full no-pause PHYSR = 0x%04X, want 0x002C", got)
	}
	a.writePHY(4, 7, 0x0010, 0x0400) // sym pause -> TX+RX
	if got := a.ReadSMI(4, 31, 0xA434); got != 0x00EC {
		t.Fatalf("1000M Full sym-pause PHYSR = 0x%04X, want 0x00EC", got)
	}
	a.writePHY(4, 7, 0x0010, 0x0800) // asym pause -> TX only
	if got := a.ReadSMI(4, 31, 0xA434); got != 0x006C {
		t.Fatalf("1000M Full asym-pause PHYSR = 0x%04X, want 0x006C", got)
	}

	a.writePHY(4, 7, 0x0010, 0x0000)
	a.writePHY(4, 7, 0x0020, 0x0080)
	if got := a.ReadSMI(4, 31, 0xA434); got != 0x021C {
		t.Fatalf("2.5G Full PHYSR = 0x%04X, want 0x021C", got)
	}

	// 5G and 10G Full on RTL8372 USXGMII copper port 3.
	a.writePHY(3, 7, 0x0000, 0x1200)
	a.writePHY(3, 7, 0x0020, 0x0100)
	if got := a.ReadSMI(3, 31, 0xA434); got != 0x022C {
		t.Fatalf("5G Full PHYSR = 0x%04X, want 0x022C", got)
	}
	a.writePHY(3, 7, 0x0020, 0x1180)
	if got := a.ReadSMI(3, 31, 0xA434); got != 0x020C {
		t.Fatalf("10G Full PHYSR = 0x%04X, want 0x020C", got)
	}

	// Power-down clears PHYSR; AN mismatch clears PHYSR.
	a.writePHY(4, 31, 0xA610, 0x2858)
	if got := a.ReadSMI(4, 31, 0xA434); got != 0 {
		t.Fatalf("powered-down PHYSR = 0x%04X, want 0", got)
	}
	a.writePHY(4, 31, 0xA610, 0x2058)
	a.writePHY(4, 31, 0xA412, 0x0000)
	a.SetPortPeerSpeed(4, soc.Speed1000M)
	if got := a.ReadSMI(4, 31, 0xA434); got != 0 {
		t.Fatalf("AN-mismatch PHYSR = 0x%04X, want 0", got)
	}
	a.SetPortPeerSpeed(4, soc.SpeedAuto)
	if got := a.ReadSMI(4, 31, 0xA434); got != 0x021C {
		t.Fatalf("restored 2.5G PHYSR = 0x%04X, want 0x021C", got)
	}

	// Verify SFR soc.ExecReadSMI reads 0xA434 accurately.
	code := []byte{0x75, soc.SFR_EXEC_GO, soc.ExecReadSMI}
	cpu := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
	a.AttachSFRs(cpu)
	cpu.SetRawSFR(soc.SFR_SMI_DEV, 0xFA) // MMD 31
	cpu.SetRawSFR(soc.SFR_SMI_REG_H, 0xA4)
	cpu.SetRawSFR(soc.SFR_SMI_REG_L, 0x34)
	cpu.SetRawSFR(soc.SFR_DATA_16, 4)
	cpu.Step()
	gotSFR := uint16(cpu.RawSFR(soc.SFR_DATA_8))<<8 | uint16(cpu.RawSFR(soc.SFR_DATA_0))
	if gotSFR != 0x021C {
		t.Fatalf("SFR soc.ExecReadSMI 0xA434 = 0x%04X, want 0x021C", gotSFR)
	}
}

func TestRTL8224ChipIDProbe(t *testing.T) {
	a := NewASIC(0)
	if got := a.ReadSMI(rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDHi); got != rtl8224ChipID {
		t.Fatalf("RTL8373 RTL8224 chip ID hi = %#04x, want %#04x", got, rtl8224ChipID)
	}
	if got := a.ReadSMI(rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDLo); got != 0 {
		t.Fatalf("RTL8373 RTL8224 chip ID lo = %#04x, want 0", got)
	}

	// Read-only ID register: readPHY returns rtl8224ChipID regardless of prior SMI writes.
	a.WriteSMI(1<<rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDHi, 0x1234)
	if got := a.ReadSMI(rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDHi); got != rtl8224ChipID {
		t.Fatalf("after WriteSMI, RTL8224 chip ID hi = %#04x, want %#04x", got, rtl8224ChipID)
	}
	if got := a.ReadSMI(1, rtl8224DevChipID, rtl8224RegChipIDHi); got != 0 {
		t.Fatalf("RTL8373 PHY 1 chip ID hi = %#04x, want 0", got)
	}

	a.Reset()
	if got := a.ReadSMI(rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDHi); got != rtl8224ChipID {
		t.Fatalf("after Reset(), RTL8224 chip ID hi = %#04x, want %#04x", got, rtl8224ChipID)
	}

	// Explicit ModelRTL8373 gate excludes RTL8372 and unknown chip IDs.
	for _, id := range []uint32{chip8372, 0x83790000} {
		other := NewASIC(id)
		if got := other.ReadSMI(rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDHi); got != 0 {
			t.Fatalf("chip %#08x RTL8224 chip ID hi = %#04x, want 0", id, got)
		}
		if got := other.ReadSMI(rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDLo); got != 0 {
			t.Fatalf("chip %#08x RTL8224 chip ID lo = %#04x, want 0", id, got)
		}
	}

	// 0x7B20 bits 21/22 select external RTL8221B only on ports 3 and 8, leaving PHY 0 unaffected.
	a.WriteReg(RegSDSModeSel, sds0ExtPHYBit|sds1ExtPHYBit)
	if got := a.ReadSMI(rtl8224PHYAddr, rtl8224DevChipID, rtl8224RegChipIDHi); got != rtl8224ChipID {
		t.Fatalf("with 0x7B20 ext PHY bits set, RTL8224 chip ID hi = %#04x, want %#04x", got, rtl8224ChipID)
	}
	if got := a.ReadSMI(3, 1, 0x0003); got != phyIDRTL8221B {
		t.Fatalf("with 0x7B20 ext PHY bits set, port 3 PHY ID = %#04x, want %#04x", got, phyIDRTL8221B)
	}

	// Verify SFR soc.ExecReadSMI path once.
	code := []byte{0x75, soc.SFR_EXEC_GO, soc.ExecReadSMI} // MOV 0xA0, #ExecReadSMI
	cpu := mcs51.NewCPU(func(pc uint16) byte { return code[pc] })
	a.AttachSFRs(cpu)
	cpu.SetRawSFR(soc.SFR_SMI_REG_H, rtl8224RegChipIDHi>>8)
	cpu.SetRawSFR(soc.SFR_SMI_REG_L, rtl8224RegChipIDHi&0xFF)
	cpu.SetRawSFR(soc.SFR_SMI_DEV, rtl8224DevChipID<<3|2)
	cpu.SetRawSFR(soc.SFR_DATA_16, rtl8224PHYAddr)
	cpu.Step()
	gotSFR := uint16(cpu.RawSFR(soc.SFR_DATA_8))<<8 | uint16(cpu.RawSFR(soc.SFR_DATA_0))
	if gotSFR != rtl8224ChipID {
		t.Fatalf("SFR soc.ExecReadSMI RTL8224 chip ID = %#04x, want %#04x", gotSFR, rtl8224ChipID)
	}
}
