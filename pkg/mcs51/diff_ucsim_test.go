package mcs51

import (
	"bytes"
	"context"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// encodeIntelHEX encodes a flat byte slice at baseAddr into Intel HEX format.
func encodeIntelHEX(baseAddr uint16, data []byte) string {
	var b strings.Builder
	for off := 0; off < len(data); off += 16 {
		chunk := data[off:min(off+16, len(data))]
		addr := baseAddr + uint16(off)
		hi := byte(addr >> 8)
		lo := byte(addr)
		sum := byte(len(chunk)) + hi + lo
		fmt.Fprintf(&b, ":%02X%04X00", len(chunk), addr)
		for _, v := range chunk {
			fmt.Fprintf(&b, "%02X", v)
			sum += v
		}
		fmt.Fprintf(&b, "%02X\n", -sum)
	}
	b.WriteString(":00000001FF\n")
	return b.String()
}

type ucsimSnapshot struct {
	pc          uint16
	ticks       uint64
	steps       int
	a           byte
	b           byte
	sp          byte
	psw         byte
	dptr        uint16
	dptr0       uint16
	dptr1       uint16
	hasDualDPTR bool
	iram        [256]byte
	xdata       [256]byte
}

var (
	reUCSimStopPC      = regexp.MustCompile(`Stop at 0x([0-9a-fA-F]+):`)
	reUCSimStopStep    = regexp.MustCompile(`Stop at 0x([0-9a-fA-F]+):[^\n]*(?:stepped ([0-9]+) ticks|\nSimulated ([0-9]+) ticks)`)
	reUCSimRegA        = regexp.MustCompile(`\bACC=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimRegB        = regexp.MustCompile(`\bB=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimRegSP       = regexp.MustCompile(`\bSP\s+(?:=\s*)?0x([0-9a-fA-F]+)\b`)
	reUCSimRegPSW      = regexp.MustCompile(`\bPSW=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimDPTR        = regexp.MustCompile(`(?:^|\s)DPTR=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimDPTR0       = regexp.MustCompile(`(?:^|\s)\*?DPTR0=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimDPTR1       = regexp.MustCompile(`(?:^|\s)\*?DPTR1=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimDPTR0Active = regexp.MustCompile(`(?:^|\s)\*DPTR0=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimDPTR1Active = regexp.MustCompile(`(?:^|\s)\*DPTR1=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimRegBlock    = regexp.MustCompile(`(?m)^\s*R0 R1 R2 R3 R4 R5 R6 R7\s*$`)
	reUCSimDump        = regexp.MustCompile(`(?m)^0x([0-9a-fA-F]{2,4})\s+((?:[0-9a-fA-F]{2}(?:[ \t]+|$)){1,16})`)
)

func parseHexField(re *regexp.Regexp, s, field string, bitSize int) (uint64, error) {
	matches := re.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return 0, fmt.Errorf("missing %s in final ucsim register block", field)
	}
	if len(matches) > 1 {
		return 0, fmt.Errorf("ambiguous %s (%d matches) in final ucsim register block", field, len(matches))
	}
	raw := matches[0][1]
	v, err := strconv.ParseUint(raw, 16, bitSize)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q in ucsim output: %w", field, raw, err)
	}
	return v, nil
}

func parseUCSimDumpSection(name, section string, baseAddr uint16, out []byte) error {
	seen := make([]bool, len(out))
	for _, m := range reUCSimDump.FindAllStringSubmatch(section, -1) {
		addr64, err := strconv.ParseUint(m[1], 16, 16)
		if err != nil {
			continue
		}
		addr := uint16(addr64)
		fields := strings.Fields(m[2])
		for i, f := range fields {
			cur := int(addr) + i
			if cur < int(baseAddr) || cur >= int(baseAddr)+len(out) {
				continue
			}
			v, err := strconv.ParseUint(f, 16, 8)
			if err != nil {
				return fmt.Errorf("%s dump invalid byte %q at 0x%04x: %w", name, f, cur, err)
			}
			idx := cur - int(baseAddr)
			out[idx] = byte(v)
			seen[idx] = true
		}
	}
	for i, ok := range seen {
		if !ok {
			return fmt.Errorf("%s dump missing byte at 0x%04x", name, int(baseAddr)+i)
		}
	}
	return nil
}

// parseUCSimOutput strictly parses uCsim's stdout from a script that steps, prints `dump iram 0x00 0xff`,
// `info reg`, and `dump xram 0x0000 0x00ff`. Every register and every byte of IRAM/XRAM must be present.
func parseUCSimOutput(raw string) (ucsimSnapshot, error) {
	var snap ucsimSnapshot

	stopMatches := reUCSimStopPC.FindAllStringSubmatchIndex(raw, -1)
	if len(stopMatches) == 0 {
		return snap, fmt.Errorf("missing Stop at PC line in ucsim output")
	}
	stepMatches := reUCSimStopStep.FindAllStringSubmatch(raw, -1)
	if len(stepMatches) != len(stopMatches) {
		return snap, fmt.Errorf("missing tick count on Stop at line in ucsim output (stops=%d steps=%d)", len(stopMatches), len(stepMatches))
	}
	var totalTicks uint64
	for _, m := range stepMatches {
		rawTicks := m[2]
		if rawTicks == "" {
			rawTicks = m[3]
		}
		ticks, err := strconv.ParseUint(rawTicks, 10, 64)
		if err != nil {
			return snap, fmt.Errorf("invalid tick count %q in ucsim output: %w", rawTicks, err)
		}
		totalTicks += ticks
	}
	snap.ticks = totalTicks
	snap.steps = len(stepMatches)

	lastStop := stopMatches[len(stopMatches)-1]
	pcVal, err := strconv.ParseUint(raw[lastStop[2]:lastStop[3]], 16, 16)
	if err != nil {
		return snap, fmt.Errorf("invalid PC in ucsim output: %w", err)
	}
	snap.pc = uint16(pcVal)

	tail := raw[lastStop[0]:]

	// Split the post-step dump region on the `R0 R1 R2` register blocks: the first follows `step`,
	// the last is emitted by `info reg`. IRAM dump lies between them; the final register snapshot
	// and XRAM dump lie after the last block.
	regBlocks := reUCSimRegBlock.FindAllStringIndex(tail, -1)
	if len(regBlocks) < 2 {
		return snap, fmt.Errorf("missing info reg separator between IRAM and XRAM dumps (found %d register blocks)", len(regBlocks))
	}
	iramSection := tail[regBlocks[0][1]:regBlocks[len(regBlocks)-1][0]]
	afterFinalReg := tail[regBlocks[len(regBlocks)-1][1]:]
	finalRegSection := afterFinalReg
	xramSection := afterFinalReg
	if firstDump := reUCSimDump.FindStringIndex(afterFinalReg); firstDump != nil {
		finalRegSection = afterFinalReg[:firstDump[0]]
		xramSection = afterFinalReg[firstDump[0]:]
	}

	a, err := parseHexField(reUCSimRegA, finalRegSection, "ACC", 8)
	if err != nil {
		return snap, err
	}
	b, err := parseHexField(reUCSimRegB, finalRegSection, "B", 8)
	if err != nil {
		return snap, err
	}
	sp, err := parseHexField(reUCSimRegSP, finalRegSection, "SP", 8)
	if err != nil {
		return snap, err
	}
	psw, err := parseHexField(reUCSimRegPSW, finalRegSection, "PSW", 8)
	if err != nil {
		return snap, err
	}
	snap.a, snap.b, snap.sp, snap.psw = byte(a), byte(b), byte(sp), byte(psw)

	if reUCSimDPTR0.MatchString(finalRegSection) {
		dptr0, err := parseHexField(reUCSimDPTR0, finalRegSection, "DPTR0", 16)
		if err != nil {
			return snap, err
		}
		dptr1, err := parseHexField(reUCSimDPTR1, finalRegSection, "DPTR1", 16)
		if err != nil {
			return snap, err
		}
		a0 := reUCSimDPTR0Active.MatchString(finalRegSection)
		a1 := reUCSimDPTR1Active.MatchString(finalRegSection)
		if a0 == a1 {
			return snap, fmt.Errorf("missing or ambiguous active DPTR marker in final ucsim register block")
		}
		snap.hasDualDPTR = true
		snap.dptr0 = uint16(dptr0)
		snap.dptr1 = uint16(dptr1)
		if a0 {
			snap.dptr = snap.dptr0
		} else {
			snap.dptr = snap.dptr1
		}
	} else {
		dptr, err := parseHexField(reUCSimDPTR, finalRegSection, "DPTR", 16)
		if err != nil {
			return snap, err
		}
		snap.dptr = uint16(dptr)
		snap.dptr0 = snap.dptr
	}

	if err := parseUCSimDumpSection("iram", iramSection, 0x00, snap.iram[:]); err != nil {
		return snap, err
	}
	if err := parseUCSimDumpSection("xram", xramSection, 0x0000, snap.xdata[:]); err != nil {
		return snap, err
	}
	return snap, nil
}

func formatSyntheticDump(baseAddr uint16, addrWidth int, data []byte) string {
	var b strings.Builder
	for off := 0; off < len(data); off += 16 {
		chunk := data[off:min(off+16, len(data))]
		fmt.Fprintf(&b, "0x%0*x", addrWidth, baseAddr+uint16(off))
		for _, v := range chunk {
			fmt.Fprintf(&b, " %02x", v)
		}
		b.WriteString("  ................\n")
	}
	return b.String()
}

func TestUCSimIntelHexAndParser(t *testing.T) {
	data := []byte{0x74, 0x55, 0x24, 0x0A, 0xD4}
	ihx := encodeIntelHEX(0x0010, data)
	want := ":050010007455240AD420\n:00000001FF\n"
	if ihx != want {
		t.Fatalf("encodeIntelHEX mismatch:\ngot:  %q\nwant: %q", ihx, want)
	}

	var wantIRAM [256]byte
	var wantXRAM [256]byte
	for i := range 256 {
		wantIRAM[i] = byte(i ^ 0xA5)
		wantXRAM[i] = byte(i + 0x11)
	}

	regBlock := strings.Join([]string{
		"     R0 R1 R2 R3 R4 R5 R6 R7",
		"     41 58 fc c9 8b bc 95 6b",
		"@R0 76 v  ACC= 0x65 101 e  B= 0x02",
		"@R1 73 s  PSW= 0x41 CY=0 AC=1 OV=0 P=1",
		"SP 0x80 -> 41",
		"   DPTR= 0x1234 @DPTR= 0x83 131 .",
	}, "\n")
	iramDump := formatSyntheticDump(0x00, 2, wantIRAM[:])
	xramDump := formatSyntheticDump(0x0000, 4, wantXRAM[:])
	sample := "Stop at 0x000015: (109) stepped 12 ticks\n" + regBlock + "\n" + iramDump + regBlock + "\n" + xramDump

	snap, err := parseUCSimOutput(sample)
	if err != nil {
		t.Fatalf("parseUCSimOutput valid input: %v", err)
	}
	if snap.pc != 0x0015 || snap.steps != 1 || snap.ticks != 12 || snap.a != 0x65 || snap.b != 0x02 || snap.sp != 0x80 || snap.psw != 0x41 || snap.dptr != 0x1234 || snap.hasDualDPTR {
		t.Fatalf("unexpected registers: %+v", snap)
	}
	if snap.iram != wantIRAM {
		t.Fatal("parsed IRAM mismatch")
	}
	if snap.xdata != wantXRAM {
		t.Fatal("parsed XRAM mismatch")
	}

	regBlockEarlier := strings.Join([]string{
		"     R0 R1 R2 R3 R4 R5 R6 R7",
		"     41 58 fc c9 8b bc 95 6b",
		"@R0 76 v  ACC= 0x11  17 .  B= 0x22",
		"@R1 73 s  PSW= 0x33 CY=0 AC=0 OV=0 P=0",
		"SP 0x44 -> 41",
		"   DPTR= 0x5678 @DPTR= 0x83 131 .",
	}, "\n")
	sampleDistinct := "Stop at 0x000010: (109) stepped 8 ticks\nStop at 0x000012: (108) F 0x000012\nSimulated 4 ticks (3.617e-07 sec)\nStop at 0x000015: (109) stepped 12 ticks\n" + regBlockEarlier + "\n" + iramDump + regBlock + "\n" + xramDump
	snapDistinct, err := parseUCSimOutput(sampleDistinct)
	if err != nil {
		t.Fatalf("parseUCSimOutput distinct register blocks: %v", err)
	}
	if snapDistinct.steps != 3 || snapDistinct.ticks != 24 || snapDistinct.a != 0x65 || snapDistinct.b != 0x02 || snapDistinct.sp != 0x80 || snapDistinct.psw != 0x41 || snapDistinct.dptr != 0x1234 {
		t.Fatalf("expected final block registers and summed ticks, got: %+v", snapDistinct)
	}

	dualBlock0 := strings.Join([]string{
		"     R0 R1 R2 R3 R4 R5 R6 R7",
		"     41 58 fc c9 8b bc 95 6b",
		"@R0 76 v  ACC= 0x65 101 e  B= 0x02",
		"@R1 73 s  PSW= 0x41 CY=0 AC=1 OV=0 P=1",
		"SP 0x80 -> 41",
		"  *DPTR0= 0x1234 @DPTR0= 0x83 131 .",
		"   DPTR1= 0x5678 @DPTR1= 0x99 153 .",
	}, "\n")
	dualBlock1 := strings.Replace(strings.Replace(dualBlock0, "*DPTR0=", " DPTR0=", 1), " DPTR1=", "*DPTR1=", 1)
	snapDual0, err := parseUCSimOutput("Stop at 0x000015: (109) stepped 12 ticks\n" + dualBlock0 + "\n" + iramDump + dualBlock0 + "\n" + xramDump)
	if err != nil {
		t.Fatalf("parseUCSimOutput dual DPTR0: %v", err)
	}
	if !snapDual0.hasDualDPTR || snapDual0.dptr != 0x1234 || snapDual0.dptr0 != 0x1234 || snapDual0.dptr1 != 0x5678 {
		t.Fatalf("unexpected dual DPTR0 snapshot: %+v", snapDual0)
	}
	snapDual1, err := parseUCSimOutput("Stop at 0x000015: (109) stepped 12 ticks\n" + dualBlock1 + "\n" + iramDump + dualBlock1 + "\n" + xramDump)
	if err != nil {
		t.Fatalf("parseUCSimOutput dual DPTR1: %v", err)
	}
	if !snapDual1.hasDualDPTR || snapDual1.dptr != 0x5678 || snapDual1.dptr0 != 0x1234 || snapDual1.dptr1 != 0x5678 {
		t.Fatalf("unexpected dual DPTR1 snapshot: %+v", snapDual1)
	}

	// Negative cases: missing/out-of-range PC or registers, missing final-block registers,
	// missing separator, or truncated dumps must fail strictly.
	replaceFinal := func(old, new string) string {
		return "Stop at 0x000015: (109) stepped 12 ticks\n" + regBlock + "\n" + iramDump + strings.Replace(regBlock, old, new, 1) + "\n" + xramDump
	}
	replaceFinalDual := func(old, new string) string {
		return "Stop at 0x000015: (109) stepped 12 ticks\n" + dualBlock0 + "\n" + iramDump + strings.Replace(dualBlock0, old, new, 1) + "\n" + xramDump
	}
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"missing_pc", regBlock + "\n" + iramDump + regBlock + "\n" + xramDump},
		{"missing_ticks", strings.Replace(sample, "stepped 12 ticks", "stopped", 1)},
		{"out_of_range_pc", strings.Replace(sample, "Stop at 0x000015:", "Stop at 0x010000:", 1)},
		{"missing_acc", strings.ReplaceAll(sample, "ACC= 0x65", "XXX= 0x65")},
		{"missing_b", strings.ReplaceAll(sample, "B= 0x02", "Y= 0x02")},
		{"missing_sp", strings.ReplaceAll(sample, "SP 0x80", "XX 0x80")},
		{"missing_psw", strings.ReplaceAll(sample, "PSW= 0x41", "ZZZ= 0x41")},
		{"missing_dptr", strings.ReplaceAll(sample, "DPTR= 0x1234", "DDDD= 0x1234")},
		{"out_of_range_acc", replaceFinal("ACC= 0x65", "ACC= 0x165")},
		{"out_of_range_b", replaceFinal("B= 0x02", "B= 0x102")},
		{"out_of_range_sp", replaceFinal("SP 0x80", "SP 0x180")},
		{"out_of_range_psw", replaceFinal("PSW= 0x41", "PSW= 0x141")},
		{"out_of_range_dptr", replaceFinal("DPTR= 0x1234", "DPTR= 0x11234")},
		{"missing_acc_in_final_block", replaceFinal("ACC= 0x65", "XXX= 0x65")},
		{"missing_b_in_final_block", replaceFinal("B= 0x02", "Y= 0x02")},
		{"missing_sp_in_final_block", replaceFinal("SP 0x80", "XX 0x80")},
		{"missing_psw_in_final_block", replaceFinal("PSW= 0x41", "ZZZ= 0x41")},
		{"missing_dptr_in_final_block", replaceFinal("DPTR= 0x1234", "DDDD= 0x1234")},
		{"missing_dptr1", replaceFinalDual("DPTR1= 0x5678", "XXXX1= 0x5678")},
		{"out_of_range_dptr1", replaceFinalDual("DPTR1= 0x5678", "DPTR1= 0x15678")},
		{"missing_active_dptr_marker", replaceFinalDual("*DPTR0=", " DPTR0=")},
		{"both_dptrs_marked_active", replaceFinalDual(" DPTR1=", "*DPTR1=")},
		{"missing_separator", "Stop at 0x000015: (109) stepped 12 ticks\n" + regBlock + "\n" + iramDump + xramDump},
		{"truncated_iram", "Stop at 0x000015: (109) stepped 12 ticks\n" + regBlock + "\n" + formatSyntheticDump(0x00, 2, wantIRAM[:240]) + regBlock + "\n" + xramDump},
		{"truncated_xram", "Stop at 0x000015: (109) stepped 12 ticks\n" + regBlock + "\n" + iramDump + regBlock + "\n" + formatSyntheticDump(0x0000, 4, wantXRAM[:16])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseUCSimOutput(tc.raw); err == nil {
				t.Fatalf("%s: expected error on incomplete ucsim output, got nil", tc.name)
			}
		})
	}
}

func findUCSimBinary() string {
	if p := os.Getenv("RTL51_UCSIM_BIN"); p != "" {
		return p
	}
	for _, name := range []string{"ucsim_51", "s51"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

type ucsimInit struct {
	pc    uint16
	a     byte
	b     byte
	sp    byte
	psw   byte
	dptr0 uint16
	dptr1 uint16
	dps   byte
	ckcon byte
	iram  [256]byte
	xdata [256]byte
	steps int
}

// ds320TickDelta returns the known cycle difference (in 4-clock ticks) between uCsim DS320
// and Synopsys DW8051. On all 253 other defined opcodes (including stretched MOVX), DS320 matches DW8051.
func ds320TickDelta(op byte) int64 {
	if op == 0x84 || op == 0xA4 { // DIV AB, MUL AB: DS320 7 cycles (28 ticks) vs DW8051 5 cycles (20 ticks)
		return 8
	}
	return 0
}

func isUCSimCompatibleSFR(addr byte, isWrite bool) bool {
	switch addr {
	case SFR_ACC, SFR_B, SFR_SP,
		SFR_DPL, SFR_DPH, SFR_DPL1, SFR_DPH1,
		SFR_P0, SFR_P1, SFR_P3,
		SFR_CKCON, SFR_PSBANK:
		return true
	case SFR_PSW:
		// uCsim leaves PSW.0 writable on direct byte writes; DW8051 recomputes parity from ACC.
		return !isWrite
	}
	return false
}

func touchesUCSimIncompatibleSFR(rom *[65536]byte, pc uint16) bool {
	op := rom[pc]
	switch op {
	case 0x05, 0x15, 0x42, 0x43, 0x52, 0x53, 0x62, 0x63, 0x75,
		0x86, 0x87, 0x88, 0x89, 0x8A, 0x8B, 0x8C, 0x8D, 0x8E, 0x8F,
		0xC5, 0xD0, 0xD5, 0xF5:
		addr := rom[pc+1]
		return addr >= 0x80 && !isUCSimCompatibleSFR(addr, true)
	case 0x25, 0x35, 0x45, 0x55, 0x65, 0x95,
		0xA6, 0xA7, 0xA8, 0xA9, 0xAA, 0xAB, 0xAC, 0xAD, 0xAE, 0xAF,
		0xB5, 0xC0, 0xE5:
		addr := rom[pc+1]
		return addr >= 0x80 && !isUCSimCompatibleSFR(addr, false)
	case 0x85: // MOV dst, src
		src := rom[pc+1]
		dst := rom[pc+2]
		return (src >= 0x80 && !isUCSimCompatibleSFR(src, false)) ||
			(dst >= 0x80 && !isUCSimCompatibleSFR(dst, true))
	case 0x10, 0x92, 0xB2, 0xC2, 0xD2:
		b := rom[pc+1]
		return b == 0xD0 || (b >= 0x80 && !isUCSimCompatibleSFR(b&0xF8, false))
	case 0x20, 0x30, 0x72, 0x82, 0xA0, 0xA2, 0xB0:
		b := rom[pc+1]
		return b >= 0x80 && !isUCSimCompatibleSFR(b&0xF8, false)
	}
	return false
}

func runUCSimCase(t *testing.T, bin string, rom *[65536]byte, init ucsimInit) (ucsimSnapshot, error) {
	t.Helper()
	dir := t.TempDir()
	ihxPath := filepath.Join(dir, "prog.ihx")
	if err := os.WriteFile(ihxPath, []byte(encodeIntelHEX(0, rom[:0x1000])), 0o600); err != nil {
		return ucsimSnapshot{}, err
	}

	var script strings.Builder
	// Match rtl51's zero-initialized ROM beyond the 4 KB image and XRAM beyond the first 256 bytes.
	script.WriteString("fill rom 0x1000 0xffff 0x00\n")
	script.WriteString("fill xram 0x0000 0xffff 0x00\n")
	fmt.Fprintf(&script, "set mem sfr 0x81 0x%02x\n", init.sp)
	fmt.Fprintf(&script, "set mem sfr 0xF0 0x%02x\n", init.b)
	// Write PSW before ACC so uCsim's PSW.0 reflects ACC parity.
	fmt.Fprintf(&script, "set mem sfr 0xD0 0x%02x\n", init.psw)
	fmt.Fprintf(&script, "set mem sfr 0xE0 0x%02x\n", init.a)
	fmt.Fprintf(&script, "set mem sfr 0x82 0x%02x\n", byte(init.dptr0))
	fmt.Fprintf(&script, "set mem sfr 0x83 0x%02x\n", byte(init.dptr0>>8))
	fmt.Fprintf(&script, "set mem sfr 0x84 0x%02x\n", byte(init.dptr1))
	fmt.Fprintf(&script, "set mem sfr 0x85 0x%02x\n", byte(init.dptr1>>8))
	fmt.Fprintf(&script, "set mem sfr 0x86 0x%02x\n", init.dps)
	fmt.Fprintf(&script, "set mem sfr 0x8E 0x%02x\n", init.ckcon)
	// Synchronize P2 = MPAGE (0x00) so DS320 MOVX @Ri matches DW8051 MPAGE=0x00.
	script.WriteString("set mem sfr 0xA0 0x00\n")
	script.WriteString("set mem sfr 0x96 0x01\n")
	// uCsim initializes IRAM and XRAM with non-zero bytes, so write all 256 entries explicitly.
	for i := range 256 {
		fmt.Fprintf(&script, "set mem iram 0x%02x 0x%02x\n", i, init.iram[i])
	}
	for i := range 256 {
		fmt.Fprintf(&script, "set mem xram 0x%04x 0x%02x\n", i, init.xdata[i])
	}
	fmt.Fprintf(&script, "pc 0x%04x\n", init.pc)
	for range init.steps {
		script.WriteString("step\n")
	}
	script.WriteString("dump iram 0x00 0xff\n")
	script.WriteString("info reg\n")
	script.WriteString("dump xram 0x0000 0x00ff\n")
	script.WriteString("quit\n")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-t", "DS320", ihxPath)
	cmd.Stdin = strings.NewReader(script.String())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return ucsimSnapshot{}, fmt.Errorf("ucsim failed: %w\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	snap, err := parseUCSimOutput(stdout.String())
	if err != nil {
		return ucsimSnapshot{}, fmt.Errorf("%w\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	return snap, nil
}

func assertUCSimMatchesCPU(t *testing.T, uc ucsimSnapshot, cpu *CPU, wantSteps int, wantTicks uint64) {
	t.Helper()
	if uc.steps != wantSteps {
		t.Fatalf("step count mismatch: rtl51=%d ucsim=%d", wantSteps, uc.steps)
	}
	if uc.ticks != wantTicks {
		t.Fatalf("tick count mismatch: want=%d (rtl51 cycles=%d) ucsim=%d", wantTicks, cpu.Cycles, uc.ticks)
	}
	if cpu.PC != uc.pc || cpu.A() != uc.a || cpu.B() != uc.b || cpu.SP() != uc.sp || cpu.DPTR() != uc.dptr {
		t.Fatalf("reg mismatch:\n  rtl51: PC=0x%04X A=0x%02X B=0x%02X SP=0x%02X DPTR=0x%04X PSW=0x%02X\n  ucsim: PC=0x%04X A=0x%02X B=0x%02X SP=0x%02X DPTR=0x%04X PSW=0x%02X",
			cpu.PC, cpu.A(), cpu.B(), cpu.SP(), cpu.DPTR(), cpu.PSW(),
			uc.pc, uc.a, uc.b, uc.sp, uc.dptr, uc.psw)
	}
	if uc.hasDualDPTR {
		cpuDPTR0 := uint16(cpu.RawSFR(SFR_DPL)) | (uint16(cpu.RawSFR(SFR_DPH)) << 8)
		cpuDPTR1 := uint16(cpu.RawSFR(SFR_DPL1)) | (uint16(cpu.RawSFR(SFR_DPH1)) << 8)
		if cpuDPTR0 != uc.dptr0 || cpuDPTR1 != uc.dptr1 {
			t.Fatalf("dual DPTR mismatch:\n  rtl51: DPTR0=0x%04X DPTR1=0x%04X\n  ucsim: DPTR0=0x%04X DPTR1=0x%04X",
				cpuDPTR0, cpuDPTR1, uc.dptr0, uc.dptr1)
		}
	}
	if cpu.PSW() != uc.psw {
		t.Fatalf("PSW mismatch: rtl51=0x%02X ucsim=0x%02X", cpu.PSW(), uc.psw)
	}
	if cpu.IRAM != uc.iram {
		for i := range 256 {
			if cpu.IRAM[i] != uc.iram[i] {
				t.Fatalf("IRAM[0x%02X] mismatch: rtl51=0x%02X ucsim=0x%02X", i, cpu.IRAM[i], uc.iram[i])
			}
		}
	}
	if !bytes.Equal(cpu.XDATA[:256], uc.xdata[:]) {
		for i := range 256 {
			if cpu.XDATA[i] != uc.xdata[i] {
				t.Fatalf("XDATA[0x%02X] mismatch: rtl51=0x%02X ucsim=0x%02X", i, cpu.XDATA[i], uc.xdata[i])
			}
		}
	}
}

func TestDifferentialAgainstUCSim(t *testing.T) {
	bin := findUCSimBinary()
	if bin == "" {
		const msg = "ucsim_51 / s51 not found in PATH; install SDCC (`brew install sdcc` or `apt install sdcc-ucsim`) or set RTL51_UCSIM_BIN to run external differential tests"
		if os.Getenv("CI") != "" || os.Getenv("RTL51_REQUIRE_UCSIM") != "" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}

	type ucCase struct {
		name string
		code []byte
		init ucsimInit
	}

	cases := []ucCase{
		{
			name: "ADDC_SUBB_overflow",
			code: []byte{0x34, 0x01, 0x34, 0x80, 0x94, 0x01, 0x94, 0x80},
			init: ucsimInit{a: 0x7F, psw: PSW_CY, ckcon: ckconReset, steps: 4},
		},
		{
			name: "DA_A_0xFA_and_0x99_AC",
			code: []byte{0xD4, 0x74, 0x99, 0xD2, 0xD6, 0xD4},
			init: ucsimInit{a: 0xFA, ckcon: ckconReset, steps: 4},
		},
		{
			name: "DirectVsIndirect_Above0x7F",
			code: []byte{0x78, 0x90, 0x76, 0x42, 0x75, 0x90, 0x55, 0xE6},
			init: ucsimInit{sp: 0x7F, ckcon: ckconReset, steps: 4},
		},
		{
			name: "MOVC_and_MOVX_MPAGE0",
			code: []byte{0x90, 0x00, 0x20, 0xE4, 0x93, 0x78, 0x10, 0xF2, 0xE2},
			init: ucsimInit{ckcon: ckconReset, steps: 5},
		},
		{
			name: "Stack_Wrap_0xFF_to_0x00",
			code: []byte{0x75, 0x40, 0xAB, 0xC0, 0x40, 0xD0, 0x41},
			init: ucsimInit{sp: 0xFF, ckcon: ckconReset, steps: 3},
		},
		{
			name: "AJMP_page_boundary",
			code: []byte{0x01, 0x34},
			init: ucsimInit{pc: 0x07FE, ckcon: ckconReset, steps: 1},
		},
		{
			name: "DualDPTR_And_CKCON_Stretch",
			code: []byte{0x90, 0x00, 0x30, 0xF0, 0xE4, 0xE0},
			init: ucsimInit{a: 0x7E, dptr0: 0x0123, dptr1: 0x0456, dps: 1, ckcon: 5, steps: 4},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rom := new([65536]byte)
			copy(rom[tc.init.pc:], tc.code)
			rom[0x0020] = 0x7C

			init := tc.init
			init.psw = (init.psw &^ PSW_P) | byte(bits.OnesCount8(init.a)&1)

			cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
			cpu.PC = init.pc
			cpu.SetRawSFR(SFR_SP, init.sp)
			cpu.SetRawSFR(SFR_ACC, init.a)
			cpu.SetRawSFR(SFR_B, init.b)
			cpu.SetRawSFR(SFR_PSW, init.psw)
			cpu.SetRawSFR(SFR_DPL, byte(init.dptr0))
			cpu.SetRawSFR(SFR_DPH, byte(init.dptr0>>8))
			cpu.SetRawSFR(SFR_DPL1, byte(init.dptr1))
			cpu.SetRawSFR(SFR_DPH1, byte(init.dptr1>>8))
			cpu.SetRawSFR(SFR_DPS, init.dps)
			cpu.SetRawSFR(SFR_CKCON, init.ckcon)
			cpu.SetRawSFR(SFR_P2, 0x00)
			cpu.SetRawSFR(SFR_MPAGE, 0x00)
			cpu.SetRawSFR(SFR_PSBANK, 0x01)
			cpu.IRAM = init.iram
			copy(cpu.XDATA[:256], init.xdata[:])

			var wantTicks uint64
			for range init.steps {
				op := rom[cpu.PC]
				cyc := cpu.Step()
				wantTicks = uint64(int64(wantTicks+uint64(cyc)*4) + ds320TickDelta(op))
			}

			uc, err := runUCSimCase(t, bin, rom, init)
			if err != nil {
				t.Fatalf("ucsim run failed: %v", err)
			}
			assertUCSimMatchesCPU(t, uc, cpu, init.steps, wantTicks)
		})
	}

	// Reuse TestDifferentialRandomPrograms's aligned generator across all 255 defined opcodes.
	numRandom := 24
	if testing.Short() {
		numRandom = 12
	}
	const stepsPerProgram = 64
	const progRegion = 2048

	cfg := randomProgConfig{
		region: progRegion,
		safeSFRs: []byte{
			SFR_ACC, SFR_B, SFR_SP,
			SFR_DPL, SFR_DPH, SFR_DPL1, SFR_DPH1,
			SFR_P0, SFR_P1, SFR_P3,
			SFR_CKCON, SFR_PSBANK,
		},
		safeBitSFRs: []byte{SFR_P0, SFR_P1, SFR_P3, SFR_PSW, SFR_ACC, SFR_B},
		forbidPSW0:  true,
		forbidA5:    true,
	}

	rng := rand.New(rand.NewPCG(0x8052_0001, 0x5151_BEEF))
	totalRandomSteps := 0
	for i := range numRandom {
		t.Run(fmt.Sprintf("random_ds320_%d", i), func(t *testing.T) {
			rom := new([65536]byte)
			instPCs := generateAlignedRandomProgram(rng, rom, cfg)

			var init ucsimInit
			init.pc = instPCs[rng.IntN(len(instPCs)-1)]
			init.a = byte(rng.IntN(256))
			init.b = byte(rng.IntN(256))
			init.sp = byte(rng.IntN(256))
			init.psw = (byte(rng.IntN(256)) &^ PSW_P) | byte(bits.OnesCount8(init.a)&1)
			init.dptr0 = (uint16(rng.IntN(8)) << 8) | uint16(rng.IntN(256))
			init.dptr1 = (uint16(rng.IntN(8)) << 8) | uint16(rng.IntN(256))
			init.dps = 0
			init.ckcon = byte(rng.IntN(8))
			for j := range 256 {
				init.iram[j] = byte(rng.IntN(256))
				init.xdata[j] = byte(rng.IntN(256))
			}

			cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
			cpu.PC = init.pc
			cpu.SetRawSFR(SFR_SP, init.sp)
			cpu.SetRawSFR(SFR_ACC, init.a)
			cpu.SetRawSFR(SFR_B, init.b)
			cpu.SetRawSFR(SFR_PSW, init.psw)
			cpu.SetRawSFR(SFR_DPL, byte(init.dptr0))
			cpu.SetRawSFR(SFR_DPH, byte(init.dptr0>>8))
			cpu.SetRawSFR(SFR_DPL1, byte(init.dptr1))
			cpu.SetRawSFR(SFR_DPH1, byte(init.dptr1>>8))
			cpu.SetRawSFR(SFR_DPS, init.dps)
			cpu.SetRawSFR(SFR_CKCON, init.ckcon)
			cpu.SetRawSFR(SFR_P2, 0x00)
			cpu.SetRawSFR(SFR_MPAGE, 0x00)
			cpu.SetRawSFR(SFR_PSBANK, 0x01)
			cpu.IRAM = init.iram
			copy(cpu.XDATA[:256], init.xdata[:])

			var executedSteps int
			var wantTicks uint64
			for range stepsPerProgram {
				op := rom[cpu.PC]
				if op == 0xA5 || (op == 0x84 && cpu.B() == 0) || touchesUCSimIncompatibleSFR(rom, cpu.PC) {
					break
				}
				cyc := cpu.Step()
				wantTicks = uint64(int64(wantTicks+uint64(cyc)*4) + ds320TickDelta(op))
				executedSteps++
			}
			if executedSteps == 0 {
				t.Skip("first instruction incompatible with uCsim DS320")
			}
			init.steps = executedSteps
			totalRandomSteps += executedSteps

			uc, err := runUCSimCase(t, bin, rom, init)
			if err != nil {
				t.Fatalf("ucsim run failed: %v", err)
			}
			assertUCSimMatchesCPU(t, uc, cpu, executedSteps, wantTicks)
		})
	}
	if totalRandomSteps < numRandom*stepsPerProgram/2 {
		t.Fatalf("too few executed random DS320 steps: got=%d want>=%d", totalRandomSteps, numRandom*stepsPerProgram/2)
	}
}
