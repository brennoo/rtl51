package soc

import (
	"bytes"
	"encoding/json/v2"
	"log"
	"strings"
	"sync"
	"testing"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

func TestUnsupportedTrackerNilSafety(t *testing.T) {
	var tracker *UnsupportedTracker
	tracker.ReportUnsupported("sub", "k", "detail", nil)
	if got := tracker.Snapshot(); got != nil {
		t.Fatalf("nil Snapshot = %v, want nil", got)
	}
	if ev, ok := tracker.First(); ok {
		t.Fatalf("nil First = (%+v, true), want false", ev)
	}
	if tracker.Len() != 0 || tracker.TotalHits() != 0 || tracker.FormatSummary() != "" {
		t.Fatal("nil UnsupportedTracker returned non-zero state")
	}
	if ev, ok := tracker.FirstEnabling(); ok {
		t.Fatalf("nil FirstEnabling = (%+v, true), want false", ev)
	}
	if tracker.EnablingLen() != 0 {
		t.Fatal("nil EnablingLen returned non-zero")
	}
	tracker.Reset()
}

func TestUnsupportedTrackerDeduplicationSortingAndCallback(t *testing.T) {
	var firstEvents []UnsupportedEvent
	var tracker *UnsupportedTracker
	tracker = NewUnsupportedTracker(func(ev UnsupportedEvent) {
		// Verify onFirst runs outside the mutex so Snapshot() does not deadlock.
		_ = tracker.Snapshot()
		firstEvents = append(firstEvents, ev)
	})

	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	cpu.PC = 0x1234
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x07)

	tracker.ReportUnsupported("switch", "acl.rule59", "unsupported rule", cpu)
	cpu.PC = 0x9999
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x02)
	tracker.ReportUnsupported("switch", "acl.rule59", "ignored later detail", cpu)
	tracker.ReportUnsupported("spi-flash", "cmd.0xAA", "", nil)

	if len(firstEvents) != 2 {
		t.Fatalf("len(firstEvents) = %d, want 2", len(firstEvents))
	}
	if tracker.Len() != 2 || tracker.TotalHits() != 3 {
		t.Fatalf("Len=%d TotalHits=%d, want (2, 3)", tracker.Len(), tracker.TotalHits())
	}

	snap := tracker.Snapshot()
	if len(snap) != 2 {
		t.Fatalf("len(Snapshot) = %d, want 2", len(snap))
	}
	// Sorted by (Subsystem, Key): "spi-flash" before "switch".
	if snap[0].Subsystem != "spi-flash" || snap[0].HasCPU || snap[0].Count != 1 {
		t.Fatalf("snap[0] = %+v", snap[0])
	}
	if snap[1].Subsystem != "switch" || !snap[1].HasCPU || snap[1].FirstPC != 0x1234 || snap[1].FirstBank != 0x07 || snap[1].Count != 2 {
		t.Fatalf("snap[1] = %+v", snap[1])
	}

	raw, err := json.Marshal(snap[0])
	if err != nil {
		t.Fatalf("json.Marshal(snap[0]): %v", err)
	}
	if strings.Contains(string(raw), "first_pc") || strings.Contains(string(raw), "detail") {
		t.Fatalf("unexpected zero fields in JSON %s", raw)
	}

	summary := tracker.FormatSummary()
	if !strings.Contains(summary, "2 unique, 3 total hits") || !strings.Contains(summary, "first@bank=0x07,pc=0x1234 hits=2") {
		t.Fatalf("unexpected summary:\n%s", summary)
	}

	tracker.Reset()
	if tracker.Len() != 0 || tracker.TotalHits() != 0 || tracker.FormatSummary() != "" {
		t.Fatal("Reset did not clear events")
	}
	if _, ok := tracker.First(); ok {
		t.Fatal("Reset did not clear First()")
	}
	if _, ok := tracker.FirstEnabling(); ok {
		t.Fatal("Reset did not clear FirstEnabling()")
	}

	// First() must track chronological order, not alphabetical Snapshot() order.
	tracker.ReportUnsupported("switch", "first-in-time", "", nil)
	tracker.ReportUnsupported("acl", "sorts-first-alpha", "", nil)
	firstEv, ok := tracker.First()
	if !ok || firstEv.Subsystem != "switch" || firstEv.Key != "first-in-time" {
		t.Fatalf("First() = (%+v, %v), want switch/first-in-time", firstEv, ok)
	}
	if snap := tracker.Snapshot(); len(snap) != 2 || snap[0].Subsystem != "acl" {
		t.Fatalf("expected Snapshot() sorted alphabetically first, got %+v", snap)
	}
}

func TestUnsupportedTrackerConcurrentRace(t *testing.T) {
	tracker := NewUnsupportedTracker(nil)
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Go(func() {
			for i := range 200 {
				key := "k0"
				if (worker+i)%3 == 0 {
					key = "k1"
				}
				tracker.ReportUnsupported("concur", key, "detail", nil)
				if i%50 == 0 {
					_ = tracker.Snapshot()
				}
			}
		})
	}
	wg.Wait()
	if got := tracker.TotalHits(); got != 8*200 {
		t.Fatalf("TotalHits = %d, want %d", got, 8*200)
	}
}

func TestFlashControllerRoutesUnhandledToUnsupportedTracker(t *testing.T) {
	var logBuf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(prev) })

	tracker := NewUnsupportedTracker(nil)
	fc := NewFlashController(FlashMedia{Data: bytes.Repeat([]byte{0xFF}, 0x80000)})
	fc.Unsupported = tracker
	cpu := mcs51.NewCPU(func(uint16) byte { return 0 })
	cpu.PC = 0x4567
	cpu.SetRawSFR(mcs51.SFR_PSBANK, 0x09)
	fc.AttachSFRs(cpu)

	execFlashCmd(cpu, 0x18, 0xAA, 0, 0)
	execFlashCmd(cpu, 0x18, 0xAA, 0, 0)

	if logBuf.Len() != 0 {
		t.Fatalf("expected silent UnsupportedTracker reporting, got log output %q", logBuf.String())
	}
	snap := tracker.Snapshot()
	if len(snap) != 1 || snap[0].Subsystem != "spi-flash" || snap[0].Count != 2 || snap[0].FirstPC != 0x4567 || snap[0].FirstBank != 0x09 {
		t.Fatalf("Snapshot = %+v", snap)
	}
}

func TestReportUnsupportedHelpers(t *testing.T) {
	// Nil reporter must be safe and allocate nothing.
	ReportUnsupported(nil, "sub", "k", "detail", nil)
	rules := []UnsupportedRegRule{
		{
			Subsystem:    "test-acl",
			KeyPrefix:    "acl-rule-",
			KeyByIndex:   true,
			Start:        0x4848,
			End:          0x4848 + 4*63,
			Stride:       4,
			BenignValues: []uint32{0, 0xFF},
			SkipRegs:     []uint16{0x4848 + 4*58},
		},
		{
			Subsystem:    "test-rate",
			KeyPrefix:    "rate-",
			Start:        0x000F,
			End:          0x00EF,
			Stride:       0x20,
			BenignValues: []uint32{0xFFFF},
		},
	}
	allocs := testing.AllocsPerRun(50, func() {
		ReportUnsupportedRegRead(nil, rules, "default", 0x4848+4*3, nil)
		if got := ReportUnsupportedRegWrite(nil, rules, "default", 0x4848+4*3, 1, 8, nil); got != "" {
			t.Fatalf("nil reporter returned %q", got)
		}
	})
	if allocs != 0 {
		t.Fatalf("nil ReportUnsupportedRegRead/Write allocated %v", allocs)
	}

	tracker := NewUnsupportedTracker(nil)

	// Passive reads and benign writes must never trigger FirstEnabling() or EnablingLen().
	ReportUnsupportedRegRead(tracker, rules, "default", 0x4848+4*7, nil)
	ReportUnsupportedRegRead(tracker, rules, "default", 0x9999, nil)
	if got := ReportUnsupportedRegWrite(tracker, rules, "default", 0x4848+4*7, 0xFF, 8, nil); got != UnsupportedBenignWrite {
		t.Fatalf("BenignValues 0xFF kind = %q, want benign-write", got)
	}
	if got := ReportUnsupportedRegWrite(tracker, rules, "default", 0x002F, 0xFFFF, 4, nil); got != UnsupportedBenignWrite {
		t.Fatalf("BenignValues 0xFFFF kind = %q, want benign-write", got)
	}
	if got := ReportUnsupportedRegWrite(tracker, rules, "default", 0x9999, 0, 4, nil); got != UnsupportedBenignWrite {
		t.Fatalf("unmatched val=0 kind = %q, want benign-write", got)
	}
	if tracker.EnablingLen() != 0 {
		t.Fatalf("EnablingLen = %d, want 0", tracker.EnablingLen())
	}
	if _, ok := tracker.FirstEnabling(); ok {
		t.Fatal("FirstEnabling unexpectedly set by read/benign writes")
	}

	// Enabling write on the same register as a prior read/benign write must still be recorded separately.
	if got := ReportUnsupportedRegWrite(tracker, rules, "default", 0x4848+4*7, 0x20, 8, nil); got != UnsupportedEnabling {
		t.Fatalf("acl-rule-7 enabling kind = %q, want enabling", got)
	}
	firstEn, ok := tracker.FirstEnabling()
	if !ok || firstEn.Subsystem != "test-acl" || firstEn.Key != "acl-rule-7" {
		t.Fatalf("FirstEnabling = (%+v, %v), want test-acl:acl-rule-7", firstEn, ok)
	}
	ReportUnsupported(tracker, "direct", "k1", "d1", nil)
	if got := ReportUnsupportedRegWrite(tracker, rules, "default", 0x4848+4*58, 0x24, 8, nil); got != UnsupportedEnabling {
		t.Fatalf("SkipRegs fell back to default subsystem: kind=%q", got)
	}
	if got := ReportUnsupportedRegWrite(tracker, rules, "default", 0x4848+2, 0x24, 8, nil); got != UnsupportedEnabling {
		t.Fatalf("unaligned stride fell back to default subsystem: kind=%q", got)
	}
	if got := ReportUnsupportedRegWrite(tracker, rules, "default", 0x000F, 0x0100, 4, nil); got != UnsupportedEnabling {
		t.Fatalf("rate-0x000F kind = %q, want enabling", got)
	}

	if tracker.EnablingLen() != 5 {
		t.Fatalf("EnablingLen = %d, want 5 (%+v)", tracker.EnablingLen(), tracker.Snapshot())
	}
	if tracker.Len() != 10 {
		t.Fatalf("Len = %d, want 10 (%+v)", tracker.Len(), tracker.Snapshot())
	}
	summary := tracker.FormatSummary()
	if !strings.Contains(summary, "[read]") || !strings.Contains(summary, "[benign-write]") {
		t.Fatalf("summary missing kind tags:\n%s", summary)
	}
	gotMap := make(map[string]string, tracker.Len())
	for _, ev := range tracker.Snapshot() {
		gotMap[string(ev.Kind)+":"+ev.Subsystem+":"+ev.Key] = ev.Detail
	}
	want := map[string]string{
		"read:test-acl:acl-rule-7":             "",
		"read:default:reg-0x9999":              "",
		"benign-write:test-acl:acl-rule-7":     "val=0x000000FF",
		"benign-write:test-rate:rate-0x002F":   "val=0xFFFF",
		"benign-write:default:reg-0x9999":      "val=0x0000",
		"enabling:test-acl:acl-rule-7":         "val=0x00000020",
		"enabling:direct:k1":                   "d1",
		"enabling:default:reg-0x4930":          "val=0x00000024",
		"enabling:default:reg-0x484A":          "val=0x00000024",
		"enabling:test-rate:rate-0x000F":       "val=0x0100",
	}
	if len(gotMap) != len(want) {
		t.Fatalf("got %v, want %v", gotMap, want)
	}
	for k, w := range want {
		if gotMap[k] != w {
			t.Fatalf("%s detail = %q, want %q", k, gotMap[k], w)
		}
	}
}
