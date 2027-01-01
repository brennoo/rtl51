# DW8051 Interrupt Controller

This note documents the Synopsys DW8051 standard (6-source) and extended (13-source) interrupt units, priority arbitration, flag semantics, interrupt latency, and how [`pkg/mcs51`](../../pkg/mcs51), [`pkg/fabric/rtl837x`](../../pkg/fabric/rtl837x), and [`pkg/fabric/rtl8367`](../../pkg/fabric/rtl8367) model them.

---

## Interrupt Sources, Vectors, and Control SFRs

### Hardware behavior

The synthesis parameter `extd_intr` selects either the **6-source standard interrupt unit** (`DW8051_intr_0`, `extd_intr = 0`) or the **13-source extended interrupt unit** (`DW8051_intr_1`, `extd_intr = 1`). When an optional peripheral is excluded at synthesis time (`timer2 = 0` removes Timer 2; `serial = 1` removes Serial Port 1; `serial = 0` removes both serial ports), its interrupt never fires even if software writes its enable or flag bits.

| Natural Priority | Source | Vector | Flag Bit(s) | Auto-Clear on ISR Entry? | Enable Bit | Priority Bit | Unit |
| :---: | :--- | :---: | :--- | :--- | :--- | :--- | :--- |
| 0 (highest) | `pfi` (Power-fail, level, active high) | `0x0033` | `EICON.4` (`PFI`) | No (SW clears) | `EICON.5` (`EPFI`, ignores `EA`) | Fixed highest | Extended |
| 1 | `int0_n` (External 0, active low) | `0x0003` | `TCON.1` (`IE0`) | Yes if `IT0 = 1`; pin-driven if `IT0 = 0` | `IE.0` (`EX0`) | `IP.0` (`PX0`) | Standard |
| 2 | Timer 0 overflow | `0x000B` | `TCON.5` (`TF0`) | Yes | `IE.1` (`ET0`) | `IP.1` (`PT0`) | Standard |
| 3 | `int1_n` (External 1, active low) | `0x0013` | `TCON.3` (`IE1`) | Yes if `IT1 = 1`; pin-driven if `IT1 = 0` | `IE.2` (`EX1`) | `IP.2` (`PX1`) | Standard |
| 4 | Timer 1 overflow | `0x001B` | `TCON.7` (`TF1`) | Yes | `IE.3` (`ET1`) | `IP.3` (`PT1`) | Standard |
| 5 | Serial Port 0 RX/TX | `0x0023` | `SCON0.0` (`RI_0`) / `SCON0.1` (`TI_0`) | No (SW clears) | `IE.4` (`ES0`) | `IP.4` (`PS0`) | Standard |
| 6 | Timer 2 overflow / external | `0x002B` | `T2CON.7` (`TF2`) / `T2CON.6` (`EXF2`) | No (SW clears) | `IE.5` (`ET2`) | `IP.5` (`PT2`) | Standard (`timer2=1`) |
| 7 | Serial Port 1 RX/TX | `0x003B` | `SCON1.0` (`RI_1`) / `SCON1.1` (`TI_1`) | No (SW clears) | `IE.6` (`ES1`) | `IP.6` (`PS1`) | Extended (`serial=2`) |
| 8 | `int2` (External 2, rising edge) | `0x0043` | `EXIF.4` (`IE2`) | No (SW clears) | `EIE.0` (`EX2`) | `EIP.0` (`PX2`) | Extended |
| 9 | `int3_n` (External 3, falling edge) | `0x004B` | `EXIF.5` (`IE3`) | No (SW clears) | `EIE.1` (`EX3`) | `EIP.1` (`PX3`) | Extended |
| 10 | `int4` (External 4, rising edge) | `0x0053` | `EXIF.6` (`IE4`) | No (SW clears) | `EIE.2` (`EX4`) | `EIP.2` (`PX4`) | Extended |
| 11 | `int5_n` (External 5, falling edge) | `0x005B` | `EXIF.7` (`IE5`) | No (SW clears) | `EIE.3` (`EX5`) | `EIP.3` (`PX5`) | Extended |
| 12 (lowest) | `wdti` (External watchdog, rising edge) | `0x0063` | `EICON.3` (`WDTI`) | No (SW clears) | `EIE.4` (`EWDI`) | `EIP.4` (`PWDI`) | Extended |

Global masking: `IE.7` (`EA`) masks every interrupt source **except `pfi`**, which is enabled solely by `EICON.5` (`EPFI = 1`) regardless of `EA`.

Control SFR addresses and bit-addressability:

- **`IE` (`0xA8`, bit-addressable, reset `0x00`):** `[EA, ES1, ET2, ES0, ET1, EX1, ET0, EX0]`. (`ES1` reads as `0` when `extd_intr = 0`.)
- **`IP` (`0xB8`, bit-addressable, reset `0x80`):** `[1, PS1, PT2, PS0, PT1, PX1, PT0, PX0]`. (`IP.7` reads as `1`; `PS1` reads as `0` when `extd_intr = 0`.)
- **`EXIF` (`0x91`, *not* bit-addressable, reset `0x08`):** `[IE5, IE4, IE3, IE2, 1, 0, 0, 0]`. Present when `extd_intr = 1`.
- **`EICON` (`0xD8`, bit-addressable, reset `0x40`):** `[SMOD1, 1, EPFI, PFI, WDTI, 0, 0, 0]`. (`EPFI`, `PFI`, `WDTI` read as `0` when `extd_intr = 0`.)
- **`EIE` (`0xE8`, bit-addressable, reset `0xE0`):** `[1, 1, 1, EWDI, EX5, EX4, EX3, EX2]`. Present when `extd_intr = 1`.
- **`EIP` (`0xF8`, bit-addressable, reset `0xE0`):** `[1, 1, 1, PWDI, PX5, PX4, PX3, PX2]`. Present when `extd_intr = 1`.

### Applicability to RTL837x

- **Confirmed (`extd_intr = 1`):** Unmanaged (`SWTG118AS-v1.0-unmanaged@0x2018`), `RTLPlayground` (`@0x1599`), and managed runtimes (`C6_RF@0x30E7`) write `EIE` (`0xE8`), `EIP` (`0xF8`), and `EXIF` (`0x91`) (see [`rtl837x-core-configuration.md`](rtl837x-core-configuration.md#interrupt-wiring-and-optional-dw8051-features-not-evidenced)):
  - `ET0` (`0x000B`) and `EX1` (`int1_n`, `0x0013`, wired to NIC RX `RegNICIntSts` / `NIC.PumpIRQ` in [`pkg/fabric/rtl837x/nic.go`](../../pkg/fabric/rtl837x/nic.go)) are used by all 16 inspected images.
  - `ES0` (`0x0023`) has an RX ISR only in `RTLPlayground` (`0x017B`) and in the 4 KB bootloader of managed full flash dumps (`SWTG018AS-A`, `SWTG115AS`, `SWTG118AS-v2.0`, `SWTG124AS`); in managed update runtimes and unmanaged images, `0x0023` holds mid-function code.
- **Confirmed (`EX0` gating & `INT2`/`INT3` wakeup priority):**
  - `EX0` (`int0_n`, `0x0003`): Silicon probing (`IT0 = 0`) confirms switchcore `Reg 0x5F84` (`0x42`) and 10-port mask `Reg 0x5F34` (`0x03FF`) directly gate `int0_n` (`TCON.1` `IE0` clears immediately when either register is zeroed and reasserts when restored). Enabled (`SETB EX0`) **only** by unmanaged images (`SWTG118AS-v1.0-unmanaged@0x1F3F: d2 a8`, `SWTG024AS-v2-RTL8372N`); managed full-dump bootloaders reuse `0x0003` for code (so managed runtimes and `RTLPlayground` explicitly `CLR EX0`). Modeled via [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) (`ASIC.PumpEX0IRQ`) and [`pkg/soc/irq.go`](../../pkg/soc/irq.go) (`PumpEX0IRQ`).
  - `INT2` (`0x0043`, low priority) and `INT3` (`0x004B`, high priority via `SETB PX3`) are enabled in unmanaged images and `RTLPlayground`: `INT2` clears `EXIF.4`, executes `ORL PCON, #0x01` (Idle Mode), and adds `10` to `IRAM[0x1E]` (`'Z'` in `RTLPlayground`), while `INT3` clears `EXIF.5` and adds `20` to `IRAM[0x1E]` (`'W'` in `RTLPlayground`). Silicon probing **Confirms** that inside a low-priority ISR, `PCON.IDL` (`PCON.0 = 1`) **ignores** pending enabled low-priority interrupts and **only wakes when a high-priority interrupt fires** (`TestIdleModeInsideLowPriorityISRWakesOnlyOnHighPriority`), explaining why `INT3` requires `PX3 = 1` (pause/congestion sleep & wake purpose **Inferred** from twin threshold blocks at `Reg 0x5F88`–`0x5FC8`). Unmodeled in `pkg/fabric/rtl837x`.
- **Strong evidence / Inferred unused:** `ET1` (`0x001B`), `ET2` (`0x002B`, Timer 2 runs only as a baud generator where `TF2` never sets), `INT4` (`0x0053`), `INT5` (`0x005B`), `Serial Port 1` (`ES1`, `0x003B`), `pfi` (`0x0033`), and `wdti` (`0x0063`) never contain an `LJMP` in any of the 16 RTL837x images—their vector slots hold ordinary code, constant tables, or `RETI` stubs. All 13 DW8051 interrupt sources (`PFI`, `ES1`, `WDTI`, `ET1`, `ET2`, and `INT0`–`INT5`) are modeled in [`pkg/mcs51`](../../pkg/mcs51), and RTL8367 switchcore link-change `EX0` (`0x1101`/`0x1102`/`0x1106`/`0x1107`) is modeled in [`pkg/fabric/rtl8367`](../../pkg/fabric/rtl8367). `SetPFI`, `TriggerWDTI`, and `ReceiveSerial1` have no production callers on RTL837x/RTL8367; they are unwired unit-test / fuzz-only injection points.
- **Watchdog (`wdti` / `EIE.4` / `EICON.3`):** `rtl51` models no DW8051 watchdog counter, and nothing in production calls `TriggerWDTI()`. Sampling `SWTG118AS-v2.0.bin`, `rtlplayground_v0_1_alpha_5_8c_1s.bin`, and `HRRF_V200.2.5_ZX310S-4T2XH_0422.bin` across 90M instructions each through boot and login (batch-boundary sampling; a transient enable between samples would not be observed) never saw `EIE.4` (`EWDI`) set or `EICON.3` (`WDTI`) raised. Liveness detection therefore relies on a cycle-budget hang detector and `Machine.ResetCount()` rather than a watchdog oracle. Whether the SoC has an independent hardware watchdog *reset* outside DW8051 `wdti` is **Uncertain**.

### Implementation

- Source: [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.checkInterruptsMask`, `CPU.tryDispatchPriorityLevel`, `CPU.dispatchISR`, `CPU.SetPFI`, `CPU.TriggerWDTI`, `CPU.ReceiveSerial1`), [`pkg/fabric/rtl837x/nic.go`](../../pkg/fabric/rtl837x/nic.go) (`NIC.PumpIRQ`), [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`ASIC.PumpEX0IRQ`), [`pkg/firmware/container.go`](../../pkg/firmware/container.go) (`assembleFullFlash` synthesizing `LJMP 0x10xx` vector-forwarding stubs across `VecReset`, `VecExt0`..`VecTimer2`, and `VecExt2`..`VecExt5` when expanding standalone update images to full-flash layout)
- Relevant constants: `VecReset` (`0x0000`), `VecExt0` (`0x0003`), `VecTimer0` (`0x000B`), `VecExt1` (`0x0013`), `VecTimer1` (`0x001B`), `VecSerial` (`0x0023`), `VecTimer2` (`0x002B`), `VecPFI` (`0x0033`), `VecSerial1` (`0x003B`), `VecExt2` (`0x0043`), `VecExt3` (`0x004B`), `VecExt4` (`0x0053`), `VecExt5` (`0x005B`), `VecWDTI` (`0x0063`), `extInterrupts = 4`, `exifFlagShift = 4`, `extVectorStep = 8`

### Tests

- Existing:
  - [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go): `TestTimer1AndInterruptPriorityPreemption`, `TestInterruptLatency`, `TestExternalInterrupts`, `TestIdleModePCONWakesOnInterrupt`, `TestIdleModeInsideLowPriorityISRWakesOnlyOnHighPriority`, `TestSerialTXInterruptLevelTriggered`, `TestNaturalAndEqualPriorityInterruptArbitration`, `TestPFIPriorityTierAndNesting`, `TestSerialPort1AndES1Interrupt`, `TestWDTIInterruptAndPriority`
  - [`pkg/fabric/rtl837x/nic_test.go`](../../pkg/fabric/rtl837x/nic_test.go): `TestNICRXInterruptFlow`
  - [`pkg/fabric/rtl8367/registers_test.go`](../../pkg/fabric/rtl8367/registers_test.go): `TestEX0PortLinkInterruptGatingAnd8051Vector`
  - [`pkg/machine/machine_test.go`](../../pkg/machine/machine_test.go): `TestExpandedUpdateForwardsAllModeledInterruptVectors`

### References

- Synopsys DW8051 Databook v3.2a, Ch. 2 Tables 2-6 & 2-7 (SFR reset values and hardwired bits), pp. 2-28–2-32
- Synopsys DW8051 Databook v3.2a, Ch. 3 "Interrupts", "803x/805x Compatibility", "Interrupt SFRs", & "Interrupt Masking", Tables 3-14–3-22, pp. 3-37–3-48

### Caveats

- See the external-pin caveat in the section below.

---

## Priority Arbitration and Nesting

### Hardware behavior

Interrupt arbitration occurs in two stages:

1. **Priority level:** Three hardware priority levels exist when `extd_intr = 1` (two when `extd_intr = 0`):
   - **Highest:** `pfi` only (cannot be preempted by any interrupt).
   - **High:** Any source with its `IP` or `EIP` bit set to `1`. Can preempt an active Low-priority ISR, and when `extd_intr = 1` can be preempted only by `pfi`.
   - **Low:** Any source with its `IP` or `EIP` bit cleared to `0`. Can only be entered when no ISR is currently active.
2. **Natural priority:** Simultaneous requests within the same priority level (both High or both Low) are resolved by fixed natural priority (`1` through `12` in the table above; e.g., `int0_n` beats `int2` when both are programmed High). Natural priority only arbitrates *entry* among simultaneous requests—a Low-priority `int0_n` **cannot** preempt an already-executing Low-priority `int2` ISR.

Executing `RETI` (`0x32`) pops the 16-bit return `PC` from the internal RAM stack and clears the highest active priority-in-service state bit, allowing equal- or lower-priority interrupts to be serviced again (after one additional instruction).

### Applicability to RTL837x

- **Inferred from `DW8051_core` specification:** Three hardware priority levels (`PFI` > `IP`/`EIP` High > Low) apply across all 13 DW8051 interrupt sources; unmanaged firmware and `RTLPlayground` configure `EIP.1 = 1` (`PX3 = 1`) alongside low-priority `EX2` (though `INT2`/`INT3` are never asserted in `rtl51`).

### Implementation

- Source: [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.irqActiveMask`, `CPU.checkInterruptsMask`, `CPU.tryDispatchPriorityLevel`, `CPU.dispatchISR`), [`pkg/mcs51/opcodes.go`](../../pkg/mcs51/opcodes.go) (`case 0x32` `RETI`)
- Relevant state: `irqActiveMask` (`irqPrioLow = 0x01`, `irqPrioHigh = 0x02`, `irqPrioHighest = 0x04` for `PFI`)

### Tests

- Existing: [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go) — `TestTimer1AndInterruptPriorityPreemption` (Timer 1 High preempting Timer 0 Low), `TestExternalInterrupts` (`INT2` High via `EIP.0` preempting Timer 0 Low), `TestNaturalAndEqualPriorityInterruptArbitration` (verifies all 13 natural priorities and equal-level wait until `RETI`), `TestPFIPriorityTierAndNesting` (verifies `PFI` ignoring `EA`, 3-level preemption/unwind, and Idle Mode wakeup)

### References

- Synopsys DW8051 Databook v3.2a, Ch. 3 "Interrupt Processing" & "Interrupt Priorities", Tables 3-21 & 3-22, pp. 3-45–3-48

### Caveats

- None for 3-tier arbitration.

---

## External Interrupt Sampling, Flag Clearing, and Emulator Pin Workarounds

### Hardware behavior

The DW8051 samples external interrupt inputs once per instruction cycle on the rising edge of `clk` at the end of `C4`:

- **`int0_n` and `int1_n` (`TCON.0` `IT0`, `TCON.2` `IT1`):**
  - **Level-sensitive (`ITn = 0`):** `IEn` (`TCON.1` / `TCON.3`) tracks the inverted `intn_n` pin (`1` while sampled low, `0` while sampled high). Software **cannot** write `IEn` in level-sensitive mode, and hardware does not clear `IEn` on vectoring—the external peripheral must deassert `intn_n` before `RETI` or the ISR re-enters.
  - **Edge-sensitive (`ITn = 1`):** `IEn` latches `1` when `intn_n` is sampled high on one `C4` edge and low on the next (requiring at least `4 clk` high and `4 clk` low). Hardware **automatically clears `IEn`** when vectoring to the ISR, and software can also set or clear `IEn`.
- **`int2`–`int5_n` (`EXIF.4:7`):** Always edge-sensitive (`int2`/`int4` rising-edge active high; `int3_n`/`int5_n` falling-edge active low). Hardware latches `IE2`–`IE5`, and **software must clear** the flag in `EXIF` before returning from the ISR; setting `IE2`–`IE5` in software also triggers the interrupt if enabled.

### Applicability to RTL837x

- **Confirmed:** RTL837x NIC RX interrupts drive `EX1` (`TCON.3` `IE1`) until firmware acknowledges `RegNICIntSts` (`0x7854`).

### Implementation

- Source: [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.applyLevelPins`, `CPU.effectiveTCON`, `CPU.EffectiveTCON`, `CPU.ReadDirect`, `CPU.WriteDirect`, `CPU.SetINT0Pin`, `CPU.SetINT1Pin`, `CPU.INT0Low`, `CPU.INT1Low`, `CPU.tryDispatchPriorityLevel`, `CPU.Reset`), [`pkg/soc/irq.go`](../../pkg/soc/irq.go) (`PumpEX0IRQ`, `traceTCONIRQDelta`), [`pkg/soc/nic.go`](../../pkg/soc/nic.go) (`NICCore.PumpIRQ`), [`pkg/fabric/rtl837x/nic.go`](../../pkg/fabric/rtl837x/nic.go) (`NIC.PumpIRQ`), [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go) (`NIC.PumpIRQ`), [`pkg/soc/uart.go`](../../pkg/soc/uart.go) (`UARTConsole.AttachCPU`)

### Tests

- Existing: [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go) — `TestExternalInterrupts` (includes level-mode pin derivation/write masking, edge latching in `SetINTxPin`, and edge auto-clear), `TestResetPreservesPinsAndDefersInsideStep`, `TestSerialTXInterruptLevelTriggered`; [`pkg/soc/irq_test.go`](../../pkg/soc/irq_test.go) — `TestPumpEX0IRQLevelAndEdgeModes`; [`pkg/soc/nic_test.go`](../../pkg/soc/nic_test.go) — `TestNICCoreTraceNICAndIRQ`; [`pkg/fabric/rtl837x/nic_test.go`](../../pkg/fabric/rtl837x/nic_test.go) — `TestNICRXInterruptFlow`; [`pkg/fabric/rtl8367/nic_test.go`](../../pkg/fabric/rtl8367/nic_test.go)
- Needed: None beyond existing `IT0`/`IT1` and `NIC` level-driven pin coverage.

### References

- Synopsys DW8051 Databook v3.2a, Ch. 3 Table 3-3 (`TCON`), p. 3-5, Table 3-17 (`EXIF`), pp. 3-42–3-43, & "Interrupt Sampling", pp. 3-48–3-49

### Caveats

- **External pin (`int0_n`/`int1_n`) level derivation, edge latching & `NICCore.PumpIRQ`:** Outside Stop mode, `int0Low`/`int1Low` are preserved across `CPU.Reset()` (along with `pfiPin`). In level-sensitive mode (`ITn = 0`), `IEn` (`TCON.1`/`TCON.3`) is derived directly from `intnLow` on `ReadDirect(SFR_TCON)`, `pendingIRQMaskFor()`, `tryDispatchPriorityLevel()`, and `WriteStateHash()`, software writes to `IEn` are masked in `WriteDirect(SFR_TCON)`, and vectoring does **not** clear `IEn`. In edge-sensitive mode (`ITn = 1`), `SetINT0Pin`/`SetINT1Pin` latch `IEn` on falling edges (`high -> low`) and vectoring auto-clears `IEn`. For `EX0`, [`pkg/soc/irq.go`](../../pkg/soc/irq.go) (`PumpEX0IRQ`) drives `SetINT0Pin(!pending)` from `ASIC.EX0Pending()`; for the NIC (`EX1`), `NICCore.PumpIRQ(cpu, rxIEEnabled)` drives `SetINT1Pin(!(rxIEEnabled && RXIS))` as a level independent of `IE.EX1` (so polling `IE1` works when `EX1 == 0` and clearing `RXIS` or `RXIE` immediately de-asserts `int1_n`/`IE1` with no stale flag or spurious post-`RETI` re-entry). Both emit `TraceIRQ` deltas when enabled.

---

## Interrupt Hold-Off, Single-Step Rule, and Latency

### Hardware behavior

- **Instruction completion and 1-instruction hold-off:** The DW8051 always finishes the instruction in progress before servicing an interrupt. If that instruction is **`RETI`** or **any write to `IE`, `IP`, `EIE`, `EIP`, or `EICON`**, the core executes **one additional program instruction** before vectoring to any pending interrupt. This guarantees `RETI` cannot re-enter an ISR before advancing the interrupted task by at least one instruction (enabling hardware single-stepping); as a derived consequence, instruction pairs beginning with an `IE`/`IP`/`EICON` write execute their following instruction before any newly unmasked interrupt can vector.
- **Hardware vectoring (`LCALL`) and response latency:** Servicing an accepted interrupt pushes `PC` onto the stack and loads the target vector via an internal **`4`-instruction-cycle (`16 clk`) `LCALL`**.
  - **Minimum response time:** **`5` instruction cycles (`20 clk`)** — `1` cycle to sample/detect the interrupt plus `4` cycles for the hardware `LCALL`.
  - **Maximum response time:** **`13` instruction cycles (`52 clk`)** — stated by the databook for an interrupt arriving at the start of `RETI` followed by `MUL AB` or `DIV AB`: `1` (detect) `+ 3` (remaining `RETI` cycles) `+ 5` (`MUL`/`DIV`) `+ 4` (vector `LCALL`) `= 13` instruction cycles (assuming `MOVX` stretch `<= 3`; by the same formula, a 9-cycle `MOVX` with `stretch = 7` after `RETI` derives `1 + 3 + 9 + 4 = 17` instruction cycles).

### Applicability to RTL837x

- **Inferred from `DW8051_core` specification:** Standard DW8051 hold-off and 4-cycle vectoring apply to RTL837x.

### Implementation

- Source: [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.WriteDirect` setting `irqInhibit`, `CPU.dispatchableIRQMask`, `CPU.pendingIRQMaskFor`, `CPU.stepTimersAndInterrupts`, `CPU.advanceTimers`, `CPU.checkInterruptsMask`, `CPU.dispatchISR` adding `vectorCycles = 4`), [`pkg/mcs51/opcodes.go`](../../pkg/mcs51/opcodes.go) (`CPU.Step` capturing `enMask`/`preFlags`, clearing `irqInhibit`, `case 0x32` `RETI` setting `irqInhibit`)

### Tests

- Existing: [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go) — `TestInterruptLatency` (verifies 1-instruction hold-off after `SETB EA` and `RETI`, 5-cycle minimum latency on last-cycle timer overflows, `SETB TF0`, Idle Mode overflow wakeups, cycle-4 vs cycle-5 `MUL AB` overflow detection, 13-cycle `RETI` + `MUL AB` maximum latency, and `CLR TF0` / `MOV TCON` / `CLR TI` cancellation including final-cycle overflow deferral), `TestExternalInterrupts` (includes level-sensitive pin-held `IE0`/`IE1` retention and edge-sensitive auto-clear), `TestNaturalAndEqualPriorityInterruptArbitration` (verifies 1-instruction hold-off on writes to `IP`, `EIE`, and `EIP`), `TestIRQInhibitOpcodeAudit` (audits all `IE` write opcode classes and read-only accesses across `IE`/`IP`/`EIE`/`EIP`/`EICON`; `IP`/`EIE`/`EIP`/`EICON` write hold-offs remain covered by `TestNaturalAndEqualPriorityInterruptArbitration` and `TestPFIPriorityTierAndNesting`), `TestAdvanceTimersSinglePassMatchesSingleCycleReference` (differential sweep against a 1-cycle reference across `clk/12`, `clk/4`, `clk/2`, timer modes, and serial TX), `TestInterruptLatencyClk12PrescalerAndMasking` (verifies `clk/12` phase latency, masked flag isolation, priority preemption, and `PFI` with `EA = 0`)

### References

- Synopsys DW8051 Databook v3.2a, Ch. 3 "Interrupt Processing", "Interrupt Latency", & "Single-Step Operation", pp. 3-45, 3-49–3-50

### Caveats

- `CPU.Step()` captures `enMask` and `preFlags` before opcode execution, filters `preFlags` against post-opcode SFR flags (`pendingIRQMaskFor(preFlags)`) inside `stepTimersAndInterrupts` before calling `advanceTimers(cycles, trackEarly)` so software flag clears (e.g., `CLR TF0`, `MOV TCON`, `CLR TI`) cannot race with final-cycle overflows (*Inferred*: the Synopsys databook does not specify whether an instruction clearing a previously sampled flag cancels dispatch when the same source overflows again on that instruction's final cycle), and tracks overflows within the first `cycles - 1` cycles whenever timer/serial0 interrupts are enabled in `enMask`, modeling the `1`-cycle interrupt detection pipeline overlap alongside the `4`-cycle vector `LCALL` (`5` cycles total). Sub-cycle `C1`–`C4` external pin edge sampling remains modeled at instruction boundaries via `PumpIRQ`/`PumpRX`.
- When step tracking is enabled (`CPU.StepWithResult()` or `CPU.SetStepHook(StepNotifyIRQ, fn)` / `Machine.SetStepHook`), `dispatchISR()` populates `StepResult.IRQTaken` and `StepResult.IRQVector` so consumers (such as guest edge coverage) can observe and exclude asynchronous interrupt-entry edges. When `stepHook == nil` and `StepWithResult()` is unused, tracking is disabled with zero callback overhead.
- **Confirmed OEM bootloader double-`RETI` quirk (`FaultStrayRETI`):** In full-flash OEM dumps such as `SWTG118AS-v2.0.bin` (code offset `= file_offset - 2`), both the bootloader `ET0` wrapper (`@0x000D: 02 0f 41`, calling runtime vector `0x100B` via `?C?ICALL` at `@0x0F63: 7b 00 7a 10 79 0b ... 12 0a 2b 80 1e`) and the runtime `ET0` ISR (`0x36F7`) end with `RETI`. The runtime's `RETI` clears `irqActiveMask`, so the bootloader wrapper's second `RETI` (`@0x0FAC: 32`, code `0x0FAA`) executes with no active ISR and triggers `FaultStrayRETI` (440 hits over 90M steps; 0 other faults across `SWTG118AS-v2.0.bin`, `rtlplayground_v0_1_alpha_5_8c_1s.bin`, and `HRRF_V200.2.5_ZX310S-4T2XH_0422.bin`). Downstream fault oracles should allowlist this bootloader epilogue PC when monitoring affected OEM full-flash dumps.
