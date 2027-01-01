# DW8051 Serial Interfaces (UART)

This note documents the Synopsys DW8051 serial port modules (`DW8051_serial`), serial operating modes, `SCON`/`SBUF` flags, baud-rate equations, and the UART console emulation in [`pkg/soc`](../../pkg/soc), [`pkg/machine`](../../pkg/machine), and [`pkg/mcs51`](../../pkg/mcs51).

---

## Serial Port Architecture and Operating Modes

### Hardware behavior

The synthesis parameter `serial` (`0`, `1`, or `2`) selects zero, one (`Serial Port 0`), or two (`Serial Port 0` and `Serial Port 1`) UART/synchronous serial modules:

- **`Serial Port 0`:** Controlled via `SCON0` (`0x98`, bit-addressable, reset `0x00`) and `SBUF0` (`0x99`, reset `0x00`), with baud doubler `SMOD0` in `PCON.7` (`0x87`) and interrupt `ES0` (`IE.4`, vector `0x0023`). Can use **either Timer 1 or Timer 2** for Mode 1/3 baud generation.
- **`Serial Port 1`:** Present only when `serial = 2`. Controlled via `SCON1` (`0xC0`, bit-addressable, reset `0x00`) and `SBUF1` (`0xC1`, reset `0x00`), with baud doubler `SMOD1` in `EICON.7` (`0xD8`) and interrupt `ES1` (`IE.6`, vector `0x003B`, requiring `extd_intr = 1` for interrupts). Can use **Timer 1 only** (never Timer 2) for Mode 1/3 baud generation.

Unlike the DS80C320, the DW8051 does **not** implement framing-error detection or hardware slave-address comparison (`SADDR0`/`SADDR1`/`SADEN0`/`SADEN1` do not exist). Each port double-buffers received bytes in a holding register so a second frame can shift in before software reads the previous byte from `SBUF`. Writing `SBUF` loads the transmit shift register; reading `SBUF` reads the separate receive holding register.

`SCON0` (`0x98`) bit layout (`SCON1` at `0xC0` is identical with `_1` suffixes):

- **`SM0_0:SM1_0` (`SCON0.7:6`):** Operating mode select:
  - **`00b` — Mode 0 (Synchronous half-duplex, 8 data bits, no start/stop):** Data shifts LSB-first on `rxd0_in`/`rxd0_out` while `txd0` outputs the shift clock at `clk/12` (`SM2_0 = 0`) or `clk/4` (`SM2_0 = 1`).
  - **`01b` — Mode 1 (Asynchronous full-duplex UART, 10-bit frame):** `1` start bit (`0`), `8` data bits (LSB first), `1` stop bit (`1`), clocked by Timer 1 or Timer 2.
  - **`10b` — Mode 2 (Asynchronous full-duplex UART, 11-bit frame):** `1` start bit, `8` data bits, programmable 9th bit (`TB8_0` / `RB8_0`), `1` stop bit, clocked at `clk/64` (`SMOD0 = 0`) or `clk/32` (`SMOD0 = 1`).
  - **`11b` — Mode 3 (Asynchronous full-duplex UART, 11-bit frame):** Same 11-bit protocol as Mode 2, clocked by Timer 1 or Timer 2 like Mode 1.
- **`SM2_0` (`SCON0.5`):** In Mode 0, selects `clk/4` (`1`) vs. `clk/12` (`0`). In Mode 1, `SM2_0 = 1` suppresses `RI_0` unless a valid high stop bit is sampled. In Modes 2/3, `SM2_0 = 1` enables multiprocessor filtering (`RI_0` asserts only when the received 9th bit is `1`).
- **`REN_0` (`SCON0.4`):** Receive enable (`1` = enable reception).
- **`TB8_0` / `RB8_0` (`SCON0.3` / `SCON0.2`):** Transmit 9th bit (Modes 2/3) and received 9th bit (Modes 2/3) or received stop bit (Mode 1).
- **`TI_0` (`SCON0.1`):** Transmit interrupt flag. Asserted at the end of the 8th bit in Mode 0. In Mode 1, explicitly asserted `2` `clk` cycles after the stop bit is transmitted (`10` bit periods $+ 2$ `clk`; databook p. 3-27). In Modes 2 and 3, databook text states `TI_0` is set "when the stop bit is placed on the txd0 pin" (`pp. 3-18, 3-30, 3-32`), leaving an ambiguity between asserting at the start of the stop bit (`10` bit periods) vs. at the completion of the stop bit (`11` bit periods). **Must be cleared by software.**
- **`RI_0` (`SCON0.0`):** Receive interrupt flag. Asserted after sampling the 8th bit (Mode 0) or around the middle of the stop bit (Modes 1–3, provided `RI_0 == 0` and the `SM2_0` condition passes; otherwise the incoming frame is dropped without overwriting `SBUF0` or asserting `RI_0`). **Must be cleared by software.**

### Applicability to RTL837x

- **Confirmed (`serial = 2`, only `Serial Port 0` used by firmware):** Silicon Mode-2 (`clk/64`) testing on RTL8372 (`MOV SCON1, #0x80; MOV SBUF1, #0x55`) shifts out an 11-bit frame and asserts `TI_1 = 1` (`SCON1` reads back `0x82`), confirming `Serial Port 1` is synthesized in hardware (`serial = 2`). However, all 16 inspected RTL837x firmwares use **only `Serial Port 0`** (`SCON` `0x98`, `SBUF` `0x99`) in Mode 1 (8N1 asynchronous UART) clocked by Timer 2 (`T2CON = 0x34`):
  - Vendor managed images run at `57,600` baud with **polled TX** (`JNB TI, $`); an `ES0` (`0x0023`) RX ISR is installed **only in the 4 KB bootloader of full flash dumps** (`SWTG018AS-A`, `SWTG115AS`, `SWTG118AS-v2.0`, `SWTG124AS`), whereas standalone update runtimes have no `0x0023` vector.
  - Vendor unmanaged images (`SWTG118AS-v1.0-unmanaged`, `SWTG024AS-v2-RTL8372N`) switch `Reg 0x6040[5:4] = 3` (`20,800,000 Hz` literal) and initialize `9,600` baud (`RCAP2 = 0xFFBD`, ~`9,701` Bd at `20.8 MHz`), with no `0x0023` ISR.
  - `RTLPlayground` (`v0_1_alpha` images in `firmwares/`) runs at `115,200` baud (`RCAP2 = 0xFFDF`) with **interrupt-driven RX** (`0x017B` ISR tests **`RI` only** and pushes `SBUF` into a 128-byte `XDATA` ring) and **polled TX** (`putchar` at `0x01B0` polls with `JBC TI, $`).
  - Neither `SCON1` (`0xC0`) nor `SBUF1` (`0xC1`) nor `ES1` (`IE.6`) is referenced by any inspected image.
- **Unverified on silicon (Mode 2/3 `TI` cycle edge):** While Mode 2 operation and `TI_1` assertion on Port 1 have been confirmed on RTL8372 (`SCON1 = 0x82`), exact cycle-level timing of `TI` assertion in Modes 2 and 3 (10-bit start-of-stop-bit vs. 11-bit end-of-stop-bit) has not been measured on physical silicon. All 16 inspected switch firmwares strictly configure Mode 1 on Port 0, so Mode 2/3 timing does not affect real-world firmware execution.

### Implementation

- Source: [`pkg/soc/uart.go`](../../pkg/soc/uart.go) (`UARTConsole.AttachCPU`, `serial0FrameCycles`, `UARTConsole.Send`, `UARTConsole.PumpRX`, `UARTConsole.Reset`), [`pkg/machine/machine.go`](../../pkg/machine/machine.go) (`Machine.SendSerial`, `Machine.StepBatch`), [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`SFR_SCON`, `SFR_SBUF`, `SFR_SCON1`, `SFR_SBUF1`, `CPU.StartSerial0TX`, `CPU.ReceiveSerial1`, `CPU.tryDispatchPriorityLevel`), [`pkg/firmware/image.go`](../../pkg/firmware/image.go) (`ImageInfo.SerialBaud`)
- Relevant registers/constants: `SFR_SCON` (`0x98`), `SFR_SBUF` (`0x99`), `VecSerial` (`0x0023`), `SFR_SCON1` (`0xC0`), `SFR_SBUF1` (`0xC1`), `VecSerial1` (`0x003B`)

How `UARTConsole` models `Serial Port 0`:

1. **Cycle-timed TX & separate RX holding register:** Writing `SBUF` (`0x99`) streams the byte to `UARTConsole.Out` without clobbering the RX holding byte in `CPU.SFR[SFR_SBUF-0x80]`, then calls `serial0FrameCycles(cpu, t2conTCLK)` and `cpu.StartSerial0TX(cycles)` so `TI` (`SCON.1 = 1`) asserts after the programmed baud frame completes (`8` or `24` cycles in Mode 0, `88` or `176` cycles in Mode 2, `10 * bitCycles` in Mode 1, `11 * bitCycles` in Mode 3; `serial0TXSkipStep` ensures the countdown starts cleanly on the first cycle after the `SBUF`-writing instruction even when the baud timer is initially stopped or gated).
2. **Level-triggered `TI` and `SCON` writes:** `SFR_SCON` writes store `val` verbatim without forcing `TI = 1`, and `CPU.pendingIRQMask()` / `CPU.tryDispatchPriorityLevel()` OR `SCON.0` (`RI`) and `SCON.1` (`TI`) directly into `VecSerial` (`0x0023`), matching hardware level-triggered semantics (and verified across managed/unmanaged/TP-Link polled TX `SCON = 0x50` + `SETB TI` init sequences such as `SWTG118AS-v2.0.bin@0x042e5`, `SWTG118AS-v1.0-unmanaged.bin@0x01ed1`, `rtlplayground_v0_1_alpha_5_8c_1s.bin@0x1f4f`, and `tplink.save.bin@0x1c0d5`).
3. **`REN`-gated RX buffering and baud-paced cooldown (`rxReadyCycle`):** Whereas real DW8051 hardware drops an incoming frame if `RI == 1`, `PumpRX()` holds queued host bytes in `rxBuf` while `SCON.4` (`REN`) is `0` or `RI == 1`, and pops the next byte into `SBUF` (setting `RI` `SCON.0 = 1`) only once firmware enables `REN == 1` and clears `RI == 0` (`CLR RI`, `0xC2 0x98`). When firmware clears `RI` (`1 -> 0`), `UARTConsole` stores the new `SCON` value and arms `rxReadyCycle = cpu.Cycles + cycles` using `serial0FrameCycles(cpu, t2conRCLK)` (selecting Timer 2 via `T2CON.5` `RCLK`, not `T2CON.4` `TCLK`), replacing the legacy fixed 2,000-step `rxCooldown` so inter-byte spacing follows emulated baud cycles even across Idle or multi-cycle instructions and echo `putchar` XON/XOFF checks (`JNB RI, ...`) do not prematurely swallow the next input character.

4. **`Serial Port 1` (`SCON1` `0xC0`, `SBUF1` `0xC1`, `ES1` `0x003B`):** Modeled as a stub directly in `pkg/mcs51` (writes to `SFR_SBUF1` assert `TI_1 = SCON1.1` immediately without baud timing and report `"sbuf1"` via `CPU.OnUnsupported`; RX and TX share `SFR_SBUF1`; `CPU.ReceiveSerial1(b)` delivers RX bytes when `REN_1 = SCON1.4` is set and `RI_1 = SCON1.0` is clear and is an unwired fuzz-only/unit-test injection point with no production callers; `IE.6`/`IP.6` dispatch `VecSerial1` without auto-clearing `RI_1`/`TI_1`). No host `UARTConsole` stream is attached to Port 1 because switch firmwares only use Port 0.

### Tests

- Existing:
  - [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go): `TestInterruptLatency` (persistent `RI` re-entry after `RETI + 1`), `TestSerialTXInterruptLevelTriggered`, `TestSerialTXGatedByBaudRateGenerator`, `TestSerialPort1AndES1Interrupt`
  - [`pkg/soc/uart_test.go`](../../pkg/soc/uart_test.go): `TestUARTConsolePolledAndIRQDrivenTX`, `TestUARTConsoleTXTimingModes`, `TestUARTConsoleRXTimingModes` (verifies `RCLK` vs. `TCLK` split and Mode 0–3 RX frame pacing), `TestUARTConsoleRXCooldownAndReset` (verifies `REN` gating, baud-paced inter-byte timing invariance across `NOP`/Idle/`SJMP`, and `Reset`), `TestUARTConsoleTXPreservedWhenTimerInitiallyStopped` (includes `Step()`-executed `MOV SBUF` subtests for stopped Timer 1/2, `GATE1`-gated Timer 1, and immediate pending `ET0` vector `LCALL` cycle accounting)
  - [`pkg/machine/machine_rtl837x_test.go`](../../pkg/machine/machine_rtl837x_test.go): non-`-short` boot tests `TestBootSWTG118ASV2` and `TestBootRTLPlayground`
- Needed: None.

### References

- Synopsys DW8051 Databook v3.2a, Ch. 3 "Serial Interface", "803x/805x Compatibility", "Mode 0", "Mode 1", "Mode 2", "Mode 3", & "Multiprocessor Communications", Tables 3-7–3-10, Figures 3-7–3-16, pp. 3-16–3-35
- Synopsys DW8051 Databook v3.2a, Appendix B "Serial Ports", p. B-2

### Caveats

- **Lossless host RX buffering:** `PumpRX()` retains unread host bytes in `rxBuf` while `REN == 0` or `RI == 1` instead of dropping overrun frames as hardware does.
- **Byte-stream host output:** `UARTConsole.Out` receives each transmitted byte on `SBUF` write while `TI` (and `VecSerial` TX interrupts) are cycle-delayed until the programmed frame shift duration finishes; Mode 0 synchronous clock edges and 9th-bit (`TB8`/`RB8`/`SM2`) framing remain unmodeled.
- **Mode 2/3 `TI` assertion boundary:** `serial0FrameCycles()` models Modes 2 and 3 as full 11-bit frame durations (`88`/`176` cycles in Mode 2; `11 * bitCycles` in Mode 3) matching Mode 1's post-stop-bit completion behavior, rather than 10-bit start-of-stop-bit timing ("when the stop bit is placed on the pin").
- **Sub-cycle Mode 1 `+2 clk` latency:** The databook specifies that Mode 1 asserts `TI` 2 `clk` cycles after the stop bit finishes shifting. Since DW8051 machine cycles are 4 `clk` periods, this 2-clock pipeline delay is $0.5$ instruction cycles, which quantizes to $0$ in the integer cycle timebase (`serial0FrameCycles()` returns $10 \times \text{bitCycles}$). Software cannot observe sub-cycle timing because instructions execute on 4-clock cycle boundaries and polling loops (`JNB TI, $`) take 4 instruction cycles (16 `clk`).
- **One-time frame duration snapshot:** `serial0FrameCycles()` calculates the full frame duration in CPU instruction cycles at the instant `SBUF` is written (using `t2conTCLK`) or `RI` is cleared (using `t2conRCLK`) regardless of whether the baud timer is currently running. While `advanceTimers()` dynamically pauses the TX countdown whenever the selected baud timer is stopped (`TR1 = 0` or `TR2 = 0`) or inhibited by pin gating (`GATE1 = 1` with `int1_n` low), RX pacing compares `cpu.Cycles` directly against `rxReadyCycle` without pausing on `TR1`/`TR2` stop, and mid-frame changes to reload registers (`TH1`, `RCAP2`) or prescalers (`CKCON.T1M`, `PCON.SMOD0`) do not dynamically rescale the remaining frame cycles. If a single `SCON` write both changes the serial mode and clears `RI`, `rxReadyCycle` uses the newly written mode's timing rather than the mode active when the prior byte arrived. No inspected firmware modifies baud timers mid-transmission.

---

## Baud-Rate Generation and Checked Examples

### Hardware behavior

Define:

- $f_{\text{clk}}$: system clock frequency on `clk` ($\text{Hz}$).
- $\text{SMOD}x \in \{0, 1\}$: baud-rate doubler bit (`PCON.7` `SMOD0` for Serial Port 0; `EICON.7` `SMOD1` for Serial Port 1).
- $d_1 \in \{4, 12\}$: Timer 1 internal prescaler (`12` when `CKCON.4` `T1M = 0`; `4` when `T1M = 1`).
- $\text{TH1} \in [0, 255]$: Timer 1 Mode 2 auto-reload value.
- $\text{RCAP2} = (\text{RCAP2H} \ll 8) \mid \text{RCAP2L} \in [0, 65535]$: Timer 2 16-bit auto-reload value.

All four baud-rate equations below are directly specified by the Synopsys databook (with $d_1 \in \{4, 12\}$ generalized for `CKCON.4` per `p. 3-25`):

1. **Mode 0 (Synchronous shift clock):**
   $$\text{Baud Rate}_{\text{M0}} = \frac{f_{\text{clk}}}{12} \quad (\text{SM2\_}x = 0), \qquad \text{Baud Rate}_{\text{M0}} = \frac{f_{\text{clk}}}{4} \quad (\text{SM2\_}x = 1)$$

2. **Mode 2 (Fixed clock divider):**
   $$\text{Baud Rate}_{\text{M2}} = \frac{2^{\text{SMOD}x}}{64} \times f_{\text{clk}}$$

3. **Modes 1 and 3 clocked by Timer 1 (Mode 2 auto-reload, `C/T1 = 0`, `RCLK = 0` / `TCLK = 0`):**
   $$\text{Baud Rate}_{\text{T1}} = \frac{2^{\text{SMOD}x}}{32} \times f_{\text{overflow,T1}} = \frac{2^{\text{SMOD}x}}{32} \times \frac{f_{\text{clk}}}{d_1 \times (256 - \text{TH1})}$$
   Solving for $\text{TH1}$ when `T1M = 0` ($d_1 = 12$, so $32 \times 12 = 384$):
   $$\text{TH1} = 256 - \frac{2^{\text{SMOD}x} \times f_{\text{clk}}}{384 \times \text{Baud Rate}}$$

4. **Modes 1 and 3 on Serial Port 0 clocked by Timer 2 (`RCLK = 1` for RX and/or `TCLK = 1` for TX, `C/T2 = 0`):**
   Setting `RCLK = 1` or `TCLK = 1` switches Timer 2 to `clk/2` (ignoring `CKCON.5` `T2M`) and divides Timer 2 overflow by `16` (ignoring `PCON.7` `SMOD0`):
   $$\text{Baud Rate}_{\text{T2}} = \frac{f_{\text{overflow,T2}}}{16} = \frac{f_{\text{clk}}}{32 \times (65536 - \text{RCAP2})}$$
   $$\text{RCAP2} = 65536 - \frac{f_{\text{clk}}}{32 \times \text{Baud Rate}}$$
   Note that `RCLK` and `TCLK` are independent, so Serial Port 0 can theoretically use Timer 2 for RX and Timer 1 for TX (or vice versa).

### Checked Numeric Examples

1. **Timer 1 Mode 2 at classic `11.0592 MHz` (`Table 3-11` verification):**
   With $f_{\text{clk}} = 11{,}059{,}200\text{ Hz}$, $\text{SMOD0} = 1$, $\text{T1M} = 0$ ($d_1 = 12$), and $\text{TH1} = \text{0xFF}$ ($255$):
   $$\text{Baud Rate}_{\text{T1}} = \frac{2^1}{32} \times \frac{11{,}059{,}200}{12 \times (256 - 255)} = \frac{11{,}059{,}200}{192} = 57{,}600\text{ Bd (exact)}$$

2. **Timer 2 on RTL837x (`57,600` Bd managed, `9,600` Bd unmanaged, & `115,200` Bd `RTLPlayground`):**
   - **Managed `57,600` Bd at `125 MHz`** (runtime $\text{RCAP2} = 65536 - \lfloor 125{,}000{,}000 / 1{,}843{,}200 \rfloor = 65536 - 67 = 65469 = \text{0xFFBD}$):
     $$\text{Baud Rate}_{\text{T2}} = \frac{125{,}000{,}000}{32 \times 67} = \frac{125{,}000{,}000}{2{,}144} \approx 58{,}302.24\text{ Bd} \quad (+1.22\%)$$
   - **Unmanaged `9,600` Bd at `20.8 MHz`** (runtime $\text{RCAP2} = 65536 - \lfloor 20{,}800{,}000 / 307{,}200 \rfloor = 65536 - 67 = \text{0xFFBD}$):
     $$\text{Baud Rate}_{\text{T2}} = \frac{20{,}800{,}000}{32 \times 67} = \frac{20{,}800{,}000}{2{,}144} \approx 9{,}701.49\text{ Bd} \quad (+1.06\%\text{ at }20.8\text{ MHz; }+1.22\%\text{ at }20.833\text{ MHz})$$
   - **`RTLPlayground` `115,200` Bd at `125 MHz`** (`@0x1F46: 75 cb ff 75 ca df`, hardcoded $\text{RCAP2} = 65536 - \lfloor 125{,}000{,}000 / (32 \times 115{,}200) \rfloor = 65536 - 33 = 65503 = \text{0xFFDF}$):
     $$\text{Baud Rate}_{\text{T2}} = \frac{125{,}000{,}000}{32 \times 33} = \frac{125{,}000{,}000}{1{,}056} \approx 118{,}371.21\text{ Bd} \quad (+2.75\%)$$

### Applicability to RTL837x

- **Confirmed *(clock mode per image)*:** Firmware configures Timer 2 Baud-Rate Generator Mode (`T2CON = 0x34`) with $f_{\text{clk}} = 125\text{ MHz}$ (`Reg 0x6040[5:4] = 0` on managed images and `RTLPlayground`) or $20.8\text{ MHz}$ (`Reg 0x6040[5:4] = 3` on unmanaged images); `CPU.advanceTimers()` advances `TH2:TL2` at `clk/2` (`2` ticks/instruction cycle) without setting `TF2`.

### Implementation

- Source: [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.advanceTimers`, Timer 2 baud-generator path, `CPU.StartSerial0TX`), [`pkg/soc/uart.go`](../../pkg/soc/uart.go) (`serial0FrameCycles`), [`pkg/fabric/rtl837x/fabric.go`](../../pkg/fabric/rtl837x/fabric.go) (`SystemClockHz`)

### Tests

- Existing: [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go) — `TestTimerClocksFollowCKCON` (verifies Timer 2 `clk/2` reload without `TF2`), `TestSerialTXGatedByBaudRateGenerator` (verifies GATE1 pin gating, TR1, and TR2 dynamically pause and resume serial TX countdown); [`pkg/soc/uart_test.go`](../../pkg/soc/uart_test.go) — `TestUARTConsoleTXTimingModes` (verifies Mode 0/1/2/3 TX frame durations against Timer 1, Timer 2, `SMOD0`, `CKCON.T1M`, and `SM2`), `TestUARTConsoleTXPreservedWhenTimerInitiallyStopped` (verifies TX countdown arming and completion when TR1 or TR2 is started subsequent to writing SBUF)
- Needed: None.

### References

- Synopsys DW8051 Databook v3.2a, Ch. 3 "Baud Rate Generator Mode", pp. 3-15–3-16, "Mode 1 Baud Rate", Tables 3-11 & 3-12, pp. 3-24–3-27, & "Mode 2", p. 3-30

### Caveats

- **One-time baud configuration sampling:** `serial0FrameCycles()` in `pkg/soc/uart.go` samples `TH1`, `RCAP2H:RCAP2L`, `PCON.7` (`SMOD0`), and `CKCON.4` (`T1M`) at `SBUF` write time (`t2conTCLK` for TX) or `RI` clear time (`t2conRCLK` for RX) to compute the frame duration without requiring `TR1 = 1` or `TR2 = 1` up front. Initial or mid-frame timer halts (`TR1 = 0` / `TR2 = 0`) or pin gating (`GATE1 = 1` with `int1_n` low) dynamically freeze and resume `serial0TXRemaining` in `advanceTimers()`, while RX pacing compares `cpu.Cycles` against `rxReadyCycle`; changes to reload rates or divisors do not dynamically rescale remaining cycles.
