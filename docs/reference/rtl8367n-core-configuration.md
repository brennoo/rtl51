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
| `0x000E + (p<<5)` | `PORT0_MISC_CFG` | Per-port egress VLAN tag mode in bits `[5:4]` (`0` = Original/table-based, `1` = KeepFormat, `2` = PriorityTag VID 0, `3` = RealKeepFormat). | **Confirmed** *(addr/mask)* / **Strong evidence** *(modes `2`/`3`)* | `tplink.save.bin@0x70f3a` (`78 05 12 27 30 ef 24 0e ff e4 3e fe`), mask `0x0030` at `@0x70f54` (`e4 7f 30 fe fd fc`); [`pkg/fabric/rtl8367/vlan.go`](../../pkg/fabric/rtl8367/vlan.go) (`ASIC.PortEgressTagMode`) |
| `0x0500`–`0x0529` | Indirect Table Controller | `0x0500` (`TABLE_ACCESS_CTRL`: `(spa<<8)\|(method<<4)\|(cmd<<3)\|tblType`), `0x0501` (`ADDR`), `0x0502` (`STATUS`: bit `13` `BUSY=0`, bit `12` `HIT_STATUS`, 13-bit hit addr in `[10:0]` + bit `14` `addr[11]` + bit `11` `addr[12]`), `0x0510..0x0519` (`WRITE_DATA0..9`), `0x0520..0x0529` (`READ_DATA0..9`). Backs 4K CVLAN (`type=3`) and 4K L2 LUT (`type=4`, write `0x000C`, read methods `0..7` in `[6:4]`, `spa` in `[11:8]`); unmodeled table types (`ACLRule=1`, `ACLAct=2`, `IGMP=5`) notify `UnsupportedReporter` and zero read data. | **Confirmed** | `tplink.save.bin@0x70b20` (`7f 01 7e 05`), `@0x4ee15` (`e4 ff 7e 05`), `@0x4edfe` (`7f 0c`), `@0x4f105` (`78 04 12 27 30 ef 54 70`), `@0x4f2b8` (`54 0f 7f 00 54 0f fe e4`), `@0x4ecac` (`7f 0d`), `@0x4ef03` (`7f 0c`), `@0x4ef9a` (`ee 54 40 fe`), `@0x4efce` (`ee 54 08 fe`), `@0x4ed87` (`ef 24 10 ff ee 34 05`), `@0x4f51a` (`ef 24 20 ff ee 34 05`); [`pkg/fabric/rtl8367/vlan.go`](../../pkg/fabric/rtl8367/vlan.go), [`pkg/fabric/rtl8367/l2.go`](../../pkg/fabric/rtl8367/l2.go) |
| `0x0700`–`0x07A7` | VLAN PVID & Member Config | `0x0700 + (p>>1)` holds 5-bit Member Config indices (`bits [4:0]` / `[12:8]`) indexing `0x0728 + 4*idx`; word 3 `[11:0]` holds 12-bit `evid` (PVID). | **Confirmed** | `tplink.save.bin@0x70fcc` (`78 01 12 27 1d e4 2f ff ee 34 07 fe`), `@0x7083f` (`ef 24 28 ff ee 34 07 fe`); [`pkg/fabric/rtl8367/vlan.go`](../../pkg/fabric/rtl8367/vlan.go) (`ASIC.PortPVID`) |
| `0x07A8`–`0x07AB` | `VLAN_CTRL`, `VLAN_INGRESS`, `VLAN_AFT` | `0x07A8` bit `0` (`VLAN_CTRL`: `1` enables 802.1Q VLAN, `0` pass-through), `0x07A9` (`VLAN_INGRESS`: 11-bit member ingress filter mask), `0x07AA..0x07AB` (`ACCEPT_FRAME_TYPE`: 2 bits/port, `0`=All, `1`=TaggedOnly, `2`=UntaggedOnly). | **Confirmed** | `tplink.save.bin@0x711e1` (`7f a8 7e 07`), `@0x6b725` (`e4 7f 01 fe fd fc 12 1b 29`), `@0x70eff` (`7f a9 7e 07`), `@0x70ddc` (`ef 24 aa ff ee 34 07 fe`); [`pkg/fabric/rtl8367/tables.go`](../../pkg/fabric/rtl8367/tables.go) |
| `0x0800`–`0x0833` | `RMA_CTRL00..2F`, `CDP`, `CSSTP`, `LLDP`, `LLDP_EN` | Reserved multicast (`01:80:C2:00:00:xx`, compressed into `0x0804`/`0x0813`/`0x0822` group reps), `0x0830` (`CDP`), `0x0831` (`CSSTP`), `0x0832` (`LLDP`), `0x0833` bit `0` (`LLDP_EN`). Fields: `bit 0` `portiso_leaky`, `bit 1` `vlan_leaky`, `bit 2` `keep_format`, `[5:3]` `trap_priority` (unmodeled), `bit 6` `discard_storm_filter` (unmodeled), `[8:7]` `rma_op` (`0`=Forward, `1`=Trap, `2`=Drop, `3`=ForwardNoCPU`). Emulator defaults `0x0800 = 0x0080` (`Trap`) so BPDUs trap before firmware config (**Inferred**). | **Confirmed** *(addrs/fields/mapping)* / **Inferred** *(reset default `0x0800`)* | `tplink.save.bin@0x8b8ab` (`e4 ff 7e 08`), `@0x8b8bf` (`e4 2f ff ee 34 08 fe`), `@0x8ba9e` (`78 07 ce c3 13 ce 13 d8 f9 54 03`), `@0x8b87d` (`e4 7f 38 fe`), group mapping `@0x8b90f..0x8ba08` (`0x0804`/`0x0813`/`0x0822`), `@0x8bb2f` (`7f 30 7e 08`), `@0x8bc64` (`7f 31 7e 08`), `@0x8bde2` (`7f 32 7e 08`), `@0x8bd76` (`7f 33 7e 08`); [`pkg/fabric/rtl8367/stp.go`](../../pkg/fabric/rtl8367/stp.go) |
| `0x08A2`–`0x08AC` | `PORT_ISOLATION_PORT0_MASK + p` | 11-bit allowed egress port mask per port `0..10` (`0x07FF` reset default **Inferred** from firmware RMW `\|= 0x0400`). | **Confirmed** *(addr)* / **Inferred** *(default `0x07FF`)* | `tplink.save.bin@0x4ccbd` (`ef 24 a2 ff ee 34 08 fe`); [`pkg/fabric/rtl8367/vlan.go`](../../pkg/fabric/rtl8367/vlan.go) (`ASIC.PortIsolationMask`) |
| `0x08C8` | `PORT_SECURITY_CTRL` | Bits `[5:4]` (`LEARN_OVER_ACT`): `0` = Forward without learning, `1` = Drop, `2` = Trap to CPU. | **Confirmed** | `tplink.save.bin@0x4ce51` (`7f 30`), `@0x4ce69` (`7f c8 7e 08`); [`pkg/fabric/rtl8367/l2.go`](../../pkg/fabric/rtl8367/l2.go) (`ASIC.LearnOverAction`) |
| `0x0A00`–`0x0A01` | `MSTI0_CTRL0..1` | 2-bit per-port MSTI 0 state (`0`=Disabled, `1`=Blocking, `2`=Learning, `3`=Forwarding): `0x0A00` covers ports `0..7`, `0x0A01` covers ports `8..10`. Emulator resets to `0xFFFF`/`0x003F` (`Forwarding` on all ports). | **Strong evidence** *(Linux DSA `rtl8365mb.c`; unexercised in `tplink.save.bin`)* / **Inferred** *(reset defaults)* | [`pkg/fabric/rtl8367/stp.go`](../../pkg/fabric/rtl8367/stp.go) (`ASIC.STPState`) |
| `0x0A20`–`0x0A2C` | `LUT_PORT0_LEARN_LIMITNO` | Split per-port dynamic learn limit (`port < 8`: `0x0A20 + p`; `port >= 8`: `0x0A22 + p`, missing `0x0A28..0x0A29`). Power-on `0x1040` (`4160`, max LUT size). | **Confirmed** | `tplink.save.bin@0x4cda2` (`ef 24 20 80`), `@0x4cdaa` (`ef 24 22 ff ee 34 0a`), `@0x4cd73` (`7f 40 7e 10`); [`pkg/fabric/rtl8367/l2.go`](../../pkg/fabric/rtl8367/l2.go) (`ASIC.PortLearnLimit`) |
| `0x0A30` | `LUT_CFG` | Power-on `0x0000`. Bit `3` (`0x0008` `LINKDOWN_AGEOUT`) flushes dynamic entries on link-down transitions (**Confirmed**); bit `0` (`AUTOAGE_DISABLE`), bits `[6:4]` (`AGE_TIMER`), bits `[8:7]` (`AGE_UNIT`: `0=50s`, `1=15s`, `2=5s`, `3=1s`, step `unit*(timer+1)`s) (**Inferred**). | **Confirmed** *(bit 3)* / **Inferred** *(bit 0, bits [8:4])* | `tplink.save.bin@0x4cd33` (`7f 03`), `@0x4cd4b` (`7f 30 7e 0a`), `@0x651cd` (`7f 01 fe fd fc 12 18 b3`); [`pkg/fabric/rtl8367/l2.go`](../../pkg/fabric/rtl8367/l2.go) (`ASIC.LUTAgingStepSeconds`) |
| `0x0A35`–`0x0A38` | `L2_FLUSH_CTRL0..3` | `0x0A37` (`CTRL0`: bits `[11:0]` VID, `[15:12]` FID); `0x0A38` (`CTRL1`: bits `[1:0]` mode `0=Port`/`1=Port+VID`/`2=Port+FID`, bit `2` `FLUSH_TYPE` include static); `0x0A36` (`CTRL2`: ports `0..7` trigger); `0x0A35` (`CTRL3`: ports `8..10` trigger), self-clearing. | **Confirmed** | `tplink.save.bin@0x4f604` (`7f 35 7e 0a`), `@0x4f5d0` (`7f 36 7e 0a`), `@0x4f6b7` (`7f 37 7e 0a`), `@0x4f64c` (`7f 38 7e 0a`), `@0x4f65d` (`7f 02`); [`pkg/fabric/rtl8367/l2.go`](../../pkg/fabric/rtl8367/l2.go) (`ASIC.FlushL2`) |
| `0x1300` | `CHIP_ID` | Reads `0` while locked; returns `0x6367` (`CHIP_RTL8367C`) or `0x6368` (`CHIP_RTL8370B`) when `0x13C2 == 0x0249`. | **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`ASIC.ReadReg16`) |
| `0x1301` | `CHIP_VER` | Reads `0x0020` when `0x13C2 == 0x0249`. | **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`ChipVerDefault`) |
| `0x1322` | `CHIP_RESET` | Self-clearing reset bits: `bit 0` (`0x0001` chip reset, `TL-SG108E_V5_Flash.bin@0x83020` `bank 11, PC = 0xB020`: `7d 01 7c 00 7f 22 7e 13`), `bit 1` (`0x0002` switchcore-only reset), `bit 4` (`0x0010` `DW8051_RST_MASK`). Bits `0` and `4` trigger a full `Machine.softReset()` preserving flash, attachments, and monotonic `Cycles`. | **Confirmed** *(`0x0001`)* / **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go), [`pkg/machine/machine.go`](../../pkg/machine/machine.go) |
| `0x1336` | `DW8051_RDY` | Power-on default `0x0041` (`62.5 MHz`). Clock selector field `(val >> 4) & 7`: `1 -> 125 MHz`, `2 -> 100 MHz`, `4 -> 62.5 MHz`, `6 -> 200 MHz`, other -> `20.8 MHz`. Drives `Fabric.CyclesPerSecond() = hz / 4`. | **Inferred** *(default/clock divisors unprobed on silicon)* | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`SystemClockHzFromStrap`) |
| `0x1352 + p` | `PORT0_STATUS + p` | Bits `[1:0]` speed (`0`=10M, `1`=100M, `2`=1G), `bit 2` duplex, `bit 3` NWay, `bit 4` link up, `bit 5` TX pause, `bit 6` RX pause. CPU port defaults to 1G full link-up (`0x0016`). Front ports resolve via shared `fabric.ResolveCopperLink` from `BMCR`/`ANAR`/`GBCR`, attachment state, and peer speed. | **Confirmed** *(addr)* / **Strong evidence** *(fields)* | `tplink.save.bin@0x4f77a` (`code 0x4f778`: `ef 24 52 ff ee 34 13 fe`); [`pkg/fabric/rtl8367/port.go`](../../pkg/fabric/rtl8367/port.go) (`ASIC.refreshPortStatus`) |
| `0x13C2` | `MAGIC_ID` | Unlock register: writing `0x0249` unlocks `0x1300` (`CHIP_ID`) and `0x1301` (`CHIP_VER`). | **Strong evidence** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`MagicIDUnlock`) |
| `0x1D19`–`0x1D1C` | `GPIO_IN_DATA0..3` | Power-on `0xFFFF` (all GPIO inputs pulled high). Polled every 1-second tick at `bank 11, PC = 0xBA65` via `0x1D19 + pin/16` (`TL-SG108E_V5_Flash.bin@0x76387` `bank 10, PC = 0xA387`: `ef 24 19 ff ee 34 1d fe`) for the active-low reset button on pin 0 (`0` = pressed; holding low for 5 ticks triggers factory default + `0x1322 = 0x0001` reboot). | **Confirmed** | [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go) (`RegGPIOIn0`–`RegGPIOIn3`) |

---

## Direct & Indirect GPHY OCP Access (`0x1D15`, `0x1F00`–`0x1F04`, `0x2000`–`0x2FFF`)

Internal Gigabit PHYs (`0..7`) expose 16-bit OCP registers through a shared `PHYOCP` backing store via two switchcore access windows:

1. **`0x1D15` (`GPHY_OCP_MSB_0`):**
   - Bits `[11:6]` (`0x0FC0`) supply `ocpAddr[15:10]` for the indirect `0x1F00`–`0x1F04` bridge.
   - Bits `[5:0]` (`0x003F`) supply `ocpAddr[15:10]` for the direct `0x2000`–`0x2FFF` switchcore window (**Confirmed** on `tplink.save.bin`, `@0x50a5d` `code 0x50a5b`: `7f 15 7e 1d`, writing `0x0A69` for prefix `0xA400` and `0x0A6E` for prefix `0xB800`).
   - Emulator power-on default is **Inferred** as `0x0A69` (`(0x29<<6) | 0x29`) so both windows default to `0xA400`.
2. **Direct DW8051 GPHY Window (`0x2000`–`0x2FFF`):**
   - Decodes identically to `0x1F02`: bits `[11:8]` (`0x0F00`) supply `ocpAddr[9:6]`, bits `[7:5]` (`0x00E0`) select internal PHY `0..7`, and bits `[4:0]` (`0x001F`) supply `ocpAddr[5:1]`. Full byte OCP address = `((reg1D15 & 0x003F) << 10) | ((reg & 0x0F00) >> 2) | ((reg & 0x001F) << 1)`.
   - Observed in `tplink.save.bin` boot trace across `0x2000 + (phy<<5)` (`BMCR`), `0x2004 + (phy<<5)` (`ANAR`), `0x2009 + (phy<<5)` (`GBCR`), `0x2017` under `0x1D15=0x0A6E` (`OCP 0xB82E`), `0x201B`/`0x201C` (`0xA436`/`0xA438`), and `0x221A + (phy<<5)` (`OCP 0xA4B4`).
3. **Indirect GPHY OCP Bridge (`0x1F00`–`0x1F04`):**
   - **`0x1F02` (`INDIRECT_ACCESS_ADDRESS`):** Same `[11:8]`, `[7:5]`, `[4:0]` layout, combined with `((reg1D15 & 0x0FC0) << 4)`.
   - **`0x1F00`–`0x1F04` (`CTRL`, `STATUS`, `WRITE_DATA`, `READ_DATA`):** Writing `0x1F00` with `bit 0` (`CMD`) set executes an immediate read (`bit 1 = 0`, result written to `0x1F04`) or write (`bit 1 = 1`, payload read from `0x1F03`) and clears `0x1F00`/`0x1F01` (`STATUS` always reads `0`).

### Modeled GPHY OCP Registers

| OCP Address | MII / Role | Power-On Default / Behavior | Confidence |
| :---: | :--- | :--- | :--- |
| `0xA400` | `BMCR` (MII 0) | Defaults to `0x1140` (`ANEnable \| FullDuplex \| Speed1000M`). Supports `BMCRReset` (`0x8000`, self-clearing restore of MII defaults), `BMCRPowerDown` (`0x0800`, admin-disables port), self-clearing `BMCRRestartAN` (`0x0200`), and forced speed/duplex when `BMCRANEnable` (`0x1000`) is cleared. | **Confirmed** *(clear PD `tplink.save.bin@0x69271` `code 0x6926f`: `ee 54 f7 fe`; set RestartAN `@0x69284` `code 0x69282`: `ee 44 02`; set PD `@0x6928c` `code 0x6928a`: `ee 44 08 fe`)* / **Inferred** *(`0x1140` uniform PHY default)* |
| `0xA402` | `BMSR` (MII 1) | Read-only. Returns `BMSRCapabilityMask` (`0x7949`: 10/100 ability + ExtStatus + MF preamble + AN ability + ExtCap) ORed dynamically with `BMSRLinkStatus` (`0x0004`, IEEE 802.3 latch-low: returns `0` on the first read after link-down/reset even if link is live, then `1` on subsequent live reads) and `BMSRANComplete` (`0x0020`, NWay links only) from `PORT0_STATUS + phy`. Silicon MF preamble default is **Unknown**. | **Inferred** |
| `0xA404` / `0xA406` | PHY ID1 / ID2 | `0x001C` / `0xC942` | **Strong evidence** |
| `0xA408` | `ANAR` (MII 4) | Defaults to `0x01E1` (10/100 HD/FD + selector). Bits `[11:10]` (`0x0800` AsymPause, `0x0400` Pause) resolve `TXPause`/`RXPause` per IEEE 802.3 Table 28B-3 in full-duplex NWay mode. | **Strong evidence** |
| `0xA412` | `GBCR` (MII 9) | Defaults to `0x0200` (`1000BASE-T` Full). Bits `[9:8]` advertise `1000FD`/`1000HD`. | **Strong evidence** |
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
| L2 Forwarding Engine | 4096-entry hardware L2 LUT (`0x0500` `type=4`, 6-word entry: `w0..w2`=MAC BE, `w3`=`vid[11:0]\|l3<<12\|ivl<<13\|spa[3]<<15`, `w4`=`fid[3:0]<<3\|spa[2:0]<<8\|age[2:0]<<11\|static<<14\|sa_blk<<15`, `w5`=`da_blk<<0`; default age `6`, deleted with `age=0`), 1 Hz aging (`0x0A30`) and link-down force aging (`bit 3`), flush (`0x0A35..0x0A38`), per-port learn limits (`0x0A20..0x0A2C`, `0x08C8`), 4K CVLAN (`0x0500` `type=3`, `tplink.save.bin@0x702a2`: `90 2e 99 12 28 9d`, `@0x70378`: `54 07 78 03 c3 33 ce 33 ce d8 f9`, `@0x703b4`: `54 0f`), PVID/AFT/ingress filter, egress tag modes, CPU `KEEP` (`0x0080`), port isolation (`0x08A2`), MSTI 0 per-port STP states (`0x0A00..0x0A01`) with BPDU bypass (`01:80:C2:00:00:00`) and `dst-stp-blocked` gating, RMA actions & `portiso_leaky`/`vlan_leaky`/`keep_format` (`0x0800..0x0833`), `SwitchMAC` CPU trap, broadcast trap+flood, unknown-UC/MC flood, `CPUTX` `PortMask`/`Allow` (with `ALLOW=0` BPDU bypass vs `ALLOW=1` STP gating), and admin-disabled gating via `BMCR.PD`. LAG/IGMP remain unmodeled. | **Inferred** *(forwarding/MSTI defaults)* / **Confirmed** *(LUT, CVLAN, RMA)* | `tplink.save.bin@0x4ea1f` (`e5 f0 c4 13 13 13 54 01`), `@0x4ea47` (`e5 f0 54 07`), `@0x4ea84` (`e5 f0 54 38 13 13 13`), `@0x4e9de` (`e5 f0 54 40`), `@0x659b5` (`54 f8 44 06`), `@0x66322` (`54 fb`), `@0x66332` (`54 f8`); [`pkg/fabric/rtl8367/tables.go`](../../pkg/fabric/rtl8367/tables.go), [`pkg/fabric/rtl8367/l2.go`](../../pkg/fabric/rtl8367/l2.go), [`pkg/fabric/rtl8367/stp.go`](../../pkg/fabric/rtl8367/stp.go), [`pkg/fabric/rtl8367/vlan.go`](../../pkg/fabric/rtl8367/vlan.go), [`pkg/fabric/rtl8367/port.go`](../../pkg/fabric/rtl8367/port.go). |

---

## Hardware MIB Counters (`0x1000`–`0x1005`)

Per-port MIB counters occupy a `0x7C`-word (`124` × 16-bit words) SRAM stride per physical/CPU port (`port * 0x7C + wordOff`), fetched indirectly in 4-word (64-bit) blocks via `0x1004`:

| Register | Name | Value / Behavior | Confidence | Evidence & `rtl51` Implementation |
| :---: | :--- | :--- | :--- | :--- |
| `0x1000`–`0x1003` | `MIB_COUNTER0..3` | Little-endian 16-bit words of the latched 4-word MIB SRAM row (`0x1000` = bits `[15:0]` .. `0x1003` = bits `[63:48]`; 32-bit counters read `((off+1)&3)` then `(off&3)`). | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x73a36` (`bank 10, PC = 0x7a36`), table `@0x3A4D`, `@0x3B81`; [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |
| `0x1004` | `MIB_ADDRESS` | Writing `mibAddr = (port * 0x7C + wordOff) >> 2` latches `MIB[mibAddr*4 .. mibAddr*4+3]` into `0x1000`–`0x1003`. | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x7396a` (`bank 10, PC = 0x796a`); [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |
| `0x1005` | `MIB_CTRL0` | Read returns `0` (`bit 0` `BUSY` = `0`). Self-clearing write resets: `bit 1` (`0x0002`) global reset all ports; `bits [9:2]` port `0..7` (`1 << (2 + p)`); `bits [15:13]` port `8..10` (`1 << (13 + p - 8)`). | **Confirmed** | `TL-SG108E_V5_Flash.bin@0x73827` (`bank 10, PC = 0x7827`), `@0x73852` (`bank 10, PC = 0x7852`), `@0x73882` (`bank 10, PC = 0x7882`), `@0x73992` (`bank 10, PC = 0x7992`); [`pkg/fabric/rtl8367/registers.go`](../../pkg/fabric/rtl8367/registers.go). |

