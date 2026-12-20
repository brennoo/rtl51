package rtl8367

import (
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ soc.RegBackend16 = (*ASIC)(nil)

// Silicon chip identifiers and versions for the RTL8367C / RTL8370B family.
const (
	ChipIDRTL8367C  uint16 = chip.IDRTL8367C // 5 UTP ports (0..4), CPU port 7
	ChipIDRTL8370B  uint16 = chip.IDRTL8370B // 8 UTP ports (0..7), CPU port 10
	ChipVerDefault  uint16 = chip.ChipVerRTL8367Default
	ChipVerRTL8367S uint16 = regmap.RTL8367ChipVerS
)

func modelForChip(chipID uint16) chip.ModelSpec {
	if chip.ModelRTL8367C.Matches(uint32(chipID)) {
		return chip.ModelRTL8367C
	}
	return chip.ModelRTL8370B
}

// NumChipPortsForChip returns the total number of chip ports (UTP + CPU) for chipID.
func NumChipPortsForChip(chipID uint16) uint8 {
	return modelForChip(chipID).NumChipPorts
}

// CPUPortForChip returns the switchcore chip port wired to the DW8051 NIC for chipID.
func CPUPortForChip(chipID uint16) uint8 {
	return modelForChip(chipID).CPUPort
}

// FrontPortMask returns the bitmask of physical front-panel chip ports for chipID.
func FrontPortMask(chipID uint16) uint16 {
	return modelForChip(chipID).FrontPortMask
}

// Core switchcore 16-bit register addresses and field definitions.
const (
	RegPort0MiscCfg           = regmap.RTL8367RegPort0MiscCfg // PORT0_MISC_CFG + (port << 5)
	RegTableAccessCtrl        = regmap.RTL8367RegTableAccessCtrl
	RegTableAccessAddr        = regmap.RTL8367RegTableAccessAddr
	RegTableAccessStatus      = regmap.RTL8367RegTableAccessStatus
	RegTableWriteData0        = regmap.RTL8367RegTableWriteData0
	RegTableReadData0         = regmap.RTL8367RegTableReadData0
	RegVLANPVIDCtrl0          = regmap.RTL8367RegVLANPVIDCtrl0
	RegVLANMemberCfgBase      = regmap.RTL8367RegVLANMemberCfgBase
	RegVLANCtrl               = regmap.RTL8367RegVLANCtrl
	RegVLANIngress            = regmap.RTL8367RegVLANIngress
	RegVLANAcceptFrameType0   = regmap.RTL8367RegVLANAcceptFrameType0
	RegVLANAcceptFrameType1   = regmap.RTL8367RegVLANAcceptFrameType1
	RegRMACtrl00              = regmap.RTL8367RegRMACtrl00
	RegRMACtrlCDP             = regmap.RTL8367RegRMACtrlCDP
	RegRMACtrlCSSTP           = regmap.RTL8367RegRMACtrlCSSTP
	RegRMACtrlLLDP            = regmap.RTL8367RegRMACtrlLLDP
	RegRMALLDPEn              = regmap.RTL8367RegRMALLDPEn
	RegUnknUCFloodMask        = regmap.RTL8367RegUnknUCFloodMask
	RegUnknMCFloodMask        = regmap.RTL8367RegUnknMCFloodMask
	RegBCFloodMask            = regmap.RTL8367RegBCFloodMask
	RegPortIsolationBase      = regmap.RTL8367RegPortIsolationBase
	RegPortSecurityCtrl       = regmap.RTL8367RegPortSecurityCtrl
	RegUnknIP4MCBehavior0     = regmap.RTL8367RegUnknIP4MCBehavior0
	RegUnknIP4MCBehavior1     = regmap.RTL8367RegUnknIP4MCBehavior1
	RegUnknIP6MCBehavior0     = regmap.RTL8367RegUnknIP6MCBehavior0
	RegUnknIP6MCBehavior1     = regmap.RTL8367RegUnknIP6MCBehavior1
	RegUnknL2MCBehavior0      = regmap.RTL8367RegUnknL2MCBehavior0
	RegPortTrunkCtrl          = regmap.RTL8367RegPortTrunkCtrl
	RegPortTrunkGroupMask     = regmap.RTL8367RegPortTrunkGroupMask
	RegUnknL2MCBehavior1      = regmap.RTL8367RegUnknL2MCBehavior1
	RegMSTI0Ctrl0             = regmap.RTL8367RegMSTI0Ctrl0
	RegMSTI0Ctrl1             = regmap.RTL8367RegMSTI0Ctrl1
	RegLUTPort0LearnLimit     = regmap.RTL8367RegLUTPort0LearnLimit
	RegLUTPort8LearnLimit     = regmap.RTL8367RegLUTPort8LearnLimit
	RegLUTCfg                 = regmap.RTL8367RegLUTCfg
	RegL2FlushCtrl3           = regmap.RTL8367RegL2FlushCtrl3
	RegL2FlushCtrl2           = regmap.RTL8367RegL2FlushCtrl2
	RegL2FlushCtrl0           = regmap.RTL8367RegL2FlushCtrl0
	RegL2FlushCtrl1           = regmap.RTL8367RegL2FlushCtrl1
	RegMIBCounter0            = regmap.RTL8367RegMIBCounter0
	RegMIBCounter1            = regmap.RTL8367RegMIBCounter1
	RegMIBCounter2            = regmap.RTL8367RegMIBCounter2
	RegMIBCounter3            = regmap.RTL8367RegMIBCounter3
	RegMIBAddress             = regmap.RTL8367RegMIBAddress
	RegMIBCtrl0               = regmap.RTL8367RegMIBCtrl0
	RegIntrPolarity           = regmap.RTL8367RegIntrPolarity
	RegIntrCtrl               = regmap.RTL8367RegIntrCtrl
	RegIntrStatus             = regmap.RTL8367RegIntrStatus
	RegPortLinkDownInd        = regmap.RTL8367RegPortLinkDownInd
	RegPortLinkUpInd          = regmap.RTL8367RegPortLinkUpInd
	RegCPUCtrl                = regmap.RTL8367RegCPUCtrl
	CPUCtrlTagRXByteCountBit  = regmap.RTL8367CPUCtrlTagRXByteCountBit // 0=72-byte min RX padding, 1=64-byte min RX padding
	RegChipID                 = regmap.RTL8367RegChipID
	RegChipVer                = regmap.RTL8367RegChipVer
	RegChipReset              = regmap.RTL8367RegChipReset
	RegDW8051Rdy              = regmap.RTL8367RegDW8051Rdy
	RegPort0Status            = regmap.RTL8367RegPort0Status // PORT0_STATUS + port
	RegMagicID                = regmap.RTL8367RegMagicID
	RegRLDPCtrl0              = regmap.RTL8367RegRLDPCtrl0
	RegRLDPRetryPeriodLoop    = regmap.RTL8367RegRLDPRetryPeriodLoop
	RegRLDPRetryPeriodChk     = regmap.RTL8367RegRLDPRetryPeriodChk
	RegRLDPTxPortMask         = regmap.RTL8367RegRLDPTxPortMask
	RegRLDPMagicNum0          = regmap.RTL8367RegRLDPMagicNum0
	RegRLDPMagicNum1          = regmap.RTL8367RegRLDPMagicNum1
	RegRLDPMagicNum2          = regmap.RTL8367RegRLDPMagicNum2
	RegRLDPLoopPortMask       = regmap.RTL8367RegRLDPLoopPortMask
	RegNICRXRDRL              = regmap.RTL8367RegNICRXRDRL
	RegNICRXRDRH              = regmap.RTL8367RegNICRXRDRH
	RegNICTXASRL              = regmap.RTL8367RegNICTXASRL
	RegNICTXASRH              = regmap.RTL8367RegNICTXASRH
	RegNICRXCMDR              = regmap.RTL8367RegNICRXCMDR
	RegNICTXCMDR              = regmap.RTL8367RegNICTXCMDR
	RegNICIMS                 = regmap.RTL8367RegNICIMS
	RegNICIMR                 = regmap.RTL8367RegNICIMR
	RegNICTXBuffCtrlL         = regmap.RTL8367RegNICTXBuffCtrlL
	RegNICTXBuffCtrlH         = regmap.RTL8367RegNICTXBuffCtrlH
	RegNICRXBuffCtrlL         = regmap.RTL8367RegNICRXBuffCtrlL
	RegNICRXBuffCtrlH         = regmap.RTL8367RegNICRXBuffCtrlH
	RegNICCRXCPRL             = regmap.RTL8367RegNICCRXCPRL
	RegNICCRXCPRH             = regmap.RTL8367RegNICCRXCPRH
	RegNICCTXCPRL             = regmap.RTL8367RegNICCTXCPRL
	RegNICCTXCPRH             = regmap.RTL8367RegNICCTXCPRH
	RegNICSTXCURPKTRL         = regmap.RTL8367RegNICSTXCURPKTRL
	RegNICSTXCURPKTRH         = regmap.RTL8367RegNICSTXCURPKTRH
	RegIGMPPort0Ctrl          = regmap.RTL8367RegIGMPPort0Ctrl
	RegIGMPMLDCfg3            = regmap.RTL8367RegIGMPMLDCfg3
	RegIGMPExtPort0Ctrl       = regmap.RTL8367RegIGMPExtPort0Ctrl
	RegGPHYOCPMSB0            = regmap.RTL8367RegGPHYOCPMSB0 // CPU_OCPADR[15:10] in bits [11:6]
	RegGPIOIn0                = regmap.RTL8367RegGPIOIn0     // GPIO input pins 0..15 (active-low reset button pulled high)
	RegGPIOIn1                = regmap.RTL8367RegGPIOIn1     // GPIO input pins 16..31
	RegGPIOIn2                = regmap.RTL8367RegGPIOIn2     // GPIO input pins 32..47
	RegGPIOIn3                = regmap.RTL8367RegGPIOIn3     // GPIO input pins 48..61
	RegIndrectAccessCtrl      = regmap.RTL8367RegIndrectAccessCtrl
	RegIndrectAccessStatus    = regmap.RTL8367RegIndrectAccessStatus
	RegIndrectAccessAddr      = regmap.RTL8367RegIndrectAccessAddr
	RegIndrectAccessWriteData = regmap.RTL8367RegIndrectAccessWriteData
	RegIndrectAccessReadData  = regmap.RTL8367RegIndrectAccessReadData
)

// NIC interrupt bits in RegNICIMS (0x1A0E) and RegNICIMR (0x1A0F).
const (
	NICIntRXIS = regmap.RTL8367NICIntRXIS
	NICIntRXIE = regmap.RTL8367NICIntRXIE
)

// RLDP control and default port-mask bits.
const (
	RLDPEnableBit     = regmap.RTL8367RLDPEnableBit
	RLDPTxMaskDefault = regmap.RTL8367RLDPTxMaskDefault
)

// Indirect table controller, VLAN, and port isolation bit definitions.
const (
	PortMiscCfgEgressModeShift = regmap.RTL8367PortMiscCfgEgressModeShift
	PortMiscCfgEgressModeMask  = regmap.RTL8367PortMiscCfgEgressModeMask
	EgressTagOriginal          = regmap.RTL8367EgressTagOriginal
	EgressTagKeepFormat        = regmap.RTL8367EgressTagKeepFormat
	EgressTagPriority          = regmap.RTL8367EgressTagPriority
	EgressTagRealKeepFormat    = regmap.RTL8367EgressTagRealKeepFormat

	TableCmdWrite    = regmap.RTL8367TableCmdWrite
	TableTypeMask    = regmap.RTL8367TableTypeMask
	TableTypeACLRule = regmap.RTL8367TableTypeACLRule
	TableTypeACLAct  = regmap.RTL8367TableTypeACLAct
	TableTypeCVLAN   = regmap.RTL8367TableTypeCVLAN
	TableTypeL2      = regmap.RTL8367TableTypeL2
	TableTypeIGMP    = regmap.RTL8367TableTypeIGMP

	TableAccessMethodShift = regmap.RTL8367TableAccessMethodShift
	TableAccessMethodMask  = regmap.RTL8367TableAccessMethodMask
	TableAccessSPAShift    = regmap.RTL8367TableAccessSPAShift
	TableAccessSPAMask     = regmap.RTL8367TableAccessSPAMask

	LUTReadMethodMAC         = regmap.RTL8367LUTReadMethodMAC
	LUTReadMethodAddress     = regmap.RTL8367LUTReadMethodAddress
	LUTReadMethodNextAddress = regmap.RTL8367LUTReadMethodNextAddress
	LUTReadMethodNextL2UC    = regmap.RTL8367LUTReadMethodNextL2UC
	LUTReadMethodNextL2MC    = regmap.RTL8367LUTReadMethodNextL2MC
	LUTReadMethodNextL3MC    = regmap.RTL8367LUTReadMethodNextL3MC
	LUTReadMethodNextL2L3MC  = regmap.RTL8367LUTReadMethodNextL2L3MC
	LUTReadMethodNextL2UCSPA = regmap.RTL8367LUTReadMethodNextL2UCSPA

	TableStatusAddrLowMask = regmap.RTL8367TableStatusAddrLowMask
	TableStatusAddr12Bit   = regmap.RTL8367TableStatusAddr12Bit
	TableStatusHitBit      = regmap.RTL8367TableStatusHitBit
	TableStatusBusyBit     = regmap.RTL8367TableStatusBusyBit
	TableStatusAddr11Bit   = regmap.RTL8367TableStatusAddr11Bit

	L2Word3L3LookupBit  = regmap.RTL8367L2Word3L3LookupBit
	L2Word3IVLBit       = regmap.RTL8367L2Word3IVLBit
	L2Word3SPA3Bit      = regmap.RTL8367L2Word3SPA3Bit
	L2Word4FIDShift     = regmap.RTL8367L2Word4FIDShift
	L2Word4FIDMask      = regmap.RTL8367L2Word4FIDMask
	L2Word4SPALowShift  = regmap.RTL8367L2Word4SPALowShift
	L2Word4SPALowMask   = regmap.RTL8367L2Word4SPALowMask
	L2Word4AgeShift     = regmap.RTL8367L2Word4AgeShift
	L2Word4AgeMask      = regmap.RTL8367L2Word4AgeMask
	L2Word4StaticBit    = regmap.RTL8367L2Word4StaticBit
	L2Word4SABlockBit   = regmap.RTL8367L2Word4SABlockBit
	L2Word5DABlockBit   = regmap.RTL8367L2Word5DABlockBit
	L2Word5NoSALearnBit = regmap.RTL8367L2Word5NoSALearnBit
	L2Word5ValidBit     = regmap.RTL8367L2Word5ValidBit

	PortSecurityLearnOverActShift = regmap.RTL8367PortSecurityLearnOverActShift
	PortSecurityLearnOverActMask  = regmap.RTL8367PortSecurityLearnOverActMask

	LUTCfgAutoAgeDisableBit = regmap.RTL8367LUTCfgAutoAgeDisableBit
	LUTCfgLinkDownAgeoutBit = regmap.RTL8367LUTCfgLinkDownAgeoutBit
	LUTCfgAgeTimerShift     = regmap.RTL8367LUTCfgAgeTimerShift
	LUTCfgAgeTimerMask      = regmap.RTL8367LUTCfgAgeTimerMask
	LUTCfgAgeUnitShift      = regmap.RTL8367LUTCfgAgeUnitShift
	LUTCfgAgeUnitMask       = regmap.RTL8367LUTCfgAgeUnitMask

	L2FlushModeMask = regmap.RTL8367L2FlushModeMask
	L2FlushTypeBit  = regmap.RTL8367L2FlushTypeBit

	LUTMaxEntries = regmap.RTL8367LUTMaxEntries
	LUTSRAMSize   = regmap.RTL8367LUTSRAMSize
	L2DefaultAge  = regmap.RTL8367L2DefaultAge

	VLANCtrlEnableBit    = regmap.RTL8367VLANCtrlEnableBit
	CVLANIVLBit          = regmap.RTL8367CVLANIVLBit
	PortIsolationDefault = regmap.RTL8367PortIsolationDefault
)

// RegMIBCtrl0 (0x1005) control/status bits and per-port MIB SRAM word offsets (stride 0x7C).
const (
	MIBCtrl0BusyBit        = regmap.RTL8367MIBCtrl0BusyBit
	MIBCtrl0ResetFlagBit   = regmap.RTL8367MIBCtrl0ResetFlagBit
	MIBCtrl0QMResetBit     = regmap.RTL8367MIBCtrl0QMResetBit
	MIBCtrl0GlobalResetBit = regmap.RTL8367MIBCtrl0GlobalResetBit
	IntrLinkChangeBit      = regmap.RTL8367IntrLinkChangeBit

	mibMaxPorts   = 11
	maxFrontPorts = 8
	MIBPortStride = 0x7C // 124 16-bit words per port
	ethFCSLen     = 4

	MIBOffIfInOctets              = 0  // 4 words (64-bit)
	MIBOffFCSErrors               = 4  // 2 words (32-bit)
	MIBOffSymbolErrors            = 6  // 2 words (32-bit)
	MIBOffIfInUcastPkts           = 16 // 2 words (32-bit)
	MIBOffEtherStatsDropEvents    = 18 // 2 words (32-bit)
	MIBOffIfInMulticastPkts       = 20 // 2 words (32-bit)
	MIBOffIfInBroadcastPkts       = 22 // 2 words (32-bit)
	MIBOffEtherStatsOctets        = 40 // 4 words (64-bit)
	MIBOffEtherStatsPkts64        = 48 // 2 words (32-bit)
	MIBOffEtherStatsPkts65to127   = 50 // 2 words (32-bit)
	MIBOffEtherStatsPkts128to255  = 52 // 2 words (32-bit)
	MIBOffEtherStatsPkts256to511  = 54 // 2 words (32-bit)
	MIBOffEtherStatsPkts512to1023 = 56 // 2 words (32-bit)
	MIBOffEtherStatsPkts1024toMax = 58 // 2 words (32-bit)
	MIBOffIfOutOctets             = 60 // 4 words (64-bit)
	MIBOffIfOutDiscards           = 78 // 2 words (32-bit)
	MIBOffDot1dTpPortInDiscards   = 80 // 2 words (32-bit)
	MIBOffIfOutUcastPkts          = 82 // 2 words (32-bit)
	MIBOffIfOutMulticastPkts      = 84 // 2 words (32-bit)
	MIBOffIfOutBroadcastPkts      = 86 // 2 words (32-bit)
)

// RegChipReset (0x1322) self-clearing software reset bits.
const (
	ChipResetBit   = regmap.RTL8367ChipResetBit   // full chip reset
	SwitchResetBit = regmap.RTL8367SwitchResetBit // switchcore reset without rebooting DW8051
	DW8051ResetBit = regmap.RTL8367DW8051ResetBit // DW8051_RST_MASK
	NICResetBit    = regmap.RTL8367NICResetBit    // NIC-only reset (preserves 0x1A44..0x1A47 bounds)
)

// RegDW8051Rdy (0x1336) clock strap default and unlock key (0x13C2).
const (
	DW8051RdyDefault = regmap.RTL8367DW8051RdyDefault // (val>>4)&7 == 4 -> 62.5 MHz
	MagicIDUnlock    = regmap.RTL8367MagicIDUnlock    // RTL8367C_REG_MAGIC_ID unlock value
	clocksPerCycle   = 4                              // DW8051 fixed 4-clock instruction cycle
)

// RegPort0Status (0x1352 + port) link status fields.
const (
	PortStatusSpeedMask  = regmap.RTL8367PortStatusSpeedMask // bits [1:0]: 0=10M, 1=100M, 2=1G
	PortStatusSpeed10M   = regmap.RTL8367PortStatusSpeed10M
	PortStatusSpeed100M  = regmap.RTL8367PortStatusSpeed100M
	PortStatusSpeed1000M = regmap.RTL8367PortStatusSpeed1000M
	PortStatusDuplexBit  = regmap.RTL8367PortStatusDuplexBit  // bit 2
	PortStatusLinkBit    = regmap.RTL8367PortStatusLinkBit    // bit 4 (bit 3 reserved)
	PortStatusRXPauseBit = regmap.RTL8367PortStatusRXPauseBit // bit 5
	PortStatusTXPauseBit = regmap.RTL8367PortStatusTXPauseBit // bit 6
	PortStatusNWayBit    = regmap.RTL8367PortStatusNWayBit    // bit 7
)

// GPHY OCP direct window (0x2000..0x2FFF), indirect bridge (0x1D15, 0x1F00..0x1F04), and OCP addresses.
const (
	GPHYOCPMSB0Mask       = regmap.RTL8367GPHYOCPMSB0Mask       // bits [11:6] hold indirect OCP addr [15:10]
	GPHYOCPMSB0DirectMask = regmap.RTL8367GPHYOCPMSB0DirectMask // bits [5:0] hold direct OCP addr [15:10]
	GPHYOCPMSB0Default    = regmap.RTL8367GPHYOCPMSB0Default    // default prefix 0xA400 on both windows
	GPHYDirectBase        = regmap.RTL8367GPHYDirectBase
	GPHYDirectEnd         = regmap.RTL8367GPHYDirectEnd

	IndrectAccessCmdBit     = regmap.RTL8367IndrectAccessCmdBit
	IndrectAccessRWBit      = regmap.RTL8367IndrectAccessRWBit // 1=write, 0=read
	IndrectAccessPHYBase    = regmap.RTL8367IndrectAccessPHYBase
	IndrectAccessOCP9_6Mask = regmap.RTL8367IndrectAccessOCP9_6Mask
	IndrectAccessPHYNumMask = regmap.RTL8367IndrectAccessPHYNumMask
	IndrectAccessOCP5_1Mask = regmap.RTL8367IndrectAccessOCP5_1Mask

	OCPMIIBMCR      = regmap.RTL8367OCPMIIBMCR
	OCPMIIBMSR      = regmap.RTL8367OCPMIIBMSR
	OCPMIIPHYID1    = regmap.RTL8367OCPMIIPHYID1 // MII PHYID1 (0x001C)
	OCPMIIPHYID2    = regmap.RTL8367OCPMIIPHYID2 // MII PHYID2 (0xC942)
	OCPMIIANAR      = regmap.RTL8367OCPMIIANAR
	OCPMIIGBCR      = regmap.RTL8367OCPMIIGBCR
	OCPPHYStatus    = regmap.RTL8367OCPPHYStatus // PHY status (3 = LAN_ON)
	OCPRTCTCtrl     = regmap.RTL8367OCPRTCTCtrl
	OCPRTCTSRAMAddr = regmap.RTL8367OCPRTCTSRAMAddr
	OCPRTCTSRAMData = regmap.RTL8367OCPRTCTSRAMData

	OCPPatchStatus   = regmap.RTL8367OCPPatchStatus
	OCPPatchReadyBit = regmap.RTL8367OCPPatchReadyBit // 0x0040
	OCPPatchCtrl     = regmap.RTL8367OCPPatchCtrl
	OCPPatchReqBit   = regmap.RTL8367OCPPatchReqBit // 0x0010
)

// SystemClockHzFromStrap decodes the DW8051 clock frequency in Hz from RegDW8051Rdy (0x1336).
func SystemClockHzFromStrap(reg1336 uint16) uint64 {
	switch (reg1336 >> 4) & 0x7 {
	case 0:
		return 200_000_000
	case 1:
		return 125_000_000
	case 2:
		return 100_000_000
	case 4:
		return 62_500_000
	default:
		// Strap 5 and reserved encodings (3, 6, 7) select 20.8 MHz.
		return 20_800_000
	}
}

// CyclesPerSecondFromStrap converts the RegDW8051Rdy (0x1336) strap value to DW8051 instruction cycles/s.
func CyclesPerSecondFromStrap(reg1336 uint16) uint64 {
	return SystemClockHzFromStrap(reg1336) / clocksPerCycle
}

// ASIC models the RTL8367C / RTL8370B 16-bit switchcore register file and indirect GPHY OCP bridge.
type ASIC struct {
	chipID        uint16
	cpuPort       uint8
	frontPortMask uint16

	Regs        [0x10000]uint16
	CVLAN       [4096][4]uint16
	L2Table     [LUTSRAMSize][6]uint16
	PHYOCP      map[uint32]uint16 // key: (phy << 16) | ocpAddr
	PHYRTCTSRAM map[uint32]uint16 // key: (phy << 16) | sramAddr
	MIB         [mibMaxPorts][MIBPortStride]uint16

	highestL2Idx       int
	l2LearnCnt         uint16
	l2PortLearnCnt     [mibMaxPorts]uint16
	portPeerSpeed      [mibMaxPorts]soc.PortSpeed
	attachedMask       uint16
	portAdminDisabled  uint16
	bmsrLinkLatchedLow uint8
	cyclesPerSecond    atomic.Uint64

	cpu            *mcs51.CPU
	ex0PrevPending bool
	tracer         atomic.Pointer[soc.Tracer]
	unsupported    soc.UnsupportedReporter

	OnRegRead     func(reg uint16) (uint16, bool)
	OnRegWrite    func(reg uint16, val uint16)
	OnNICReset    func()
	OnSwitchReset func()
	OnSoftReset   func()
}

// SetTracer attaches an optional Tracer for switchcore register events.
func (a *ASIC) SetTracer(t *soc.Tracer) {
	a.tracer.Store(t)
}

// Tracer returns the currently attached switchcore Tracer.
func (a *ASIC) Tracer() *soc.Tracer {
	return a.tracer.Load()
}

var rtl8367UnsupportedRegRules = []soc.UnsupportedRegRule{
	{
		Subsystem:    "rtl8367-qos",
		KeyPrefix:    "qos-",
		Start:        regmap.RTL8367RegQoSCtrl,
		End:          regmap.RTL8367RegQoSCtrl,
		IgnoreValues: []uint32{0},
	},
	{
		Subsystem:    "rtl8367-qos",
		KeyPrefix:    "qos-",
		Start:        regmap.RTL8367RegQoSPriSelBase,
		End:          regmap.RTL8367RegQoSPriSelEnd,
		IgnoreValues: []uint32{0},
	},
	{
		Subsystem:    "rtl8367-storm",
		KeyPrefix:    "storm-",
		Start:        regmap.RTL8367RegStormCtrlBase,
		End:          regmap.RTL8367RegStormCtrlEnd,
		IgnoreValues: []uint32{0},
	},
	{
		Subsystem:    "rtl8367-ratelimit",
		KeyPrefix:    "rate-",
		Start:        regmap.RTL8367RegRateIngressBase,
		End:          regmap.RTL8367RegRateIngressEnd,
		Stride:       regmap.RTL8367RateIngressStride,
		IgnoreValues: []uint32{0xFFFF},
	},
	{
		Subsystem:    "rtl8367-ratelimit",
		KeyPrefix:    "rate-",
		Start:        regmap.RTL8367RegRateEgressBase,
		End:          regmap.RTL8367RegRateEgressEnd,
		Stride:       regmap.RTL8367RateEgressStride,
		IgnoreValues: []uint32{0xFFFF},
	},
}

// NewASIC initializes a 16-bit switchcore ASIC for chipID, normalizing unrecognized IDs to ChipIDRTL8370B.
func NewASIC(chipID uint16) *ASIC {
	if chipID != ChipIDRTL8367C {
		chipID = ChipIDRTL8370B
	}
	model := modelForChip(chipID)
	a := &ASIC{
		chipID:        chipID,
		cpuPort:       model.CPUPort,
		frontPortMask: model.FrontPortMask,
		PHYOCP:        make(map[uint32]uint16),
		PHYRTCTSRAM:   make(map[uint32]uint16),
	}
	a.initDefaults()
	return a
}

// ChipID returns the configured silicon chip ID (ChipIDRTL8367C or ChipIDRTL8370B).
func (a *ASIC) ChipID() uint16 {
	return a.chipID
}

// CyclesPerSecond returns the current DW8051 instruction cycle rate derived from RegDW8051Rdy (0x1336).
func (a *ASIC) CyclesPerSecond() uint64 {
	return a.cyclesPerSecond.Load()
}

// Reset restores volatile switchcore and GPHY OCP registers to power-on defaults while preserving
// chip identity, port attachments, simulated link speeds, and registered callbacks.
func (a *ASIC) Reset() {
	clear(a.Regs[:])
	clear(a.CVLAN[:])
	a.ResetL2Table()
	clear(a.PHYOCP)
	clear(a.PHYRTCTSRAM)
	clear(a.MIB[:])
	a.portAdminDisabled = 0
	a.initDefaults()
	a.refreshAllFrontPorts()
	a.Regs[RegIntrStatus] = 0
	a.Regs[RegPortLinkDownInd] = 0
	a.Regs[RegPortLinkUpInd] = 0
	a.ex0PrevPending = false
}

func (a *ASIC) initDefaults() {
	a.Regs[RegDW8051Rdy] = DW8051RdyDefault
	a.cyclesPerSecond.Store(CyclesPerSecondFromStrap(DW8051RdyDefault))
	a.Regs[RegGPHYOCPMSB0] = GPHYOCPMSB0Default
	a.Regs[RegGPIOIn0] = 0xFFFF
	a.Regs[RegGPIOIn1] = 0xFFFF
	a.Regs[RegGPIOIn2] = 0xFFFF
	a.Regs[RegGPIOIn3] = 0xFFFF
	for p := range uint8(mibMaxPorts) {
		a.Regs[RegPortIsolationBase+uint16(p)] = PortIsolationDefault
		a.Regs[PortLearnLimitReg(p)] = LUTMaxEntries
	}
	a.Regs[RegRMACtrl00] = regmap.RTL8367RMATrapDefault
	a.Regs[RegMSTI0Ctrl0] = regmap.RTL8367MSTI0Ctrl0Default
	a.Regs[RegMSTI0Ctrl1] = regmap.RTL8367MSTI0Ctrl1Default
	a.Regs[RegUnknUCFloodMask] = regmap.RTL8367FloodMaskDefault
	a.Regs[RegUnknMCFloodMask] = regmap.RTL8367FloodMaskDefault
	a.Regs[RegBCFloodMask] = regmap.RTL8367FloodMaskDefault
	a.Regs[RegRLDPTxPortMask] = RLDPTxMaskDefault
	a.Regs[RegNICRXBuffCtrlL] = regmap.RTL8367NICRXStopDefault & 0xFF
	a.Regs[RegNICRXBuffCtrlH] = regmap.RTL8367NICRXStopDefault >> 8
	a.Regs[RegNICTXBuffCtrlL] = regmap.RTL8367NICTXStopDefault & 0xFF
	a.Regs[RegNICTXBuffCtrlH] = regmap.RTL8367NICTXStopDefault >> 8

	a.Regs[RegPort0Status+uint16(a.cpuPort)] = PortStatusSpeed1000M | PortStatusDuplexBit | PortStatusLinkBit
	for p := range uint16(maxFrontPorts) {
		a.Regs[regmap.RTL8367RegRateIngressBase+(p<<5)] = 0xFFFF
		a.Regs[regmap.RTL8367RegRateIngressBase+(p<<5)+1] = 0x0001
		a.Regs[regmap.RTL8367RegRateEgressBase+(p<<1)] = 0xFFFF
		a.Regs[regmap.RTL8367RegRateEgressBase+(p<<1)+1] = 0x0001
	}
	if a.chipID == ChipIDRTL8367C {
		// Power-on defaults probed on physical RTL8367S silicon (0x6367 rev 0x00A0).
		for p := range uint16(8) {
			a.Regs[RegPort0MiscCfg+(p<<5)] = regmap.RTL8367PortMiscCfgSDefault
			a.Regs[RegIGMPPort0Ctrl+p] = regmap.RTL8367IGMPPortCtrlSDefault
		}
		a.Regs[RegIGMPMLDCfg3] = regmap.RTL8367IGMPMLDCfg3Default
		a.Regs[regmap.RTL8367RegSWC0] = regmap.RTL8367SWC0SDefault
		a.Regs[RegLUTCfg] = regmap.RTL8367LUTCfgSDefault
		a.Regs[regmap.RTL8367RegMirrorCtrl2] = regmap.RTL8367MirrorCtrl2SDefault
	}
	a.bmsrLinkLatchedLow = 0xFF

	for phy := range uint8(maxFrontPorts) {
		a.initPHYDefaults(phy)
	}
}

// AttachSFRs wires the split 16-bit indirect switchcore SFR bus (0xA0..0xA7) onto cpu.
func (a *ASIC) AttachSFRs(cpu *mcs51.CPU) {
	a.cpu = cpu
	soc.AttachSplitRegBus16(cpu, a)
}

// ReadReg16 reads a 16-bit switchcore register.
func (a *ASIC) ReadReg16(reg uint16) uint16 {
	if a.OnRegRead != nil {
		if v, ok := a.OnRegRead(reg); ok {
			return v
		}
	}
	if reg >= GPHYDirectBase && reg <= GPHYDirectEnd {
		phy, ocpAddr := a.decodeDirectPHYAddr(reg)
		return a.readPHYOCP(phy, ocpAddr)
	}
	switch reg {
	case RegChipID:
		if a.Regs[RegMagicID] == MagicIDUnlock {
			return a.chipID
		}
	case RegChipVer:
		if a.Regs[RegMagicID] == MagicIDUnlock {
			if a.chipID == ChipIDRTL8367C {
				return ChipVerRTL8367S
			}
			return ChipVerDefault
		}
	case RegIndrectAccessStatus, RegMIBCtrl0:
		return 0
	}
	return a.Regs[reg]
}

// WriteReg16 writes a 16-bit switchcore register and runs reset/clock/OCP/MIB handlers.
func (a *ASIC) WriteReg16(reg uint16, val uint16) {
	switch {
	case reg >= GPHYDirectBase && reg <= GPHYDirectEnd:
		phy, ocpAddr := a.decodeDirectPHYAddr(reg)
		a.writePHYOCP(phy, ocpAddr, val)
	case reg == RegChipReset:
		a.Regs[RegChipReset] = val &^ (ChipResetBit | SwitchResetBit | DW8051ResetBit | NICResetBit)
		if val&(ChipResetBit|DW8051ResetBit) != 0 {
			if a.OnSoftReset != nil {
				a.OnSoftReset()
			} else {
				a.Reset()
				if a.OnSwitchReset != nil {
					a.OnSwitchReset()
				}
			}
			return
		}
		if val&SwitchResetBit != 0 {
			a.Reset()
			if a.OnSwitchReset != nil {
				a.OnSwitchReset()
			}
			a.emitResetTrace("switch-reset")
		} else if val&NICResetBit != 0 {
			a.Regs[RegNICIMS] = 0
			if a.OnNICReset != nil {
				a.OnNICReset()
			}
			a.emitResetTrace("nic-reset")
		}
	case reg == RegGPIOIn0 || reg == RegGPIOIn1 || reg == RegGPIOIn2 || reg == RegGPIOIn3:
		// GPIO input registers are hardware-driven and read-only to firmware writes.
	case reg == RegDW8051Rdy:
		a.Regs[RegDW8051Rdy] = val
		a.cyclesPerSecond.Store(CyclesPerSecondFromStrap(val))
	case reg == RegMIBAddress:
		a.Regs[RegMIBAddress] = val
		base := uint32(val) * 4
		for i := range 4 {
			a.Regs[RegMIBCounter0+uint16(i)] = a.mibWord(base + uint32(i))
		}
	case reg == RegMIBCtrl0:
		a.Regs[RegMIBCtrl0] = 0
		a.resetMIBs(val)
	case reg == RegIntrStatus || reg == RegPortLinkDownInd || reg == RegPortLinkUpInd:
		a.Regs[reg] &^= val
	case reg == RegTableAccessCtrl:
		a.Regs[RegTableAccessCtrl] = val
		a.execTableAccess(val)
	case reg == RegL2FlushCtrl2:
		a.Regs[RegL2FlushCtrl2] = 0
		if val&0x00FF != 0 {
			a.flushL2FromRegs(val & 0x00FF)
		}
	case reg == RegL2FlushCtrl3:
		a.Regs[RegL2FlushCtrl3] = 0
		if val&0x0007 != 0 {
			a.flushL2FromRegs((val & 0x0007) << 8)
		}
	case reg == RegIndrectAccessCtrl:
		if val&IndrectAccessCmdBit != 0 {
			a.Regs[RegIndrectAccessCtrl] = 0
			a.Regs[RegIndrectAccessStatus] = 0
			a.execIndirectPHY(val)
		} else {
			a.Regs[RegIndrectAccessCtrl] = val
		}
	default:
		a.Regs[reg] = val
		soc.ReportUnsupportedRegWrite(a.unsupported, rtl8367UnsupportedRegRules, reg, uint32(val), 4, a.cpu)
	}

	if a.OnRegWrite != nil {
		a.OnRegWrite(reg, val)
	}
}

// MirrorConfig returns the RTL8367 mirror destination port and RX/TX source port masks
// from MIRROR_CTRL (0x121C) and MIRROR_CTRL3 (0x12FB).
func (a *ASIC) MirrorConfig() (dstPort uint8, rxMask, txMask uint16) {
	ctrl := a.Regs[regmap.RTL8367RegMirrorCtrl]
	src := a.Regs[regmap.RTL8367RegMirrorSrcMask] & a.frontPortMask
	if ctrl&0x0200 != 0 {
		rxMask = src
	}
	if ctrl&0x0400 != 0 {
		txMask = src
	}
	dstPort = uint8((ctrl >> 4) & 0x000F)
	return dstPort, rxMask, txMask
}

// SwitchMAC returns the MAC programmed via RTL8367 switch MAC registers 0x1209..0x120B, if non-zero.
func (a *ASIC) SwitchMAC() ([6]byte, bool) {
	w0 := a.Regs[regmap.RTL8367RegSwitchMAC0]
	w1 := a.Regs[regmap.RTL8367RegSwitchMAC1]
	w2 := a.Regs[regmap.RTL8367RegSwitchMAC2]
	if (w0 | w1 | w2) == 0 {
		return [6]byte{}, false
	}
	return [6]byte{byte(w2 >> 8), byte(w2), byte(w1 >> 8), byte(w1), byte(w0 >> 8), byte(w0)}, true
}

func (a *ASIC) emitResetTrace(op string) {
	if tr := a.Tracer(); tr.Enabled(soc.TraceReset) {
		ev := soc.TraceEvent{
			Op:     op,
			Target: "rtl8367",
			Detail: "reg=0x1322",
		}
		if a.cpu != nil {
			ev.Cycle = a.cpu.Cycles
			ev.PC = a.cpu.PC
			ev.Bank = a.cpu.RawSFR(mcs51.SFR_PSBANK)
			ev.HasCPU = true
		}
		tr.Emit(soc.TraceReset, ev)
	}
}

func (a *ASIC) execIndirectPHY(ctrl uint16) {
	addrReg := a.Regs[RegIndrectAccessAddr]
	phy := uint8((addrReg & IndrectAccessPHYNumMask) >> 5)
	ocpAddr := ((a.Regs[RegGPHYOCPMSB0] & GPHYOCPMSB0Mask) << 4) |
		((addrReg & IndrectAccessOCP9_6Mask) >> 2) |
		((addrReg & IndrectAccessOCP5_1Mask) << 1)

	if ctrl&IndrectAccessRWBit != 0 {
		a.writePHYOCP(phy, ocpAddr, a.Regs[RegIndrectAccessWriteData])
		return
	}
	a.Regs[RegIndrectAccessReadData] = a.readPHYOCP(phy, ocpAddr)
}

func (a *ASIC) mibWord(idx uint32) uint16 {
	port := idx / MIBPortStride
	off := idx % MIBPortStride
	if port >= mibMaxPorts {
		return 0
	}
	return a.MIB[port][off]
}

func (a *ASIC) resetMIBs(ctrl uint16) {
	if ctrl&MIBCtrl0GlobalResetBit != 0 {
		clear(a.MIB[:])
		return
	}
	for p := range uint8(maxFrontPorts) {
		if (ctrl>>(2+p))&1 != 0 {
			clear(a.MIB[p][:])
		}
	}
	for p := range uint8(mibMaxPorts - maxFrontPorts) {
		if (ctrl>>(13+p))&1 != 0 {
			clear(a.MIB[maxFrontPorts+p][:])
		}
	}
}

func (a *ASIC) addMIB32(port uint8, wordOff int, delta uint32) {
	v := uint32(a.MIB[port][wordOff]) | (uint32(a.MIB[port][wordOff+1]) << 16)
	v += delta
	a.MIB[port][wordOff] = uint16(v)
	a.MIB[port][wordOff+1] = uint16(v >> 16)
}

func (a *ASIC) addMIB64(port uint8, wordOff int, delta uint64) {
	v := uint64(a.MIB[port][wordOff]) |
		(uint64(a.MIB[port][wordOff+1]) << 16) |
		(uint64(a.MIB[port][wordOff+2]) << 32) |
		(uint64(a.MIB[port][wordOff+3]) << 48)
	v += delta
	a.MIB[port][wordOff] = uint16(v)
	a.MIB[port][wordOff+1] = uint16(v >> 16)
	a.MIB[port][wordOff+2] = uint16(v >> 32)
	a.MIB[port][wordOff+3] = uint16(v >> 48)
}

// CountRX updates per-port ingress byte, unicast/multicast/broadcast packet, and RMON size MIB counters.
func (a *ASIC) CountRX(port uint8, frame []byte) {
	if port >= mibMaxPorts || len(frame) < 6 {
		return
	}
	wireLen := uint64(len(frame) + ethFCSLen)
	a.addMIB64(port, MIBOffIfInOctets, wireLen)
	a.addMIB64(port, MIBOffEtherStatsOctets, wireLen)

	da := [6]byte(frame[:6])
	switch {
	case fabric.IsBroadcastMAC(da):
		a.addMIB32(port, MIBOffIfInBroadcastPkts, 1)
	case fabric.IsMulticastMAC(da):
		a.addMIB32(port, MIBOffIfInMulticastPkts, 1)
	default:
		a.addMIB32(port, MIBOffIfInUcastPkts, 1)
	}

	var bucketOff int
	switch {
	case wireLen <= 64:
		bucketOff = MIBOffEtherStatsPkts64
	case wireLen <= 127:
		bucketOff = MIBOffEtherStatsPkts65to127
	case wireLen <= 255:
		bucketOff = MIBOffEtherStatsPkts128to255
	case wireLen <= 511:
		bucketOff = MIBOffEtherStatsPkts256to511
	case wireLen <= 1023:
		bucketOff = MIBOffEtherStatsPkts512to1023
	default:
		bucketOff = MIBOffEtherStatsPkts1024toMax
	}
	a.addMIB32(port, bucketOff, 1)
}

// CountTX updates per-port egress byte and unicast/multicast/broadcast packet MIB counters.
func (a *ASIC) CountTX(port uint8, frame []byte) {
	if port >= mibMaxPorts || len(frame) < 6 {
		return
	}
	a.addMIB64(port, MIBOffIfOutOctets, uint64(len(frame)+ethFCSLen))

	da := [6]byte(frame[:6])
	switch {
	case fabric.IsBroadcastMAC(da):
		a.addMIB32(port, MIBOffIfOutBroadcastPkts, 1)
	case fabric.IsMulticastMAC(da):
		a.addMIB32(port, MIBOffIfOutMulticastPkts, 1)
	default:
		a.addMIB32(port, MIBOffIfOutUcastPkts, 1)
	}
}

// CountRXDrop increments ingress drop MIB counters for port.
func (a *ASIC) CountRXDrop(port uint8) {
	if port >= mibMaxPorts {
		return
	}
	a.addMIB32(port, MIBOffEtherStatsDropEvents, 1)
	a.addMIB32(port, MIBOffDot1dTpPortInDiscards, 1)
}

// CountInDiscard increments dot1dTpPortInDiscards when L2 switching drops an ingress frame.
func (a *ASIC) CountInDiscard(port uint8) {
	if port < mibMaxPorts {
		a.addMIB32(port, MIBOffDot1dTpPortInDiscards, 1)
	}
}

// CountTXDrop increments egress discard MIB counters for port.
func (a *ASIC) CountTXDrop(port uint8) {
	if port >= mibMaxPorts {
		return
	}
	a.addMIB32(port, MIBOffIfOutDiscards, 1)
}

// ReadMIB32 latches the 4-word MIB SRAM block via RegMIBAddress and returns the 32-bit counter at wordOff.
func (a *ASIC) ReadMIB32(port uint8, wordOff int) uint32 {
	mibOff := int(port)*MIBPortStride + wordOff
	a.WriteReg16(RegMIBAddress, uint16(mibOff>>2))
	base := mibOff & 3
	lo := uint32(a.ReadReg16(RegMIBCounter0 + uint16(base)))
	hi := uint32(a.ReadReg16(RegMIBCounter0 + uint16(base+1)))
	return (hi << 16) | lo
}

// ReadMIB64 latches the 4-word MIB SRAM block via RegMIBAddress and returns the 64-bit counter at wordOff.
func (a *ASIC) ReadMIB64(port uint8, wordOff int) uint64 {
	mibOff := int(port)*MIBPortStride + wordOff
	a.WriteReg16(RegMIBAddress, uint16(mibOff>>2))
	var v uint64
	for i := range 4 {
		v |= uint64(a.ReadReg16(RegMIBCounter0+uint16(i))) << (16 * i)
	}
	return v
}

// EX0Pending reports whether an enabled RTL8367 switchcore interrupt is asserting int0_n.
func (a *ASIC) EX0Pending() bool {
	return (a.Regs[RegIntrStatus] & a.Regs[RegIntrCtrl]) != 0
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
	soc.PumpEX0IRQ(cpu, pending, &a.ex0PrevPending, a.tracer.Load(), "rtl8367-link")
}
