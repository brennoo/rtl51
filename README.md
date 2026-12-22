# rtl51

[![CI](https://github.com/brennoo/rtl51/actions/workflows/ci.yml/badge.svg)](https://github.com/brennoo/rtl51/actions/workflows/ci.yml)

Many inexpensive managed and unmanaged switches (HRUI, Horaco, Hasivo, Sirivision, NICGIGA, TP-Link Easy Smart, and similar OEM boxes) are built around Realtek **RTL8372 / RTL8372N / RTL8373** or **RTL8367C / RTL8370B** switch ASICs controlled by an on-die **8051** microcontroller.

**`rtl51`** emulates the CPU, flash, and L2 switching fabric in pure Go so you can boot vendor and open-source `.bin` firmware on your laptop — Web UI, serial CLI, virtual cabling, and Wireshark capture included. RTL837x images run unmodified (with SPI OTP provisioned out-of-band); TP-Link Easy Smart images are re-signed in memory at boot with an emulator RSA-1024 `SignCheck` key when their UID signature does not already match. No root, no TAP devices, no hardware required.

![rtl51 booting firmware and serving the switch Web UI](demo.gif)

```
          firmware.bin (SPI NOR dump or web-upgrade .bin)
                                 │
                                 ▼
┌──────────────────────────────────────────────────────────────────┐
│  DW8051 CPU (banked Keil/SDCC)  ◄────►  SPI NOR Flash + OTP      │
│        │                  │                                      │
│      UART            Switchcore ASIC + L2 Forwarding Engine      │
│        │             (VLAN, STP, LACP, IGMP, RLDP, I2C PoE)      │
└────────┼──────────────────────┬───────────────────┬──────────────┘
         ▼                      ▼                   ▼
  stdin / stdout         gVisor netstack     UDP port tunnels
   (serial CLI)      http://127.0.0.1:8080   & per-port pcapng
```

## Quick Start

Grab a prebuilt binary from [Releases](https://github.com/brennoo/rtl51/releases), install via Go, or build from source:

```bash
git clone https://github.com/brennoo/rtl51.git && cd rtl51
go build ./cmd/rtl51

# Grab an RTLPlayground image (or any image listed in firmwares/firmwares.txt)
curl -fL -o firmwares/rtlplayground_v0_1_alpha_5_8c_1s.bin \
  https://github.com/RTLPlayground/firmware/releases/download/v0_1_alpha/rtlplayground_v0_1_alpha_5_8c_1s.bin

./rtl51 boot ./firmwares/rtlplayground_v0_1_alpha_5_8c_1s.bin
```

Or install just the CLI:

```bash
go install github.com/brennoo/rtl51/cmd/rtl51@latest
```

Once booted:
- **Serial console** is attached to `stdin`/`stdout` (`Ctrl+C` to exit; vendor CLI password shown by `rtl51 inspect`).
- **Web UI** is forwarded to `http://127.0.0.1:8080` (vendor default credentials: `admin` / `admin`; `RTLPlayground` has no login).
- **Read-only on disk by default**: input files are never modified; pass `-write-flash out.bin` to persist NVRAM/config changes on exit (when pre-boot in-memory patches such as TP-Link `SignCheck` re-signing were applied, `boot` logs a notice and flags the `-write-flash` output as modified).

## CLI & Lab Recipes

### Inspect, Checksum & SPI OTP

```bash
# Inspect image layout, chip ID, checksums, OTP/SignCheck status, default IP/MAC, and serial password
./rtl51 inspect ./firmwares/SWTG118AS-v2.0.bin
./rtl51 inspect -json './firmwares/TL-SG108Ev4.0_en_1.0.0_[20211021-rel.58928]_up.bin'

# Verify or recalculate 0x12345678 runtime header & payload checksums
./rtl51 checksum ./firmwares/HRRF_V200.2.5_ZX310S-4T2XH_0422.bin
./rtl51 checksum -o patched.bin modified.bin

# Generate SPI Flash Security Register (0x48) payload for a flash chip UID
./rtl51 otp -a v1-1       10093f3010093f30   # v1-algo1 (-a v1-2 for v1-algo2)
./rtl51 otp -a v2-1       e6632c25a344b330   # v2-algo1 (-a v2-2 for v2-algo2)
```

### L2 Explain, Hardware Tracing & Unsupported Accesses

```bash
# Explain L2 forwarding decisions (VLAN, STP, LAG, IGMP, flood/drop) in text or JSON Lines
./rtl51 boot -explain-l2 ./firmwares/SWTG118AS-v2.0.bin
./rtl51 boot -trace switch,reg,phy,irq,reset -trace-json -trace-file trace.jsonl ./firmwares/SWTG118AS-v2.0.bin

# Report unmodeled registers, indirect tables, or DW8051 features (use -strict-unsupported to fail fast)
./rtl51 boot -warn-unsupported ./firmwares/SWTG118AS-v2.0.bin
./rtl51 boot -strict-unsupported ./firmwares/rtlplayground_v0_1_alpha_5_8c_1s.bin
```

### Multi-Switch Labs & Wireshark Capture

Cable emulated switches together over localhost UDP and capture traffic across all ports in Wireshark:

```bash
# Cable port 2 on Switch A to port 2 on Switch B and capture Switch A's fabric
./rtl51 boot -http 127.0.0.1:8081 -pcap switch-a.pcapng \
  -port 2=127.0.0.1:10001,peer=127.0.0.1:10002 ./firmwares/SWTG118AS-v2.0.bin

./rtl51 boot -http 127.0.0.1:8082 -mac 02:00:00:00:00:02 \
  -port 2=127.0.0.1:10002,peer=127.0.0.1:10001 ./firmwares/SWTG118AS-v2.0.bin
```

## Architecture & Scope

| Package | Role | Highlights |
| :--- | :--- | :--- |
| `pkg/mcs51` | 8051 CPU | DW8051 core, `PSBANK` code banking, timers 0–2 (incl. T0 Mode 3), `CKCON`, idle mode, 2-level IRQ preemption |
| `pkg/chip` | Silicon metadata | Family descriptors, capabilities, chip IDs, `pkg/chip/regmap` register/bit constants |
| `pkg/board` | Physical boards | Front-to-chip port maps and physical board profiles (HRUI, TP-Link, `RTLPlayground`) |
| `pkg/firmware` | Image tools | Auto-detects chip/board/IP/passwords, OTP provisioning, TP-Link `SignCheck`, checksums, standalone `.bin` boot |
| `pkg/soc` | Shared SoC | SPI NOR flash + OTP, code banker, UART0, SFR register buses, `NICCore` DMA, `PortMux`, `Tracer`, `UnsupportedTracker`, `pcapng` |
| `pkg/fabric` | Switchcore fabric | Family-neutral L2 fabric (`rtl837x` 32-bit & `rtl8367` 16-bit engines for VLAN, STP, LACP, IGMP, RLDP, MIB, plus `Explain` trace) |
| `pkg/machine` | Emulator wiring | Dynamic-clock `Machine` root, flag/board/silicon precedence, explicit chip-family dispatch |
| `pkg/netbridge` | Host networking | User-space gVisor TCP/IP stack, Web UI HTTP proxy, localhost UDP port tunnels |

**Compatibility Matrix:** See [`docs/compatibility.md`](docs/compatibility.md) (generated from `pkg/chip`, `pkg/board`, and `pkg/firmware`) for per-family silicon models, hardware/L2 feature support, board profiles, and firmware formats.

**Not emulated:** sub-instruction bus/baud delays, RMON size-bucket counters (RTL837x only) & physical error counters, general hardware ACLs (only RTL837x rule 58 LACP and rule 60 BPDU traps), autonomous ASIC IGMP snooping, and QoS scheduling/storm control.

Hardware behavior, RTL837x and RTL8367C/RTL8370B core configurations, custom SFR mappings, and checked timer/baud formulas for the DW8051 core are documented in [`docs/reference/`](docs/reference/README.md).

## Reference Firmwares

The repo doesn't carry vendor firmware. [`firmwares/firmwares.txt`](firmwares/firmwares.txt) lists where the images I test against can be found, as `URL,name,sha256`, and [`firmwares/README.md`](firmwares/README.md) says what each one is. Any compatible image you already have works too.

## Testing

```bash
# drop reference images into firmwares/ first; tests that need a missing image skip
go test ./...
go test -race -short ./...
go test -race -run '^Fuzz' ./...
```

Integration tests boot the reference images end-to-end to exercise the Web UI, L2 protocols (VLAN, RSTP, LACP, IGMP, RLDP), MIB counters, soft reset, UDP tunnels, and `pcapng` capture.

## License & Credits

- **Source code:** [MIT License](LICENSE).
- **Firmware binaries:** Not included in this repository; all firmware belongs to its respective vendors and authors.
- **Credits:**
  - [up-n-atom/SWTG118AS](https://github.com/up-n-atom/SWTG118AS) — foundational re work: flash layout, register map, and SPI OTP (`encuid` / `encuid2`)
  - [JiaY-shi/rtl83xx](https://github.com/JiaY-shi/rtl83xx) — RTL837x switchcore and peripheral documentation
  - [logicog/RTLPlayground](https://github.com/logicog/RTLPlayground) — open-source firmware and board port profiles (MIT)
  - The [ServeTheHome](https://forums.servethehome.com/) community — OEM hardware teardowns and firmware dumps
