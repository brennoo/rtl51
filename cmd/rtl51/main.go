package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"net"
	"os"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/machine"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "inspect":
		cmdInspect(os.Args[2:])
	case "checksum":
		cmdChecksum(os.Args[2:])
	case "otp":
		cmdOTP(os.Args[2:])
	case "boot":
		cmdBoot(os.Args[2:])
	default:
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `Usage: rtl51 <command> [options]

Commands:
  inspect [-json] <firmware.bin>       Inspect firmware layout, checksums, chip spec, and config
  checksum [-o out.bin] <firmware.bin> Verify or recalculate firmware header/payload checksums
  otp [-a v1-1|v1-2|v2-1|v2-2] <uid>   Generate SPI Flash Security Register (0x48) payload for UID
  boot [options] <firmware.bin>        Boot and emulate a vanilla switch firmware image
`)
}

func cmdInspect(args []string) {
	fs := flag.NewFlagSet("inspect", flag.ExitOnError)
	jsonOut := fs.Bool("json", false, "Emit inspection metadata as JSON")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: rtl51 inspect [-json] <firmware.bin>")
		os.Exit(1)
	}
	_, info, err := firmware.LoadReadOnly(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if *jsonOut {
		if err := writeInspectJSON(os.Stdout, info); err != nil {
			fmt.Fprintf(os.Stderr, "Error formatting JSON: %v\n", err)
			os.Exit(1)
		}
		return
	}
	writeInspectText(os.Stdout, info)
}

func cmdChecksum(args []string) {
	fs := flag.NewFlagSet("checksum", flag.ExitOnError)
	outPath := fs.String("o", "", "Write updated firmware image to this path (input file is never modified in place)")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: rtl51 checksum [-o out.bin] <firmware.bin>")
		os.Exit(1)
	}
	raw, info, err := firmware.LoadReadOnly(fs.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if info.Header == nil {
		fmt.Fprintln(os.Stderr, "Error: image does not have a runtime header")
		os.Exit(1)
	}
	fmt.Printf("Header Sum:  0x%08X (expected 0x%08X)\n", info.Header.HeaderSum, info.ComputedHeaderSum)
	fmt.Printf("Payload Sum: 0x%08X (expected 0x%08X)\n", info.Header.PayloadSum, info.ComputedPayloadSum)
	if *outPath != "" {
		updated, newHdr, err := firmware.UpdateChecksum(raw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error updating checksum: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*outPath, updated, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing %s: %v\n", *outPath, err)
			os.Exit(1)
		}
		fmt.Printf("Wrote updated image to %s (HeaderSum=0x%08X, PayloadSum=0x%08X)\n",
			*outPath, newHdr.HeaderSum, newHdr.PayloadSum)
		return
	}
	if !info.ChecksumValid {
		os.Exit(1)
	}
}

func cmdOTP(args []string) {
	fs := flag.NewFlagSet("otp", flag.ExitOnError)
	algoStr := fs.String("a", "v2-1", "OTP algorithm: v1-1 (encuid.py), v1-2 (S25G), v2-1 (encuid2 -a 1), v2-2 (encuid2 -a 2)")
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: rtl51 otp [-a v1-1|v1-2|v2-1|v2-2] <uid-hex>")
		os.Exit(1)
	}
	uidBytes, err := hex.DecodeString(fs.Arg(0))
	if err != nil || (len(uidBytes) != 4 && len(uidBytes) != 8) {
		fmt.Fprintln(os.Stderr, "Error: <uid-hex> must be 8 or 16 hex characters")
		os.Exit(1)
	}
	var uid [8]byte
	copy(uid[:], uidBytes)

	var algo firmware.OTPAlgo
	switch *algoStr {
	case "v1-1", "v1", "0":
		algo = firmware.OTPAlgoV1_1
	case "v1-2":
		algo = firmware.OTPAlgoV1_2
	case "v2-1", "1":
		algo = firmware.OTPAlgoV2_1
	case "v2-2", "2":
		algo = firmware.OTPAlgoV2_2
	default:
		fmt.Fprintf(os.Stderr, "Unknown algorithm %q\n", *algoStr)
		os.Exit(1)
	}
	otp, err := firmware.GenerateOTP(algo, uid)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	if algo == firmware.OTPAlgoV1_1 || algo == firmware.OTPAlgoV1_2 {
		fmt.Printf("ASCII: %s\n", string(otp))
	}
	fmt.Printf("Hex:   %s\n", hex.EncodeToString(otp))
}

func cmdBoot(args []string) {
	fs := flag.NewFlagSet("boot", flag.ExitOnError)
	var opts bootOptions
	var macStr string
	fs.StringVar(&opts.httpAddr, "http", "127.0.0.1:8080", "Host address to forward HTTP traffic into the emulated switch")
	fs.StringVar(&macStr, "mac", "", "Optional hardware MAC address override in memory (e.g. 02:00:00:00:00:02)")
	fs.StringVar(&opts.writeFlashPath, "write-flash", "", "Optional output file path to persist in-memory flash modifications on exit")
	fs.Uint64Var(&opts.maxCycles, "max-cycles", 0, "Optional maximum CPU cycles to execute (0 = run until interrupted)")
	fs.BoolVar(&opts.turbo, "turbo", false, "Run at full speed instead of pacing the idle emulation loop to real time")
	fs.StringVar(&opts.pcapPath, "pcap", "", "Optional output file path to write per-port pcapng capture")
	fs.StringVar(&opts.portMap, "portmap", "", "Optional comma-separated front-to-chip port map (e.g. 4,5,6,7,8,3)")
	fs.IntVar(&opts.mgmtFrontPort, "mgmt-port", 1, "1-based front-panel port for the gVisor management host")
	fs.BoolVar(&opts.obs.explainL2, "explain-l2", false, "Emit L2 switch forwarding decision traces (shorthand for -trace switch)")
	fs.StringVar(&opts.obs.trace, "trace", "", "Comma-separated trace categories (switch,reg,phy,flash,nic,irq,reset,all,none)")
	fs.StringVar(&opts.obs.traceFile, "trace-file", "", "Optional file path for trace output (defaults to stderr)")
	fs.BoolVar(&opts.obs.traceJSON, "trace-json", false, "Format trace output as JSON Lines instead of text")
	fs.BoolVar(&opts.obs.warnUnsupported, "warn-unsupported", false, "Log unmodeled hardware accesses on first hit and print a summary on exit")
	fs.BoolVar(&opts.obs.strictUnsupported, "strict-unsupported", false, "Fail and exit non-zero on the first unmodeled hardware access")
	fs.Func("port", "Repeatable UDP port tunnel: <front>=<bind [host]:port>[,peer=<host:port>][,speed=<rate>]", func(v string) error {
		opts.portSpecs = append(opts.portSpecs, v)
		return nil
	})
	_ = fs.Parse(args)
	if fs.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "Usage: rtl51 boot [options] <firmware.bin>")
		os.Exit(1)
	}

	var overrideMAC net.HardwareAddr
	if macStr != "" {
		var err error
		overrideMAC, err = net.ParseMAC(macStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error parsing -mac %q: %v\n", macStr, err)
			os.Exit(1)
		}
	}

	tracer, unsupported, traceCloser, err := buildObservability(opts.obs, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error configuring observability: %v\n", err)
		os.Exit(1)
	}
	closeTrace := func() {
		if traceCloser != nil {
			_ = traceCloser.Close()
		}
	}

	raw, info, err := firmware.LoadReadOnly(fs.Arg(0))
	if err != nil {
		closeTrace()
		fmt.Fprintf(os.Stderr, "Error loading firmware: %v\n", err)
		os.Exit(1)
	}
	if len(overrideMAC) > 0 {
		raw, info, err = firmware.OverrideMAC(raw, info, overrideMAC)
		if err != nil {
			closeTrace()
			fmt.Fprintf(os.Stderr, "Error applying -mac: %v\n", err)
			os.Exit(1)
		}
	}

	emuSoc, err := machine.New(raw, info, machine.Options{
		SerialOut:         os.Stdout,
		PortMap:           opts.portMap,
		Tracer:            tracer,
		Unsupported:       unsupported,
		StrictUnsupported: opts.obs.strictUnsupported,
	})
	if err != nil {
		closeTrace()
		fmt.Fprintf(os.Stderr, "Error initializing machine: %v\n", err)
		os.Exit(1)
	}

	opts.portMap = ""
	opts.info = emuSoc.Info
	opts.unsupported = unsupported
	opts.errOut = os.Stderr
	err = bootEmulator(emuSoc, opts)
	closeTrace()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
