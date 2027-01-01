# DW8051 Memory Spaces, SFR Bus, and RTL837x Code Banking

This note documents the DW8051 program, internal RAM, Special Function Register (`SFR`), bit-addressable, and external data (`XDATA`) spaces, `MOVX` stretch cycles, and how [`pkg/mcs51`](../../pkg/mcs51), [`pkg/soc`](../../pkg/soc), [`pkg/machine`](../../pkg/machine), and [`pkg/fabric/rtl837x`](../../pkg/fabric/rtl837x) connect them to switch peripherals and SPI flash banking.

---

## Address Spaces Overview

### Hardware behavior

Like the standard 8051, the DW8051 separates memory into distinct address spaces selected by instruction addressing mode rather than a single flat memory map:

1. **Program Memory (`0x0000`–`0xFFFF`, up to 64 KB):** Fetched by `PC` and read by `MOVC A, @A+DPTR` / `MOVC A, @A+PC`. Partitioned between optional internal ROM (`irom_bus`, width `rom_addr_size` `0`–`16` when `mem_ea_n = 1`) and external ROM (`mem_addr`/`mem_psrd_n` on `mem_bus`).
2. **Internal Data RAM (`IRAM`, `0x00`–`0x7F` or `0x00`–`0xFF`):** Connected via the dedicated `iram_bus`:
   - **Lower 128 bytes (`0x00`–`0x7F`):** Accessible by **both direct and indirect** (`@R0`, `@R1`, `SP` stack) addressing. Divided into four 8-byte register banks (`0x00`–`0x1F`, selected by `PSW.4:3` `RS1:RS0`), 16 bit-addressable bytes (`0x20`–`0x2F`, bit addresses `0x00`–`0x7F`), and general scratchpad RAM (`0x30`–`0x7F`).
   - **Upper 128 bytes (`0x80`–`0xFF`):** Present when synthesis parameter `ram_256 = 1`. Accessible **only by indirect addressing** (`@R0`, `@R1`, and `PUSH`/`POP`/call stack via `SP`).
3. **Special Function Registers (`SFR`, `0x80`–`0xFF`):** Accessible **only by direct addressing** (and bit addressing for addresses ending in `0h` or `8h`). Shares numerical range `0x80`–`0xFF` with upper `IRAM`, disambiguated strictly by direct vs. indirect opcode.
4. **External Data Memory (`XDATA`, `0x0000`–`0xFFFF`, up to 64 KB):** Accessed exclusively by `MOVX` instructions over the 16-bit `mem_addr` / `mem_data_in` / `mem_data_out` bus with `mem_rd_n` and `mem_wr_n` strobes.

### Applicability to RTL837x

- **Confirmed:** RTL837x provides the full **256-byte `IRAM`** (`ram_256 = 1`, **Confirmed** by `MOV SP, #0x7F` in managed firmware), a portless 16-bit **`XDATA`** bus backed by **`48 KB` of physical SRAM (`0x0000`–`0xBFFF`)** with `0xC000`–`0xFFFF` unmapped (**Confirmed** by per-4KB silicon probe; `64 KB` modeled in `CPU.XDATA`), hookable `SFR` bus peripherals (`0x80`–`0xFF`), and a **custom banked SPI NOR code MMU** (`PSBANK` `1`–`0x55` = `85` 48 KB banks up to `4 MB`, **Confirmed** on silicon) behind the 64 KB program space.

### Implementation

- Source: [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.IRAM`, `CPU.SFR`, `CPU.XDATA`, `CPU.ReadDirect`, `CPU.WriteDirect`, `CPU.ReadIndirect`, `CPU.WriteIndirect`, `CPU.ReadX`, `CPU.WriteX`, `CPU.regBankBase`, `CPU.PushByte`, `CPU.PopByte`)

### Tests

- Existing: [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go) — `TestOpcodeTable` (`MOV_direct_imm`, `MOV_indirect_imm`, `ADD_A_indirect` in lower `IRAM`), `TestMOVDirectSrcDstAndBankTrampoline`, `TestUpperIRAMDirectSFRDisambiguationAndStack` (verifies register-bank switching via `PSW.4:3`, `PUSH`/`POP` stack operations into upper `IRAM` `0x80`–`0xFF`, and direct `SFR` `0x90` vs. indirect `@R0`/`@R1` upper-`IRAM` disambiguation).
- Needed: None.

### References

- Synopsys DW8051 Databook v3.2a, Ch. 2 "User-Modifiable Parameters" & "Memory Organization", Table 2-2, Figures 2-3 & 2-4, pp. 2-8–2-16
- Synopsys DW8051 Databook v3.2a, Ch. 4 "Interfacing to Internal RAM", "Interfacing to Internal ROM", & "Interfacing to External Memory Devices", pp. 4-34–4-59

### Caveats

- `XDATA` is backed by a flat 64 KB array (`CPU.XDATA`); RTL837x switchcore, NIC, flash, and PHY registers are accessed through custom `SFR` bridges rather than memory-mapped `XDATA`.

---

## External Data Access (`MOVX`), `MPAGE` (`0x92`), and Stretch Cycles (`CKCON.2:0`)

### Hardware behavior

- **16-bit vs. 8-bit `MOVX` addressing and `MPAGE` (`0x92`):**
  - `MOVX A, @DPTR` (`0xE0`) and `MOVX @DPTR, A` (`0xF0`) drive the full 16-bit `mem_addr[15:0]` bus from the active `DPTR` selected by `DPS.0`.
  - In designs using the DW8051 16-bit memory interface rather than external 8051 `P0`/`P2` port modules, `MOVX A, @Ri` (`0xE2`–`0xE3`) and `MOVX @Ri, A` (`0xF2`–`0xF3`) drive `mem_addr[7:0]` from `R0`/`R1` and **`mem_addr[15:8]` from `MPAGE` (`0x92`, reset `0x00`)** instead of Port 2 (`0xA0`), freeing bit-addressable `0xA0` for custom on-chip peripherals.
- **`SPC_FNC` (`0x8F`) program-write strobe:** Setting `SPC_FNC.0` (`WRS = 1`, reset `0`) redirects `MOVX` writes from `mem_wr_n` to `mem_pswr_n` to support external ROM/Flash downloading. Bits `7:1` read as `0`.
- **Stretch memory cycles (`CKCON.2:0` `MD2:MD0`):**
  - Software dynamically controls `MOVX` duration via `s = CKCON & 0x07` (`0` to `7`):
    $$\text{MOVX Instruction Cycles} = 2 + s \quad (8 + 4s \text{ clk cycles})$$
  - Reset value `CKCON = 0x01` selects `s = 1` (**`3` instruction cycles**, `4 clk` read/write strobe width). Setting `s = 0` gives full-speed **`2`-cycle** `MOVX` (`2 clk` strobe width); `s = 7` gives **`9`-cycle** `MOVX` (`28 clk` strobe width, `4s` clocks for $s \ge 1$). Stretch settings affect **only** `MOVX` data accesses, never program fetches or `MOVC`.

### Applicability to RTL837x

- **Confirmed (`MPAGE`) / Inferred (`CKCON` stretch):** RTL837x uses the portless 16-bit `XDATA` interface: `MPAGE` (`0x92`, `_XPAGE` in SDCC / Keil C51 `pdata` access) supplies the high address byte for `MOVX @Ri`, while `0xA0` is repurposed as `SFR_EXEC_GO` (switchcore indirect register trigger). Standard `DW8051_core` `CKCON.2:0` stretch cycles are inferred to apply (firmware initializes `CKCON = 0x00` for 0 stretch cycles).
- **Not used / Not modeled (`SPC_FNC`):** RTL837x stores code in SPI NOR flash accessed through the `SFR_FLASH_*` controller rather than `mem_pswr_n`; `SPC_FNC` (`0x8F`) is not modeled.

### Implementation

- Source: [`pkg/mcs51/opcodes.go`](../../pkg/mcs51/opcodes.go) (`CPU.Step` `MOVX` stretch calculation and `case 0xE0/0xE2/0xE3/0xF0/0xF2/0xF3`), [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`SFR_MPAGE = 0x92`, `SFR_CKCON = 0x8E`, `ckconStretch = 0x07`, `movxBaseCycles = 2`)

### Tests

- Existing: [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go) — `TestDW8051InstructionCycles` (`stretch = 0, 1, 7` cycle counts), `TestAutoReloadTimersReloadOnEveryOverflow`, `TestMOVXDataPointersAndMPAGE` (verifies `MOVX` `@DPTR` across dual data pointers `DPS.0 = 0/1` and `@R0`/`@R1` across non-zero `MPAGE` pages).
- Needed: None.

### References

- Synopsys DW8051 Databook v3.2a, Ch. 2 "External ROM" (`SPC_FNC`), "External RAM" (`MPAGE`), "Stretch Memory Cycles", & Table 2-5, pp. 2-12–2-14, 2-25–2-26
- Synopsys DW8051 Databook v3.2a, Ch. 4 "16-Bit Address Memory Interface" & "External RAM Timing", pp. 4-47–4-60

### Caveats

- `SPC_FNC` (`0x8F`) is unmodeled (`MOVX` always accesses `CPU.XDATA`).

---

## External SFR Bus and Bit Addressing

### Hardware behavior

- **External SFR Bus (`sfr_addr`, `sfr_data_out`, `sfr_data_in`, `sfr_wr`, `sfr_rd`):**
  - `DW8051_core` exposes an 8-bit synchronous on-chip peripheral bus covering unused addresses in `0x80`–`0xFF`. Writes assert `sfr_wr` during `C1` (latched on the rising `clk` edge ending `C1`); reads assert `sfr_rd` during `C3` (sampled on the rising `clk` edge ending `C3`).
  - **Internal SFR decode priority:** `DW8051_core` ignores `sfr_data_in` whenever `sfr_addr` matches an internal SFR built into the configured core; external peripherals can only occupy free SFR slots (including standard port addresses `0x80`, `0x90`, `0xA0`, `0xB0` when external 8051 parallel port modules are omitted, as listed in `Table 4-8`).
- **Bit Addressing (`0x00`–`0xFF`):**
  - Bit addresses `0x00`–`0x7F` address bits `0`–`7` of `IRAM` bytes `0x20`–`0x2F` (`byteAddr = 0x20 + (bitAddr >> 3)`, `bit = bitAddr & 7`).
  - Bit addresses `0x80`–`0xFF` address bits `0`–`7` of **direct SFRs whose byte address ends in `0h` or `8h`** (`sfrAddr = bitAddr & 0xF8`, `bit = bitAddr & 7`), namely `0x80`, `0x88` (`TCON`), `0x90`, `0x98` (`SCON0`), `0xA0`, `0xA8` (`IE`), `0xB0`, `0xB8` (`IP`), `0xC0` (`SCON1`), `0xC8` (`T2CON`), `0xD0` (`PSW`), `0xD8` (`EICON`), `0xE0` (`ACC`), `0xE8` (`EIE`), `0xF0` (`B`), and `0xF8` (`EIP`).
  - External SFR peripherals mapped at `0x80`, `0x90`, `0xA0`, or `0xB0` automatically participate in bit-read (`JB`, `JNB`, `MOV C, bit`, `ANL`/`ORL C, [/]bit`) and bit read-modify-write (`SETB`, `CLR`, `CPL`, `JBC`, `MOV bit, C`) instructions.

### Applicability to RTL837x & SPI Flash Controller

- **Confirmed:** Realtek attaches all SoC management controllers—SPI flash (`0x80`, `0x9A`–`0x9E`, `0xA9`–`0xAF`, `0xB1`–`0xB2`, `0xBC`), code bank selector, flash-to-XDATA selector, and XDATA-backed hardware bank stack (`0x96`–`0x97`, `0xB9`–`0xBB`), SerDes/switchcore indirect access (`0x93`–`0x94`, `0xA0`–`0xA7`), NIC ring DMA (`0xB3`–`0xB7`), and SMI/MDIO (`0xC2`–`0xC5`)—to the DW8051 external SFR bus, including bit-addressable `SFR_FLASH_EXEC` at `0x80` (`SETB 0x82` triggers flash execution; `JB 0x80, $` polls busy) and `SFR_EXEC_GO` at `0xA0`.
- **SPI NOR JEDEC ID (`0x9F`) & SFDP (`0x5A`):**
  - `SPICmdReadJEDECID` (`0x9F`, confirmed by `rtlplayground_v0_1_alpha_4c_2s.bin@0x26af: 75 b1 9f 75 9d 00 75 9e 13`, `PC = 0x26AD`) returns `*FlashController.JEDECID` when non-`nil` (including an explicit all-zero `[3]byte{}`), or defaults to Winbond W25Q (`0xEF 0x40 0x13|0x15|0x16` for 512 KB / 2 MB / 4 MB) when `JEDECID` is `nil`.
  - `SPICmdReadSFDP` (`0x5A`) reads 4 bytes from the 256-byte `SFDP` parameter table (`& 0xFF`), aligned to JEDEC JESD216's 8 dummy cycles when `SFR_FLASH_DUMMYCYCLES` (`0x9D`) `== 0x08` and shifting earlier idle `0xFF` bits or skipping trailing bits when `DUMMYCYCLES != 8` (**Inferred** from SPI MISO wire shifting, matching the hardware controller's `DUMMYCYCLES` bit-shift behavior observed for `0x4B`).
- **Security Registers (`0x48`, `0x42`, `0x44`):**
  - **Confirmed** *(firmware opcodes & addresses)* / **Inferred** *(256-byte wrap & invalid-address `0xFF`)*: `FlashController` models three independent 256-byte W25Q16JV security registers (`SecReg [3][256]byte`) addressed at `0x001000`–`0x0010FF` (#1), `0x002000`–`0x0020FF` (#2), and `0x003000`–`0x0030FF` (#3). `RTLPlayground` reads all three addresses via `0x48` (`rtlplayground_v0_1_alpha_4c_2s.bin@0x006724: 90 0b 78 e4 f0 74 10 ... 12 28 a8`, `@0x00673e` `74 20`, `@0x006758` `74 30`, helper `@0x0028b5: 75 b1 48 75 9d 08 75 9e 04`, `PC = 0x28B3`); OEM firmwares issue addressed `0x44` (`SWTG118AS-v2.0.bin@0x0036bc: 75 9e 08 75 b2 44 e8 f5 ab e9 f5 aa ea f5 a9 d2 82`, `PC = 0x36BA`) and `0x42` (`SWTG118AS-v2.0.bin@0x003569: 75 b2 42`, `PC = 0x3567`). 256-byte wraparound on `0x48`/`0x42`, single-register erasure on `0x44` (`TraceFlash` reports `HasAddr=true`), and `0xFF` reads on unmapped security-register addresses are **Inferred** from the Winbond W25Q16JV datasheet (unprobed on physical switch silicon).
- **FM25Q16A `0x000000` alias (`SecRegZeroAlias`):**
  - **Confirmed** *(OEM firmware addresses)* / **Inferred** *(emulator alias)*: Managed Realtek OEM firmwares issue `0x48` against `0x000000`–`0x00000C` (v1) or `0x000000`–`0x00003C` (v2) (`SWTG118AS-v2.0.bin@0x003627: 75 b1 48 75 9e 04`, `PC = 0x3625`; `C6_RF_V1.9.1_ZX-SWTG124AS_0318.bin@0x0025a3: 75 b1 48 75 9e 04`; `HRRF_V200.2.5_ZX310S-4T2XH_0422.bin@0x002a01: 75 b1 48 75 9e 04`), matching factory FM25Q16A Security Register 0 addressing. Setting `FlashMedia.SecRegZeroAlias = true` (enabled by `provisionOTP` and `oemProfile.ProvisionFlash`) aliases `0x000000`–`0x0000FF` onto `SecReg[0]` (sharing `LB1`) as an emulator compatibility bridge while keeping strict W25Q16JV `0x1000`/`0x2000`/`0x3000` behavior when `false`.
- **Status Registers 1–3 & OTP Lock Bits (`LB1`–`LB3`):**
  - **Confirmed** *(`0x05` & 1-byte `0x01`)* / **Inferred** *(`0x35`/`0x31`/`0x15`/`0x11`/`0x50` & `LB1`–`LB3`)* / **Uncertain** *(`TCONF = 0x1A` 2-byte controller encoding)*: Inspected switch firmwares exercise `0x05` (`SR1` read, e.g., `rtlplayground_v0_1_alpha_4c_2s.bin@0x002638: 75 9e 11 75 b1 05`) and 1-byte `0x01` (`SR1` write, `TCONF = 0x19`, e.g., `rtlplayground_v0_1_alpha_4c_2s.bin@0x002622: 75 b2 01 75 ac 00`). `SR2` (`0x35`/`0x31`, reset `0x00`, writable mask `0x7B`, OTP lock bits `LB1`=`0x08`, `LB2`=`0x10`, `LB3`=`0x20` permanently gating `0x42`/`0x44`), `SR3` (`0x15`/`0x11`, reset `0x60` `DRV1:DRV0=11b`, writable mask `0x64`), and `0x50` (`SPICmdVolSRWriteEn` volatile status writes reverting on `Reset()` without entering `BUSY`) are **Inferred** from the Winbond W25Q16JV datasheet and unused by inspected firmware. Using `TCONF = 0x1A` to issue a 2-byte `0x01` (`SR1`+`SR2`) write through the Realtek SPI controller is **Uncertain** (extrapolated from `TCONF = 0x18`/`0x19`; unprobed on RTL837x silicon).
- **`WRDI` (`0x04`), unknown `cmdR`, and scaled `BUSY` (`SR1.0`):**
  - **Confirmed** *(firmware `SR1.0` polling)* / **Inferred** *(`0x04`, busy gating, unknown `cmdR` `0xFF`, class-bucketed unsupported keys)* / **Uncertain** *(exact hardware busy timing)*: Firmware polling of `SR1.0` (`BUSY`) via `0x05` is confirmed in `SWTG118AS-v2.0.bin@0x0034ea: 12 34 d7 ef 20 e0 f9` (`PC = 0x34E8`) and `rtlplayground_v0_1_alpha_4c_2s.bin@0x002647: 12 26 33 e5 82 20 e0 f8` (`PC = 0x2645`). `0x04` (`WRDI` clearing `WEL` and `volSRWriteEn`, unused by inspected firmware), ignoring non-status commands while `BUSY = 1`, and returning `0xFF` + reporting via `UnsupportedReporter` bucketed by transfer class (`unhandled-read-status`, `unhandled-single-cmd`, `unhandled-write-status`, `unhandled-erase`, `unhandled-program`, `unhandled-read`, with raw `tconf`/`cmd`/`cmd_r` in event `Detail`) are **Inferred** from the W25Q16JV datasheet and idle-high SPI MISO behavior (unprobed on RTL837x silicon). The modeled `BUSY` windows (`32` cycles for NV status writes, `64` for page/security-register programs, `256` for sector/block/security-register erases, `1024` for chip erases) are an intentional emulator scaling convention far below physical millisecond flash datasheet timings so firmware polling loops observe `BUSY = 1` without stalling emulated Web UI upgrades; physical `SFR_FLASH_EXEC` controller latency vs. flash `SR1.0` timing on RTL837x silicon is **Uncertain**.

### Implementation

- Source: [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`CPU.SetSFRHooks`, `CPU.ReadDirect`, `CPU.WriteDirect`, `CPU.ReadBit`, `CPU.WriteBit`, `CPU.RawSFR`, `CPU.SetRawSFR`), [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) (`AttachRegBus32`, `AttachSplitRegBus16`), [`pkg/soc/flash.go`](../../pkg/soc/flash.go) (`FlashController.AttachSFRs`), and [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (`CodeBanker.AttachCPU`)

`WriteBit` on an SFR (`bitAddr >= 0x80`) reads `sfrAddr = bitAddr & 0xF8` via `ReadDirect`, modifies `1 << (bitAddr & 7)`, and writes back via `WriteDirect`, invoking registered peripheral `SFRWriteHook` callbacks identically to byte writes.

On RTL837x, `AttachRegBus32` dispatches 32-bit switchcore registers (`0xA4..0xA7`), indirect SerDes (`0x93`–`0x94`), and SMI/MDIO (`0xC2`–`0xC5`); split-staged 16-bit targets use `AttachSplitRegBus16`, where `ExecReadReg` (`0x01`) writes `0xA6:0xA7` without altering `0xA4:0xA5` and `ExecWriteReg` (`0x03`) reads `0xA4:0xA5` without altering `0xA6:0xA7`. When a backend implements `Unsupported() UnsupportedReporter` returning a non-nil reporter, unknown `SFR_EXEC_GO` commands report under subsystem `regbus` (`exec-cmd-zero` as `UnsupportedBenignWrite`, missing SDS/SMI reads as `UnsupportedRead`, and missing SDS/SMI writes or other unknown commands as `UnsupportedEnabling`).

### Tests

- Existing:
  - [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go) — `TestBitOperationsAndSFRHook`, `TestOpcodeTable` (`JB_taken`, `JNB_taken`, `JBC_clears_bit` on `IRAM` bit `0x00`), `TestJBCAndCPLBitWithSFRHooks` (verifies `JBC` `0x10` and `CPL bit` `0xB2` on SFRs with both read and write hooks attached).
  - [`pkg/mcs51/accuracy_test.go`](../../pkg/mcs51/accuracy_test.go) — `TestSFRReadModifyWriteSemantics` (verifies single `ReadDirect` + `WriteDirect` RMW cycle for `JBC` `0x10` and `CPL bit` `0xB2`, with no write on not-taken `JBC`, and exact hook counts across all byte/bit RMW instructions).
  - [`pkg/mcs51/diff_ref_test.go`](../../pkg/mcs51/diff_ref_test.go) & [`pkg/mcs51/diff_ucsim_test.go`](../../pkg/mcs51/diff_ucsim_test.go) — differential instruction tests against clean-room Go 8051/DW8051 reference and opt-in `ucsim_51`/`s51`.
  - [`pkg/soc/regbus_test.go`](../../pkg/soc/regbus_test.go) — `TestAttachRegBus32` and `TestAttachSplitRegBus16` (32-bit R/W, SDS/SMI staging preservation, and split 16-bit read/write isolation including `SETB 0xA0`).
  - [`pkg/soc/flash_test.go`](../../pkg/soc/flash_test.go) — `TestFlashJEDECIDDefaultAndCustom`, `TestFlashReadSFDP`, `TestFlashSecurityRegistersAddressingAndWrap`, `TestFlashStatusRegistersAndLockBits`, `TestFlashWriteDisableAndBusyWindow`, `TestFlashUnknownReadCmdDoesNotReadData` (W25Q16JV `0x1000`/`0x2000`/`0x3000` security registers + `SecRegZeroAlias`, `0x44` addressed erase, 256B `0x48`/`0x42` wrap, `SR1`/`SR2`/`SR3` + `0x50` + OTP `LB1`–`LB3`, `WRDI`, scaled `BUSY`, and unknown `cmdR` rejection).
- Needed: None.

### References

- Synopsys DW8051 Databook v3.2a, Ch. 2 "Internal RAM", pp. 2-14–2-16
- Synopsys DW8051 Databook v3.2a, Ch. 3 "SFR Bus Peripheral Interface", "External SFR Bus", & "Bit Addressing", Table 3-13, pp. 3-35–3-37
- Synopsys DW8051 Databook v3.2a, Ch. 4 "Custom SFR Peripheral Integration", Table 4-8, Figures 4-29–4-31, pp. 4-60–4-64
- Synopsys DW8051 Databook v3.2a, Appendix B "Parallel Ports", p. B-4
- Winbond *W25Q16JV 3V 16M-Bit Serial Flash Memory Datasheet* (Security Registers `42h`/`44h`/`48h`, Status Registers 1–3 `05h`/`01h`/`35h`/`31h`/`15h`/`11h`/`50h`, `WRDI` `04h`)
- Fudan Micro *FM25Q16A* Security Register 0 (`0x000000`) layout (corroborated by OEM firmware `0x48` traces)

### Caveats

- **Read hooks fire during read-modify-write operations:** In `pkg/mcs51`, byte read-modify-write instructions (`INC direct`, `DEC direct`, `ANL`/`ORL`/`XRL direct`, `DJNZ direct`) and bit read-modify-write instructions (`SETB`, `CLR`, `CPL`, `JBC`, `MOV bit, C`) on an SFR call `ReadDirect()` once before `WriteDirect()`, which invokes any attached `SFRReadHook` (for example, an RMW instruction such as `INC 0xBB` targeting `SFR_BANK_RET` `0xBB` pops on the read phase — incrementing `0xBA:0xB9` by `+1` — and pushes on the write phase — decrementing `0xBA:0xB9` by `-1` — leaving the pointer where it started and storing the modified byte in both the top-of-stack latch and `XDATA[ptr]`). `JBC` (`0x10`) and `CPL bit` (`0xB2`) use single-read helpers (`jbcBit`, `cplBit`) so they do not invoke `SFRReadHook` twice; a not-taken `JBC` calls `ReadDirect()` once and does not call `WriteDirect()`.
- **Uncertain (not-taken `JBC` SFR write-back on silicon):** Whether a not-taken `JBC` (`0x10`) still performs a write-back cycle to the SFR on physical DW8051 / RTL837x silicon is **Uncertain**. Firmware only uses `JBC` on interrupt-control bits as `JBC EA` in the Keil C51 EA-guarded pointer-store routine (`SWTG118AS-v2.0.bin@0x002866: 10 af 06 85 82 31 f5 30 22 85 82 31 f5 30 d2 af 22`, `PC = 0x2864`; same routine in `TL-SG105E_EU_5.46_flash.bin@0x000a22: 10 af 06 85 82 19 f5 18 22 85 82 19 f5 18 d2 af 22`). There, a not-taken `JBC` implies `EA = 0`, so any write-back would have no visible effect. `pkg/mcs51` omits `WriteDirect()` when the tested bit is clear.

---

## RTL837x Program Memory Banking (`PSBANK` – `0x96`, `SFR_XDATA_BANK` – `0x97`, `SFR_BANK_SP_L/H` – `0xB9`/`0xBA`, `SFR_BANK_RET` – `0xBB`)

### Hardware behavior

Standard `DW8051_core` addresses at most 64 KB of program memory (`0x0000`–`0xFFFF`). To execute ~512 KB–4 MB switch flash images (`512 KB`–`2 MB` active code/data), RTL837x places a **banked code MMU**, an independent **flash-bank-to-`XDATA` window**, and an **`XDATA`-backed hardware bank-return stack** on the external SFR bus (outside generic Synopsys `DW8051_core`):

- **Common (unbanked) region (`PC` `0x0000`–`0x3FFF`, 16 KB):** Backed by 16 KB of on-die RAM (**Confirmed** by `RTLPlayground`'s OTA self-updater erasing and rewriting SPI flash `0x000000` while executing from `0x22F5`–`0x2435`; whether wired to `DW8051_core` `irom_bus` with `rom_addr_size = 14` or external `mem_bus` with `rom_addr_size = 0` is **Inferred**), populated at boot/reset from SPI flash byte offset `0x0002`–`0x4001` (following the 2-byte `0x4000` LE header on full flash dumps). Holds interrupt vectors, startup code, and cross-bank call trampolines.
- **Banked window (`PC` `0x4000`–`0xFFFF`, 48 KB per bank):** Selected by `SFR_PSBANK` (`0x96`, reset `0x01`, **Confirmed** on RTL8372 silicon):
  - `PSBANK == 0x00`: returns `0x00` (unmapped).
  - `1 <= PSBANK <= 0x55` (`85` banks, spanning `0x004000`–`0x3FFFFF` = exact `4 MB` code ceiling):
    $$\text{Flash Offset} = \big(\text{0x004000} + (\text{PSBANK} - 1) \times \text{0xC000} + (\text{PC} - \text{0x4000})\big) \ \& \ (\text{ChipSize} - 1)$$
    where $\text{ChipSize} = 2^{\lceil \log_2(\text{len(Flash.Data)}) \rceil}$ is the power-of-two SPI NOR chip capacity (`flashAddrMask` cached at `NewCodeBanker` init; if a truncated non-power-of-two image is loaded, unpopulated bytes in $[\text{len(Flash.Data)}, \text{ChipSize})$ read as erased `0xFF`).
  - `PSBANK >= 0x56` (`0x56`–`0xFF`): clamps back to Bank 1 (`0x004000 + (PC - 0x4000)`).
  *(Note: Keil's software helper `?C?CLDOPTR` at `PC = 0x0326` additionally masks its tag byte with `ANL A, #0x3F`.)*
- **Flash-bank-to-`XDATA` selector (`SFR_XDATA_BANK` – `0x97`, reset `0x01`):** Full 8-bit R/W register controlling a **read-only 32 KB flash window at `XDATA` `0x4000`–`0xBFFF`**, completely **independent of `PSBANK` (`0x96`)** (**Confirmed** on RTL8372 silicon):
  - `0x97 == 0x00`: exposes normal `XDATA` SRAM across `0x4000`–`0xBFFF`.
  - `0x97 == 1, 2, 3, 4, ...`: maps the first 32 KB (`+0x0000`–`+0x7FFF`) of flash bank `0x97` read-only into `XDATA` `0x4000`–`0xBFFF` (`0x3FFF` and `0xC000`–`0xFFFF` are unaffected). `0x80` and `0xFF` both clamp back to Bank 1 (**Confirmed** on RTL8372 silicon; exact upper bank limit `0x55` matching `PSBANK` is **Inferred**).
  - `MOVX` writes to `0x4000`–`0xBFFF` while `0x97 != 0` are **dropped** (underlying SRAM retains its prior value when `0x97` is later cleared to `0x00`).
  - Cold-reset default is `0x01`, so every inspected Realtek firmware clears `0x97 = 0x00` early in startup (e.g., `SWTG118AS-v1.0-unmanaged.bin@0x001F66: e4 f5 8e f5 97`, `SWTG024AS-v2-RTL8372N.bin@0x003054: e4 f5 8e f5 97`, `SWTG118AS-v2.0.bin@0x0046B9: e4 f5 8e f5 97` & `@0x01E341: f5 97`, `C6_RF_V1.9.1_ZX-SWTG124AS_0318.bin@0x005353: f5 97`, `TL-SG105Ev4@0x00542E: f5 97`, `TL-SG105Ev5@0x00542E: f5 97`, and `RTLPlayground` `__sdcc_external_startup()` / `@0x001FCB: f5 97`). When expanding standalone update images without a 4 KB bootloader, [`assembleFullFlash`](../../pkg/firmware/container.go) emits a minimal reset handoff stub at `CODE 0x0080` (`75 97 00 02 10 00`: `MOV 0x97, #0x00; LJMP 0x1000`).
- **Bank-return stack pointer (`SFR_BANK_SP_L` – `0xB9`, `SFR_BANK_SP_H` – `0xBA`) and port (`SFR_BANK_RET` – `0xBB`):**
  - **Confirmed** on RTL8372 silicon (and present in every managed Realtek DW8051 startup across both RTL837x and RTL8367C/S): `0xBA:0xB9` (both full 8-bit R/W) is the **16-bit little-endian full-descending `XDATA` stack pointer** backing `SFR_BANK_RET` (`0xBB`), paired with a **1-byte top-of-stack (`TOS`) latch** inside `0xBB`:
    - **Push (`MOV 0xBB, val`):** decrements `ptr = (0xBA:0xB9 - 1) & 0xFFFF` (full 16-bit borrow across page boundaries), writes `val` directly to physical `XDATA[ptr]` (**bypassing** `SFR_XDATA_BANK` `0x97` flash mapping), and latches `TOS = val`.
    - **Pop (`MOV dst, 0xBB`):** returns cached `TOS`, increments `ptr = (0xBA:0xB9 + 1) & 0xFFFF` (full 16-bit carry), and prefetches `TOS = XDATA[ptr]`.
    - **Direct writes to `0xB9` / `0xBA`:** update `ptr` without invalidating or refreshing `TOS`.
  - Managed `STARTUP.A51` initializes `0xBA:0xB9 = 0x8000` (`75 B9 00 75 BA 80`) across both chip families (`SWTG118AS-v2.0.bin@0x000DF9` & `@0x001027`, `C6_RF@0x000039`, `Hasivo-PoE@0x000039`, `S25G2109F@0x000039`, `TL-SG105Ev4@0x00210B`, `TL-SG105Ev5@0x002247`, and `rtlplayground_v0_1_alpha_4c_2s.bin@0x001FCD: f5 b9 75 ba 80`), resetting the pointer after warm bootloader-to-runtime handoffs (which enter with `0xBA:0xB9 = 0x7FFF` on stock HRUI RTL8372). Unmanaged `SWTG118AS-v1.0-unmanaged.bin` (which uses XDATA only up to `0x0FC0`) and `SWTG024AS-v2-RTL8372N.bin` omit the `75 B9 00 75 BA 80` init.
  - Silicon probes also confirmed `0xB9`/`0xBA` have **no** effect on `MOVC`/fetch timing, `IRAM`, `MPAGE`, `XDATA` decoding, or `0x97`.
  - Pre-loader cold-reset value of `0xBA:0xB9` is **Inferred** as `0x8000` (unprobed prior to the 4 KB bootloader; modeled via `DefaultBankStackTop = 0x8000`). Whether a chip soft reset (`RegReset` `0x0024`) on physical silicon resets `0x97` and `0xBA:0xB9` is **Uncertain** (unprobed across soft reset; `Machine.softReset` and `CPU.Reset` via `CodeBanker`'s reset hook restore `0x97 = 0x01` and `0xBA:0xB9 = 0x8000`).

### Applicability to RTL837x

- **Confirmed:** Required to boot multi-bank Keil C51 vendor images and multi-bank SDCC `RTLPlayground` images.

### Implementation

- Source: [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (`SFR_XDATA_BANK`, `SFR_BANK_SP_L`, `SFR_BANK_SP_H`, `SFR_BANK_RET`, `MaxCodeBank = 0x55`, `XDATASRAMLimit = 0xC000`, `DefaultBankStackTop = 0x8000`, `DefaultXDATABank = 0x01`, `CodeBanker.AttachCPU`, `CodeBanker.readBankedFlash`, `CodeBanker.buildBankWindows`, `CodeBanker.Reload`, `CodeBanker.Reset`, `CodeBanker.BankStackPtr`, `CodeBanker.ReadCode`), [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go) (`SFR_PSBANK = 0x96`, `CPU.AddXDATAHooks`, `CPU.AddResetHook`, `CPU.ReadX`, `CPU.WriteX`, `CPU.SetCodeWindows`, `CPU.readCode`), [`pkg/firmware/container.go`](../../pkg/firmware/container.go) (`assembleFullFlash` `0x0080` handoff stub clearing `0x97`), [`pkg/machine/machine.go`](../../pkg/machine/machine.go) (`machine.New`, `Machine.softReset`)

### Tests

- Existing:
  - [`pkg/mcs51/cpu_test.go`](../../pkg/mcs51/cpu_test.go): `TestMOVDirectSrcDstAndBankTrampoline`, `TestCPUXDATAHooks`
  - [`pkg/soc/banking_test.go`](../../pkg/soc/banking_test.go): `TestCodeBankerCommonCodeIsolationAndReset`, `TestCodeBankerPSBANKBounds`, `TestCodeBankerLIFOStack` (verifies `0xBA:0xB9` full-descending pointer, `XDATA` storage bypassing `0x97`, 1-byte `TOS` latch, `RD4`/`OVP` silicon behaviors, 16-bit borrow/carry, deep >512 pushes, and `Reset`), `TestCodeBankerXDATABankMapping`, `TestCodeBankerDirectWindowsMatchReadCode`, `TestCodeBankerMOVCWrapAndWindowsParity`
  - [`pkg/firmware/profile_test.go`](../../pkg/firmware/profile_test.go): `TestAssembleFullFlashPureNoVendorNVRAM`
  - [`pkg/machine/reset_rtl837x_test.go`](../../pkg/machine/reset_rtl837x_test.go): `TestNICResetBitResetsOnlyNIC`, `TestChipSoftResetClearsVolatileStateAndPreservesNVRAMAndAttachments`
  - [`pkg/machine/machine_rtl837x_test.go`](../../pkg/machine/machine_rtl837x_test.go): `TestBootSWTG118ASV2`, `TestBootStandaloneUpdateImage`, `TestBootRTLPlayground` (all three skip under `-short`)
- Needed: None.

### References

- Synopsys DW8051 Databook v3.2a, Ch. 2 "Program Memory", pp. 2-12–2-13, & Ch. 4 Table 4-8 "Available SFR Addresses for External Peripherals" (`0x96`–`0x97` in `93h–97h`, `0xB9`–`0xBB` in `B9h–BFh`), pp. 4-60–4-61
- RTL8372 silicon probes v1 & v2, firmware disassembly across RTL837x and RTL8367C/S, `RTLPlayground` (`rtl837x_sfr.h`, commit `98763e3b`), & `rtl51` SoC implementation ([`pkg/soc/banking.go`](../../pkg/soc/banking.go), [`pkg/machine/machine.go`](../../pkg/machine/machine.go))

### Caveats

- Pre-bootloader cold-reset value of `0xBA:0xB9` is **Inferred** as `0x8000` (unprobed before the 4 KB stock bootloader); exact upper bank clamp of `SFR_XDATA_BANK` (`0x97`) beyond bank `0x04` (with `0x80`/`0xFF` confirmed -> Bank 1) is **Inferred** as `0x55` matching `PSBANK`. Whether a chip soft reset (`RegReset` `0x0024`) on physical silicon resets `0x97` and `0xBA:0xB9` is **Uncertain** (unprobed across soft reset; emulator resets them to `0x01` and `0x8000`).
- `CPU.XDATA` remains 64 KB for general `MOVX` accesses, whereas physical RTL8372 SRAM is 48 KB (`0x0000`–`0xBFFF`); `CodeBanker` enforces `XDATASRAMLimit` (`0xC000`) on `SFR_BANK_RET` (`0xBB`) backing accesses so pointers in `0xC000`–`0xFFFF` store only in the 1-byte `TOS` latch and prefetch `0x00` on pop (matching silicon `BA0_PP: A2 00`).
