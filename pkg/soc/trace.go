package soc

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/mcs51"
)

// TraceMask identifies enabled trace event categories as a bitmask.
type TraceMask uint32

const (
	TraceSwitch TraceMask = 1 << iota
	TraceReg
	TracePHY
	TraceFlash
	TraceNIC
	TraceIRQ
	TraceReset

	TraceAll TraceMask = TraceSwitch | TraceReg | TracePHY | TraceFlash | TraceNIC | TraceIRQ | TraceReset
)

var traceCategories = []struct {
	mask TraceMask
	name string
}{
	{TraceSwitch, "switch"},
	{TraceReg, "reg"},
	{TracePHY, "phy"},
	{TraceFlash, "flash"},
	{TraceNIC, "nic"},
	{TraceIRQ, "irq"},
	{TraceReset, "reset"},
}

// ParseTraceMask parses a comma-separated list of trace category names ("switch", "reg", "phy",
// "flash", "nic", "irq", "reset"), "all", "none", or "".
func ParseTraceMask(spec string) (TraceMask, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return 0, nil
	}
	var mask TraceMask
	for raw := range strings.SplitSeq(spec, ",") {
		part := strings.ToLower(strings.TrimSpace(raw))
		switch part {
		case "":
			return 0, fmt.Errorf("empty trace category in %q", spec)
		case "all":
			mask |= TraceAll
		case "none":
			mask = 0
		default:
			matched := false
			for _, cat := range traceCategories {
				if cat.name == part {
					mask |= cat.mask
					matched = true
					break
				}
			}
			if !matched {
				return 0, fmt.Errorf("unknown trace category %q", part)
			}
		}
	}
	return mask, nil
}

// TraceCategoryName returns the lowercase name of a single TraceMask bit, or "unknown".
func TraceCategoryName(cat TraceMask) string {
	for _, c := range traceCategories {
		if c.mask == cat {
			return c.name
		}
	}
	return "unknown"
}

// String renders the active categories in m as a comma-separated list, or "none" when 0.
func (m TraceMask) String() string {
	if m == 0 {
		return "none"
	}
	var parts []string
	for _, cat := range traceCategories {
		if m&cat.mask != 0 {
			parts = append(parts, cat.name)
		}
	}
	if len(parts) == 0 {
		return fmt.Sprintf("0x%x", uint32(m))
	}
	return strings.Join(parts, ",")
}

// TraceFormat selects text or JSON Lines output encoding for Tracer.
type TraceFormat uint8

const (
	TraceText TraceFormat = iota
	TraceJSONL
)

// Traceable is implemented by emulated subsystems that accept an optional Tracer.
type Traceable interface {
	SetTracer(t *Tracer)
}

// TraceEvent carries structured observability telemetry for SoC and fabric events.
type TraceEvent struct {
	Cycle    uint64
	PC       uint16
	Bank     byte
	HasCPU   bool
	Category TraceMask
	Op       string
	Target   string
	Addr     uint32
	HasAddr  bool
	Value    uint32
	HasValue bool
	Detail   string
	Fields   any
}

// Tracer writes filtered SoC and fabric trace events with zero overhead when nil or disabled.
type Tracer struct {
	mask   atomic.Uint32
	mu     sync.Mutex
	out    io.Writer
	format TraceFormat
}

// NewTracer constructs a Tracer writing events matching mask to out in format.
func NewTracer(out io.Writer, mask TraceMask, format TraceFormat) *Tracer {
	t := &Tracer{
		out:    out,
		format: format,
	}
	t.mask.Store(uint32(mask))
	return t
}

// Enabled reports whether cat has any bit active in t's mask. Safe to call on a nil receiver.
func (t *Tracer) Enabled(cat TraceMask) bool {
	return t != nil && (TraceMask(t.mask.Load())&cat) != 0
}

// Mask returns the active trace category mask. Safe to call on a nil receiver.
func (t *Tracer) Mask() TraceMask {
	if t == nil {
		return 0
	}
	return TraceMask(t.mask.Load())
}

// SetMask atomically replaces t's enabled trace category mask. Safe to call on a nil receiver.
func (t *Tracer) SetMask(mask TraceMask) {
	if t == nil {
		return
	}
	t.mask.Store(uint32(mask))
}

// EmitCPU populates CPU context from cpu (when non-nil and not already set) and delegates to Emit.
// Safe to call on a nil receiver.
func (t *Tracer) EmitCPU(cat TraceMask, cpu *mcs51.CPU, ev TraceEvent) {
	if !t.Enabled(cat) {
		return
	}
	if cpu != nil && !ev.HasCPU {
		ev.Cycle = cpu.Cycles
		ev.PC = cpu.PC
		ev.Bank = cpu.RawSFR(mcs51.SFR_PSBANK)
		ev.HasCPU = true
	}
	t.Emit(cat, ev)
}

// Emit writes ev under cat if that category is currently enabled and out is non-nil.
// Safe to call on a nil receiver.
func (t *Tracer) Emit(cat TraceMask, ev TraceEvent) {
	if !t.Enabled(cat) || t.out == nil {
		return
	}
	ev.Category = cat
	line, err := formatTraceLine(ev, t.format)
	if err != nil {
		return
	}
	t.mu.Lock()
	_, _ = t.out.Write(line)
	t.mu.Unlock()
}

type traceJSONRecord struct {
	Category string  `json:"category"`
	Op       string  `json:"op,omitempty"`
	Target   string  `json:"target,omitempty"`
	Cycle    *uint64 `json:"cycle,omitzero"`
	PC       *uint16 `json:"pc,omitzero"`
	Bank     *byte   `json:"bank,omitzero"`
	Addr     *uint32 `json:"addr,omitzero"`
	Value    *uint32 `json:"value,omitzero"`
	Detail   string  `json:"detail,omitempty"`
	Fields   any     `json:"fields,omitzero"`
}

func formatTraceLine(ev TraceEvent, format TraceFormat) ([]byte, error) {
	catName := TraceCategoryName(ev.Category)
	if format == TraceJSONL {
		rec := traceJSONRecord{
			Category: catName,
			Op:       ev.Op,
			Target:   ev.Target,
			Detail:   ev.Detail,
			Fields:   ev.Fields,
		}
		if ev.HasCPU {
			rec.Cycle = new(ev.Cycle)
			rec.PC = new(ev.PC)
			rec.Bank = new(ev.Bank)
		}
		if ev.HasAddr {
			rec.Addr = new(ev.Addr)
		}
		if ev.HasValue {
			rec.Value = new(ev.Value)
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			return nil, err
		}
		return append(raw, '\n'), nil
	}

	var b strings.Builder
	b.Grow(96)
	b.WriteByte('[')
	b.WriteString(catName)
	b.WriteByte(']')
	if ev.HasCPU {
		fmt.Fprintf(&b, " cyc=%d bank=0x%02X pc=0x%04X", ev.Cycle, ev.Bank, ev.PC)
	}
	if ev.Op != "" {
		b.WriteByte(' ')
		b.WriteString(ev.Op)
	}
	if ev.Target != "" {
		b.WriteByte(' ')
		b.WriteString(ev.Target)
	}
	if ev.HasAddr {
		fmt.Fprintf(&b, " addr=0x%X", ev.Addr)
	}
	if ev.HasValue {
		fmt.Fprintf(&b, " val=0x%X", ev.Value)
	}
	if ev.Detail != "" {
		b.WriteByte(' ')
		b.WriteString(ev.Detail)
	}
	b.WriteByte('\n')
	return []byte(b.String()), nil
}

// TraceCategories returns all canonical trace category names in mask bit order.
func TraceCategories() []string {
	out := make([]string, 0, len(traceCategories))
	for _, cat := range traceCategories {
		out = append(out, cat.name)
	}
	return slices.Clip(out)
}
