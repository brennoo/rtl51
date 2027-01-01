package soc

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"sync"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func TestParseTraceMaskAndString(t *testing.T) {
	m, err := ParseTraceMask("reg, flash,phy")
	if err != nil {
		t.Fatalf("ParseTraceMask: %v", err)
	}
	if m != (TraceReg|TraceFlash|TracePHY) || m.String() != "reg,phy,flash" {
		t.Fatalf("mask=%v string=%q", m, m.String())
	}
	all, err := ParseTraceMask("all")
	if err != nil || all != TraceAll {
		t.Fatalf("all = (%v, %v)", all, err)
	}
	none, err := ParseTraceMask("none")
	if err != nil || none != 0 || none.String() != "none" {
		t.Fatalf("none = (%v, %v, %q)", none, err, none.String())
	}
	empty, err := ParseTraceMask("")
	if err != nil || empty != 0 {
		t.Fatalf("empty = (%v, %v)", empty, err)
	}
	for _, bad := range []string{"bogus", "reg,,phy", "all,unknown"} {
		if _, err := ParseTraceMask(bad); err == nil {
			t.Fatalf("ParseTraceMask(%q) succeeded, want error", bad)
		}
	}
}

func TestTracerNilAndDisabledZeroAllocs(t *testing.T) {
	var nilTracer *Tracer
	if nilTracer.Enabled(TraceAll) || nilTracer.Mask() != 0 {
		t.Fatal("nil Tracer must report disabled and mask 0")
	}
	nilTracer.Emit(TraceReg, TraceEvent{Op: "read", Addr: 1, HasAddr: true})

	var buf bytes.Buffer
	tr := NewTracer(&buf, TraceFlash, TraceText)
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })

	allocsNil := testing.AllocsPerRun(100, func() {
		nilTracer.EmitCPU(TraceReg, cpu, TraceEvent{Op: "read", Addr: 0x10, HasAddr: true})
	})
	allocsDisabled := testing.AllocsPerRun(100, func() {
		tr.EmitCPU(TraceReg, cpu, TraceEvent{Op: "read", Addr: 0x10, HasAddr: true})
	})
	if allocsNil != 0 || allocsDisabled != 0 {
		t.Fatalf("expected 0 allocs when nil/disabled, got nil=%v disabled=%v", allocsNil, allocsDisabled)
	}
	if buf.Len() != 0 {
		t.Fatalf("unexpected output for disabled category: %q", buf.String())
	}
}

func TestTracerTextAndJSONLEncoding(t *testing.T) {
	var textBuf bytes.Buffer
	txt := NewTracer(&textBuf, TraceReg|TraceReset, TraceText)
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	cpu.PC = 0x1234
	cpu.Cycles = 42
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x05)

	txt.EmitCPU(TraceReg, cpu, TraceEvent{
		Op:       "write",
		Target:   "reg32",
		Addr:     0x0024,
		HasAddr:  true,
		Value:    0x00000001,
		HasValue: true,
	})
	wantSub := "[reg] cyc=42 bank=0x05 pc=0x1234 write reg32 addr=0x24 val=0x1\n"
	if got := textBuf.String(); got != wantSub {
		t.Fatalf("text = %q, want %q", got, wantSub)
	}

	// JSONL must preserve explicit 0 values when HasAddr/HasValue/HasCPU are true and omit when false.
	var jsonBuf bytes.Buffer
	js := NewTracer(&jsonBuf, TraceAll, TraceJSONL)
	js.Emit(TraceReg, TraceEvent{
		Op:       "read",
		Target:   "reg16",
		Addr:     0,
		HasAddr:  true,
		Value:    0,
		HasValue: true,
	})
	js.Emit(TraceReset, TraceEvent{
		Op:     "chip-reset",
		Detail: "soft",
	})
	lines := strings.Split(strings.TrimSpace(jsonBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d (%q), want 2", len(lines), jsonBuf.String())
	}

	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("json.Unmarshal(line0): %v", err)
	}
	if _, ok := first["addr"]; !ok {
		t.Fatalf("line0 omitted explicit addr=0: %s", lines[0])
	}
	if _, ok := first["value"]; !ok {
		t.Fatalf("line0 omitted explicit value=0: %s", lines[0])
	}
	if _, ok := first["cycle"]; ok {
		t.Fatalf("line0 unexpectedly included cycle with HasCPU=false: %s", lines[0])
	}

	var second map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("json.Unmarshal(line1): %v", err)
	}
	if second["category"] != "reset" || second["op"] != "chip-reset" || second["detail"] != "soft" {
		t.Fatalf("line1 = %+v", second)
	}
	if _, ok := second["addr"]; ok {
		t.Fatalf("line1 included addr when HasAddr=false: %s", lines[1])
	}
}

func TestTracerConcurrentEmit(t *testing.T) {
	var buf bytes.Buffer
	tr := NewTracer(&buf, TraceAll, TraceText)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for j := range 200 {
				tr.Emit(TraceReg, TraceEvent{Op: "read", Addr: uint32(j), HasAddr: true})
			}
		})
	}
	wg.Wait()
}

func TestFlashControllerEmitsTraceFlash(t *testing.T) {
	var buf bytes.Buffer
	tr := NewTracer(&buf, TraceFlash, TraceJSONL)
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	fc.SetTracer(tr)
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	cpu.PC = 0x2000
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x03)
	fc.AttachSFRs(cpu)

	_ = execFlashRead(cpu, 0x13, SPICmdReadJEDECID, 0x00, 0)
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("json.Unmarshal: %v (raw=%q)", err, buf.String())
	}
	if rec["category"] != "flash" || rec["op"] != "read-jedec-id" || rec["target"] != "spi-flash" {
		t.Fatalf("unexpected flash trace record: %+v", rec)
	}

	// Verify address-less commands (including the tconf < 0x08 Read Status fast path) omit addr
	// even when SFR_FLASH_ADDR* holds non-zero bytes, while ReadData includes addr.
	for _, tc := range []struct {
		name     string
		tconf    byte
		cmdR     byte
		addr     uint32
		wantAddr bool
	}{
		{"read_status_fast_path", 0x01, SPICmdReadStatus, 0x123456, false},
		{"read_status2_fast_path", 0x01, SPICmdReadStatus2, 0x123456, false},
		{"read_status3_fast_path", 0x01, SPICmdReadStatus3, 0x123456, false},
		{"read_jedec_id_tconf03", 0x03, SPICmdReadJEDECID, 0x123456, false},
		{"read_uid_tconf04", 0x04, SPICmdReadUniqueID, 0x123456, false},
		{"read_data_has_addr", 0x04, SPICmdReadData, 0x001234, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			_ = execFlashRead(cpu, tc.tconf, tc.cmdR, 0x00, tc.addr)
			var ev map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &ev); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			_, hasAddr := ev["addr"]
			if hasAddr != tc.wantAddr {
				t.Fatalf("hasAddr=%v, want %v (record=%s)", hasAddr, tc.wantAddr, buf.String())
			}
		})
	}

	// Verify erase-secreg (0x44) includes addr and write-disable (0x04) omits addr.
	buf.Reset()
	execFlashCmd(cpu, 0x18, SPICmdWriteDisable, 0x123456, 0)
	var wrdiEv map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &wrdiEv); err != nil {
		t.Fatalf("json.Unmarshal(wrdi): %v", err)
	}
	if _, hasAddr := wrdiEv["addr"]; wrdiEv["op"] != "write-disable" || hasAddr {
		t.Fatalf("unexpected write-disable trace: %+v", wrdiEv)
	}

	buf.Reset()
	execFlashCmd(cpu, 0x08, SPICmdEraseSecReg, 0x001000, 0)
	var eraseEv map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &eraseEv); err != nil {
		t.Fatalf("json.Unmarshal(erase-secreg): %v", err)
	}
	if addrVal, hasAddr := eraseEv["addr"].(float64); eraseEv["op"] != "erase-secreg" || !hasAddr || addrVal != 0x1000 {
		t.Fatalf("unexpected erase-secreg trace: %+v (raw=%s)", eraseEv, buf.String())
	}

	// Verify chip-erase (tconf=0x08) omits addr, page-program includes addr, and read-data while BUSY keeps op/addr.
	for _, tc := range []struct {
		name     string
		run      func()
		wantOp   string
		wantAddr bool
	}{
		{"chip_erase_no_addr", func() { execFlashCmd(cpu, 0x08, SPICmdChipErase, 0x123456, 0) }, "chip-erase", false},
		{"page_program_has_addr", func() {
			execFlashCmd(cpu, 0x18, SPICmdWriteEnable, 0, 0)
			execFlashCmd(cpu, 0x09, SPICmdPageProgram, 0x001234, 0xAA)
		}, "page-program", true},
		{"read_data_while_busy", func() { _ = execFlashRead(cpu, 0x04, SPICmdReadData, 0x00, 0x001234) }, "read-data", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			tc.run()
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			var ev map[string]any
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &ev); err != nil {
				t.Fatalf("json.Unmarshal: %v (raw=%q)", err, buf.String())
			}
			_, hasAddr := ev["addr"]
			if ev["op"] != tc.wantOp || hasAddr != tc.wantAddr {
				t.Fatalf("got op=%v hasAddr=%v, want op=%q hasAddr=%v (record=%s)", ev["op"], hasAddr, tc.wantOp, tc.wantAddr, lines[len(lines)-1])
			}
		})
	}
}

func TestTracerJSONLDeterministic(t *testing.T) {
	ev := TraceEvent{
		Op:     "test",
		Target: "map",
		Fields: map[string]any{
			"zeta":  6,
			"alpha": 1,
			"delta": 4,
			"beta":  2,
			"gamma": 3,
			"eps":   5,
		},
	}
	var first []byte
	for i := range 200 {
		var buf bytes.Buffer
		tr := NewTracer(&buf, TraceAll, TraceJSONL)
		tr.Emit(TraceReg, ev)
		got := buf.Bytes()
		if i == 0 {
			first = bytes.Clone(got)
			wantFields := `"fields":{"alpha":1,"beta":2,"delta":4,"eps":5,"gamma":3,"zeta":6}`
			if !strings.Contains(string(first), wantFields) {
				t.Fatalf("JSONL fields not sorted: %s", first)
			}
			continue
		}
		if !bytes.Equal(got, first) {
			t.Fatalf("iteration %d differed:\ngot:  %s\nwant: %s", i, got, first)
		}
	}
}
