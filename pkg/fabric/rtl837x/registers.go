package rtl837x

import (
	"bytes"
	"fmt"
	"sync/atomic"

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
	RegRLDPTXPortMask  = regmap.RTL837xRLDPTXPortMask  // bits 9:0: RLDP_TX_PMSK
	RegRandNum0        = regmap.RTL837xRandNum0        // hardware RNG output low word (triggered by RegRLDPCtrl bit 3) [RP]
	RegRandNum1        = regmap.RTL837xRandNum1        // hardware RNG output high word [RP]
	RegMACL2PortMaxLen = regmap.RTL837xMACL2PortMaxLen // + (port << 8), bits 13:0 FE / 27:14 Giga / bit 28 TAG_INC [SDK]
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
	RegIntrLinkSts     = regmap.RTL837xIntrLinkSts     // bits 9:0: W1C per-port link-change pending status
	RegIntrLinkMask    = regmap.RTL837xIntrLinkMask    // bits 9:0: per-port link-change interrupt enable mask
	RegIntrGlbCtrl     = regmap.RTL837xIntrGlbCtrl     // bit 1 (0x02): global link-change EX0 enable
	RegIntrMiscCtrl    = regmap.RTL837xIntrMiscCtrl    // misc switchcore interrupt control (init clears/sets bits 20:19)
	RegClkCtrl         = regmap.RTL837xClkCtrl         // bits 5:4: DW8051 clock selector (0=125MHz, 1=62.5MHz, 2=31.25MHz, 3=20.8MHz)
	RegSMIPortMask     = regmap.RTL837xSMIPortMask     // bitmask of copper PHY ports polled over SMI [PROBE]
	RegIGMPTrapCtrl    = regmap.RTL837xIGMPTrapCtrl    // bits 17:16 CPU_PMSK, bits 2:0 PRI
	RegCPUTagTPIDCtrl  = regmap.RTL837xCPUTagTPIDCtrl  // 0x8899 TPID
	RegCPUTagAwareCtrl = regmap.RTL837xCPUTagAwareCtrl // bits 9:0 CPU tag-aware port mask
	RegCPUTagCtrl      = regmap.RTL837xCPUTagCtrl      // bits 1:0 INT/EXT_CPUTAG_EN, bits 11:8 INSERTMOD
	RegExtCPUCtrl      = regmap.RTL837xExtCPUCtrl      // bits 3:0 trap target port (0xF = drop)
	RegVLANPortEgrTag  = regmap.RTL837xVLANPortEgrTag  // 2 bits/port egress tag mode [SDK]
	RegLinksSts        = regmap.RTL837xLinksSts        // bits 9:0 LINK_STS, bits 25:16 MAC_LINK_STS [SDK]
	RegLinks           = regmap.RTL837xLinks           // speed nibble per port (ports 0..7)
	RegLinks89         = regmap.RTL837xLinks89         // speed nibble per port (ports 8..9)
	RegLinksDuplex     = regmap.RTL837xLinksDuplex     // bit p: full duplex [assumed]; LACP only runs on set ports [PROBE]
	RegLinksPause      = regmap.RTL837xLinksPause      // bits 9:0 TX pause status [SILICON]
	RegLinksRXPause    = regmap.RTL837xLinksRXPause    // bits 9:0 RX pause status [SILICON]
	RegNICBuffSizeCtrl = regmap.RTL837xNICBuffSizeCtrl // bits 10:0 TXSTOP_ADDR (inclusive last 8B TX slot)
	RegNICRXBuffCtrl   = regmap.RTL837xNICRXBuffCtrl   // bits 10:0 RXSTOP_ADDR (inclusive last 8B RX slot)
	RegNICRXCmd        = regmap.RTL837xNICRXCmd
	RegNICTXCmd        = regmap.RTL837xNICTXCmd
	RegNICIntSts       = regmap.RTL837xNICIntSts // bit 1: RXIS (write-1-to-clear) [RP]
	RegNICIntMsk       = regmap.RTL837xNICIntMsk // bit 1: RXIE [RP]
	RegNICRXCtrl       = regmap.RTL837xNICRXCtrl // NIC RX enable and packet filter controls
	RegNICTXCtrl       = regmap.RTL837xNICTXCtrl // NIC TX enable and loopback controls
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

// RegReset (0x0024) reset defaults and self-clearing software reset trigger bits [SDK/SILICON].
const (
	ResetDefault   = regmap.RTL837xResetDefault
	ResetChipBit   = regmap.RTL837xResetChipBit   // bit 0: full chip / SoC soft reset (SW_CHIP_RST / RESET_SOC_BIT)
	ResetNICBit    = regmap.RTL837xResetNICBit    // bit 2: CPU NIC DMA ring reset (SW_NIC_RST / RESET_NIC_BIT)
	Reset8051Bit   = regmap.RTL837xReset8051Bit   // bit 4: DW8051 halt until chip reset or power-cycle [SILICON]
	ResetSwitchBit = regmap.RTL837xResetSwitchBit // bit 5: full switchcore + DW8051 reboot through bootloader [SILICON]
	ClkCtrlDefault = regmap.RTL837xClkCtrlDefault
	IntrGlbLinkBit = regmap.RTL837xIntrGlbLinkBit
)

// RegVLANPortEgrTag (0x6738) 2-bit per-port CVLAN egress tag modes [SDK].
const (
	EgressTagOriginal       = regmap.RTL837xVLANPortEgrTagOriginal
	EgressTagKeepFormat     = regmap.RTL837xVLANPortEgrTagKeepFormat
	EgressTagPriority       = regmap.RTL837xVLANPortEgrTagPriority
	EgressTagRealKeepFormat = regmap.RTL837xVLANPortEgrTagRealKeep
)

// SystemClockHzFromClkCtrl decodes the DW8051 clock frequency in Hz from RegClkCtrl (0x6040[5:4]).
func SystemClockHzFromClkCtrl(reg6040 uint32) uint64 {
	switch (reg6040 >> regmap.RTL837xClkCtrlSelShift) & regmap.RTL837xClkCtrlSelMask {
	case 0:
		return 125_000_000
	case 1:
		return 62_500_000
	case 2:
		return 31_250_000
	default:
		return 20_800_000
	}
}

// CyclesPerSecondFromClkCtrl converts RegClkCtrl (0x6040) to DW8051 instruction cycles/s.
func CyclesPerSecondFromClkCtrl(reg6040 uint32) uint64 {
	return SystemClockHzFromClkCtrl(reg6040) / clocksPerCycle
}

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
	L2Table   [l2TotalSize][3]uint32 // 4096 hashed SRAM slots (0..4095) + 64 CAM overflow slots (4096..4159)
	SDSRegs   map[uint32]uint16      // key: (sdsID<<16) | (page<<8) | reg
	PHYRegs   map[uint32]uint16      // key: (phyID<<24) | (dev<<16) | reg
	PHYSRAM   map[uint32]uint16      // key: (phyID<<16) | sramAddr
	PSERegs   [256]byte              // 4-port IEEE 802.3af/at/bt I2C PSE controller registers (slave 0x0D, Device ID 0x91)

	// MIB holds per-port counters by hardware MIB_ID; ids without a MIB* constant above stay zero.
	MIB [CPUPort + 1][mibIDs]uint64

	highestL2Idx int    // highest valid L2Table index, bounds L2 scans; maintained by putL2
	rngState     uint32 // deterministic xorshift32 backing RegRandNum0/1

	portAttached      [numChipPorts]bool
	portPeerSpeed     [numChipPorts]PortSpeed
	portAdminDisabled uint16 // bit p set when front chip port p is administratively disabled

	cpu             *mcs51.CPU
	ex0PrevPending  bool
	tracer          atomic.Pointer[soc.Tracer]
	unsupported     soc.UnsupportedReporter
	cyclesPerSecond atomic.Uint64

	OnRegWrite    func(reg uint16, val uint32)
	OnRegRead     func(reg uint16) (uint32, bool)
	OnSoftReset   func()
	OnCPUHalt     func()
	OnSwitchReset func()
	OnNICReset    func()
}

var rtl837xUnsupportedRegRules = []soc.UnsupportedRegRule{
	{
		// Ignore 0x00 (disabled) and 0xFF (inferred clear/inactive entry written by both the 96-rule
		// boot-init sweep in SWTG118AS-v2.0.bin@0x0A896A / @0x0A8987 and runtime rule delete
		// @0x0A88F9). Trade-off: 0xFF has bit 5 (FWD) set, so suppressing 0xFF globally would also
		// silence an active non-vendor unmodeled rule that deliberately writes 0x000000FF.
		Subsystem:    "rtl837x-acl",
		KeyPrefix:    "acl-rule-",
		KeyByIndex:   true,
		Start:        RegACLActCtrl,
		End:          RegACLActCtrl + 4*63,
		Stride:       4,
		IgnoreValues: []uint32{0, 0xFF},
		SkipRegs:     []uint16{RegACLActCtrl + 4*aclRuleLACP, RegACLActCtrl + 4*aclRuleBPDU},
	},
}

// SetTracer attaches an optional Tracer for switchcore register and PHY events.
func (a *ASIC) SetTracer(t *soc.Tracer) {
	a.tracer.Store(t)
}

// Tracer returns the currently attached switchcore Tracer.
func (a *ASIC) Tracer() *soc.Tracer {
	return a.tracer.Load()
}

// CyclesPerSecond returns the current DW8051 instruction cycle rate derived from RegClkCtrl (0x6040).
func (a *ASIC) CyclesPerSecond() uint64 {
	if cps := a.cyclesPerSecond.Load(); cps > 0 {
		return cps
	}
	return CyclesPerSecond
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
	a.Regs[RegIntrLinkSts] = 0
	a.ex0PrevPending = false
}

func (a *ASIC) initDefaults() {
	// Silicon-verified identity and clock defaults (Horaco RTL8372 console probe):
	// 0x0004 = chipID (0x83720000), 0x000C = 0x00200000 (locked; 0x202A6818 when bits [19:16] = 0xA),
	// 0x0024 = 0x00000F80 (persistent strap/config bits [11:7]), 0x6040 = 0x00001101 (125 MHz).
	a.Regs[RegModelNameInfo] = a.chipID
	a.Regs[RegClkCtrl] = ClkCtrlDefault
	a.cyclesPerSecond.Store(CyclesPerSecondFromClkCtrl(ClkCtrlDefault))
	a.Regs[RegChipInfo] = regmap.RTL837xChipInfoDefault
	a.Regs[RegReset] = ResetDefault
	// Board-dependent / synthetic defaults (Horaco silicon: 0x0010=0x61B81615, 0x0014=0x53315054 "S1PT",
	// 0x107C/0x1080 = live PRNG).
	a.Regs[RegChipUUID] = 0x52544C51
	a.Regs[RegChipLotNo] = a.chipID >> 16
	a.rngState = 0x52544C51
	a.Regs[RegRandNum0] = a.rngState
	a.Regs[RegRandNum1] = a.rngState ^ 0xA5A55A5A
	// RTL8373_BOND_INFO_ADDR (0x7F60): Horaco RTL8372 silicon reads 0x00000FFE, where bits [1:0]=0x2
	// encode chip_mode (extracted via getAsicRegBits(0x7F60, 1, 0) in HRRF_V200, SWTG024AS, and SWTG018AS-A).
	// Bits [11:2] read as 0x3FF on the tested Horaco board;
	// their meaning and reset values remain unverified.
	if chip.ModelRTL8372.Matches(a.chipID) {
		a.Regs[RegBondInfo] = 0x00000002
	} else {
		a.Regs[RegBondInfo] = 0x00000003
	}
	// Forwarding defaults confirmed on Horaco silicon (0x4F80=1, 0x5384+4*p=0x1040, 0x1250+(p<<8)=0x0FFFFFFF,
	// 0x5310..0x534C=0xFFFFF, 0x536C=0x3FF, 0x50C0..0x50E4=0x3FF/0x3F8, 0x1078=0x3FF, 0x6738=0xFFFFF pre-OEM):
	// unprobed cold-reset flood masks 0x5360..0x5368/0x5370 default to chip ports (OEM clears CPU bit to 0x1F8).
	ports := uint32(ChipPortMask(a.chipID))
	a.Regs[RegL2PortLimitAct] = regmap.RTL837xL2LimitActDefault
	var mstpDefault uint32
	for p := range uint16(CPUPort + 1) {
		if ports>>p&1 == 0 {
			continue
		}
		mstpDefault |= 3 << (2 * p)
		a.Regs[RegL2PortLearnLimit+4*p] = 0x1040
		a.Regs[RegMACL2PortMaxLen+(p<<8)] = regmap.RTL837xMACL2PortMaxLenDefault
		if p < CPUPort {
			a.Regs[RegPortIsolation+4*p] = ports
		}
	}
	for msti := range uint16(regmap.RTL837xMSTPInstanceCount) {
		a.Regs[RegMSTPState+4*msti] = mstpDefault
	}
	for _, r := range []uint16{RegL2UnknUCFloodMsk, RegL2UnknMCFloodMsk, RegIPv4UnknMCFloodMsk, RegIPv6UnknMCFloodMsk, RegL2BCFloodMsk} {
		a.Regs[r] = ports
	}
	a.Regs[RegRLDPTXPortMask] = regmap.RTL837xRLDPTXPortMaskDefault
	a.Regs[RegVLANPortEgrTag] = regmap.RTL837xVLANPortEgrTagDefault
	// GPIO Inputs: all high (reset button not pressed, SFP MOD_DEF0 high; board-dependent on silicon).
	a.Regs[RegGPIOIn0] = 0xFFFFFFFF
	a.Regs[RegGPIOIn1] = 0xFFFFFFFF
	// Temperature sensor (~42 C; unprobed synthetic vs Horaco 0x0340=0x00020FEB).
	a.Regs[RegTMResult] = 0x00002A00
	// Port link states confirmed on Horaco silicon: front ports down until attached; CPU port 9 permanently up
	// at 10G Full with TX/RX pause enabled (0x63E8=0x02000200, 0x63F8=0x200, 0x63FC=0x200, 0x6400=0x200).
	const cpuBit = uint32(1) << CPUPort
	a.Regs[RegLinksSts] = cpuBit | cpuBit<<16
	a.Regs[RegLinks] = 0
	a.Regs[RegLinks89] = linkSpeed10G << (4 * (CPUPort - 8))
	a.Regs[RegLinksDuplex] = cpuBit
	a.Regs[RegLinksPause] = cpuBit
	a.Regs[RegLinksRXPause] = cpuBit
	// CPU tag & trap defaults: 0x6038=0x8899, 0x6724=0xF, 0x50BC=0x00020007 confirmed on Horaco silicon;
	// 0x603C=0 and 0x6720=0x0500 bits [9:8] inferred cold-reset defaults before OEM init.
	a.Regs[RegIGMPTrapCtrl] = regmap.RTL837xIGMPTrapDefault
	a.Regs[RegCPUTagTPIDCtrl] = regmap.RTL837xCPUTagTPIDDefault
	a.Regs[RegCPUTagAwareCtrl] = 0
	a.Regs[RegCPUTagCtrl] = regmap.RTL837xCPUTagCtrlDefault
	a.Regs[RegExtCPUCtrl] = regmap.RTL837xExtCPUDefault
	a.initNICDefaults()

	// Pre-populate Clause 45 PHY registers for ports 0..9:
	// - dev=1, reg=2/3 and dev=30, reg=2/3 -> 0xC849 ("Not rtl8221b and skip init flow...id = c849")
	// - dev=31, reg=0xA600 -> 0x0003 (phy_status == LAN_ON; RL6818_rls_lockmain spins while pcs_state == 1)
	// - dev=31, reg=0xB800 -> 0x0040 (patch_rdy == 1<<6 so RL6818_pwr_on_patch doesn't spin)
	for phy := range uint32(16) {
		for _, dev := range []uint32{1, 7, 30, 31} {
			a.PHYRegs[(phy<<24)|(dev<<16)|0x0002] = phyOUIRealtek
			a.PHYRegs[(phy<<24)|(dev<<16)|0x0003] = phyIDInternal
		}
		a.PHYRegs[(phy<<24)|(31<<16)|0xA600] = 0x0003
		a.PHYRegs[(phy<<24)|(31<<16)|0xB800] = 0x0040
		// Internal RTL8224 PHY-embedded SDS links (keys >= 2) remain ready by default;
		// switchcore lanes 0 and 1 track attachment via syncSDSStatus below.
		if phy >= 2 {
			a.SDSRegs[(phy<<16)|(0x05<<8)|0x00] = sds10GLinkUpVal
			a.SDSRegs[(phy<<16)|(0x1F<<8)|0x15] = sdsSigRXIdle // RXIDLE=1, NSQ=0
		}
	}
	a.syncSDSStatus(0)
	a.syncSDSStatus(1)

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

// initNICDefaults sets NIC ring and control reset defaults (`0x7848=0x04FF` and `0x7844=0x07FE` match cold
// post-loader Horaco silicon, explicitly written by stock bootloaders after SW_NIC_RST; `0x785C=0x0000201E`
// and `0x7860=0` remain inferred pre-loader defaults vs post-loader `0x0400201B`/`0x1`).
func (a *ASIC) initNICDefaults() {
	a.Regs[RegNICBuffSizeCtrl] = regmap.RTL837xNICTXStopDefault
	a.Regs[RegNICRXBuffCtrl] = regmap.RTL837xNICRXStopDefault
	a.Regs[RegNICRXCtrl] = regmap.RTL837xNICRXCtrlDefault
	a.Regs[RegNICTXCtrl] = 0
	a.Regs[RegNICIntSts] = 0
	a.Regs[RegNICIntMsk] = 0
}

func (a *ASIC) readSDS(sdsID, page, reg uint32) uint16 {
	return a.SDSRegs[((sdsID&1)<<16)|(page<<8)|reg]
}

// ReadSDS reads a 16-bit SerDes register addressed by raw SFR_SDS_PAGE and SFR_SDS_REG values.
func (a *ASIC) ReadSDS(sdsPage, sdsReg byte) uint16 {
	return a.readSDS(uint32(sdsPage)&1, uint32(sdsPage)>>1, uint32(sdsReg))
}

// WriteSDS writes a 16-bit SerDes register and refreshes the corresponding lane link status.
func (a *ASIC) WriteSDS(sdsPage, sdsReg byte, val uint16) {
	sdsID := uint32(sdsPage) & 1
	sdsKey := (sdsID << 16) | (uint32(sdsPage)>>1)<<8 | uint32(sdsReg)
	a.SDSRegs[sdsKey] = val
	a.refreshSDSLane(sdsID)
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
	a.cpu = cpu
	soc.AttachRegBus32(cpu, a)
}

func isClause45IDDev(dev uint32) bool {
	return dev == 1 || dev == 3 || dev == 7 || dev == 30
}

func (a *ASIC) readPHY(phyID, dev, reg uint32) uint16 {
	if dev == 31 && reg == phyRegPHYSR {
		return a.synthesizePHYSR(phyID)
	}
	if phyID < CPUPort && a.hasExtRTL8221B(uint8(phyID)) && isClause45IDDev(dev) {
		if reg == 0x0002 {
			return phyOUIRealtek
		}
		if reg == 0x0003 {
			return phyIDRTL8221B
		}
	}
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
		return phyIDInternal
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

// CountInDiscard increments the low 32 bits (dot1dTpPortInDiscards) of MIBOutDiscards when L2 switching drops a frame.
func (a *ASIC) CountInDiscard(p uint8) {
	if p <= CPUPort {
		lo := uint32(a.MIB[p][MIBOutDiscards]) + 1
		a.MIB[p][MIBOutDiscards] = (a.MIB[p][MIBOutDiscards] &^ 0xFFFFFFFF) | uint64(lo)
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
		// Horaco RTL8372 silicon: 0x000C defaults to 0x00200000, echoes bits [19:16], and exposes
		// RL_VID=2 (Rev C) + RL_ID=0x6818 (0x202A6818) only while bits [19:16] == 0xA.
		if (a.Regs[RegChipInfo]&regmap.RTL837xChipInfoEnableMask)>>regmap.RTL837xChipInfoEnableShift == regmap.RTL837xChipInfoUnlockKey {
			return regmap.RTL837xChipInfoUnlocked
		}
		return (a.Regs[RegChipInfo] & regmap.RTL837xChipInfoEnableMask) | regmap.RTL837xChipInfoDefault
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
	prev := a.Regs[reg]
	a.Regs[reg] = val

	switch reg {
	case RegReset:
		// Persist non-trigger bits (e.g. [11:7] = 0x0F80) and self-clear only software reset trigger bits.
		a.Regs[RegReset] = val &^ regmap.RTL837xResetTriggerMask
		if val&(ResetChipBit|ResetSwitchBit) != 0 {
			if a.OnSoftReset != nil {
				a.OnSoftReset()
			} else {
				a.Reset()
				a.runSwitchOrNICResetCallbacks()
				if a.cpu != nil {
					a.cpu.Reset()
				}
			}
			if val&ResetSwitchBit != 0 {
				a.emitResetTrace("switch-reset")
			}
			break
		}
		if val&ResetNICBit != 0 {
			// Live Horaco regset 0024 0f84 preserves 0x7844/0x7848/0x785C/0x7860 while resetting NIC datapath state.
			a.Regs[RegNICIntSts] = 0
			if a.OnNICReset != nil {
				a.OnNICReset()
			}
			a.emitResetTrace("nic-reset")
		}
		if val&Reset8051Bit != 0 {
			if a.OnCPUHalt != nil {
				a.OnCPUHalt()
			} else if a.cpu != nil {
				a.cpu.Halt()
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
				a.Regs[RegSDSIndacsRD] = uint32(a.readSDS(sdsID, page, sdsReg))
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
			default:
				if a.unsupported != nil {
					soc.ReportUnsupported(a.unsupported, "rtl837x-table", fmt.Sprintf("tbl-0x%02X", tblType), fmt.Sprintf("entry=0x%04X write=%v", entry, isWrite), a.cpu)
				}
			}
			a.Regs[RegTblCtrl] = val &^ 0x01
		}

	case RegIntrLinkSts:
		a.Regs[RegIntrLinkSts] = prev &^ val

	case RegClkCtrl:
		hz := SystemClockHzFromClkCtrl(val)
		cps := hz / clocksPerCycle
		if prev := a.cyclesPerSecond.Swap(cps); prev != cps {
			if tr := a.tracer.Load(); tr.Enabled(soc.TraceReg) {
				tr.EmitCPU(soc.TraceReg, a.cpu, soc.TraceEvent{
					Op:       "clock",
					Target:   "rtl837x-clk",
					Addr:     uint32(RegClkCtrl),
					HasAddr:  true,
					Value:    val,
					HasValue: true,
					Detail:   fmt.Sprintf("%dHz (%d cycles/s)", hz, cps),
				})
			}
		}

	default:
		soc.ReportUnsupportedRegWrite(a.unsupported, rtl837xUnsupportedRegRules, reg, val, 8, a.cpu)
	}

	if a.OnRegWrite != nil {
		a.OnRegWrite(reg, val)
	}
}

func (a *ASIC) runSwitchOrNICResetCallbacks() {
	if a.OnSwitchReset != nil {
		a.OnSwitchReset()
	} else if a.OnNICReset != nil {
		a.OnNICReset()
	}
}

func (a *ASIC) emitResetTrace(op string) {
	if tr := a.tracer.Load(); tr.Enabled(soc.TraceReset) {
		tr.EmitCPU(soc.TraceReset, a.cpu, soc.TraceEvent{
			Op:     op,
			Target: "rtl837x",
			Detail: "reg=0x0024",
		})
	}
}

// EX0Pending reports whether an enabled RTL837x port link-change interrupt is asserting int0_n.
func (a *ASIC) EX0Pending() bool {
	if (a.Regs[RegIntrGlbCtrl] & IntrGlbLinkBit) == 0 {
		return false
	}
	return (a.Regs[RegIntrLinkSts] & a.Regs[RegIntrLinkMask] & regmap.RTL837xIntrLinkPortMsk) != 0
}

// PumpEX0IRQ drives cpu's EX0 (TCON.1 / IE0) from EX0Pending and emits TraceIRQ events on transitions.
func (a *ASIC) PumpEX0IRQ(cpu *mcs51.CPU) {
	if cpu == nil {
		return
	}
	pending := a.EX0Pending()
	if !pending && !a.ex0PrevPending && (cpu.RawSFR(mcs51.SFR_TCON)&0x02) == 0 {
		cpu.SetINT0Pin(true)
		return
	}
	soc.PumpEX0IRQ(cpu, pending, &a.ex0PrevPending, a.tracer.Load(), "rtl837x-link")
}
