# Compatibility Matrix

This matrix documents the silicon models, hardware/L2 feature support, physical board profiles, and firmware profiles in [`pkg/chip`](../pkg/chip/chip.go), [`pkg/board`](../pkg/board/board.go), and [`pkg/firmware`](../pkg/firmware/profile.go).

## Chip Families & Silicon Models

| Family | Model | Chip ID | Front Ports | CPU Port | Total Chip Ports | Max Link | Reg Bus | Reference |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :--- | :--- |
| `rtl837x` | RTL8372 / RTL8372N | `0x83720000` | `6` (`0x01F8`) | `9` | `10` | `10G` | 32-bit shared (0xA4..0xA7) | [RTL8372 / RTL8373](reference/rtl837x-core-configuration.md) |
| `rtl837x` | RTL8373 / RTL8373N | `0x83730000` | `9` (`0x01FF`) | `9` | `10` | `10G` | 32-bit shared (0xA4..0xA7) | [RTL8372 / RTL8373](reference/rtl837x-core-configuration.md) |
| `rtl8367` | RTL8367C | `0x6367` | `5` (`0x001F`) | `7` | `8` | `1G` | 16-bit split (0xA4:A5 wr, 0xA6:A7 rd) | [RTL8367C / RTL8370B](reference/rtl8367n-core-configuration.md) |
| `rtl8367` | RTL8370B | `0x6368` | `8` (`0x00FF`) | `10` | `11` | `1G` | 16-bit split (0xA4:A5 wr, 0xA6:A7 rd) | [RTL8367C / RTL8370B](reference/rtl8367n-core-configuration.md) |

## Hardware & L2 Feature Support

| Category | Feature | RTL8372 / RTL8373 | RTL8367C / RTL8370B |
| :--- | :--- | :--- | :--- |
| Core | DW8051 4-clock CPU, timers 0-2, extended IRQ | **supported** — 4-clock core, dual DPTR, CKCON, Timers 0-2 (incl. T0 Mode 3, GATE, C/T, T2EX), Idle/Stop modes, all 13 IRQs (PFI, ES1, WDTI, INT0-5) | **supported** — 4-clock core, dual DPTR, CKCON, Timers 0-2 (incl. T0 Mode 3, GATE, C/T, T2EX), Idle/Stop modes, all 13 IRQs (PFI, ES1, WDTI, INT0-5) |
| Core | PSBANK (0x96) + SFR_BANK_RET (0xBB) code banking | **supported** — 16 KB common + 85 banks (4 MB max) via PSBANK + SFR_BANK_RET | **supported** — 16 KB common + banked code via PSBANK + SFR_BANK_RET |
| Peripherals | SPI NOR flash controller (0x03/0x0B/0xBB, 0x48/0x4B/0x5A/0x9F) | **supported** — In-memory copy-on-write NOR, aliasing, 256B page wrap, BP/TB/SEC/CMP protect, 0x4B UID, 0x48 SecReg, 0x5A SFDP, 0x9F JEDEC ID | **supported** — In-memory copy-on-write NOR, aliasing, 256B page wrap, BP/TB/SEC/CMP protect, 0x4B UID, 0x48 SecReg, 0x5A SFDP, 0x9F JEDEC ID |
| Peripherals | UART0 serial console (SCON/SBUF) | **supported** — UART0 polling and IRQ-driven TX/RX | **supported** — UART0 polling console (SCON/SBUF) |
| Peripherals | Indirect switchcore SFR register bus (0xA0..0xA7) | **supported** — 32-bit switchcore + SDS (0x93/0x94) + SMI (0xC2..0xC5) | **supported** — 16-bit split-staged switchcore SFR bus (0xA0..0xA7) |
| Peripherals | Dynamic DW8051 clock divider register | **supported** — Reg 0x6040[5:4] clock divider (125 / 62.5 / 31.25 / 20.8 MHz) | **supported** — RegDW8051Rdy (0x1336) strap divider |
| Peripherals | Switchcore port/link interrupt (EX0 / int0_n) | **supported** — Reg 0x5F84/0x5F34/0x5F30 EX0 (int0_n) link-change IRQ (level & edge) | **supported** — Reg 0x1101/0x1102/0x1106/0x1107 EX0 (int0_n) link-change IRQ (level & edge) |
| NIC | CPU NIC DMA rings (0xB3..0xB7), 0x8899 v4 tags, TX csum offload, EX1 | **supported** — Configurable RX/TX rings (0x7844/0x7848), enables/filters (0x785C/0x7860), 0x8899 v4 tag ctrl/reason (0x6720/0x603C), 0x6724 trap target, RX flags, split TX offloads, EX1 | **supported** — Configurable shared-SRAM RX/TX rings (0x1A44..0x1A47; cold 0x1000/0x1000), byte-split L/H status/ptrs, BE length desc, 0x8899 v4 tags, csum offload, EX1 |
| PHY | Internal/external PHY & SerDes register access | **supported** — Clause 45 copper PHY + PHYSR (0xA434), external RTL8221B via 0x7B20[22:21], SerDes status pages (0x01:0x1D, 0x05:0x00, 0x1F:0x15), forced power-down (0x20:0x00), SGMII/HSGMII/QXGMII/USXGMII | **supported** — Direct (0x2000..0x2FFF) & indirect (0x1D15, 0x1F00..0x1F04) GPHY OCP, BMCR/BMSR/ANAR/GBCR, pause, patch_ready, RTCT (0xA422/0xA436/0xA438) |
| Control | Chip / DW8051 / switchcore / NIC software reset | **supported** — RegReset (0x0024, default 0x0F80) chip reboot (bit 0), NIC reset (bit 2), DW8051 halt (bit 4), and switchcore+CPU reboot (bit 5) | **supported** — RegChipReset (0x1322) chip, switchcore, DW8051, and NIC (bit 5) resets |
| Telemetry | Per-port hardware MIB counters | **supported** — Per-port byte/pkt/discard MIB counters via RegStatGet | **supported** — Per-port 0x7C-word MIB SRAM via 0x1000..0x1005 |
| L2 | 802.1Q VLAN table, PVID, AFT, ingress filter, egress tagging | **supported** — 4K VLAN table, PVID, AFT, VID0_TYPE (0x4E14), ingress filter, egress tag modes (0x6738) | **supported** — Indirect 4K CVLAN (0x0500 type 3), 32 Member Config/PVID, AFT, ingress filter, egress tag modes, CPU KEEP |
| L2 | Per-port isolation / MTU / port-based VLAN masks | **supported** — RegPortIsolation per-port egress masks and per-port FE/Giga max frame length (0x1250) | **supported** — Per-port PORT_ISOLATION_PORT0_MASK (0x08A2..0x08AC) |
| L2 | L2 MAC learning table (LUT), static entries, aging, learn limits, flush | **supported** — 4096-entry 4-way hashed SRAM + 64-entry overflow CAM L2 LUT (methods 0-7, TBL_TYPE, ENTRY_CLR), static/SVL/IVL, 1 Hz aging, LINKDOWN_AGEOUT (0x5350), learn limits, flush | **supported** — 4096-entry L2 LUT via 0x0500 type 4 (methods 0-7), 1 Hz aging (0x0A30), static/block flags, flush (0x0A35..0x0A38), port learn limits (0x0A20..0x0A2C, 0x08C8) |
| L2 | STP/MSTP port states & RMA reserved multicast actions | **supported** — 16 MSTP instances (0x5310..0x534C) keyed by VLAN FID/MSTI, BPDU bypass, RMA/CDP/CSSTP/LLDP actions | **supported** — MSTI 0 per-port states (0x0A00..0x0A01) with BPDU bypass; RMA 0x0800..0x0833 (incl. CDP/CSSTP/LLDP) |
| L2 | LAG/trunk member masks, flow hashing & LACP PDU trapping | **supported** — 4 trunk groups, FNV-1a flow hash, ACL rule 58 LACP trap | **supported** — Static LAG groups (0x08D0, 4-port slices), 7-bit hash selector (0x08CF), LACP trap via RMA 0x0802 |
| L2 | IGMP/MLD snooping traps & L2/IP multicast forwarding | **partial** — Per-port IGMP/MLD trap/drop/flood and L2/L3MC LUT; no autonomous ASIC snooping | **partial** — Per-port IGMP/MLD trap/drop/flood (0x1C05..0x1C0C, 0x1CB0..0x1CB2), L2MC/IPMCv4 LUT, unknown MC behavior & flood masks (0x0890..0x0892, 0x08C9..0x08CD/0x08D5); no autonomous ASIC snooping |
| L2 | RLDP / loop prevention probes & looped-port status | **supported** — 1 Hz RLDP probes gated by RLDP_TX_PMSK (0x1078) and LOOPED_STATE detection | **supported** — 1 Hz RLDP probes (0x18E0, 0x18E2..0x18E4, 0x18E8..0x18EA) and RLDP_LOOP_PMSK (0x18F1) detection |
| Board/I2C | SFP+ I2C serial ID (A0h) & DDM diagnostics (A2h) | **supported** — I2C 0x50 serial ID + 0x51 DDM diagnostics on attached SFP ports | **n/a** — UTP copper family; no SFP+ I2C cages |
| Board/I2C | I2C PSE PoE controller | **supported** — Mock 4-port I2C PSE controller at slave 0x0D | **unsupported** — External PSE controller unmodeled |
| L2/L3 | General hardware ACL engine | **partial** — OEM rules 58 (LACP) and 60 (BPDU) traps only; general ACL rules unmodeled | **unsupported** — General hardware ACL engine unmodeled |
| L2/L3 | Hardware QoS queues, storm control & rate limiting | **unsupported** — QoS scheduling and rate limiting unmodeled | **unsupported** — QoS queues and storm control unmodeled |

## Physical Board Profiles

| Board | Chip Family | Front-to-Chip Port Map |
| :--- | :--- | :--- |
| `8GT+1SFP` | `rtl837x` | `1->0, 2->1, 3->2, 4->3, 5->4, 6->5, 7->6, 8->7, 9->8` |
| `4GT+2SFP` | `rtl837x` | `1->4, 2->5, 3->6, 4->7, 5->8, 6->3` |
| `4GT+2XGT` | `rtl837x` | `1->4, 2->5, 3->6, 4->7, 5->3, 6->8` |
| `5GT` | `rtl837x` | `1->4, 2->5, 3->6, 4->7, 5->3` |
| `5GT` | `rtl8367` | `1->0, 2->1, 3->2, 4->3, 5->4` |
| `8GT` | `rtl8367` | `1->0, 2->1, 3->2, 4->3, 5->4, 6->5, 7->6, 8->7` |

## Firmware Profiles

| Profile ID | Name | Chip Family | Container / Header | Security Provisioning | NVRAM Layout |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `realtek-oem` | Realtek OEM Managed (HRUI / Horaco / Hasivo / Sirivision) | `rtl837x` | 0x0040 full dump + 0x12345678 / 0x332255FF runtime header | SPI 0x48 OTP (v1-1, v1-2, v2-1, v2-2) | MAC @ 0x1FC000, Hasivo PSE @ 0x1FC028, 0x23792379 IP @ 0x1FE000 |
| `rtlplayground` | RTLPlayground Open-Source Firmware | `rtl837x` | 0x0040 full dump (162-byte struct machine in Bank 0) | None (optional SPI 0x48 OTP if present) | Text config @ 0x06F000 / 0x070000, optional MAC offset from struct machine |
| `unmanaged` | Unmanaged Switch Firmware | `rtl837x` | 0x0040 full dump (no runtime header) | SPI 0x48 OTP if detected | None (compiled-in defaults) |
| `tplink-easysmart` | TP-Link Easy Smart | `rtl8367` | 0x0040 full dump + 0x123410xx/0x332255FF or 0x504510xx/0x332256FF | RSA-1024 SignCheck (PUBLICKEYBLOB + sig @ 0x1FC026..0x1FC0A5) | MAC @ 0x1FC000, factory strings @ 0x1FD000, 0x23892389/0x23532353 IP @ 0x1FF000 |
