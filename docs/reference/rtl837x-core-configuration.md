# RTL837x DW8051 Core Configuration

This note records how Realtek instantiates and integrates the Synopsys `DW8051_core` macrocell inside the **RTL8372 / RTL8372N / RTL8373** switch SoC family, separating **hardware-evidenced facts** from **firmware observations** and **emulator conventions**.

Confidence levels used throughout this document:

- **Confirmed:** Proven directly by unmodified target firmware execution, DW8051 non-optional architecture, or chip register/SFR decoding required to boot.
- **Strong evidence:** Independently corroborated by multiple firmware constants or calculations, though not directly inspected from RTL netlists or silicon datasheets.
- **Inferred:** Consistent with firmware behavior and DW8051 synthesis rules, with no contradicting evidence, but alternative hardware tie-offs would behave identically for existing firmware.
- **Unknown:** Cannot be determined from available firmware images or public documentation.

---

## DW8051 Synthesis Parameter Matrix

Synopsys `DW8051_core` exposes five synthesis-time parameters (`Databook v3.2a, Table 2-2, pp. 2-8–2-9` & `Table 4-5, pp. 4-13–4-14`, which spells `ram_256` as `ram256`):

| DW8051 Parameter | Legal Range | RTL837x Value | Confidence | Evidence & `rtl51` Mapping |
| :--- | :--- | :--- | :--- | :--- |
| *(Clocks / cycle)* | Fixed `4` | `4 clk` / instruction cycle | **Confirmed** | Fixed in `DW8051_core` (`Table 1-1, p. 1-8`); firmware configures `CKCON` (`0x8E`) and 4-clock timer/baud dividers. Modeled in [`pkg/mcs51/opcodes.go`](../../pkg/mcs51/opcodes.go) (`dwCycles`) and [`pkg/fabric/rtl837x/fabric.go`](../../pkg/fabric/rtl837x/fabric.go) (`clocksPerCycle = 4`). |
| *(Data pointers)* | Fixed `2` | Dual `DPTR` (`DPTR0`, `DPTR1`, `DPS` `0x86`) | **Confirmed** | Non-optional in `DW8051_core` (`Table 1-1, p. 1-8`, `pp. 2-26–2-27`) and verified on RTL8372 silicon (`DPS` `0x86` writes `0xFE`/`0xFF` read back `0x00`/`0x01`, switching independent `DPTR0`/`DPTR1`), though none of the 16 inspected firmware images touch `DPS`. Modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`SFR_DPL`..`SFR_DPS`). |
| `ram_256` (`ram256`) | `0` (`128B`) or `1` (`256B`) | `1` (`256` bytes `IRAM`) | **Confirmed** | Managed vendor firmware initializes `MOV SP, #0x7F` (`SWTG118AS-v2.0.bin@0x1024: 75 81 7f`, `PC = 0x1022`), so the first call/push writes into upper `IRAM` (`0x80`–`0xFF`). (`RTLPlayground` sets `SP = 0x64`; unmanaged sets `SP = 0x21`.) Modeled as `IRAM [256]byte` in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go). |
| `timer2` | `0` or `1` | `1` (Timer 2 present) | **Confirmed** | All 16 images configure `T2CON = 0x34` (`0xC8`), `RCAP2L` (`0xCA`), and `RCAP2H` (`0xCB`) for UART0 baud generation. Modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.advanceTimers`). |
| `serial` | `0`, `1`, or `2` | `2` (`Serial Port 0` & `Serial Port 1` synthesized; `Port 1` unused by firmware) | **Confirmed** | Silicon Mode-2 (`clk/64`) self-clocked probe writing `SCON1` (`0xC0`) `= 0x80` and `SBUF1` (`0xC1`) `= 0x55` shifts out an 11-bit frame and asserts `TI_1 = 1` (`SCON1` reads back `0x82`), proving `serial = 2` in hardware. All 16 inspected switch images touch `Serial Port 0` (`0x98`/`0x99`) only, so only `Serial Port 0` has a host `UARTConsole` while `SCON1`/`SBUF1`/`ES1` core semantics are modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go). |
| `extd_intr` | `0` (6-src) or `1` (13-src) | `1` (Extended interrupt unit) | **Confirmed** | Unmanaged (`SWTG118AS-v1.0-unmanaged.bin@0x2018: d2 e8 d2 e9 d2 f9`), `RTLPlayground` (`@0x1599: d2 e8 d2 e9 d2 f9`), and managed runtimes (`C6_RF@0x30E7: f5 e8`) write `EIE` (`0xE8`), `EIP` (`0xF8`), and `EXIF` (`0x91`); silicon probe confirms `EXIF` hardwires bit 3 `= 1` (`0x08`). `INT2`–`INT5` are modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go). |
| `rom_addr_size` | `0`–`16` | `14` (`16 KB` `irom_bus`) or `0` (`16 KB` write-protected shadow SRAM on `mem_bus`) | **Inferred** *(16 KB read-only on-die RAM **Confirmed**)* | `RTLPlayground`'s in-place OTA updater (`PC` `0x22F5`–`0x2435` in `rtlplayground_v0_1_alpha_5_8c_1s.bin`) erases and rewrites SPI NOR flash at `0x000000` while executing from `0x0000`–`0x3FFF`, proving `0x0000`–`0x3FFF` runs from on-die RAM; silicon probe confirms `SPC_FNC` (`0x8F`) `= 0x01` + `MOVX @DPTR, A` (`mem_pswr_n`) does **not** modify `0x0000`–`0x3FFF`. Modeled via `CodeBanker.CommonCode` in [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (wired by [`pkg/machine/machine.go`](../../pkg/machine/machine.go)). |

---

## System Clock and Timebase

All 16 inspected images program a DW8051 clock selector in switchcore **`Reg 0x6040` bits `[5:4]`** (corroborated by Realtek's SDK clock-select switch and `RTLPlayground`'s `"Clock register: "` readout of `0x6040` at `PC` `0x24D1`–`0x24DA`):

| `Reg 0x6040[5:4]` | Firmware `sys_clk` Literal | Hardware `clk` Frequency | Selected By |
| :---: | :---: | :--- | :--- |
| `0` (`00b`) | `0x07735940` (`125,000,000`) | **`125 MHz`** (`8 ns` period; managed SDK and `RTLPlayground` `PC` `0x15C5`–`0x15E6` also set `Reg 0x6040` bit `8 = 1`) | All **managed / update** vendor images (compile-time index `0`) and **`RTLPlayground`** |
| `1` (`01b`) | `0x03B9ACA0` (`62,500,000`) | `62.5 MHz` (`125 MHz / 2`) | Unused in inspected images (present in SDK switch table) |
| `2` (`10b`) | `0x01DCD650` (`31,250,000`) | `31.25 MHz` (`125 MHz / 4`) | Unused in inspected images (present in SDK switch table) |
| `3` (`11b`) | `0x013D6200` (`20,800,000`) | **`20.8 MHz`** (`~20.83 MHz` = `125 MHz / 6` *Inferred*; does not write bit `8`) | **Unmanaged** vendor images (`SWTG118AS-v1.0-unmanaged@0x1D01: 7b 03` and `SWTG024AS-v2-RTL8372N@0x2C80: 7b 03`) |

Clock selection is chosen per firmware build without reading any chip-ID register (target chip attributions across RTL8372, RTL8372N, and RTL8373 come from `firmwares/firmwares.txt` and board profiles).

| Property | Value in `rtl51` | Confidence | Hardware & Firmware Evidence |
| :--- | :--- | :--- | :--- |
| `clk` frequency (`SystemClockHz`) | Dynamic via `RegClkCtrl` (`0x6040[5:4]`; power-on `0x00001101` = `125,000,000 Hz`) | **Confirmed** *(literals & `0x6040`)* / **Inferred** *(`20.8` vs `125/6 MHz`)* | (1) Directly verified on RTL8372 silicon running managed firmware: CLI `regget 6040` reads `reg 0x6040,data 0x1101` (bit 8 = 1, bits `[5:4] = 00b`), and `showip` outputs `CPU :125 MHz`. (2) Corroborated by SDK clock switch decoding `bits [5:4]` (`0 -> 125,000,000 Hz`, `1 -> 62,500,000 Hz`, `2 -> 31,250,000 Hz`, `3 -> 20,800,000 Hz` literal; exact hardware divider vs `125 MHz / 6 ≈ 20.83 MHz` is **Inferred**) and `RCAP2 = 0xFFDF` (`@0x1F46: 75 cb ff 75 ca df`) for `115,200` Bd. Modeled dynamically in [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) (`SystemClockHzFromClkCtrl`, `CyclesPerSecondFromClkCtrl`, `ASIC.CyclesPerSecond`), emitting `TraceReg` `"clock"` events on rate changes; `SystemClockHz` (`125_000_000`) remains the default/reset constant. |
| Instruction cycle rate (`CyclesPerSecond`) | `hz / 4` cycles/s (`31,250,000` default at `125 MHz`; `5,200,000` at `20.8 MHz`) | **Confirmed** | Follows from `clk / 4` (`DW8051_core` 4-clock cycle). Drives 1-second L2 MAC aging (`Switch.AgeTick`) and RLDP (`Switch.RLDPTick`) boundaries dynamically via `Fabric.CyclesPerSecond()` in `Machine.StepBatch()`. |

---

## Memory Map and Bus Integration

| Space / Interface | RTL837x Configuration | Confidence | Evidence & Implementation |
| :--- | :--- | :--- | :--- |
| Internal RAM (`IRAM`) | `256` bytes (`0x00`–`0x7F` direct/indirect, `0x80`–`0xFF` indirect) | **Confirmed** | [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.IRAM`). |
| External Data RAM (`XDATA`) | Portless 16-bit `mem_addr` bus + `MPAGE` (`0x92`); **`48 KB` physical SRAM (`0x0000`–`0xBFFF`)**, `0xC000`–`0xFFFF` unmapped (`64 KB` modeled) | **Confirmed** | `0x80` (`SFR_FLASH_EXEC`) and `0xA0` (`SFR_EXEC_GO`) are custom SFRs rather than 8051 `P0`/`P2` latches, so `MPAGE` (`0x92`) supplies `mem_addr[15:8]` for `MOVX @Ri` (`Databook pp. 2-13–2-14, 4-47`). Per-4KB silicon RAM scan confirms 12 independent 4 KB SRAM blocks at `0x0000`–`0xBFFF` (`48 KB` total; consistent with managed globals up to `0xB269` at `C6_RF@0x5C985`), while `0xC000`–`0xFFFF` is unmapped. Modeled as `CPU.XDATA [65536]byte`. |
| Program Memory (`CODE`) | `16 KB` common (`0x0000`–`0x3FFF`) + `48 KB` banked (`0x4000`–`0xFFFF` via `PSBANK` `0x96`, banks `1`–`0x55` = `4 MB` ceiling) + deep LIFO (`SFR_BANK_RET` `0xBB`, `> 256` entries) | **Confirmed** | Silicon `MOVC` probe confirms exact bank decoder rules: `PSBANK == 0` returns `0x00`; `1 <= PSBANK <= 0x55` (`85` banks, up to `0x3FFFFF` = `4 MB`) maps to `0x004000 + (PSBANK - 1) * 0xC000` masked by power-of-two SPI NOR chip capacity (`flashAddrMask` cached at `NewCodeBanker` init; unpopulated bytes of truncated slices read `0xFF`); and `PSBANK >= 0x56` (`0x56`–`0xFF`) defaults back to Bank 1 (`0x004000`). Silicon `0xBB` probe holds `> 256` consecutive pushes without loss (ring pointer without empty clamp). Modeled in [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (`CodeBanker.ReadCode`, `MaxCodeBank = 0x55`, `MaxBankStackDepth = 512`), wired by [`pkg/machine/machine.go`](../../pkg/machine/machine.go). |
| Standard 8051 GPIO Ports (`P0`–`P3`) | `P0` (`0x80`) & `P2` (`0xA0`) repurposed; `P1`/`P3` unused (`RegGPIO*` MMIO used instead) | **Confirmed** *(`0x80`/`0xA0`)* / **Inferred** *(`P1`/`P3` omitted)* | `DW8051_core` omits parallel port modules unless instantiated externally (`Databook p. B-4, Table 4-8`). Firmware drives board GPIO/SFP pins through switchcore MMIO (`RegGPIOIn0`/`RegGPIOIn1`, `0x0044`/`0x0048`). (`0x90` and `0xB0` remain unhooked backing bytes in `CPU.SFR`.) |

---

## Custom RTL837x External-SFR Peripheral Map

All custom RTL837x SFRs occupy free external-SFR slots permitted by Synopsys `Table 4-8` (`Databook pp. 4-60–4-61`) when standard 8051 parallel port modules (`0x80`, `0xA0`) are absent:

| SFR Address(es) | RTL837x Name(s) | Subsystem | Bit-Addressable? | `rtl51` Implementation |
| :---: | :--- | :--- | :---: | :--- |
| `0x80` | `SFR_FLASH_EXEC` (`bit 0`: `BUSY`, `bit 2`: `GO`) | SPI NOR Flash / OTP controller | Yes (`0x80`–`0x87`) | [`pkg/soc/flash.go`](../../pkg/soc/flash.go) (`FlashController.AttachSFRs`) |
| `0x93`–`0x94` | `SFR_SDS_REG`, `SFR_SDS_PAGE` | SerDes indirect address | No | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) (`AttachRegBus32`), backend in [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) |
| `0x96` | `SFR_PSBANK` | Code bank selector (`0x4000`–`0xFFFF`) | No | [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (`CodeBanker.ReadCode`), [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) |
| `0x9A`–`0x9E` | `SFR_FLASH_MODEB`, `CONF_DIV`, `CONF_RCMD`, `DUMMYCYCLES`, `TCONF` | SPI Flash mode/timing config | No | [`pkg/soc/flash.go`](../../pkg/soc/flash.go) |
| `0xA0` | `SFR_EXEC_GO` (`Read/Write Reg, SDS, SMI`) | Switchcore / SDS / SMI command trigger | Yes (`0xA0`–`0xA7`) | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) (`AttachRegBus32`), [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) (`ASIC.AttachSFRs`) |
| `0xA1`–`0xA3` | `SFR_EXEC_STATUS`, `SFR_REG_ADDRH`, `SFR_REG_ADDRL` | Switchcore indirect status & 16-bit reg addr | No | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) |
| `0xA4`–`0xA7` | `SFR_DATA_24`, `SFR_DATA_16`, `SFR_DATA_8`, `SFR_DATA_0` | 32-bit big-endian data staging | No | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) (`AttachRegBus32`), [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) (`ASIC.AttachSFRs`) |
| `0xA9`–`0xAF` | `SFR_FLASH_ADDR0..16`, `SFR_FLASH_DATA0..24` | SPI Flash 24-bit addr & 32-bit data | No | [`pkg/soc/flash.go`](../../pkg/soc/flash.go) |
| `0xB1`–`0xB2`, `0xBC` | `SFR_FLASH_CMD_R`, `SFR_FLASH_CMD`, `SFR_FLASH_CONFIG` | SPI Flash opcode & config | No | [`pkg/soc/flash.go`](../../pkg/soc/flash.go) |
| `0xB3`–`0xB7` | `SFR_NIC_DATA_L/H`, `SFR_NIC_RING_L/H`, `SFR_NIC_CTRL` | CPU NIC RX/TX ring buffer access | No | [`pkg/fabric/rtl837x/nic.go`](../../pkg/fabric/rtl837x/nic.go) (`NIC.AttachSFRs`) over [`pkg/soc/nic.go`](../../pkg/soc/nic.go) (`NICCore` emits `TraceNIC` telemetry when tracing is enabled and `InjectRXFrame` reports overflow drops so `Machine.deliverEgress` gates CPU port `CountTX` / pcap `RecordCPURX` vs `CountTXDrop` on actual queue acceptance, matching RTL8367; [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) `CountInDiscard` increments the low 32 bits `dot1dTpPortInDiscards` of `MIBOutDiscards` id `8` on L2 forwarding drops while high 32 bits `ifOutDiscards` count egress/CPU queue drops) |
| `0xBB` | `SFR_BANK_RET` | Hardware LIFO stack for `PSBANK` | No | Confirmed on silicon (`0x0100`, `0x1102`–`0x125A`); [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (`CodeBanker.AttachCPU`), wired in [`pkg/machine/machine.go`](../../pkg/machine/machine.go), tested in [`pkg/soc/banking_test.go`](../../pkg/soc/banking_test.go) & [`pkg/machine/reset_rtl837x_test.go`](../../pkg/machine/reset_rtl837x_test.go) (`TestSFRBankRetLIFOStack`) |
| `0xC2`–`0xC5` | `SFR_SMI_REG_H/L`, `SFR_SMI_DEV`, `SFR_SMI_PHYMASK` | Clause 45 / MDIO PHY access | No | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) (`AttachRegBus32`), [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) |

---

## Interrupt Wiring and Optional DW8051 Features Not Evidenced

| Feature | Status on RTL837x | Confidence | Notes |
| :--- | :--- | :--- | :--- |
| `EX1` (`int1_n`, vector `0x0013`) | Wired to on-chip NIC packet RX interrupt (`RegNICIntSts` `0x7854` `RXIS`) | **Confirmed** | Used by all 16 images. Driven by `NIC.PumpIRQ()` in [`pkg/fabric/rtl837x/nic.go`](../../pkg/fabric/rtl837x/nic.go) over `soc.PumpEX1IRQWithTracer` (`TraceIRQ` on `0 -> 1` `TCON.3` transitions); verified in `TestNICRXInterruptFlow` (and non-`-short` `TestBoot*` tests). |
| `ET0` (`0x000B`) | Internal DW8051 Timer 0 overflow interrupt | **Confirmed** | Used by all 16 inspected vendor and `RTLPlayground` images. |
| `ES0` (`0x0023`) | Internal DW8051 UART0 interrupt | **Confirmed** *(selective)* | RX ISR installed only in `RTLPlayground` (`0x017B`) and in the 4 KB bootloader of managed full flash dumps (`SWTG018AS-A`, `SWTG115AS`, `SWTG118AS-v2.0`, `SWTG124AS`); unused (`0x0023` holds mid-function code) in managed update runtimes and unmanaged images. |
| `ET1` (`0x001B`) & `ET2` (`0x002B`) | Internal core logic present; interrupts unused by firmware | **Confirmed** *(core)* / **Strong evidence** *(unused)* | Neither `0x001B` nor `0x002B` holds an `LJMP` in any of the 16 images (code, data, or zeros in vendor images; `RETI` stubs in `RTLPlayground`). Timer 2 runs only as a baud generator (`T2CON = 0x34`, `TF2` never set). |
| `EX0` (`int0_n`, vector `0x0003`) | Switchcore port/link interrupt (`Reg 0x5F84` global enable, `Reg 0x5F34` 10-port mask, `Reg 0x5F30` pending status) | **Confirmed** *(gating & firmware)* / **Inferred** *(`0x5F84` bit 1 & `0x5F30` W1C)* | Silicon probe (`IT0 = 0`) confirms `int0_n` (`TCON.1` `IE0`) is directly gated by `Reg 0x5F84` (`0x42`) and `Reg 0x5F34` (`0x03FF` 10-port mask): clearing either register immediately releases `int0_n` high (`TCON: 0x22 -> 0x20`) and restoring it reasserts `int0_n` low (`0x20 -> 0x22`) while `Reg 0x5F30 = 0x1` is pending. Enabled in unmanaged images (`SWTG118AS-v1.0-unmanaged.bin@0x01F24: 7f 84 7e 5f 12 01 42`, `@0x01F38: 7f 34 7e 5f 12 01 42`, `@0x01F3F: d2 a8 d2 88 d2 af`, ISR `@0x01FD3: c0 d0 75 d0 00 c0 00 c2 a8 78 1d 06 d2 88 d2 a8 d0 00 d0 d0 32`; `SWTG024AS-v2-RTL8372N.bin@0x03004`, `@0x03018`, ISR `@0x030E4`; init clears/sets `0x5FD4` bits `[20:19]` at `SWTG118AS-v1.0-unmanaged.bin@0x00BAC` / `@0x00BD7`); managed bootloaders lack a `0x0003` forwarding stub (so managed runtimes `CLR EX0`). Modeled via `RegIntrLinkSts` (`0x5F30`), `RegIntrLinkMask` (`0x5F34`), `RegIntrGlbCtrl` (`0x5F84`), `RegIntrMiscCtrl` (`0x5FD4`), and `ASIC.PumpEX0IRQ` / `soc.PumpEX0IRQ`. |
| `INT2` (`0x0043`) & `INT3` (`0x004B`) | Enabled in unmanaged & `RTLPlayground` (`INT2` low-prio sets `PCON.IDL`; only high-prio `INT3` wakes it); unmodeled in `pkg/fabric/rtl837x` | **Confirmed** *(wakeup priority)* / **Inferred** *(SoC trigger)* | Unmanaged images and `RTLPlayground` set `EX2`, `EX3`, and `PX3` (`D2 E8 D2 E9 D2 F9`): `INT2` clears `EXIF.4` and executes `ORL PCON, #0x01` (Idle Mode), while high-priority `INT3` clears `EXIF.5`. Silicon probe confirms that inside a low-priority ISR, `PCON.IDL` (`PCON.0 = 1`) **ignores** pending enabled low-priority interrupts (`TF0 = 1`) and **only wakes when a high-priority interrupt fires** (`PT1 = 1`), explaining why `INT3` must have `PX3 = 1` (likely switchcore pause/flow-control threshold twin blocks at `Reg 0x5F88`–`0x5FA4` and `0x5FAC`–`0x5FC8`). Managed bootloaders reuse `0x0043`/`0x004B` for code, so managed runtimes set `EIE = 0x00`. |
| `INT4` (`0x0053`) & `INT5` (`0x005B`) | Unused on RTL837x (`extd_intr = 1` logic present) | **Strong evidence** | Vector slots `0x0053` and `0x005B` hold ordinary code, constant tables, or `RETI` stubs—never an `LJMP`—across all 16 images, and `EX4`/`EX5` are never enabled. Modeled in `pkg/mcs51`. |
| `Serial Port 1` (`SCON1` `0xC0`, `SBUF1` `0xC1`, `ES1` `0x003B`) | Synthesized in core (`serial = 2`), unused by switch firmware | **Confirmed** *(present)* / **Strong evidence** *(unused)* | Silicon Mode-2 (`SCON1 = 0x80`, `SBUF1 = 0x55`) test asserts `TI_1` (`SCON1 -> 0x82`); `0x003B` holds code, data, or a `RETI` stub in all 16 images. Core `SCON1`/`SBUF1`/`ES1` and `ReceiveSerial1` are modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) without a host console stream. |
| `pfi` (`0x0033`) & `wdti` (`0x0063`) (`EICON` `0xD8`) | Core interrupt inputs unused on RTL837x | **Inferred** | `0x0033` and `0x0063` hold code, data, or `RETI` stubs in all 16 images; RTL837x reset/watchdog control lives in switchcore MMIO (`RegReset` `0x0024`) rather than `EICON`. Reset (`0x40`), hardwired bits (`bit 6 = 1`, `bits 2:0 = 0`), `PFI` highest-priority arbitration (`SetPFI`), and `WDTI` (`TriggerWDTI`) are modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go). |
| `SPC_FNC` (`0x8F` `WRS` program-write strobe) | Core SFR present (`0x8F` bit 0 readable/writable), `mem_pswr_n` unconnected/ignored | **Confirmed** | Silicon write `0x8F = 0xFF` reads back `0x01`, and `MOVX @DPTR, A` with `WRS = 1` leaves `CommonCode` unchanged; code updates write SPI NOR flash via `SFR_FLASH_*`. Hardwired `bits 7:1 = 0` are enforced and `SPC_FNC.0 = 1` writes trigger `CPU.OnUnsupported`. |
| External timer pins (`t0`, `t1`, `t2`, `t2ex`) & `Stop Mode` (`PCON.1`) | Unused by switch firmware | **Inferred** | External timer inputs (`PulseT0`, `PulseT1`, `PulseT2`, `TriggerT2EX`, `GATE0`/`GATE1` via `SetINT0Pin`/`SetINT1Pin`) and Stop Mode (`PCON.1`, halts execution, timers, and interrupts until `CPU.Reset()`) are modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go); `PCON` resets to `0x30` with `bits 5:4` hardwired `1`. |

---

## Silicon Hardware Verification (RTL8372 Target)

The following registers and subsystem behaviors were directly queried and confirmed on physical Horaco RTL8372 silicon via the serial console interface:

| Subsystem / Register | Physical Address / Command | Silicon Readout | Confirmation & Hardware Meaning |
| :--- | :--- | :--- | :--- |
| **Model Name Info** | `regget 0x0004` | `0x83720000` | Identifies chip family as **RTL8372**. |
| **Chip Info** | `regget 0x000C` | `0x00200000` | Silicon revision/stepping indicator. |
| **UUID** | `regget 0x0010` | `0x61B81615` | Unique silicon chip identifier. |
| **Lot Number** | `regget 0x0014` | `0x53315054` | Silicon fabrication lot ASCII `"S1PT"`. |
| **Reset Control** | `regget 0x0024` | `0x00000F80` | `RegReset` default active value. |
| **DW8051 Clock** | `regget 0x6040` / `showip` | `0x00001101` / `CPU :125 MHz` | Bit 8 = 1, bits [5:4] = `00b` selecting **125 MHz** DW8051 clock. |
| **Link Status** | `regget 0x63E8` | `0x02000200` | Port 9 internal CPU link is UP (bit 9 set in both words); external ports 0–8 DOWN. |
| **SerDes 0/1 Modes** | `fiber` / `sdsget 0 0 0` | `sds0=0x1a, sds1=0x1a` / `0x1403` | Both SerDes configured for `sdsMode10GBaseR` (`0x1A` = 10G Base-R / SFP+). |
| **SPI Flash Layout & Viewer Mask** | Boot log / `r 0x100000 0x10` | `FLSH_CONFIG_ADDR_START = 0x1FE000` | Board uses a **2 MB** layout (`0x1FE000`–`0x1FEA42` NVRAM config; `0x0FC000`–`0x0FFFFF` is all `0xFF`). Bootloader SPI Flash Viewer's `r` command software-masks `addr &= 0x0FFFF0` (Bank 1 `PC = 0x5AD0`–`0x5ADD`: `ef 54 f0 ff ed 54 0f fd e4 fc`), wrapping viewer reads above `0x0FFFFF` to `0x000000` in software. |
| **Bootloader & Runtime Identity** | Flash `0x000000` / `0x01D000` | Matches `SWTG124AS-v1.9` + `C6_RF` | Bootloader (`0x000000`–`0x001002`, `0x004000`–`0x01C000`) is 100% bit-identical to `firmwares/SWTG124AS-v1.9.bin`; runtime kernel (`923,808` B, header sum `0x00000496`, payload sum `0x041ab83d`) is 100% bit-identical to `firmwares/C6_RF_V1.9.1_ZX-SWTG124AS_0318.bin`. |
| **`PSBANK` (`0x96`) & `0xBB` Probe** | Custom 8051 silicon probe | `0x00->0x00`, `1..0x55` (`4 MB`), `>=0x56->Bank 1`; `0xBB > 256` deep | `PSBANK` decodes 85 banks (`0x55`, `4 MB` ceiling) and clamps `0x56`–`0xFF` back to Bank 1; `SFR_BANK_RET` (`0xBB`) holds `> 256` pushes without loss (pointer-wrapped ring without empty clamp). |
| **`XDATA`, `SCON1`, `IDL`, & `int0_n` Probe** | Custom 8051 silicon probe | `48 KB` SRAM (`0x0000`–`0xBFFF`); `SCON1=0x82`; `IDL` HP-only wake; `5F84`/`5F34` gate `int0_n` | Physical `XDATA` is `48 KB` (`0xC000`–`0xFFFF` unmapped); `serial = 2` (`TI_1` asserts in Mode 2); `PCON.IDL` inside a low-priority ISR wakes only on high-priority IRQ; `Reg 0x5F84` (`0x42`) & `Reg 0x5F34` (`0x03FF`) directly gate `int0_n`. |

---

## Remaining Unmodeled / Peripheral Questions

1. **Exact switchcore event driving `int2` (`EXIF.4`) and `int3_n` (`EXIF.5`):** Silicon testing confirmed the DW8051 core behavior (`PCON.IDL` inside low-priority `INT2` blocks all low-priority wakeups until high-priority `INT3` fires) and confirmed `Reg 0x5F84`/`0x5F34` gate `int0_n`. The `0x5Fxx` scan revealed twin threshold register blocks at `0x5F88`–`0x5FA4` (`0x200, 0x0F, 0x18, 0x07`) and `0x5FAC`–`0x5FC8` (`0x200, 0x0F, 0x18, 0x07`), strongly pointing to switchcore buffer/pause watermark high/low thresholds for `INT2` (throttle CPU) and `INT3` (resume CPU), though live packet-congestion triggering remains unprobed.
2. **Upper ceiling of `SFR_BANK_RET` (`0xBB`) beyond 256 entries:** Silicon probe confirmed `> 256` consecutive pushes succeed with zero loss (e.g., a 512- or 1024-byte on-die SRAM ring), far exceeding any Keil C51 call tree (`<= 4` nested banked calls in vendor firmware; `maxBankStackDepth = 512` in `rtl51`).
3. **Unmodeled feature reporting (`UnsupportedReporter`):** [`pkg/fabric/rtl837x/registers.go`](../../pkg/fabric/rtl837x/registers.go) and [`pkg/fabric/rtl837x/switch.go`](../../pkg/fabric/rtl837x/switch.go) report unmodeled `RegTblCtrl` indirect table accesses (`tblType != 0x03, 0x04`), non-LACP `RegACLActCtrl` rules (`rule != 58` with active programmed values, ignoring `0x0` disabled and **Inferred** `0xFF` inactive/delete writes observed in `SWTG118AS-v2.0.bin@0x0A896A: e4 7f 60 fe fd fc`, `@0x0A8987: ef 24 48 ff ee 34 48 fe c0 06 c0 07 e4 7f ff fe fd fc`, and runtime delete `@0x0A88F9: ef 24 48 ff ee 34 48 fe c0 06 c0 07 e4 7f ff fe fd fc`; trade-off: an active rule intentionally written as `0x000000FF` would also be suppressed), and per-port `IGMPActionASIC` fallthroughs (`rtl837x-table`, `rtl837x-acl`, `rtl837x-igmp`) when `soc.UnsupportedReporter` is configured.
