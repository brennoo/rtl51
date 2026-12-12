# RTL8367C / RTL8370B DW8051 Core Configuration

This note documents how Realtek instantiates and integrates the Synopsys `DW8051_core` macrocell inside the **RTL8367C / RTL8370B** (`RTL8367N` / `RTL8365MB` family) switch SoCs as modeled in `rtl51`, separating verified behavior from public SDK / driver inference and unprobed areas.

Confidence levels used throughout this document:

- **Confirmed:** Directly observed in target firmware execution, Synopsys DW8051 architecture, or register/SFR contracts required for execution.
- **Strong evidence:** Consistently documented across public Realtek RTL8367C SDK sources and Linux DSA (`drivers/net/dsa/realtek/rtl8365mb.c`), though not yet directly probed on physical RTL8367C / RTL8370B silicon.
- **Inferred:** Consistent with switchcore SDK / firmware behavior without contradicting evidence, where exact hardware details are not yet silicon-probed.
- **Unknown:** Not determined from available public documentation or firmware images.

---

## DW8051 Macrocell & Bus Integration

[`pkg/fabric/rtl8367`](../../pkg/fabric/rtl8367) shares the DW8051 CPU core, SPI NOR flash controller, code banker, and UART console with [`rtl837x-core-configuration.md`](rtl837x-core-configuration.md), while replacing the 32-bit switchcore bus with a split-staged 16-bit register bus and 16-bit switchcore/GPHY register map:

| Subsystem | RTL8367C / RTL8370B Configuration | Confidence | Evidence & `rtl51` Implementation |
| :--- | :--- | :--- | :--- |
| CPU instruction timing | `4` clocks / instruction cycle (`DW8051_core`) | **Strong evidence** | Shared DW8051 4-clock core model in [`pkg/mcs51/opcodes.go`](../../pkg/mcs51/opcodes.go); cycle rate scaled dynamically from switchcore clock strap `0x1336` in [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |
| Internal / External RAM | `256B` `IRAM` + `64KB` modeled `XDATA` | **Strong evidence** | Modeled in [`pkg/mcs51/cpu.go`](../../pkg/mcs51/cpu.go); physical XDATA SRAM size on RTL8367C / RTL8370B is **Unknown** (unprobed on silicon). |
| Program memory (`CODE`) | `16KB` common (`0x0000`–`0x3FFF`) + `48KB` banked (`0x4000`–`0xFFFF` via `PSBANK` `0x96`, LIFO `SFR_BANK_RET` `0xBB`) | **Strong evidence** | Modeled by [`pkg/soc/banking.go`](../../pkg/soc/banking.go) (`CodeBanker.ReadCode`) and wired in [`pkg/machine/machine.go`](../../pkg/machine/machine.go). |
| SPI NOR Flash / OTP controller | SFRs `0x80`, `0x9A`–`0x9E`, `0xA9`–`0xAF`, `0xB1`–`0xB2`, `0xBC` (including `0x4B` UID, `0x48` SecReg, `0x5A` SFDP, `0x9F` JEDEC ID) | **Strong evidence** | Shared in [`pkg/soc/flash.go`](../../pkg/soc/flash.go) (`FlashController.AttachSFRs`), documented in [`dw8051-memory-and-bus.md`](dw8051-memory-and-bus.md). |
| Serial Console | UART0 (`SCON` `0x98`, `SBUF` `0x99`) | **Strong evidence** | Modeled by [`pkg/soc/uart.go`](../../pkg/soc/uart.go) (`UARTConsole`). |
| Port Topology | `0x6367` (`CHIP_RTL8367C`): 5 UTP (`0..4`), CPU port `7` (`8` ports); `0x6368` (`CHIP_RTL8370B`): 8 UTP (`0..7`), CPU port `10` (`11` ports) | **Strong evidence** | Public Realtek RTL8367C SDK port definitions; encoded in [`pkg/chip/rtl8367.go`](../../pkg/chip/rtl8367.go) and [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`NumChipPortsForChip`, `CPUPortForChip`, `FrontPortMask`). |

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
| `0x1300` | `CHIP_ID` | Reads `0` while locked; returns `0x6367` (`CHIP_RTL8367C`) or `0x6368` (`CHIP_RTL8370B`) when `0x13C2 == 0x0249`. | **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`ASIC.ReadReg16`) |
| `0x1301` | `CHIP_VER` | Reads `0x0020` when `0x13C2 == 0x0249`. | **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`ChipVerDefault`) |
| `0x1322` | `CHIP_RESET` | Self-clearing reset bits: `bit 0` (`0x0001` chip reset, `TL-SG108E_V5_Flash.bin@0x83020` `bank 11, PC = 0xB020`: `7d 01 7c 00 7f 22 7e 13`), `bit 1` (`0x0002` switchcore-only reset), `bit 4` (`0x0010` `DW8051_RST_MASK`). Bits `0` and `4` trigger a full `Machine.softReset()` preserving flash, attachments, and monotonic `Cycles`. | **Confirmed** *(`0x0001`)* / **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go), [`pkg/machine/machine.go`](../../pkg/machine/machine.go) |
| `0x1336` | `DW8051_RDY` | Power-on default `0x0041` (`62.5 MHz`). Clock selector field `(val >> 4) & 7`: `1 -> 125 MHz`, `2 -> 100 MHz`, `4 -> 62.5 MHz`, `6 -> 200 MHz`, other -> `20.8 MHz`. Drives `Fabric.CyclesPerSecond() = hz / 4`. | **Inferred** *(default/clock divisors unprobed on silicon)* | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`SystemClockHzFromStrap`) |
| `0x1352 + p` | `PORT0_STATUS + p` | Bits `[1:0]` speed (`0`=10M, `1`=100M, `2`=1G), `bit 2` duplex, `bit 3` NWay, `bit 4` link up, `bit 5` TX pause, `bit 6` RX pause. CPU port defaults to 1G full link-up (`0x0016`). | **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`ASIC.refreshPortStatus`) |
| `0x13C2` | `MAGIC_ID` | Unlock register: writing `0x0249` unlocks `0x1300` (`CHIP_ID`) and `0x1301` (`CHIP_VER`). | **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`MagicIDUnlock`) |
| `0x1D19`–`0x1D1C` | `GPIO_IN_DATA0..3` | Power-on `0xFFFF` (all GPIO inputs pulled high). Polled every 1-second tick at `bank 11, PC = 0xBA65` via `0x1D19 + pin/16` (`TL-SG108E_V5_Flash.bin@0x76387` `bank 10, PC = 0xA387`: `ef 24 19 ff ee 34 1d fe`) for the active-low reset button on pin 0 (`0` = pressed; holding low for 5 ticks triggers factory default + `0x1322 = 0x0001` reboot). | **Confirmed** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`RegGPIOIn0`–`RegGPIOIn3`) |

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

---

## 16-bit CPU Port NIC & L2 Forwarding (`nic.go`, `switch.go`)

| Feature / Register | RTL8367C / RTL8370B Behavior | Confidence | Evidence & `rtl51` Implementation |
| :--- | :--- | :--- | :--- |
| DMA SFRs (`0xB3`–`0xB7`) | Shared `SFR_NIC_DATA_L/H`, `SFR_NIC_RING_L/H`, and `SFR_NIC_CTRL` transfer `8`-byte chunks between DW8051 `XDATA` and the `0x1800`-byte RX / `0x1000`-byte TX rings (`ringPtr & 0x8000` selects TX). | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x1f539` (`bank 3, PC = 0x7539`), `@0x1fa72` (`bank 3, PC = 0x7a72`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go) over [`pkg/soc/nic.go`](../../pkg/soc/nic.go). |
| `0x1A04:05` (`NIC_RXRDRL:H`) | Pending RX byte count; read by NIC ISR before issuing RX DMA. | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x1f4b7` (`bank 3, PC = 0x74b7`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go). |
| `0x1A08:09` (`NIC_TXASRL:H`) | Available 8-byte TX ring slots (`512` slots). | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x1f96a` (`bank 3, PC = 0x796a`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go). |
| `0x1A0C` (`NIC_RXCMDR`) / `0x1A0D` (`NIC_TXCMDR`) | Bit `0` strobes advance RX consumer (`0x1A0C`) or drain TX ring (`0x1A0D`), self-clearing. | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x1f580` (`bank 3, PC = 0x7580`), `@0x1fa8b` (`bank 3, PC = 0x7a8b`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go). |
| `0x1A0E:0F` (`NIC_IMS` / `NIC_IMR`) | Bit `7` (`0x0080`): `0x1A0E` (`NIC_IMS`) is W1C RX interrupt status, and `0x1A0F` (`NIC_IMR`) is the read/write RX interrupt enable mask; asserts `EX1` (`TCON.3`) when both bits and `IE.EX1` are set. | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x36ac` (`PC = 0x36aa: 75 a2 1a 75 a3 0e 75 a5 80 75 a0 03`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go). |
| `0x1A50:51` (`NIC_CRXCPRL:H`) | Current RX ring pointer. `rtl51` stages one RX frame at ring offset `0` and returns `0`; multi-frame silicon pointer progression is **Unknown**. | **Confirmed** *(addr)* / **Inferred** *(value `0`)* | `TL-SG108E_V5_Flash.bin@0x1f4f5` (`bank 3, PC = 0x74f5`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go). |
| `0x1A52:53` (`NIC_CTXCPRL:H`) / `0x1A56:57` (`NIC_STXCURPKTRL:H`) | Current TX consumer slot (`txSlot`), updated as TX descriptors drain. | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x1f9a6` (`bank 3, PC = 0x79a6`), `@0x1fa78` (`bank 3, PC = 0x7a78`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go). |
| `0x121A` (`CPU_CTRL`) | Bit `7` (`CPU_TAG_RXBYTECOUNT`): `0` = `72`-byte minimum RX tagged length, `1` = `64`-byte minimum RX tagged length. | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x1c23e` (`bank 3, PC = 0x423e: 7f 1a 7e 12 12 37 4d 7d 80 7c`); [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |
| RX/TX Descriptor Format & Tagging | 8-byte descriptors carry **big-endian length in `[6:7]`**; TX byte `+1` low 3 bits (`0x07`) trigger IPv4/TCP/UDP checksum offload (`soc.ComputeChecksums`); `0x8899` v4 CPU tags handled via `soc.ParseCPUTag` / `soc.FormatCPUTaggedFrame`. | **Confirmed** | RX `[6:7]`: `@0x1f54c` (`bank 3, PC = 0x754c`); TX `[6:7]`: `@0x1fa22` (`bank 3, PC = 0x7a22`); TX offload byte `+1`: `@0x1f70a` (`bank 3, PC = 0x770a`); [`pkg/fabric/rtl8367/nic.go`](../../pkg/fabric/rtl8367/nic.go). |
| L2 Forwarding Engine | Unicast SMAC learning, `01:80:C2:00:00:xx` and `SwitchMAC` CPU-only trap, broadcast trap+flood, unknown-unicast/multicast flood, `CPUTX` `PortMask`/`Allow`. Full VLAN/ACL/STP filtering unmodeled (**Inferred** subset). | **Inferred** | [`pkg/fabric/rtl8367/tables.go`](../../pkg/fabric/rtl8367/tables.go). |

---

## Hardware MIB Counters (`0x1000`–`0x1005`)

Per-port MIB counters occupy a `0x7C`-word (`124` × 16-bit words) SRAM stride per physical/CPU port (`port * 0x7C + wordOff`), fetched indirectly in 4-word (64-bit) blocks via `0x1004`:

| Register | Name | Value / Behavior | Confidence | Evidence & `rtl51` Implementation |
| :---: | :--- | :--- | :--- | :--- |
| `0x1000`–`0x1003` | `MIB_COUNTER0..3` | Little-endian 16-bit words of the latched 4-word MIB SRAM row (`0x1000` = bits `[15:0]` .. `0x1003` = bits `[63:48]`; 32-bit counters read `((off+1)&3)` then `(off&3)`). | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x73a36` (`bank 10, PC = 0x7a36`), table `@0x3A4D`, `@0x3B81`; [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |
| `0x1004` | `MIB_ADDRESS` | Writing `mibAddr = (port * 0x7C + wordOff) >> 2` latches `MIB[mibAddr*4 .. mibAddr*4+3]` into `0x1000`–`0x1003`. | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x7396a` (`bank 10, PC = 0x796a`); [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |
| `0x1005` | `MIB_CTRL0` | Read returns `0` (`bit 0` `BUSY` = `0`). Self-clearing write resets: `bit 1` (`0x0002`) global reset all ports; `bits [9:2]` port `0..7` (`1 << (2 + p)`); `bits [15:13]` port `8..10` (`1 << (13 + p - 8)`). | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x73827` (`bank 10, PC = 0x7827`), `@0x73852` (`bank 10, PC = 0x7852`), `@0x73882` (`bank 10, PC = 0x7882`), `@0x73992` (`bank 10, PC = 0x7992`); [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |

