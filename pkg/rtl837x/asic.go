package rtl837x

import (
	"bytes"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

// Switchcore / SDS / PHY SFR addresses (from rtl837x_sfr.h).
const (
	SFR_SDS_REG     = soc.SFR_SDS_REG
	SFR_SDS_PAGE    = soc.SFR_SDS_PAGE
	SFR_EXEC_GO     = soc.SFR_EXEC_GO
	SFR_EXEC_STATUS = soc.SFR_EXEC_STATUS
	SFR_REG_ADDRH   = soc.SFR_REG_ADDRH
	SFR_REG_ADDRL   = soc.SFR_REG_ADDRL
	SFR_DATA_24     = soc.SFR_DATA_24
	SFR_DATA_16     = soc.SFR_DATA_16
	SFR_DATA_8      = soc.SFR_DATA_8
	SFR_DATA_0      = soc.SFR_DATA_0
	SFR_SMI_REG_H   = soc.SFR_SMI_REG_H
	SFR_SMI_REG_L   = soc.SFR_SMI_REG_L
	SFR_SMI_DEV     = soc.SFR_SMI_DEV
	SFR_SMI_PHYMASK = soc.SFR_SMI_PHYMASK
)

// SFR_EXEC_GO command values.
const (
	ExecReadReg  = soc.ExecReadReg
	ExecWriteReg = soc.ExecWriteReg
	ExecReadSDS  = soc.ExecReadSDS
	ExecWriteSDS = soc.ExecWriteSDS
	ExecReadSMI  = soc.ExecReadSMI
	ExecWriteSMI = soc.ExecWriteSMI
)

// Key RTL8372/RTL8373 Switchcore register addresses (from rtl8373_reg_definition.h & rtl837x_regs.h).
const (
	RegModelNameInfo   = regmap.RTL837xModelNameInfo
	RegChipInfo        = regmap.RTL837xChipInfo
	RegChipUUID        = regmap.RTL837xChipUUID
	RegChipLotNo       = regmap.RTL837xChipLotNo
	RegReset           = regmap.RTL837xReset
	RegGPIOIn0         = regmap.RTL837xGPIOIn0
	RegGPIOIn1         = regmap.RTL837xGPIOIn1
	RegTMResult        = regmap.RTL837xTMResult
	RegSDSIndacsCmd    = regmap.RTL837xSDSIndacsCmd
	RegSDSIndacsRD     = regmap.RTL837xSDSIndacsRD
	RegSDSIndacsWD     = regmap.RTL837xSDSIndacsWD
	RegI2CCtrl         = regmap.RTL837xI2CCtrl
	RegI2CRegAddr      = regmap.RTL837xI2CRegAddr
	RegI2CData         = regmap.RTL837xI2CData
	RegSecCounter      = regmap.RTL837xSecCounter
	RegStatReset       = regmap.RTL837xStatReset     // bit 0: RST_GLB_MIB [SDK]
	RegStatPortReset   = regmap.RTL837xStatPortReset // bit 4: RST_PORT_FLAG, bits 3:0: port [SDK]
	RegStatGet         = regmap.RTL837xStatGet       // bits 10:5: MIB_ID, bits 4:1: PORT_ID, bit 0: ACC_CMD [SDK]
	RegStatVHigh       = regmap.RTL837xStatVHigh
	RegStatVLow        = regmap.RTL837xStatVLow
	RegRandNum0        = regmap.RTL837xRandNum0        // hardware RNG output low word (triggered by RegRLDPCtrl bit 3) [RP]
	RegRandNum1        = regmap.RTL837xRandNum1        // hardware RNG output high word [RP]
	RegMACL2PortMaxLen = regmap.RTL837xMACL2PortMaxLen // + (port << 8), bits 13:0: max L2 frame length [RP]
	RegL2LearnCnt      = regmap.RTL837xL2LearnCnt
	RegL2PortLearnCnt  = regmap.RTL837xL2PortLearnCnt // + 4*port
	RegL2FlushCtrl     = regmap.RTL837xL2FlushCtrl
	RegL2FlushMode     = regmap.RTL837xL2FlushMode
	RegL2FlushXID      = regmap.RTL837xL2FlushXID
	RegTblCtrl         = regmap.RTL837xTblCtrl
	RegTblData0        = regmap.RTL837xTblData0
	RegTblDataInA      = regmap.RTL837xTblDataInA
	RegTblDataInB      = regmap.RTL837xTblDataInB
	RegTblDataInC      = regmap.RTL837xTblDataInC
	RegL2DataOutA      = regmap.RTL837xL2DataOutA
	RegL2DataOutB      = regmap.RTL837xL2DataOutB
	RegL2DataOutC      = regmap.RTL837xL2DataOutC
	RegSMIPortMask     = regmap.RTL837xSMIPortMask // bitmask of copper PHY ports polled over SMI [PROBE]
	RegLinksSts        = regmap.RTL837xLinksSts    // bits 9:0 LINK_STS, bits 25:16 MAC_LINK_STS [SDK]
	RegLinks           = regmap.RTL837xLinks       // speed nibble per port (ports 0..7)
	RegLinks89         = regmap.RTL837xLinks89     // speed nibble per port (ports 8..9)
	RegLinksDuplex     = regmap.RTL837xLinksDuplex // bit p: full duplex [assumed]; LACP only runs on set ports [PROBE]
	RegLinksPause      = regmap.RTL837xLinksPause  // bits 9:0 TX pause status, bits 25:16 RX pause status [PROBE]
	RegNICRXCmd        = regmap.RTL837xNICRXCmd
	RegNICTXCmd        = regmap.RTL837xNICTXCmd
	RegNICIntSts       = regmap.RTL837xNICIntSts // bit 1: RXIS (write-1-to-clear) [RP]
	RegNICIntMsk       = regmap.RTL837xNICIntMsk // bit 1: RXIE [RP]
	RegNICRXBuffData   = regmap.RTL837xNICRXBuffData
	RegCPURXCurrPkt    = regmap.RTL837xCPURXCurrPkt
	RegNICTXBuffAvail  = regmap.RTL837xNICTXBuffAvail
	RegNICTXCurrPkt    = regmap.RTL837xNICTXCurrPkt
	RegCPUTXCurrPkt    = regmap.RTL837xCPUTXCurrPkt
	RegSDSModeSel      = regmap.RTL837xSDSModeSel // bits 4:0 SDS 0 mode, bits 9:5 SDS 1 mode [PROBE]
	RegBondInfo        = regmap.RTL837xBondInfo
)

// RegNICIntSts / RegNICIntMsk interrupt bits [RP].
const (
	NICIntRXIS = regmap.RTL837xNICIntRXIS
	NICIntRXIE = regmap.RTL837xNICIntRXIE
)

// RegReset (0x0024) self-clearing software reset trigger bits [SDK/PROBE].
const (
	ResetChipBit = regmap.RTL837xResetChipBit // full chip / SoC soft reset (SW_CHIP_RST / RESET_SOC_BIT)
	ResetNICBit  = regmap.RTL837xResetNICBit  // CPU NIC DMA ring reset (SW_NIC_RST / RESET_NIC_BIT)
)

// Port MIB counters by hardware MIB_ID [SDK rtk_stat_port_type_t / 2]. Ids 0..7, 46 and 47 are 64-bit.
// The others are two 32-bit counters: the even SDK id in the high word (read from 0x0F64) and the odd
// one in the low word (0x0F68).
const (
	MIBIfInOctets         = 0
	MIBIfOutOctets        = 1
	MIBIfInUcastPkts      = 2
	MIBIfInMulticastPkts  = 3
	MIBIfInBroadcastPkts  = 4
	MIBIfOutUcastPkts     = 5
	MIBIfOutMulticastPkts = 6
	MIBIfOutBroadcastPkts = 7
	MIBOutDiscards        = 8  // high: ifOutDiscards, low: dot1dTpPortInDiscards
	MIBDropEvents         = 13 // high: dot3OutPauseFrames, low: etherStatsDropEvents
	MIBTxGoodCnt          = 46
	MIBRxGoodCnt          = 47
	MIBErrorCnt           = 48 // high: RxErrorCnt, low: TxErrorCnt; emulated links carry no bad frames

	mibIDs    = 64 // MIB_ID is a 6-bit field
	ethFCSLen = 4  // counted in octets, but not carried by emulated frames
)

// I2C_MST1_CTRL1 (RegI2CCtrl) fields [SDK] and the slaves on the bus.
const (
	i2cTrig     uint32 = 1 << 0 // I2C_TRIG: execute, self-clearing
	i2cFail     uint32 = 1 << 1 // I2C_FAIL: the addressed slave did not ACK
	i2cWrite    uint32 = 1 << 2 // RWOP: 0 = read, 1 = write
	i2cDevShift        = 3      // DEV_ADDR, 7 bits
	i2cDevMask         = 0x7F
	i2cSDAShift        = 10 // SDA_OUT_SEL, 3 bits: which SDA line the transfer uses
	i2cSDAMask         = 0x07
	i2cNoACK    byte   = 0xFF // what a read returns when nothing drives the bus
	pseI2CAddr  byte   = 0x0D // PSE controller
)

// ASIC models the RTL8372/RTL8373 Switchcore registers, VLAN/L2 tables, SerDes pages, Clause 45 MDIO PHYs, and I2C PSE controller.
type ASIC struct {
	chipID uint32

	Regs      [65536]uint32
	VLANTable [4096]uint32
	L2Table   [4096][3]uint32   // hashed SRAM only; the 64 CAM slots (4096..4159) are never allocated and always miss
	SDSRegs   map[uint32]uint16 // key: (sdsID<<16) | (page<<8) | reg
	PHYRegs   map[uint32]uint16 // key: (phyID<<24) | (dev<<16) | reg
	PHYSRAM   map[uint32]uint16 // key: (phyID<<16) | sramAddr
	PSERegs   [256]byte         // 4-port IEEE 802.3af/at/bt I2C PSE controller registers (slave 0x0D, Device ID 0x91)

	// MIB holds per-port counters by hardware MIB_ID; ids without a MIB* constant above stay zero.
	MIB [CPUPort + 1][mibIDs]uint64

	highestL2Idx int    // highest valid L2Table index, bounds L2 scans; maintained by putL2
	rngState     uint32 // deterministic xorshift32 backing RegRandNum0/1

	portAttached      [numChipPorts]bool
	portPeerSpeed     [numChipPorts]PortSpeed
	portAdminDisabled uint16 // bit p set when front chip port p is administratively disabled

	OnRegWrite  func(reg uint16, val uint32)
	OnRegRead   func(reg uint16) (uint32, bool)
	OnSoftReset func()
	OnNICReset  func()
}

// NewASIC initializes the Switchcore register file with the RTL8372/RTL8373 Rev C power-on defaults
// dal_rtl8373_switch_init() needs.
func NewASIC(chipID uint32) *ASIC {
	if chipID == 0 {
		chipID = chip.IDRTL8373 // RTL8373 (required by dal_rtl8373_switch_init to run rtl8373_8224_init and set CHIP_TYPE)
	}
	a := &ASIC{
		chipID:  chipID,
		SDSRegs: make(map[uint32]uint16),
		PHYRegs: make(map[uint32]uint16),
		PHYSRAM: make(map[uint32]uint16),
	}
	a.initDefaults()
	return a
}

// Reset restores all volatile switchcore registers, tables, MIB counters, PHY/SerDes state,
// and I2C PSE registers to power-on defaults while preserving chip identity, port attachments,
// simulated link speeds, and registered callbacks.
func (a *ASIC) Reset() {
	clear(a.Regs[:])
	clear(a.VLANTable[:])
	clear(a.L2Table[:])
	clear(a.MIB[:])
	clear(a.SDSRegs)
	clear(a.PHYRegs)
	clear(a.PHYSRAM)
	clear(a.PSERegs[:])
	a.highestL2Idx = 0
	a.portAdminDisabled = 0
	a.initDefaults()
	a.refreshAllFrontPorts()
}

func (a *ASIC) initDefaults() {
	a.Regs[RegModelNameInfo] = a.chipID
	// RTL8373_CHIP_INFO_ADDR (0x000C): RL_VID (bits 31:28) = 2 (Rev C), RL_ID = 0x6818
	a.Regs[RegChipInfo] = 0x20006818
	// Deterministic non-zero chip UUID, lot number, and RNG seed for RTLPlayground LAA MAC & session IDs.
	a.Regs[RegChipUUID] = 0x52544C51
	a.Regs[RegChipLotNo] = a.chipID >> 16
	a.rngState = 0x52544C51
	a.Regs[RegRandNum0] = a.rngState
	a.Regs[RegRandNum1] = a.rngState ^ 0xA5A55A5A
	// RTL8373_BOND_INFO_ADDR (0x7F60): chip_mode = 0x2 for RTL8372/8372N, 0x3 for RTL8373/8373N.
	if chip.ModelRTL8372.Matches(a.chipID) {
		a.Regs[RegBondInfo] = 0x00000002
	} else {
		a.Regs[RegBondInfo] = 0x00000003
	}
	// Forwarding hardware power-on defaults: all ports STP-forwarding, unisolated, full L2 learn capacity,
	// all-port flood masks, and 1536-byte max L2 frame length. Vendor firmware overwrites these during init,
	// whereas RTLPlayground relies on the reset defaults unless STP/isolation/limits are explicitly configured.
	ports := uint32(ChipPortMask(a.chipID))
	a.Regs[RegL2PortLimitAct] = 1
	for p := range uint16(CPUPort + 1) {
		if ports>>p&1 == 0 {
			continue
		}
		a.Regs[RegMSTPState] |= 3 << (2 * p)
		a.Regs[RegL2PortLearnLimit+4*p] = 0x1040
		a.Regs[RegMACL2PortMaxLen+(p<<8)] = 0x0600
		if p < CPUPort {
			a.Regs[RegPortIsolation+4*p] = ports
		}
	}
	for _, r := range []uint16{RegL2UnknUCFloodMsk, RegL2UnknMCFloodMsk, RegIPv4UnknMCFloodMsk, RegIPv6UnknMCFloodMsk, RegL2BCFloodMsk} {
		a.Regs[r] = ports
	}
	// GPIO Inputs: all high (reset button not pressed, SFP MOD_DEF0 high = no module or ready)
	a.Regs[RegGPIOIn0] = 0xFFFFFFFF
	a.Regs[RegGPIOIn1] = 0xFFFFFFFF
	// Temperature sensor (~42 C)
	a.Regs[RegTMResult] = 0x00002A00
	// Port link states: front ports start link-down until attached via SoC.Attach;
	// only the CPU port (9) starts permanently up at 10G Full [SDK].
	const cpuBit = uint32(1) << CPUPort
	a.Regs[RegLinksSts] = cpuBit | cpuBit<<16
	a.Regs[RegLinks] = 0
	a.Regs[RegLinks89] = linkSpeed10G << (4 * (CPUPort - 8))
	a.Regs[RegLinksDuplex] = cpuBit
	a.Regs[RegLinksPause] = 0

	// Pre-populate Clause 45 PHY registers for ports 0..9:
	// - dev=1, reg=2/3 and dev=30, reg=2/3 -> 0xC849 ("Not rtl8221b and skip init flow...id = c849")
	// - dev=31, reg=0xA600 -> 0x0003 (phy_status == LAN_ON; RL6818_rls_lockmain spins while pcs_state == 1)
	// - dev=31, reg=0xB800 -> 0x0040 (patch_rdy == 1<<6 so RL6818_pwr_on_patch doesn't spin)
	for phy := range uint32(16) {
		for _, dev := range []uint32{1, 7, 30, 31} {
			a.PHYRegs[(phy<<24)|(dev<<16)|0x0002] = 0x001C
			a.PHYRegs[(phy<<24)|(dev<<16)|0x0003] = 0xC849
		}
		a.PHYRegs[(phy<<24)|(31<<16)|0xA600] = 0x0003
		a.PHYRegs[(phy<<24)|(31<<16)|0xB800] = 0x0040
		// SerDes link status OK (SYNC_OK = bit 0, LINK_OK = bit 12)
		a.SDSRegs[(phy<<16)|(0x05<<8)|0x00] = 0x1001
		a.SDSRegs[(phy<<16)|(0x1F<<8)|0x15] = 0x0080 // RXIDLE=1, NSQ=0
	}

	// Pre-populate 4-port IEEE 802.3af/at/bt I2C PSE controller registers:
	a.PSERegs[0x0C] = 0x91 // Device ID expected by POE_MSG_GET_DEV_ALIVE (0xCB86)
	a.PSERegs[0x14] = 0x0F // Port Enable mask (bits 3..0 = ports 0..3 enabled)
	a.PSERegs[0x01] = 0x4F // Port Power Good status (0x40 = Vmain OK, bits 3..0 = ports 0..3 delivering power)
	a.PSERegs[0x19] = 0x2A // PSE Type per port (2 bits/port: port 0 = BT, ports 1..3 = AT)
	a.PSERegs[0x02] = 0x14 // Supply voltage high byte (5320 = 53.20 V, read by 0xCFF5)
	a.PSERegs[0x03] = 0xC8 // Supply voltage low byte
	a.PSERegs[0x1D] = 0x14 // System voltage high byte (5320 = 53.20 V)
	a.PSERegs[0x1E] = 0xC8 // System voltage low byte
	// Per-port PD Class (0x0D..0x10): 4=AT(Class4), 3=AF(Class3), 2=AF(Class2), 0=AF(Class0)
	a.PSERegs[0x0D] = 4
	a.PSERegs[0x0E] = 3
	a.PSERegs[0x0F] = 2
	a.PSERegs[0x10] = 0
	// Per-port Voltage (0x21..0x28, in 0.01 V -> 5320 = 53.20 V) and Current (0x04..0x0B, in mA)
	portCurrents := [4]uint16{250, 150, 100, 80} // 13.30 W, 7.98 W, 5.32 W, 4.25 W
	for p, mA := range portCurrents {
		a.PSERegs[0x04+p*2] = byte(mA >> 8)
		a.PSERegs[0x05+p*2] = byte(mA)
		a.PSERegs[0x21+p*2] = 0x14
		a.PSERegs[0x22+p*2] = 0xC8
	}
}

// EncodeL2Unicast packs an RTL8373 96-bit L2 unicast LUT entry ([3]uint32 for 0x5CCC..0x5CD4).
func EncodeL2Unicast(mac [6]byte, vid uint16, port uint8, isStatic bool, age uint8) [3]uint32 {
	w0 := (uint32(mac[2]) << 24) | (uint32(mac[3]) << 16) | (uint32(mac[4]) << 8) | uint32(mac[5])
	w1 := ((uint32(port) & 0x03) << 30) | (1 << 29) | ((uint32(vid) & 0x0FFF) << 16) | (uint32(mac[0]) << 8) | uint32(mac[1])
	w2 := ((uint32(age) & 0x07) << 2) | ((uint32(port) >> 2) & 0x03)
	if isStatic {
		w2 |= (1 << 16)
	}
	return [3]uint32{w0, w1, w2}
}

// l2Kind classifies a LUT record [RP][RS]. Unicast and L2MC: A = MAC[2..5], B = MAC[0..1] | VID<<16 |
// valid<<29 | port/mask[1:0]<<30. Unicast C = static<<16 | age<<2 | port[3:2]; multicast C[7:0] = mask[9:2].
// L3MC: A = SIP, B[27:0] = DIP, bit 28 set and bit 29 clear.
type l2Kind uint8

const (
	l2Unicast l2Kind = iota
	l2Multicast
	l3Multicast
)

func l2KindOf(rec [3]uint32) l2Kind {
	switch {
	case (rec[1]>>28)&3 == 1:
		return l3Multicast
	case rec[1]&0x100 != 0: // MAC[0] bit 0
		return l2Multicast
	}
	return l2Unicast
}

// l2RecValid: unicast needs a key and a nonzero age or the static bit; multicast entries have no age and
// are valid on bit 29 (L2MC) or bit 28 (L3MC) [RP][RS].
func l2RecValid(rec [3]uint32) bool {
	switch l2KindOf(rec) {
	case l3Multicast:
		return true
	case l2Multicast:
		return rec[1]&(1<<29) != 0
	}
	if rec[0] == 0 && (rec[1]&0xFFFF) == 0 {
		return false
	}
	return (rec[2]>>2)&0x07 != 0 || (rec[2]>>16)&0x01 != 0
}

func l2EntryPort(rec [3]uint32) uint8 { return uint8(rec[1]>>30 | (rec[2]&0x03)<<2) }

func l2McastMask(rec [3]uint32) uint16 { return uint16(rec[1]>>30 | (rec[2]&0xFF)<<2) }

// l2LearnPort reports the port a dynamic unicast entry counts against ("auto learning number" [SDK]).
func l2LearnPort(rec [3]uint32) (uint8, bool) {
	if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast || (rec[2]>>16)&0x01 != 0 {
		return 0, false
	}
	return l2EntryPort(rec), true
}

func (a *ASIC) isL2EntryValid(idx int) bool {
	return idx >= 0 && idx < len(a.L2Table) && l2RecValid(a.L2Table[idx])
}

func (a *ASIC) countL2(rec [3]uint32, delta int) {
	p, ok := l2LearnPort(rec)
	if !ok {
		return
	}
	a.Regs[RegL2LearnCnt] += uint32(delta)
	if p <= CPUPort { // 0x53AC+4*10 would be L2_TBL_FLUSH_CMD
		a.Regs[RegL2PortLearnCnt+4*uint16(p)] += uint32(delta)
	}
}

// putL2 is the only L2Table mutation: it stores rec at idx (an invalid rec frees the slot) and keeps
// highestL2Idx, RegL2LearnCnt and the per-port counts 0x53AC+4p in sync.
func (a *ASIC) putL2(idx int, rec [3]uint32) {
	if !l2RecValid(rec) {
		rec = [3]uint32{}
	}
	a.countL2(a.L2Table[idx], -1)
	a.L2Table[idx] = rec
	a.countL2(rec, 1)
	if rec != ([3]uint32{}) {
		a.highestL2Idx = max(a.highestL2Idx, idx)
	}
	for a.highestL2Idx > 0 && !a.isL2EntryValid(a.highestL2Idx) {
		a.highestL2Idx--
	}
}

// findL2 returns the valid entry whose key (word A, word B bits 28:0) matches, or -1.
func (a *ASIC) findL2(keyA, keyB uint32) int {
	for i := range a.highestL2Idx + 1 {
		if a.L2Table[i][0] == keyA && (a.L2Table[i][1]^keyB)&0x1FFFFFFF == 0 && a.isL2EntryValid(i) {
			return i
		}
	}
	return -1
}

// freeL2Slot returns the first free SRAM slot, or -1 when SRAM is full (CAM is never allocated).
func (a *ASIC) freeL2Slot() int {
	for i := range a.L2Table {
		if !a.isL2EntryValid(i) {
			return i
		}
	}
	return -1
}

// flushL2 runs L2_TBL_FLUSH_CMD on the ports in pmask: dynamic unicast entries, static ones too with
// FLUSH_TYPE (0x53DC bit 2), narrowed by FLUSH_MODE 1 (VID) or 2 (FID) from 0x53E0 [SDK][RS].
func (a *ASIC) flushL2(pmask uint32) {
	mode, xid := a.Regs[RegL2FlushMode], a.Regs[RegL2FlushXID]
	for i := range a.highestL2Idx + 1 {
		rec := a.L2Table[i]
		if !l2RecValid(rec) || l2KindOf(rec) != l2Unicast || ((rec[2]>>16)&1 != 0 && mode&4 == 0) {
			continue
		}
		vid := (rec[1] >> 16) & 0x0FFF
		switch {
		case pmask>>l2EntryPort(rec)&1 == 0:
		case mode&3 == 1 && vid != xid&0x0FFF:
		case mode&3 == 2 && (a.VLANTable[vid]>>20)&0x0F != (xid>>16)&0x0F:
		default:
			a.putL2(i, [3]uint32{})
		}
	}
}

// ReadSDS reads a 16-bit SerDes register addressed by raw SFR_SDS_PAGE and SFR_SDS_REG values.
func (a *ASIC) ReadSDS(sdsPage, sdsReg byte) uint16 {
	sdsKey := (uint32(sdsPage)&1)<<16 | (uint32(sdsPage)>>1)<<8 | uint32(sdsReg)
	return a.SDSRegs[sdsKey]
}

// WriteSDS writes a 16-bit SerDes register and refreshes the corresponding lane link status.
func (a *ASIC) WriteSDS(sdsPage, sdsReg byte, val uint16) {
	sdsKey := (uint32(sdsPage)&1)<<16 | (uint32(sdsPage)>>1)<<8 | uint32(sdsReg)
	a.SDSRegs[sdsKey] = val
	a.refreshSDSLane(uint32(sdsPage))
}

// ReadSMI reads a 16-bit Clause 45 / MDIO PHY register via the SMI backend contract.
func (a *ASIC) ReadSMI(phyID, dev uint8, reg uint16) uint16 {
	return a.readPHY(uint32(phyID), uint32(dev), uint32(reg))
}

// WriteSMI writes a 16-bit Clause 45 / MDIO PHY register across all ports enabled in phyMask.
func (a *ASIC) WriteSMI(phyMask uint16, dev uint8, reg uint16, val uint16) {
	for p := range uint32(10) {
		if phyMask>>p&1 != 0 {
			a.writePHY(p, uint32(dev), uint32(reg), val)
		}
	}
}

// AttachSFRs hooks SFR_EXEC_GO (0xA0) and SFR_EXEC_STATUS (0xA1) onto the DW8051 CPU.
func (a *ASIC) AttachSFRs(cpu *mcs51.CPU) {
	soc.AttachRegBus32(cpu, a)
}

func (a *ASIC) readPHY(phyID, dev, reg uint32) uint16 {
	// Handle indirect PHY SRAM reads via dev=31, reg=0xA438 (addr in 0xA436)
	if dev == 31 && reg == 0xA438 {
		sramAddr := uint32(a.PHYRegs[(phyID<<24)|(31<<16)|0xA436])
		if v, ok := a.PHYSRAM[(phyID<<16)|sramAddr]; ok {
			return v
		}
	}
	if v, ok := a.PHYRegs[(phyID<<24)|(dev<<16)|reg]; ok {
		return v
	}
	// If reading MMD30 reg 0x000D or unknown PHY ID register, return 0xC849 so rtl8221b check skips
	if reg == 0x0003 || (dev == 30 && reg == 0x0000) {
		return 0xC849
	}
	return 0
}

func (a *ASIC) writePHY(phyID, dev, reg uint32, val uint16) {
	// Handle RTL8224 top-level SDS indirect access (reg 0x03F8 = SDS_INDACS_CMD, 0x03FC = RD, 0x0400 = WD)
	if reg == uint32(RegSDSIndacsCmd) && (val&0x8000) != 0 {
		sdsID := uint32(val & 1)
		page := uint32((val >> 1) & 0x3F)
		sdsReg := uint32((val >> 7) & 0x1F)
		key := ((phyID + 2) << 16) | (sdsID << 15) | (page << 8) | sdsReg
		if (val & 0x4000) != 0 {
			wd := a.PHYRegs[(phyID<<24)|(dev<<16)|uint32(RegSDSIndacsWD)]
			a.SDSRegs[key] = wd
		} else {
			rd := a.SDSRegs[key]
			if page == 0x05 && sdsReg == 0x00 && rd == 0 {
				rd = 0x1001 // LINK_OK | SYNC_OK
			} else if page == 0x1F && sdsReg == 0x15 && rd == 0 {
				rd = 0x0080 // RXIDLE=1, NSQ=0
			}
			a.PHYRegs[(phyID<<24)|(dev<<16)|uint32(RegSDSIndacsRD)] = rd
		}
		val &^= 0x8000 // Auto-clear bit 15 (SDS_CMD execute bit)
	}

	a.PHYRegs[(phyID<<24)|(dev<<16)|reg] = val
	if dev == 31 && reg == 0xA438 {
		sramAddr := uint32(a.PHYRegs[(phyID<<24)|(31<<16)|0xA436])
		a.PHYSRAM[(phyID<<16)|sramAddr] = val
	}
	// Keep pcs_state and patch_rdy asserted
	if dev == 31 && reg == 0xB820 && (val&(1<<4)) != 0 {
		a.PHYRegs[(phyID<<24)|(31<<16)|0xB800] |= (1 << 6)
	}
	if phyID < CPUPort {
		a.refreshPortStatus(uint8(phyID))
	}
}

// mibClass is the offset of a frame's counter within the unicast, multicast, broadcast triples.
func mibClass(frame []byte) int {
	switch {
	case frame[0]&1 == 0:
		return 0
	case bytes.Equal(frame[:6], bcastDA):
		return 2
	}
	return 1
}

// CountRX records a frame received on chip port p.
func (a *ASIC) CountRX(p uint8, frame []byte) {
	if p > CPUPort || len(frame) < 6 {
		return
	}
	m := &a.MIB[p]
	m[MIBIfInOctets] += uint64(len(frame)) + ethFCSLen
	m[MIBIfInUcastPkts+mibClass(frame)]++
	m[MIBRxGoodCnt]++
}

// CountTX records a frame transmitted on chip port p.
func (a *ASIC) CountTX(p uint8, frame []byte) {
	if p > CPUPort || len(frame) < 6 {
		return
	}
	m := &a.MIB[p]
	m[MIBIfOutOctets] += uint64(len(frame)) + ethFCSLen
	m[MIBIfOutUcastPkts+mibClass(frame)]++
	m[MIBTxGoodCnt]++
}

// CountTXDrop records a frame dropped leaving chip port p because its egress queue was full (ifOutDiscards).
func (a *ASIC) CountTXDrop(p uint8) {
	if p <= CPUPort {
		a.MIB[p][MIBOutDiscards] += 1 << 32
	}
}

// CountRXDrop records a frame dropped arriving on chip port p for lack of queue space (etherStatsDropEvents).
func (a *ASIC) CountRXDrop(p uint8) {
	if p <= CPUPort {
		a.MIB[p][MIBDropEvents]++
	}
}

// ReadReg reads a 32-bit Switchcore register.
func (a *ASIC) ReadReg(reg uint16) uint32 {
	if a.OnRegRead != nil {
		if v, ok := a.OnRegRead(reg); ok {
			return v
		}
	}
	if reg == RegChipInfo {
		// Always preserve RL_VID=2 (Rev C) in bits 31:28 and RL_ID=0x6818 in bits 15:0
		return (a.Regs[RegChipInfo] & 0x0FFF0000) | 0x20006818
	}
	return a.Regs[reg]
}

func (a *ASIC) nextRand32() uint32 {
	x := a.rngState
	if x == 0 {
		x = 0x52544C51
	}
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	a.rngState = x
	return x
}

// WriteReg writes a 32-bit Switchcore register and executes any hardware table/reset state machines.
func (a *ASIC) WriteReg(reg uint16, val uint32) {
	a.Regs[reg] = val

	switch reg {
	case RegReset:
		// All bits in 0x0024 (ResetChipBit bit 0, ResetNICBit bit 2, etc.) are self-clearing reset triggers.
		a.Regs[RegReset] = 0
		switch {
		case val&ResetChipBit != 0:
			if a.OnSoftReset != nil {
				a.OnSoftReset()
			} else {
				a.Reset()
				if a.OnNICReset != nil {
					a.OnNICReset()
				}
			}
		case val&ResetNICBit != 0:
			if a.OnNICReset != nil {
				a.OnNICReset()
			}
		}

	case RegSDSIndacsCmd:
		// Bit 15: SDS_CMD execute, Bit 14: RWOP (1=write, 0=read), Bits 11:7: reg, Bits 6:1: page, Bit 0: sds_idx
		if (val & 0x8000) != 0 {
			sdsID := val & 1
			page := (val >> 1) & 0x3F
			sdsReg := (val >> 7) & 0x1F
			key := (sdsID << 16) | (page << 8) | sdsReg
			if (val & 0x4000) != 0 {
				a.SDSRegs[key] = uint16(a.Regs[RegSDSIndacsWD])
				a.refreshSDSLane(sdsID)
			} else {
				a.Regs[RegSDSIndacsRD] = uint32(a.SDSRegs[key])
			}
			a.Regs[RegSDSIndacsCmd] = val &^ 0x8000
		}

	case RegSMIPortMask:
		a.refreshAllFrontPorts()

	case RegSDSModeSel:
		for lane := range uint32(2) {
			a.refreshSDSLane(lane)
		}

	case RegI2CCtrl:
		// RegI2CRegAddr (0x0420) = register, RegI2CData (0x0424) = data.
		if (val & i2cTrig) != 0 {
			// The PSE controller answers at its own address and an SFP module at 0x50/0x51 on its cage's
			// bus. Any other slave, e.g. an empty cage, does not ACK.
			regAddr := byte(a.Regs[RegI2CRegAddr])
			if dev := byte(val>>i2cDevShift) & i2cDevMask; dev != pseI2CAddr {
				data, ok := a.readSFP(dev, (val>>i2cSDAShift)&i2cSDAMask, regAddr)
				val &^= i2cTrig | i2cFail // firmware writes back the I2C_FAIL of the previous transfer
				if !ok {
					data = i2cNoACK
					val |= i2cFail
				}
				if (val & i2cWrite) == 0 {
					a.Regs[RegI2CData] = uint32(data)
				}
				a.Regs[RegI2CCtrl] = val
				break
			}
			if (val & i2cWrite) != 0 {
				data := byte(a.Regs[RegI2CData])
				switch regAddr {
				case 0x14: // Port Enable mask (bits 3..0 = ports 0..3; bit 6 = write commit strobe)
					a.PSERegs[0x14] = data & 0x0F
					a.PSERegs[0x01] = 0x40 | (data & 0x0F)
				case 0x1F: // Port Reset strobe (self-clearing)
					a.PSERegs[0x1F] = 0
				default:
					a.PSERegs[regAddr] = data
				}
			} else {
				data := a.PSERegs[regAddr]
				if regAddr == 0x01 {
					data = 0x40 | (a.PSERegs[0x14] & 0x0F)
				}
				a.Regs[RegI2CData] = uint32(data)
			}
			a.Regs[RegI2CCtrl] = val &^ (i2cTrig | i2cFail)
		}

	case RegStatGet:
		// Bit 0 executes and self-clears; a 64-bit counter returns its high word in 0x0F64 [SDK].
		if (val & 1) != 0 {
			var cnt uint64
			if port := (val >> 1) & 0x0F; port <= CPUPort {
				cnt = a.MIB[port][(val>>5)&0x3F]
			}
			a.Regs[RegStatGet] = val &^ 1
			a.Regs[RegStatVHigh] = uint32(cnt >> 32)
			a.Regs[RegStatVLow] = uint32(cnt)
		}

	case RegStatReset:
		if (val & 1) != 0 {
			a.MIB = [CPUPort + 1][mibIDs]uint64{}
			a.Regs[RegStatReset] = val &^ 1
		}

	case RegStatPortReset:
		if (val & 0x10) != 0 {
			if port := val & 0x0F; port <= CPUPort {
				a.MIB[port] = [mibIDs]uint64{}
			}
			a.Regs[RegStatPortReset] = val &^ 0x10
		}

	case RegRLDPCtrl:
		if (val & (1 << 3)) != 0 { // RLDP_RND_EN: refresh RAND_NUM0/1 [RP]
			a.Regs[RegRandNum0] = a.nextRand32()
			a.Regs[RegRandNum1] = a.nextRand32()
		}

	case RegL2FlushCtrl:
		// FLUSH_ACT (bit 16) self-clears; FLUSH_PMSK is bits 9:0 (vendor firmware flushes 0x1FF/0x1F8).
		if (val & 0x10000) != 0 {
			a.flushL2(val & 0x3FF)
		}
		a.Regs[RegL2FlushCtrl] = val &^ 0x10000

	case RegTblCtrl:
		// Entry: bits 28:16, Table: bits 15:8, Cmd: bits 7:0 (bit 0 = EXEC, bit 1 = WRITE)
		if (val & 0x01) != 0 {
			entry := (val >> 16) & 0x1FFF
			tblType := (val >> 8) & 0xFF
			isWrite := (val & 0x02) != 0
			switch tblType {
			case 0x03: // TBL_VLAN
				vlanIdx := entry & 0x0FFF
				// Entry word goes in via WRITE_DATA0 (0x5CB8) and out via READ_DATA0 (0x5CCC); 0x5CB0 is L2-only.
				if isWrite {
					a.VLANTable[vlanIdx] = a.Regs[RegTblDataInA]
				} else {
					a.Regs[RegL2DataOutA] = a.VLANTable[vlanIdx]
				}
			case 0x04: // TBL_L2_UNICAST
				a.handleL2TableAccess(int(entry), isWrite)
			}
			a.Regs[RegTblCtrl] = val &^ 0x01
		}
	}

	if a.OnRegWrite != nil {
		a.OnRegWrite(reg, val)
	}
}

func (a *ASIC) handleL2TableAccess(entry int, isWrite bool) {
	readMethodBits := a.Regs[RegTblData0] & 0x0003C000
	if isWrite {
		inA := a.Regs[RegTblDataInA]
		inB := a.Regs[RegTblDataInB]
		inC := a.Regs[RegTblDataInC]
		target := a.findL2(inA, inB)
		if target < 0 {
			// entry is 13 bits wide; CAM and out-of-range slots fall back to the first free SRAM one.
			if entry >= 0 && entry < len(a.L2Table) && !a.isL2EntryValid(entry) {
				target = entry
			} else {
				target = a.freeL2Slot()
			}
		}
		if target >= 0 {
			a.putL2(target, [3]uint32{inA, inB, inC})
			a.Regs[RegTblData0] = readMethodBits | (1 << 12) | uint32(target)
		} else {
			a.Regs[RegTblData0] = readMethodBits
		}
		return
	}

	readMethod := (a.Regs[RegTblData0] >> 14) & 0x0F
	a.Regs[RegTblData0] = readMethodBits // miss unless hit overrides it
	a.Regs[RegL2DataOutA] = 0
	a.Regs[RegL2DataOutB] = 0
	a.Regs[RegL2DataOutC] = 0
	hit := func(idx int) {
		rec := a.L2Table[idx]
		a.Regs[RegL2DataOutA], a.Regs[RegL2DataOutB], a.Regs[RegL2DataOutC] = rec[0], rec[1], rec[2]
		a.Regs[RegTblData0] = readMethodBits | (1 << 12) | uint32(idx)
	}
	switch readMethod {
	case 0: // LUT_READ_METHOD_MAC
		if i := a.findL2(a.Regs[RegTblDataInA], a.Regs[RegTblDataInB]); i >= 0 {
			hit(i)
		}

	case 1: // LUT_READ_METHOD_ADDRESS
		if a.isL2EntryValid(entry) {
			hit(entry)
		} else {
			// TBL_ADDR is 12 bits, so a CAM index must not leak into the hit bit.
			a.Regs[RegTblData0] = readMethodBits | (uint32(entry) & 0x0FFF)
		}

	case 2, 3: // LUT_READ_METHOD_NEXT_ADDRESS, LUT_READ_METHOD_NEXT_L2UC
		// Wraps like HW: end-of-table is an index below start (SDK dal_rtl8373_l2_addr_next_get, vendor mac.cgi).
		// NEXT_L2UC skips multicast entries (SDK name; RS measured the L3MC skip).
		limit := a.highestL2Idx + 1
		start := entry
		if start >= limit {
			start = 0
		}
		for offset := range limit {
			idx := (start + offset) % limit
			if a.isL2EntryValid(idx) && (readMethod == 2 || l2KindOf(a.L2Table[idx]) == l2Unicast) {
				hit(idx)
				return
			}
		}
		// Other methods (multicast / L3 table searches) always miss.
	}
}
