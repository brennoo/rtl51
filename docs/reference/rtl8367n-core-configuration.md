# RTL8367C / RTL8370B DW8051 Core Configuration

This note documents how Realtek instantiates and integrates the Synopsys `DW8051_core` macrocell inside the **RTL8367C / RTL8370B** (`RTL8367N` / `RTL8365MB` family) switch SoCs as modeled in `rtl51`, separating verified behavior from public SDK / driver inference and unprobed areas.

Confidence levels used throughout this document:

- **Confirmed:** Directly observed in target firmware execution, Synopsys DW8051 architecture, or register/SFR contracts required for execution.
- **Strong evidence:** Consistently documented across public Realtek RTL8367C SDK sources and Linux DSA (`drivers/net/dsa/realtek/rtl8365mb.c`), though not yet directly probed on physical RTL8367C / RTL8370B silicon.
- **Inferred:** Consistent with switchcore SDK / firmware behavior without contradicting evidence, where exact hardware details are not yet silicon-probed.
- **Unknown:** Not determined from available public documentation or firmware images.

---

## DW8051 Macrocell & Bus Integration

`pkg/rtl8367` shares the DW8051 CPU core, SPI NOR flash controller, code banker, and UART console with [`rtl837x-core-configuration.md`](rtl837x-core-configuration.md), while replacing the 32-bit switchcore bus with a split-staged 16-bit register bus and 16-bit switchcore/GPHY register map:

| Subsystem | RTL8367C / RTL8370B Configuration | Confidence | Evidence & `rtl51` Implementation |
| :--- | :--- | :--- | :--- |
| CPU instruction timing | `4` clocks / instruction cycle (`DW8051_core`) | **Strong evidence** | Shared DW8051 4-clock core model in [`pkg/mcs51/opcodes.go`](../../pkg/mcs51/opcodes.go); cycle rate scaled dynamically from switchcore clock strap `0x1336` in [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go). |
| Internal / External RAM | `256B` `IRAM` + `64KB` modeled `XDATA` | **Strong evidence** | Modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go); physical XDATA SRAM size on RTL8367C / RTL8370B is **Unknown** (unprobed on silicon). |
| Program memory (`CODE`) | `16KB` common (`0x0000`–`0x3FFF`) + `48KB` banked (`0x4000`–`0xFFFF` via `PSBANK` `0x96`, LIFO `SFR_BANK_RET` `0xBB`) | **Strong evidence** | Modeled by [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (`CodeBanker.ReadCode`) and wired in [`pkg/rtl8367/soc.go`](../../pkg/rtl8367/soc.go). |
| SPI NOR Flash / OTP controller | SFRs `0x80`, `0x9A`–`0x9E`, `0xA9`–`0xAF`, `0xB1`–`0xB2`, `0xBC` (including `0x4B` UID, `0x48` SecReg, `0x5A` SFDP, `0x9F` JEDEC ID) | **Strong evidence** | Shared in [`pkg/soc/flash.go`](../../pkg/soc/flash.go) (`FlashController.AttachSFRs`), documented in [`dw8051-memory-and-bus.md`](dw8051-memory-and-bus.md). |
| Serial Console | UART0 (`SCON` `0x98`, `SBUF` `0x99`) | **Strong evidence** | Modeled by [`pkg/soc/uart.go`](../../pkg/soc/uart.go) (`UARTConsole`). |
| Port Topology | `0x6367` (`CHIP_RTL8367C`): 5 UTP (`0..4`), CPU port `7` (`8` ports); `0x6368` (`CHIP_RTL8370B`): 8 UTP (`0..7`), CPU port `10` (`11` ports) | **Strong evidence** | Public Realtek RTL8367C SDK port definitions; encoded in [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go) (`NumChipPortsForChip`, `CPUPortForChip`, `FrontPortMask`). |

---

## Split 16-bit Switchcore Indirect SFR Bus

Unlike the 32-bit `0xA4`–`0xA7` staging used on RTL837x, the RTL8367C / RTL8370B DW8051 bus uses separate 16-bit write and read data SFR pairs on `0xA0`–`0xA7`:

| SFR Address(es) | Name / Role | Behavior | `rtl51` Implementation |
| :---: | :--- | :--- | :--- |
| `0xA0` | `SFR_EXEC_GO` (`ExecReadReg = 1`, `ExecWriteReg = 3`) | Reading always returns `0` (so bit operations such as `SETB 0xA0` start from `0` after reset). Writing triggers a 16-bit read/write and clears `0xA0`/`0xA1`. | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) (`AttachSplitRegBus16`) |
| `0xA1` | `SFR_EXEC_STATUS` | Always reads `0` (ready). | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) |
| `0xA2:0xA3` | `SFR_REG_ADDRH:L` | Big-endian 16-bit switchcore register address. | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) |
| `0xA4:0xA5` | `SFR_REG_WR_H:L` | Big-endian 16-bit write payload for `ExecWriteReg` (`3`). **Never modified by `ExecReadReg` (`1`)**. | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) |
| `0xA6:0xA7` | `SFR_REG_RD_H:L` | Big-endian 16-bit read result populated by `ExecReadReg` (`1`). **Never modified by `ExecWriteReg` (`3`)**. | [`pkg/soc/regbus.go`](../../pkg/soc/regbus.go) |

---

## Core 16-bit Switchcore Registers

All switchcore registers are 16-bit wide and accessed via `AttachSplitRegBus16`:

| Register | Name | Value / Field Layout | Confidence | `rtl51` Implementation |
| :---: | :--- | :--- | :--- | :--- |
| `0x1300` | `CHIP_ID` | Reads `0` while locked; returns `0x6367` (`CHIP_RTL8367C`) or `0x6368` (`CHIP_RTL8370B`) when `0x13C2 == 0x0249`. | **Strong evidence** | [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go) (`ASIC.ReadReg16`) |
| `0x1301` | `CHIP_VER` | Reads `0x0020` when `0x13C2 == 0x0249`. | **Strong evidence** | [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go) (`ChipVerDefault`) |
| `0x1322` | `CHIP_RESET` | Self-clearing reset bits: `bit 0` (`0x0001` chip reset), `bit 1` (`0x0002` switchcore-only reset), `bit 4` (`0x0010` `DW8051_RST_MASK`). Bits `0` and `4` trigger a full `SoC.softReset()` preserving flash, attachments, and monotonic `Cycles`. | **Strong evidence** | [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go), [`pkg/rtl8367/soc.go`](../../pkg/rtl8367/soc.go) |
| `0x1336` | `DW8051_RDY` | Power-on default `0x0041` (`62.5 MHz`). Clock selector field `(val >> 4) & 7`: `1 -> 125 MHz`, `2 -> 100 MHz`, `4 -> 62.5 MHz`, `6 -> 200 MHz`, other -> `20.8 MHz`. Drives `SoC.CyclesPerSecond() = hz / 4`. | **Inferred** *(default/clock divisors unprobed on silicon)* | [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go) (`SystemClockHzFromStrap`) |
| `0x1352 + p` | `PORT0_STATUS + p` | Bits `[1:0]` speed (`0`=10M, `1`=100M, `2`=1G), `bit 2` duplex, `bit 3` NWay, `bit 4` link up, `bit 5` TX pause, `bit 6` RX pause. CPU port defaults to 1G full link-up (`0x0016`). | **Strong evidence** | [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go) (`ASIC.refreshPortStatus`) |
| `0x13C2` | `MAGIC_ID` | Unlock register: writing `0x0249` unlocks `0x1300` (`CHIP_ID`) and `0x1301` (`CHIP_VER`). | **Strong evidence** | [`pkg/rtl8367/asic.go`](../../pkg/rtl8367/asic.go) (`MagicIDUnlock`) |

---

## Indirect GPHY OCP Bridge (`0x1D15`, `0x1F00`–`0x1F04`)

Internal Gigabit PHYs (`0..7`) expose 16-bit OCP registers via switchcore registers `0x1D15` and `0x1F00`–`0x1F04`:

1. **`0x1D15` (`GPHY_OCP_MSB_0`):** Bits `[11:6]` (`0x0FC0`, power-on `0x0A40` -> prefix `0xA400`) supply `ocpAddr[15:10]`.
2. **`0x1F02` (`INDIRECT_ACCESS_ADDRESS`):**
   - Bits `[11:8]` (`0x0F00`) supply `ocpAddr[9:6]`.
   - Bits `[7:5]` (`0x00E0`) select internal PHY index `0..7`.
   - Bits `[4:0]` (`0x001F`) supply `ocpAddr[5:1]` (word-aligned; full byte OCP address = `((reg1D15 & 0x0FC0) << 4) | ((reg1F02 & 0x0F00) >> 2) | ((reg1F02 & 0x001F) << 1)`).
3. **`0x1F00`–`0x1F04` (`CTRL`, `STATUS`, `WRITE_DATA`, `READ_DATA`):** Writing `0x1F00` with `bit 0` (`CMD`) set executes an immediate read (`bit 1 = 0`, result written to `0x1F04`) or write (`bit 1 = 1`, payload read from `0x1F03`) and clears `0x1F00`/`0x1F01` (`STATUS` always reads `0`).

### Modeled GPHY OCP Registers and `patch_ready` Handshake

| OCP Address | Role | Power-On Default / Behavior | Confidence |
| :---: | :--- | :--- | :--- |
| `0xA404` / `0xA406` | PHY ID1 / ID2 | `0x001C` / `0xC942` | **Strong evidence** |
| `0xA420` | `PHY_STATUS` | `0x0003` (`LAN_ON`) | **Strong evidence** |
| `0xB800` / `0xB820` | Patch status / request | Writing `0xB820` mirrors bit `4` (`0x0010`) onto `0xB800` bit `6` (`0x0040`, `patch_ready`) for that PHY. | **Inferred** |
