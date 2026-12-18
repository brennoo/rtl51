package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/netbridge"
	"github.com/brennoo/rtl51/pkg/soc"
)

type obsOptions struct {
	explainL2         bool
	trace             string
	traceFile         string
	traceJSON         bool
	warnUnsupported   bool
	strictUnsupported bool
}

func buildObservability(cfg obsOptions, errOut io.Writer) (*soc.Tracer, *soc.UnsupportedTracker, io.Closer, error) {
	if errOut == nil {
		errOut = os.Stderr
	}
	mask, err := soc.ParseTraceMask(cfg.trace)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid -trace: %w", err)
	}
	if cfg.explainL2 {
		mask |= soc.TraceSwitch
	}

	var tracer *soc.Tracer
	var traceCloser io.Closer
	if mask == 0 {
		if cfg.traceFile != "" {
			return nil, nil, nil, fmt.Errorf("-trace-file requires -trace or -explain-l2")
		}
		if cfg.traceJSON {
			return nil, nil, nil, fmt.Errorf("-trace-json requires -trace or -explain-l2")
		}
	} else {
		out := errOut
		if cfg.traceFile != "" {
			f, err := os.Create(cfg.traceFile)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("create -trace-file %q: %w", cfg.traceFile, err)
			}
			out = f
			traceCloser = f
		}
		format := soc.TraceText
		if cfg.traceJSON {
			format = soc.TraceJSONL
		}
		tracer = soc.NewTracer(out, mask, format)
	}

	var tracker *soc.UnsupportedTracker
	if cfg.warnUnsupported || cfg.strictUnsupported {
		tracker = soc.NewUnsupportedTracker(func(ev soc.UnsupportedEvent) {
			fmt.Fprintf(errOut, "[rtl51] unsupported: %s\n", soc.FormatUnsupportedEvent(ev))
		})
	}
	return tracer, tracker, traceCloser, nil
}

type bootOptions struct {
	info           firmware.ImageInfo
	httpAddr       string
	writeFlashPath string
	maxCycles      uint64
	pcapPath       string
	portMap        string
	mgmtFrontPort  int
	portSpecs      []string
	turbo          bool
	obs            obsOptions
	unsupported    *soc.UnsupportedTracker
	errOut         io.Writer
	fastBootCycles uint64              // 0 uses defaultFastBootCycles
	sleep          func(time.Duration) // nil uses time.Sleep
	now            func() time.Time    // nil uses time.Now
}

func bootEmulator(s soc.SoC, opts bootOptions) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return bootEmulatorWithContext(ctx, s, opts)
}

func bootEmulatorWithContext(ctx context.Context, s soc.SoC, opts bootOptions) error {
	errOut := opts.errOut
	if errOut == nil {
		errOut = os.Stderr
	}
	patches := s.PreBootPatches()

	if opts.portMap != "" {
		b, err := board.ParsePortMap(opts.portMap, s.ValidFrontPortMask())
		if err != nil {
			return fmt.Errorf("invalid -portmap: %w", err)
		}
		s.SetBoard(b)
	}

	b := s.BoardProfile()
	mgmtFront := opts.mgmtFrontPort
	if mgmtFront == 0 {
		mgmtFront = 1
	}
	mgmtChip, ok := b.ChipPort(mgmtFront)
	if !ok {
		return fmt.Errorf("invalid -mgmt-port %d (board %s has %d front ports)", mgmtFront, b.Name, len(b.FrontToChip))
	}

	type resolvedTunnel struct {
		spec     netbridge.PortSpec
		chipPort uint8
	}
	var tunnels []resolvedTunnel
	seenFront := make(map[int]bool)
	for _, rawSpec := range opts.portSpecs {
		ps, err := netbridge.ParsePortSpec(rawSpec)
		if err != nil {
			return err
		}
		chipPort, ok := b.ChipPort(ps.FrontPort)
		if !ok {
			return fmt.Errorf("front port %d out of range for board %s (1..%d)", ps.FrontPort, b.Name, len(b.FrontToChip))
		}
		if ps.FrontPort == mgmtFront || chipPort == mgmtChip {
			return fmt.Errorf("front port %d (chip port %d) is already used as -mgmt-port", ps.FrontPort, chipPort)
		}
		if seenFront[ps.FrontPort] {
			return fmt.Errorf("duplicate -port for front port %d", ps.FrontPort)
		}
		seenFront[ps.FrontPort] = true
		tunnels = append(tunnels, resolvedTunnel{spec: ps, chipPort: chipPort})
	}

	if opts.pcapPath != "" {
		pcapSink, err := soc.OpenPcap(opts.pcapPath, b, s.NumChipPorts(), s.CPUPort())
		if err != nil {
			return fmt.Errorf("failed to open pcap %s: %w", opts.pcapPath, err)
		}
		s.SetPcap(pcapSink)
		defer func() {
			s.SetPcap(nil)
			_ = pcapSink.Close()
		}()
	}

	bridge, err := netbridge.NewBridge(s, mgmtChip)
	if err != nil {
		return fmt.Errorf("failed to initialize network bridge: %w", err)
	}
	defer bridge.Close()

	for _, t := range tunnels {
		link, err := netbridge.StartUDPLink(ctx, s, t.chipPort, t.spec.BindAddr, t.spec.PeerAddr)
		if err != nil {
			return fmt.Errorf("failed to bind -port %d (%s): %w", t.spec.FrontPort, t.spec.BindAddr, err)
		}
		defer link.Close()
		if t.spec.Speed != soc.SpeedAuto {
			s.SetPortSpeed(t.chipPort, t.spec.Speed)
		}
		peer := t.spec.PeerAddr
		if peer == "" {
			peer = "<learned>"
		}
		speedInfo := ""
		if t.spec.Speed != soc.SpeedAuto {
			speedInfo = ", speed=" + t.spec.Speed.String()
		}
		fmt.Fprintf(errOut, "[rtl51] Port %d (chip %d) UDP %s (peer=%s%s)\n",
			t.spec.FrontPort, t.chipPort, link.Addr(), peer, speedInfo)
	}

	if opts.httpAddr != "" {
		ln, err := bridge.StartTCPProxy(ctx, opts.httpAddr, 80)
		if err != nil {
			return fmt.Errorf("failed to listen on %s: %w", opts.httpAddr, err)
		}
		swMAC := s.SwitchMAC()
		fmt.Fprintf(errOut, "[rtl51] Forwarding http://%s -> switch %s:80 (mac=%s, port %d/chip %d, chip=0x%08X, otp=%s)\n",
			ln.Addr(), bridge.SwitchIP(), net.HardwareAddr(swMAC[:]), mgmtFront, mgmtChip, opts.info.ExpectedChipID, opts.info.OTPAlgo)
	}

	if len(patches) > 0 {
		fmt.Fprintf(errOut, "[rtl51] Notice: applied %d in-memory pre-boot flash patch(es) (input file is unchanged):\n", len(patches))
		for _, p := range patches {
			fmt.Fprintf(errOut, "[rtl51]   - %s\n", p)
		}
	}

	// Read stdin lines and forward to emulated UART RX. A blocked Read can't be interrupted,
	// so this goroutine outlives bootEmulator until the next input or process exit.
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := os.Stdin.Read(buf)
			if ctx.Err() != nil {
				return
			}
			if n > 0 {
				for _, b := range buf[:n] {
					if b == '\n' {
						s.SendSerial([]byte{'\r'})
					} else {
						s.SendSerial([]byte{b})
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()

	const stepChunk = 25_000
	const defaultFastBootCycles uint64 = 200_000_000 // vendor images reach their login prompt within 160M DW8051 cycles
	fastBootCycles := cmp.Or(opts.fastBootCycles, defaultFastBootCycles)
	sleep := opts.sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	now := opts.now
	if now == nil {
		now = time.Now
	}
	defer func() {
		if (opts.obs.warnUnsupported || opts.obs.strictUnsupported) && opts.unsupported != nil {
			if summary := opts.unsupported.FormatSummary(); summary != "" {
				fmt.Fprint(errOut, summary)
			}
		}
	}()

	// Idle emulation is paced to real time unless -turbo or -max-cycles asks for full speed. HTTP, serial
	// and front-port input lifts the pacing until inputBoost after the last of it.
	const inputBoost = 100 * time.Millisecond
	// A paced stretch that starts, or has fallen this far behind, paces from now instead of catching up.
	const maxPaceLag = 100 * time.Millisecond
	paced := !opts.turbo && opts.maxCycles == 0
	var boostUntil time.Time
	var due time.Time // when the wall clock catches up with the emulated clock
	for ctx.Err() == nil {
		if paced && (bridge.Busy() || s.InputPending()) {
			boostUntil = now().Add(inputBoost)
		}
		boost := s.CyclesSinceReset() < fastBootCycles || bridge.Busy() || now().Before(boostUntil)
		start, before := now(), s.Cycles()
		if boost {
			s.StepBatch(100_000)
		} else {
			s.StepBatch(stepChunk)
		}
		if opts.obs.strictUnsupported && opts.unsupported != nil {
			if first, ok := opts.unsupported.First(); ok {
				return fmt.Errorf("strict-unsupported triggered: %s", soc.FormatUnsupportedEvent(first))
			}
		}
		curCycles := s.Cycles()
		if opts.maxCycles > 0 && curCycles >= opts.maxCycles {
			break
		}
		switch {
		case boost || s.CyclesSinceReset() < fastBootCycles:
		case !paced:
			// Yield briefly when idle after initial boot so CPU usage stays reasonable while maintaining fast HTTP/CLI response.
			sleep(50 * time.Microsecond)
		default:
			// Sleep until the wall clock reaches the emulated time, waking at once for new input. The due
			// time runs on from the previous batch, so a sleep that overshot is made up by the next one.
			if start.Sub(due) > maxPaceLag {
				due = start
			}
			due = due.Add(batchDuration(curCycles-before, s.CyclesPerSecond()))
			for now().Before(due) && ctx.Err() == nil && !bridge.Busy() && !s.InputPending() {
				sleep(100 * time.Microsecond)
			}
		}
	}

	if opts.writeFlashPath != "" {
		if err := os.WriteFile(opts.writeFlashPath, s.FlashBytes(), 0o644); err != nil {
			return fmt.Errorf("failed to write flash image to %s: %w", opts.writeFlashPath, err)
		}
		fmt.Fprintf(errOut, "\n[rtl51] Persisted flash image to %s\n", opts.writeFlashPath)
		if len(patches) > 0 {
			fmt.Fprintf(errOut, "[rtl51] WARNING: %s contains emulator-injected pre-boot flash modifications (%s)\n",
				opts.writeFlashPath, strings.Join(patches, "; "))
		}
	}
	return nil
}

// batchDuration is the real time that cycles CPU cycles of emulated time take.
func batchDuration(cycles, cyclesPerSec uint64) time.Duration {
	if cyclesPerSec == 0 {
		return 0
	}
	return time.Duration(cycles) * time.Second / time.Duration(cyclesPerSec)
}
