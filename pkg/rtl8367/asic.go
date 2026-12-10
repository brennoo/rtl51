package rtl8367

import (
	"sync/atomic"

	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/soc"
)

var _ soc.RegBackend16 = (*ASIC)(nil)

// Silicon chip identifiers and versions for the RTL8367C / RTL8370B family.
const (
	ChipIDRTL8367C uint16 = 0x6367 // 5 UTP ports (0..4), CPU port 7
	ChipIDRTL8370B uint16 = 0x6368 // 8 UTP ports (0..7), CPU port 10
	ChipVerDefault uint16 = 0x0020
)

// NumChipPortsForChip returns the total number of chip ports (UTP + CPU) for chipID.
func NumChipPortsForChip(chipID uint16) uint8 {
	if chipID == ChipIDRTL8367C {
		return 8
	}
	return 11
}

// CPUPortForChip returns the switchcore chip port wired to the DW8051 NIC for chipID.
func CPUPortForChip(chipID uint16) uint8 {
	if chipID == ChipIDRTL8367C {
		return 7
	}
	return 10
}

// FrontPortMask returns the bitmask of physical front-panel chip ports for chipID.
func FrontPortMask(chipID uint16) uint16 {
	if chipID == ChipIDRTL8367C {
		return 0x001F
	}
	return 0x00FF
}

// Core switchcore 16-bit register addresses and field definitions.
const (
	RegChipID                 uint16 = 0x1300
	RegChipVer                uint16 = 0x1301
	RegChipReset              uint16 = 0x1322
	RegDW8051Rdy              uint16 = 0x1336
	RegPort0Status            uint16 = 0x1352 // PORT0_STATUS + port
	RegMagicID                uint16 = 0x13C2
	RegGPHYOCPMSB0            uint16 = 0x1D15 // CPU_OCPADR[15:10] in bits [11:6]
	RegIndrectAccessCtrl      uint16 = 0x1F00
	RegIndrectAccessStatus    uint16 = 0x1F01
	RegIndrectAccessAddr      uint16 = 0x1F02
	RegIndrectAccessWriteData uint16 = 0x1F03
	RegIndrectAccessReadData  uint16 = 0x1F04
)

// RegChipReset (0x1322) self-clearing software reset bits.
const (
	ChipResetBit   uint16 = 1 << 0 // full chip reset
	SwitchResetBit uint16 = 1 << 1 // switchcore reset without rebooting DW8051
	DW8051ResetBit uint16 = 1 << 4 // DW8051_RST_MASK
)

// RegDW8051Rdy (0x1336) clock strap default and unlock key (0x13C2).
const (
	DW8051RdyDefault uint16 = 0x0041 // (val>>4)&7 == 4 -> 62.5 MHz
	MagicIDUnlock    uint16 = 0x0249 // RTL8367C_REG_MAGIC_ID unlock value
	clocksPerCycle          = 4      // DW8051 fixed 4-clock instruction cycle
)

// RegPort0Status (0x1352 + port) link status fields.
const (
	PortStatusSpeedMask  uint16 = 0x0003 // 0=10M, 1=100M, 2=1G
	PortStatusDuplexBit  uint16 = 1 << 2
	PortStatusNWayBit    uint16 = 1 << 3
	PortStatusLinkBit    uint16 = 1 << 4
	PortStatusTXPauseBit uint16 = 1 << 5
	PortStatusRXPauseBit uint16 = 1 << 6
)

// GPHY indirect OCP bridge (0x1D15, 0x1F00..0x1F04) and key GPHY OCP registers.
const (
	GPHYOCPMSB0Mask    uint16 = 0x0FC0 // bits [11:6] hold OCP addr [15:10]
	GPHYOCPMSB0Default uint16 = 0x0A40 // default prefix 0xA400

	IndrectAccessCmdBit     uint16 = 1 << 0
	IndrectAccessRWBit      uint16 = 1 << 1 // 1=write, 0=read
	IndrectAccessPHYBase    uint16 = 0x2000
	IndrectAccessOCP9_6Mask uint16 = 0x0F00
	IndrectAccessPHYNumMask uint16 = 0x00E0
	IndrectAccessOCP5_1Mask uint16 = 0x001F

	OCPMIIPHYID1 uint16 = 0xA404 // MII PHYID1 (0x001C)
	OCPMIIPHYID2 uint16 = 0xA406 // MII PHYID2 (0xC942)
	OCPPHYStatus uint16 = 0xA420 // PHY status (3 = LAN_ON)

	OCPPatchStatus   uint16 = 0xB800
	OCPPatchReadyBit uint16 = 1 << 6 // 0x0040
	OCPPatchCtrl     uint16 = 0xB820
	OCPPatchReqBit   uint16 = 1 << 4 // 0x0010
)

// SystemClockHzFromStrap decodes the DW8051 clock frequency in Hz from RegDW8051Rdy (0x1336).
func SystemClockHzFromStrap(reg1336 uint16) uint64 {
	switch (reg1336 >> 4) & 0x7 {
	case 1:
		return 125_000_000
	case 2:
		return 100_000_000
	case 4:
		return 62_500_000
	case 6:
		return 200_000_000
	default:
		return 20_800_000
	}
}

// CyclesPerSecondFromStrap converts the RegDW8051Rdy (0x1336) strap value to DW8051 instruction cycles/s.
func CyclesPerSecondFromStrap(reg1336 uint16) uint64 {
	return SystemClockHzFromStrap(reg1336) / clocksPerCycle
}

// ASIC models the RTL8367C / RTL8370B 16-bit switchcore register file and indirect GPHY OCP bridge.
type ASIC struct {
	chipID uint16

	Regs   [0x10000]uint16
	PHYOCP map[uint32]uint16 // key: (phy << 16) | ocpAddr

	portAttached    [11]bool
	portPeerSpeed   [11]soc.PortSpeed
	cyclesPerSecond atomic.Uint64

	OnRegRead     func(reg uint16) (uint16, bool)
	OnRegWrite    func(reg uint16, val uint16)
	OnSwitchReset func()
	OnSoftReset   func()
}

// NewASIC initializes a 16-bit switchcore ASIC for chipID, normalizing unrecognized IDs to ChipIDRTL8370B.
func NewASIC(chipID uint16) *ASIC {
	if chipID != ChipIDRTL8367C {
		chipID = ChipIDRTL8370B
	}
	a := &ASIC{
		chipID: chipID,
		PHYOCP: make(map[uint32]uint16),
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
	clear(a.PHYOCP)
	a.initDefaults()
	a.refreshAllFrontPorts()
}

func (a *ASIC) initDefaults() {
	a.Regs[RegDW8051Rdy] = DW8051RdyDefault
	a.cyclesPerSecond.Store(CyclesPerSecondFromStrap(DW8051RdyDefault))
	a.Regs[RegGPHYOCPMSB0] = GPHYOCPMSB0Default

	cpuPort := CPUPortForChip(a.chipID)
	a.Regs[RegPort0Status+uint16(cpuPort)] = 2 | PortStatusDuplexBit | PortStatusLinkBit

	for phy := range uint32(8) {
		a.PHYOCP[(phy<<16)|uint32(OCPMIIPHYID1)] = 0x001C
		a.PHYOCP[(phy<<16)|uint32(OCPMIIPHYID2)] = 0xC942
		a.PHYOCP[(phy<<16)|uint32(OCPPHYStatus)] = 0x0003
	}
}

// AttachSFRs wires the split 16-bit indirect switchcore SFR bus (0xA0..0xA7) onto cpu.
func (a *ASIC) AttachSFRs(cpu *mcs51.CPU) {
	soc.AttachSplitRegBus16(cpu, a)
}

// SetPortAttached sets whether an external peer is attached to front chip port p and refreshes link status.
func (a *ASIC) SetPortAttached(port uint8, attached bool) {
	if !a.isValidFrontPort(port) {
		return
	}
	a.portAttached[port] = attached
	a.refreshPortStatus(port)
}

// SetPortPeerSpeed configures the simulated link partner speed for front chip port p.
func (a *ASIC) SetPortPeerSpeed(port uint8, speed soc.PortSpeed) {
	if !a.isValidFrontPort(port) {
		return
	}
	a.portPeerSpeed[port] = speed
	a.refreshPortStatus(port)
}

func (a *ASIC) isValidFrontPort(port uint8) bool {
	return port < 16 && (FrontPortMask(a.chipID)>>port)&1 != 0
}

func (a *ASIC) refreshAllFrontPorts() {
	mask := FrontPortMask(a.chipID)
	for p := range uint8(8) {
		if (mask>>p)&1 != 0 {
			a.refreshPortStatus(p)
		}
	}
}

func (a *ASIC) refreshPortStatus(port uint8) {
	if !a.portAttached[port] {
		a.Regs[RegPort0Status+uint16(port)] = 0
		return
	}
	var speedCode uint16
	switch a.portPeerSpeed[port] {
	case soc.Speed10M:
		speedCode = 0
	case soc.Speed100M:
		speedCode = 1
	default:
		speedCode = 2 // 1000M max UTP speed
	}
	a.Regs[RegPort0Status+uint16(port)] = speedCode | PortStatusDuplexBit | PortStatusNWayBit | PortStatusLinkBit
}

// ReadReg16 reads a 16-bit switchcore register.
func (a *ASIC) ReadReg16(reg uint16) uint16 {
	if a.OnRegRead != nil {
		if v, ok := a.OnRegRead(reg); ok {
			return v
		}
	}
	switch reg {
	case RegChipID:
		if a.Regs[RegMagicID] == MagicIDUnlock {
			return a.chipID
		}
	case RegChipVer:
		if a.Regs[RegMagicID] == MagicIDUnlock {
			return ChipVerDefault
		}
	case RegIndrectAccessStatus:
		return 0
	}
	return a.Regs[reg]
}

// WriteReg16 writes a 16-bit switchcore register and runs reset/clock/OCP handlers.
func (a *ASIC) WriteReg16(reg uint16, val uint16) {
	switch reg {
	case RegChipReset:
		a.Regs[RegChipReset] = val &^ (ChipResetBit | SwitchResetBit | DW8051ResetBit)
		if val&(ChipResetBit|DW8051ResetBit) != 0 {
			if a.OnSoftReset != nil {
				a.OnSoftReset()
			} else {
				a.Reset()
			}
			return
		}
		if val&SwitchResetBit != 0 && a.OnSwitchReset != nil {
			a.OnSwitchReset()
		}
	case RegDW8051Rdy:
		a.Regs[RegDW8051Rdy] = val
		a.cyclesPerSecond.Store(CyclesPerSecondFromStrap(val))
	case RegIndrectAccessCtrl:
		if val&IndrectAccessCmdBit != 0 {
			a.Regs[RegIndrectAccessCtrl] = 0
			a.Regs[RegIndrectAccessStatus] = 0
			a.execIndirectPHY(val)
		} else {
			a.Regs[RegIndrectAccessCtrl] = val
		}
	default:
		a.Regs[reg] = val
	}

	if a.OnRegWrite != nil {
		a.OnRegWrite(reg, val)
	}
}

func (a *ASIC) execIndirectPHY(ctrl uint16) {
	addrReg := a.Regs[RegIndrectAccessAddr]
	phy := uint8((addrReg & IndrectAccessPHYNumMask) >> 5)
	ocpAddr := ((a.Regs[RegGPHYOCPMSB0] & GPHYOCPMSB0Mask) << 4) |
		((addrReg & IndrectAccessOCP9_6Mask) >> 2) |
		((addrReg & IndrectAccessOCP5_1Mask) << 1)
	key := (uint32(phy) << 16) | uint32(ocpAddr)

	if ctrl&IndrectAccessRWBit != 0 {
		wdata := a.Regs[RegIndrectAccessWriteData]
		a.PHYOCP[key] = wdata
		if ocpAddr == OCPPatchCtrl {
			statusKey := (uint32(phy) << 16) | uint32(OCPPatchStatus)
			if wdata&OCPPatchReqBit != 0 {
				a.PHYOCP[statusKey] |= OCPPatchReadyBit
			} else {
				a.PHYOCP[statusKey] &^= OCPPatchReadyBit
			}
		}
		return
	}
	a.Regs[RegIndrectAccessReadData] = a.PHYOCP[key]
}
