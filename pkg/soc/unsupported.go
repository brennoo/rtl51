package soc

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// UnsupportedKind classifies an unmodeled hardware access so fuzzing and strict-mode consumers
// can distinguish passive status reads and benign/default writes from enabling writes.
type UnsupportedKind string

const (
	UnsupportedEnabling    UnsupportedKind = "enabling"
	UnsupportedRead        UnsupportedKind = "read"
	UnsupportedBenignWrite UnsupportedKind = "benign-write"
)

// UnsupportedReporter receives notifications when firmware exercises an unmodeled SoC or ASIC feature.
type UnsupportedReporter interface {
	ReportUnsupported(subsystem, key, detail string, cpu *mcs51.CPU)
	ReportUnsupportedKind(kind UnsupportedKind, subsystem, key, detail string, cpu *mcs51.CPU)
}

// UnsupportedEvent records a deduplicated unsupported hardware access and its hit statistics.
type UnsupportedEvent struct {
	Kind      UnsupportedKind `json:"kind,omitempty"`
	Subsystem string          `json:"subsystem"`
	Key       string          `json:"key"`
	Detail    string          `json:"detail,omitempty"`
	FirstPC   uint16          `json:"first_pc,omitzero"`
	FirstBank byte            `json:"first_bank,omitzero"`
	HasCPU    bool            `json:"has_cpu,omitzero"`
	Count     uint64          `json:"count"`
}

type unsupportedKey struct {
	kind      UnsupportedKind
	subsystem string
	key       string
}

var _ UnsupportedReporter = (*UnsupportedTracker)(nil)

// UnsupportedTracker records deduplicated unsupported feature events in a thread-safe table.
type UnsupportedTracker struct {
	mu            sync.Mutex
	events        map[unsupportedKey]*UnsupportedEvent
	first         atomic.Pointer[UnsupportedEvent]
	firstEnabling atomic.Pointer[UnsupportedEvent]
	onFirst       func(UnsupportedEvent)
}

// NewUnsupportedTracker constructs an empty tracker. When non-nil, onFirst is called once
// for each unique (subsystem, key) pair after releasing the internal lock.
func NewUnsupportedTracker(onFirst func(UnsupportedEvent)) *UnsupportedTracker {
	return &UnsupportedTracker{
		events:  make(map[unsupportedKey]*UnsupportedEvent),
		onFirst: onFirst,
	}
}

// ReportUnsupported increments the hit count for (UnsupportedEnabling, subsystem, key), capturing
// detail and the first-seen CPU PC/PSBANK when first observed. Safe to call on a nil receiver.
func (t *UnsupportedTracker) ReportUnsupported(subsystem, key, detail string, cpu *mcs51.CPU) {
	t.ReportUnsupportedKind(UnsupportedEnabling, subsystem, key, detail, cpu)
}

// ReportUnsupportedKind increments the hit count for (kind, subsystem, key), capturing detail and
// the first-seen CPU PC/PSBANK when first observed. Empty kind normalizes to UnsupportedEnabling.
// Safe to call on a nil receiver.
func (t *UnsupportedTracker) ReportUnsupportedKind(kind UnsupportedKind, subsystem, key, detail string, cpu *mcs51.CPU) {
	if t == nil {
		return
	}
	if kind == "" {
		kind = UnsupportedEnabling
	}
	k := unsupportedKey{kind: kind, subsystem: subsystem, key: key}

	var firstCopy *UnsupportedEvent
	t.mu.Lock()
	if t.events == nil {
		t.events = make(map[unsupportedKey]*UnsupportedEvent)
	}
	if ev, exists := t.events[k]; exists {
		ev.Count++
		if ev.Detail == "" && detail != "" {
			ev.Detail = detail
		}
	} else {
		ev := &UnsupportedEvent{
			Kind:      kind,
			Subsystem: subsystem,
			Key:       key,
			Detail:    detail,
			Count:     1,
		}
		if cpu != nil {
			ev.FirstPC = cpu.PC
			ev.FirstBank = cpu.RawSFR(mcs51.SFR_PSBANK)
			ev.HasCPU = true
		}
		t.events[k] = ev
		evCopy := new(*ev)
		t.first.CompareAndSwap(nil, evCopy)
		if kind == UnsupportedEnabling {
			t.firstEnabling.CompareAndSwap(nil, evCopy)
		}
		if t.onFirst != nil {
			firstCopy = evCopy
		}
	}
	t.mu.Unlock()

	if firstCopy != nil {
		t.onFirst(*firstCopy)
	}
}

// First returns the chronologically first unsupported event observed since creation or the last Reset.
// Safe to call on a nil receiver without locking.
func (t *UnsupportedTracker) First() (UnsupportedEvent, bool) {
	if t == nil {
		return UnsupportedEvent{}, false
	}
	if ev := t.first.Load(); ev != nil {
		return *ev, true
	}
	return UnsupportedEvent{}, false
}

// FirstEnabling returns the chronologically first UnsupportedEnabling event observed since
// creation or the last Reset. Safe to call on a nil receiver without locking.
func (t *UnsupportedTracker) FirstEnabling() (UnsupportedEvent, bool) {
	if t == nil {
		return UnsupportedEvent{}, false
	}
	if ev := t.firstEnabling.Load(); ev != nil {
		return *ev, true
	}
	return UnsupportedEvent{}, false
}

// Snapshot returns value copies of all recorded events sorted deterministically by (Subsystem, Key, Kind).
func (t *UnsupportedTracker) Snapshot() []UnsupportedEvent {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	out := make([]UnsupportedEvent, 0, len(t.events))
	for _, ev := range t.events {
		out = append(out, *ev)
	}
	t.mu.Unlock()

	slices.SortFunc(out, func(a, b UnsupportedEvent) int {
		return cmp.Or(
			cmp.Compare(a.Subsystem, b.Subsystem),
			cmp.Compare(a.Key, b.Key),
			cmp.Compare(a.Kind, b.Kind),
		)
	})
	return out
}

// Len returns the number of unique unsupported (kind, subsystem, key) entries recorded.
func (t *UnsupportedTracker) Len() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.events)
}

// EnablingLen returns the number of unique UnsupportedEnabling entries recorded.
func (t *UnsupportedTracker) EnablingLen() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var n int
	for _, ev := range t.events {
		if ev.Kind == "" || ev.Kind == UnsupportedEnabling {
			n++
		}
	}
	return n
}

// TotalHits returns the total occurrence count across all recorded unsupported events.
func (t *UnsupportedTracker) TotalHits() uint64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var total uint64
	for _, ev := range t.events {
		total += ev.Count
	}
	return total
}

// Reset clears all recorded events while retaining any configured onFirst callback.
func (t *UnsupportedTracker) Reset() {
	if t == nil {
		return
	}
	t.mu.Lock()
	clear(t.events)
	t.first.Store(nil)
	t.firstEnabling.Store(nil)
	t.mu.Unlock()
}

// FormatUnsupportedEvent formats a single unsupported event as a compact human-readable line.
func FormatUnsupportedEvent(ev UnsupportedEvent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s:%s", ev.Subsystem, ev.Key)
	if ev.Kind != "" && ev.Kind != UnsupportedEnabling {
		fmt.Fprintf(&b, " [%s]", ev.Kind)
	}
	if ev.Detail != "" {
		fmt.Fprintf(&b, " (%s)", ev.Detail)
	}
	if ev.HasCPU {
		fmt.Fprintf(&b, " first@bank=0x%02X,pc=0x%04X", ev.FirstBank, ev.FirstPC)
	}
	fmt.Fprintf(&b, " hits=%d", ev.Count)
	return b.String()
}

// FormatSummary renders all recorded events as a multi-line summary, or "" when none occurred.
func (t *UnsupportedTracker) FormatSummary() string {
	events := t.Snapshot()
	if len(events) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "unsupported features observed (%d unique, %d total hits):\n", len(events), t.TotalHits())
	for _, ev := range events {
		fmt.Fprintf(&b, "  - %s\n", FormatUnsupportedEvent(ev))
	}
	return b.String()
}

// ReportUnsupported forwards an UnsupportedEnabling event to r when r is non-nil.
func ReportUnsupported(r UnsupportedReporter, subsystem, key, detail string, cpu *mcs51.CPU) {
	if r == nil {
		return
	}
	r.ReportUnsupported(subsystem, key, detail, cpu)
}

// ReportUnsupportedKind forwards a classified unsupported-feature event to r when r is non-nil.
func ReportUnsupportedKind(r UnsupportedReporter, kind UnsupportedKind, subsystem, key, detail string, cpu *mcs51.CPU) {
	if r == nil {
		return
	}
	r.ReportUnsupportedKind(kind, subsystem, key, detail, cpu)
}

// UnsupportedRegRule declaratively matches an unmodeled register range and maps accesses to UnsupportedReporter.
type UnsupportedRegRule struct {
	Subsystem    string
	KeyPrefix    string
	KeyByIndex   bool
	Start        uint16
	End          uint16
	Stride       uint16
	BenignValues []uint32
	SkipRegs     []uint16
}

func matchUnsupportedRegRule(rules []UnsupportedRegRule, reg uint16) (UnsupportedRegRule, string, bool) {
	for _, rule := range rules {
		if reg < rule.Start || reg > rule.End {
			continue
		}
		if slices.Contains(rule.SkipRegs, reg) {
			continue
		}
		stride := max(rule.Stride, uint16(1))
		if (reg-rule.Start)%stride != 0 {
			continue
		}
		if rule.KeyByIndex {
			return rule, fmt.Sprintf("%s%d", rule.KeyPrefix, (reg-rule.Start)/stride), true
		}
		return rule, fmt.Sprintf("%s0x%04X", rule.KeyPrefix, reg), true
	}
	return UnsupportedRegRule{}, "", false
}

// ReportUnsupportedRegRead reports a read of an unmodeled register to r with zero allocation when r is nil.
func ReportUnsupportedRegRead(r UnsupportedReporter, rules []UnsupportedRegRule, defaultSubsystem string, reg uint16, cpu *mcs51.CPU) {
	if r == nil {
		return
	}
	subsystem := defaultSubsystem
	key := fmt.Sprintf("reg-0x%04X", reg)
	if rule, ruleKey, ok := matchUnsupportedRegRule(rules, reg); ok {
		subsystem = rule.Subsystem
		key = ruleKey
	}
	r.ReportUnsupportedKind(UnsupportedRead, subsystem, key, "", cpu)
}

// ReportUnsupportedRegWrite reports a write to an unmodeled register to r with zero allocation when r is nil.
// Matching rules classify values in BenignValues as UnsupportedBenignWrite and all others as UnsupportedEnabling;
// unmatched registers fall back to defaultSubsystem with val == 0 classified as UnsupportedBenignWrite.
func ReportUnsupportedRegWrite(r UnsupportedReporter, rules []UnsupportedRegRule, defaultSubsystem string, reg uint16, val uint32, valHexWidth int, cpu *mcs51.CPU) UnsupportedKind {
	if r == nil {
		return ""
	}
	subsystem := defaultSubsystem
	key := fmt.Sprintf("reg-0x%04X", reg)
	kind := UnsupportedEnabling
	if rule, ruleKey, ok := matchUnsupportedRegRule(rules, reg); ok {
		subsystem = rule.Subsystem
		key = ruleKey
		if slices.Contains(rule.BenignValues, val) {
			kind = UnsupportedBenignWrite
		}
	} else if val == 0 {
		kind = UnsupportedBenignWrite
	}
	detail := fmt.Sprintf("val=0x%0*X", valHexWidth, val)
	r.ReportUnsupportedKind(kind, subsystem, key, detail, cpu)
	return kind
}
