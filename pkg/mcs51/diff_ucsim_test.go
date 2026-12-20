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
	reUCSimDump  = regexp.MustCompile(`(?m)^0x([0-9a-fA-F]{4})\s+((?:[0-9a-fA-F]{2}(?:[ \t]+|$)){1,16})`)
	reUCSimRegA  = regexp.MustCompile(`(?m)\bACC=\s*0x([0-9a-fA-F]+)|\bA\s*=\s*0x([0-9a-fA-F]+)`)
	reUCSimRegB  = regexp.MustCompile(`(?m)\bB\s*=\s*0x([0-9a-fA-F]+)`)
	reUCSimRegSP = regexp.MustCompile(`(?m)\bSP\s*=\s*0x([0-9a-fA-F]+)`)
	reUCSimPSW   = regexp.MustCompile(`(?m)\bPSW\s*=\s*0x([0-9a-fA-F]+)`)
	reUCSimDPTR  = regexp.MustCompile(`(?m)\bDPTR\s*=\s*0x([0-9a-fA-F]+)`)
	reUCSimPC    = regexp.MustCompile(`(?m)\bPC\s*=\s*0x([0-9a-fA-F]+)`)
)

func parseFirstHex(re *regexp.Regexp, s string) (uint64, bool) {
	m := re.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	for _, g := range m[1:] {
		if g != "" {
			v, err := strconv.ParseUint(g, 16, 64)
			return v, err == nil
		}
	}
	return 0, false
}

func parseUCSimDumpSection(section string, out []byte) {
	for _, m := range reUCSimDump.FindAllStringSubmatch(section, -1) {
		addr, err := strconv.ParseUint(m[1], 16, 16)
		if err != nil {
			continue
		}
		fields := strings.Fields(m[2])
		for i, f := range fields {
			if int(addr)+i >= len(out) {
				break
			}
			v, err := strconv.ParseUint(f, 16, 8)
			if err == nil {
				out[int(addr)+i] = byte(v)
			}
		}
	}
}

func parseUCSimOutput(raw string) (ucsimSnapshot, error) {
	var snap ucsimSnapshot
	v, ok := parseFirstHex(reUCSimPC, raw)
	if !ok {
		return snap, fmt.Errorf("missing PC in ucsim output")
	}
	snap.pc = uint16(v)
	if v, ok := parseFirstHex(reUCSimRegA, raw); ok {
		snap.a = byte(v)
	}
	if v, ok := parseFirstHex(reUCSimRegB, raw); ok {
		snap.b = byte(v)
	}
	if v, ok := parseFirstHex(reUCSimRegSP, raw); ok {
		snap.sp = byte(v)
	}
	if v, ok := parseFirstHex(reUCSimPSW, raw); ok {
		snap.psw = byte(v)
	}
	if v, ok := parseFirstHex(reUCSimDPTR, raw); ok {
		snap.dptr = uint16(v)
	}
	if _, after, found := strings.Cut(raw, "===IRAM==="); found {
		iramPart, xramPart, _ := strings.Cut(after, "===XRAM===")
		parseUCSimDumpSection(iramPart, snap.iram[:])
		parseUCSimDumpSection(xramPart, snap.xdata[:])
	}
	return snap, nil
}

func TestUCSimIntelHexAndParser(t *testing.T) {
	data := []byte{0x74, 0x55, 0x24, 0x0A, 0xD4}
	ihx := encodeIntelHEX(0x0010, data)
	want := ":050010007455240AD420\n:00000001FF\n"
	if ihx != want {
		t.Fatalf("encodeIntelHEX mismatch:\ngot:  %q\nwant: %q", ihx, want)
	}

	sample := strings.Join([]string{
		"PC=0x0015",
		"ACC= 0x65 101 e  B= 0x02   2 .  DPTR= 0x1234",
		"SP= 0x80 128 .  PSW= 0x41",
		"===IRAM===",
		"0x0000 01 02 03 04 05 06 07 08 09 0a 0b 0c 0d 0e 0f 10",
		"0x0080 aa bb cc dd ee ff 00 11 22 33 44 55 66 77 88 99",
		"===XRAM===",
		"0x0000 de ad be ef",
	}, "\n")
	snap, err := parseUCSimOutput(sample)
	if err != nil {
		t.Fatalf("parseUCSimOutput: %v", err)
	}
	if snap.pc != 0x0015 || snap.a != 0x65 || snap.b != 0x02 || snap.sp != 0x80 || snap.psw != 0x41 || snap.dptr != 0x1234 {
		t.Fatalf("unexpected registers: %+v", snap)
	}
	if snap.iram[0x00] != 0x01 || snap.iram[0x0F] != 0x10 || snap.iram[0x80] != 0xAA || snap.iram[0x8F] != 0x99 {
		t.Fatalf("unexpected IRAM parse: [00]=0x%02X [0F]=0x%02X [80]=0x%02X [8F]=0x%02X",
			snap.iram[0x00], snap.iram[0x0F], snap.iram[0x80], snap.iram[0x8F])
	}
	if snap.xdata[0] != 0xDE || snap.xdata[3] != 0xEF {
		t.Fatalf("unexpected XRAM parse: % X", snap.xdata[:4])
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
	for i := range 256 {
		if initIRAM[i] != 0 {
			fmt.Fprintf(&script, "set mem iram 0x%02x 0x%02x\n", i, initIRAM[i])
		}
	}
	for i := range 256 {
		if initXDATA[i] != 0 {
			fmt.Fprintf(&script, "set mem xram 0x%04x 0x%02x\n", i, initXDATA[i])
		}
	}
	fmt.Fprintf(&script, "pc 0x%04x\n", initPC)
	for range steps {
		script.WriteString("step\n")
	}
	script.WriteString("info reg\n")
	script.WriteString("expr \"===IRAM===\"\n")
	script.WriteString("dump iram 0x00 0xff\n")
	script.WriteString("expr \"===XRAM===\"\n")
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
		return ucsimSnapshot{}, fmt.Errorf("ucsim failed: %w\nstderr: %s", err, stderr.String())
	}
	return parseUCSimOutput(stdout.String())
}

func TestDifferentialAgainstUCSim(t *testing.T) {
	bin := findUCSimBinary()
	if bin == "" {
		t.Skip("ucsim_51 / s51 not found in PATH; install SDCC (`brew install sdcc`) or set RTL51_UCSIM_BIN to run external differential tests")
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
