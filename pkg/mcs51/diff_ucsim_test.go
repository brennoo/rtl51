package mcs51

import (
	"bytes"
	"context"
	"fmt"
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
	pc    uint16
	a     byte
	b     byte
	sp    byte
	psw   byte
	dptr  uint16
	iram  [256]byte
	xdata [256]byte
}

var (
	reUCSimStopPC   = regexp.MustCompile(`Stop at 0x([0-9a-fA-F]+):`)
	reUCSimRegA     = regexp.MustCompile(`\bACC=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimRegB     = regexp.MustCompile(`\bB=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimRegSP    = regexp.MustCompile(`\bSP\s+(?:=\s*)?0x([0-9a-fA-F]+)\b`)
	reUCSimRegPSW   = regexp.MustCompile(`\bPSW=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimDPTR     = regexp.MustCompile(`(?:^|\s)DPTR=\s*0x([0-9a-fA-F]+)\b`)
	reUCSimRegBlock = regexp.MustCompile(`(?m)^\s*R0 R1 R2 R3 R4 R5 R6 R7\s*$`)
	reUCSimDump     = regexp.MustCompile(`(?m)^0x([0-9a-fA-F]{2,4})\s+((?:[0-9a-fA-F]{2}(?:[ \t]+|$)){1,16})`)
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
	dptr, err := parseHexField(reUCSimDPTR, finalRegSection, "DPTR", 16)
	if err != nil {
		return snap, err
	}
	snap.a, snap.b, snap.sp, snap.psw, snap.dptr = byte(a), byte(b), byte(sp), byte(psw), uint16(dptr)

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
	if snap.pc != 0x0015 || snap.a != 0x65 || snap.b != 0x02 || snap.sp != 0x80 || snap.psw != 0x41 || snap.dptr != 0x1234 {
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
	sampleDistinct := "Stop at 0x000015: (109) stepped 12 ticks\n" + regBlockEarlier + "\n" + iramDump + regBlock + "\n" + xramDump
	snapDistinct, err := parseUCSimOutput(sampleDistinct)
	if err != nil {
		t.Fatalf("parseUCSimOutput distinct register blocks: %v", err)
	}
	if snapDistinct.a != 0x65 || snapDistinct.b != 0x02 || snapDistinct.sp != 0x80 || snapDistinct.psw != 0x41 || snapDistinct.dptr != 0x1234 {
		t.Fatalf("expected final block registers, got: %+v", snapDistinct)
	}

	// Negative cases: missing/out-of-range PC or registers, missing final-block registers,
	// missing separator, or truncated dumps must fail strictly.
	replaceFinal := func(old, new string) string {
		return "Stop at 0x000015: (109) stepped 12 ticks\n" + regBlock + "\n" + iramDump + strings.Replace(regBlock, old, new, 1) + "\n" + xramDump
	}
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"missing_pc", regBlock + "\n" + iramDump + regBlock + "\n" + xramDump},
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

func runUCSimCase(t *testing.T, bin string, rom *[65536]byte, initSP, initA, initB, initPSW byte, initDPTR uint16, initIRAM [256]byte, initXDATA [256]byte, initPC uint16, steps int) (ucsimSnapshot, error) {
	t.Helper()
	dir := t.TempDir()
	ihxPath := filepath.Join(dir, "prog.ihx")
	if err := os.WriteFile(ihxPath, []byte(encodeIntelHEX(0, rom[:0x1000])), 0o600); err != nil {
		return ucsimSnapshot{}, err
	}

	var script strings.Builder
	fmt.Fprintf(&script, "set mem sfr 0x81 0x%02x\n", initSP)
	fmt.Fprintf(&script, "set mem sfr 0xE0 0x%02x\n", initA)
	fmt.Fprintf(&script, "set mem sfr 0xF0 0x%02x\n", initB)
	fmt.Fprintf(&script, "set mem sfr 0xD0 0x%02x\n", initPSW)
	fmt.Fprintf(&script, "set mem sfr 0x82 0x%02x\n", byte(initDPTR))
	fmt.Fprintf(&script, "set mem sfr 0x83 0x%02x\n", byte(initDPTR>>8))
	// Synchronize P2 = MPAGE (0x00) so classic 8052 MOVX @Ri matches DW8051 MPAGE=0x00.
	script.WriteString("set mem sfr 0xA0 0x00\n")
	// uCsim initializes IRAM and XRAM with non-zero bytes, so write all 256 entries explicitly.
	for i := range 256 {
		fmt.Fprintf(&script, "set mem iram 0x%02x 0x%02x\n", i, initIRAM[i])
	}
	for i := range 256 {
		fmt.Fprintf(&script, "set mem xram 0x%04x 0x%02x\n", i, initXDATA[i])
	}
	fmt.Fprintf(&script, "pc 0x%04x\n", initPC)
	for range steps {
		script.WriteString("step\n")
	}
	script.WriteString("dump iram 0x00 0xff\n")
	script.WriteString("info reg\n")
	script.WriteString("dump xram 0x0000 0x00ff\n")
	script.WriteString("quit\n")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-t", "52", ihxPath)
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
		name     string
		code     []byte
		pc       uint16
		a, b, sp byte
		psw      byte
		dptr     uint16
		iram     [256]byte
		xdata    [256]byte
		steps    int
	}

	cases := []ucCase{
		{
			name:  "ADDC_SUBB_overflow",
			code:  []byte{0x34, 0x01, 0x34, 0x80, 0x94, 0x01, 0x94, 0x80},
			a:     0x7F,
			psw:   PSW_CY,
			steps: 4,
		},
		{
			name:  "DA_A_0xFA_and_0x99_AC",
			code:  []byte{0xD4, 0x74, 0x99, 0xD2, 0xD6, 0xD4},
			a:     0xFA,
			psw:   0x00,
			steps: 4,
		},
		{
			name:  "DirectVsIndirect_Above0x7F",
			code:  []byte{0x78, 0x90, 0x76, 0x42, 0x75, 0x90, 0x55, 0xE6},
			sp:    0x7F,
			steps: 4,
		},
		{
			name:  "MOVC_and_MOVX_MPAGE0",
			code:  []byte{0x90, 0x00, 0x20, 0xE4, 0x93, 0x78, 0x10, 0xF2, 0xE2},
			steps: 5,
		},
		{
			name:  "Stack_Wrap_0xFF_to_0x00",
			code:  []byte{0x75, 0x40, 0xAB, 0xC0, 0x40, 0xD0, 0x41},
			sp:    0xFF,
			steps: 3,
		},
		{
			name:  "AJMP_page_boundary",
			code:  []byte{0x01, 0x34},
			pc:    0x07FE,
			steps: 1,
		},
	}

	// Add a small seeded batch of random 8052-compatible instruction sequences.
	rng := rand.New(rand.NewPCG(0x8052_0001, 0x5151_BEEF))
	aluOps := []byte{0x03, 0x04, 0x13, 0x14, 0x23, 0x24, 0x33, 0x34, 0x44, 0x54, 0x64, 0x74, 0x94, 0xC4, 0xD4, 0xE4, 0xF4}
	for i := range 10 {
		var prog []byte
		for range 8 {
			op := aluOps[rng.IntN(len(aluOps))]
			prog = append(prog, op)
			if InstructionLen(op) == 2 {
				prog = append(prog, byte(rng.IntN(256)))
			}
		}
		cases = append(cases, ucCase{
			name:  fmt.Sprintf("random_8052_%d", i),
			code:  prog,
			a:     byte(rng.IntN(256)),
			b:     byte(rng.IntN(256)),
			psw:   byte(rng.IntN(256)) & (PSW_CY | PSW_AC | PSW_OV | PSW_F0 | PSW_RS1 | PSW_RS0),
			sp:    0x07,
			steps: 8,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rom := new([65536]byte)
			copy(rom[tc.pc:], tc.code)
			rom[0x0020] = 0x7C

			uc, err := runUCSimCase(t, bin, rom, tc.sp, tc.a, tc.b, tc.psw, tc.dptr, tc.iram, tc.xdata, tc.pc, tc.steps)
			if err != nil {
				t.Fatalf("ucsim run failed: %v", err)
			}

			cpu := NewCPU(func(pc uint16) byte { return rom[pc] })
			cpu.PC = tc.pc
			cpu.SetRawSFR(SFR_SP, tc.sp)
			cpu.SetRawSFR(SFR_ACC, tc.a)
			cpu.SetRawSFR(SFR_B, tc.b)
			cpu.SetRawSFR(SFR_PSW, tc.psw)
			cpu.SetRawSFR(SFR_P2, 0x00)
			cpu.SetRawSFR(SFR_MPAGE, 0x00)
			cpu.SetDPTR(tc.dptr)
			cpu.IRAM = tc.iram
			copy(cpu.XDATA[:256], tc.xdata[:])
			for range tc.steps {
				cpu.Step()
			}

			if cpu.PC != uc.pc || cpu.A() != uc.a || cpu.B() != uc.b || cpu.SP() != uc.sp || cpu.DPTR() != uc.dptr {
				t.Fatalf("reg mismatch:\n  rtl51: PC=0x%04X A=0x%02X B=0x%02X SP=0x%02X DPTR=0x%04X PSW=0x%02X\n  ucsim: PC=0x%04X A=0x%02X B=0x%02X SP=0x%02X DPTR=0x%04X PSW=0x%02X",
					cpu.PC, cpu.A(), cpu.B(), cpu.SP(), cpu.DPTR(), cpu.PSW(),
					uc.pc, uc.a, uc.b, uc.sp, uc.dptr, uc.psw)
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
		})
	}
}
