package rtl837x

import (
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// RTL8372/RTL8373 RegLinks / RegLinks89 4-bit speed nibbles [PROBE].
const (
	linkSpeed10M   uint32 = 0x0
	linkSpeed100M  uint32 = 0x1
	linkSpeed1000M uint32 = 0x2
	linkSpeed10G   uint32 = 0x4
	linkSpeed2500M uint32 = 0x5
	linkSpeed5G    uint32 = 0x6
)

// RegSDSModeSel (0x7B20) 5-bit SerDes mode/submode encodings and external PHY select bits [PROBE/SDK].
const (
	sdsModeSGMII     uint32 = 0x02
	sdsMode1000BaseX uint32 = 0x04
	sdsMode100BaseFX uint32 = 0x05
	sdsModeUSXGMII   uint32 = 0x0D
	sdsModeHSGMII    uint32 = 0x12
	sdsMode2500BaseX uint32 = 0x16
	sdsMode10GBaseR  uint32 = 0x1A
	sdsModeOff       uint32 = 0x1F

	sdsSubModeUSXGMII uint32 = 0x00
	sdsSubModeQXGMII  uint32 = 0x02

	sdsModeMask      uint32 = 0x1F
	sds1ModeShift           = 5
	sds0SubModeShift        = 10
	sds1SubModeShift        = 16
	sds0ExtPHYBit    uint32 = 1 << 21
	sds1ExtPHYBit    uint32 = 1 << 22
)

// SerDes indirect register pages, offsets, and status/power-down bit definitions [SDK/SILICON].
const (
	sds1GStatusPage   uint32 = 0x01
	sds1GStatusReg    uint32 = 0x1D
	sds1GSyncOK       uint16 = 1 << 0
	sds1GLinkOK       uint16 = 1 << 4
	sds1GSigOK        uint16 = 1 << 8
	sds1GLinkUpVal    uint16 = sds1GSyncOK | sds1GLinkOK | sds1GSigOK
	sds10GStatusPage  uint32 = 0x05
	sds10GStatusReg   uint32 = 0x00
	sds10GSyncOK      uint16 = 1 << 0
	sds10GLinkOK      uint16 = 1 << 12
	sds10GLinkUpVal   uint16 = sds10GSyncOK | sds10GLinkOK
	sdsSigStatusPage  uint32 = 0x1F
	sdsSigStatusReg   uint32 = 0x15
	sdsSigNSQ         uint16 = 1 << 6
	sdsSigRXIdle      uint16 = 1 << 7
	sdsPowerCtrlPage  uint32 = 0x20
	sdsPowerCtrlReg   uint32 = 0x00
	sdsForceRXEnBit   uint16 = 1 << 4
	sdsForceRXValBit  uint16 = 1 << 5
	sdsForcePDEnBit   uint16 = 1 << 6
	sdsForcePDValBit  uint16 = 1 << 7
	sdsForceClkEnBit  uint16 = 1 << 10
	sdsForceClkValBit uint16 = 1 << 11
)

// Clause 45 / OCP PHY IDs and PHYSR (0xA434) bit encodings [SILICON/SDK].
const (
	phyOUIRealtek uint16 = 0x001C
	phyIDInternal uint16 = 0xC849
	phyIDRTL8221B uint16 = 0xC848

	phyRegPHYSR      uint32 = 0xA434
	physrLinkBit     uint16 = 1 << 2
	physrDuplexBit   uint16 = 1 << 3
	physrSpeedLShift        = 4
	physrTXPauseBit  uint16 = 1 << 6
	physrRXPauseBit  uint16 = 1 << 7
	physrSpeedHShift        = 9

	// RTL8224 PHY identity probed by RTLPlayground (phy_config_8224 in rtl837x_phy.c).
	rtl8224PHYAddr            = 0      // RTL8224_PHY_ID
	rtl8224DevChipID          = 30     // MMD 30 (vendor-specific)
	rtl8224RegChipIDLo        = 0x0004 // RTL837X_REG_CHIP_ID low half (UNCERTAIN, left at 0)
	rtl8224RegChipIDHi        = 0x0005 // RTL837X_REG_CHIP_ID upper half (0x8224)
	rtl8224ChipID      uint16 = 0x8224
)

func linkSpeedForPeer(s soc.PortSpeed) uint32 {
	switch s {
	case soc.Speed10M:
		return linkSpeed10M
	case soc.Speed100M:
		return linkSpeed100M
	case soc.Speed1000M:
		return linkSpeed1000M
	case soc.Speed2500M:
		return linkSpeed2500M
	case soc.Speed5G:
		return linkSpeed5G
	case soc.Speed10G:
		return linkSpeed10G
	default:
		return linkSpeed2500M
	}
}

func isFrontPort(port uint8) bool { return port < CPUPort }

func (a *ASIC) lagGroups() [trkGroups]fabric.LAGGroup {
	var groups [trkGroups]fabric.LAGGroup
	for g := range uint16(trkGroups) {
		groups[g] = fabric.LAGGroup{
			Members: uint16(a.Regs[RegTrkMbrCtrl+4*g]) & frontPorts,
			HashSel: uint8(a.Regs[RegTrkHashCtrl+4*g] & 0x7F),
		}
	}
	return groups
}

func (a *ASIC) trunkOf(port uint8) uint16 {
	groups := a.lagGroups()
	return fabric.TrunkOf(groups[:], port)
}

// sdsLanePort maps a switchcore SerDes lane (0 or 1) to its front chip port (3 or 8).
func sdsLanePort(sdsID uint32) uint8 {
	if sdsID&1 == 0 {
		return 3
	}
	return 8
}

// portToSDSLane maps front chip port 3 or 8 to its switchcore SerDes lane (0 or 1).
func portToSDSLane(port uint8) (uint32, bool) {
	switch port {
	case 3:
		return 0, true
	case 8:
		return 1, true
	default:
		return 0, false
	}
}

// hasExtRTL8221B reports whether RegSDSModeSel selects an external RTL8221B PHY on port 3 or 8.
func (a *ASIC) hasExtRTL8221B(port uint8) bool {
	switch port {
	case 3:
		return a.Regs[RegSDSModeSel]&sds0ExtPHYBit != 0
	case 8:
		return a.Regs[RegSDSModeSel]&sds1ExtPHYBit != 0
	default:
		return false
	}
}

// copperPortSDSLane reports the SerDes lane backing a copper port (external RTL8221B or RTL8372
// port 3 USXGMII 10GBASE-T), returning false for legacy SMI-direct copper ports.
func (a *ASIC) copperPortSDSLane(port uint8) (uint32, bool) {
	if a.hasExtRTL8221B(port) {
		return portToSDSLane(port)
	}
	if a.isRTL8372Port3(port) && a.Regs[RegSMIPortMask]&(1<<3) == 0 {
		mode, submode := a.sdsModeAndSubMode(0)
		if mode == sdsModeUSXGMII && submode != sdsSubModeQXGMII {
			return 0, true
		}
	}
	return 0, false
}

func (a *ASIC) sdsModeAndSubMode(sdsID uint32) (mode, submode uint32) {
	v := a.Regs[RegSDSModeSel]
	if sdsID&1 == 1 {
		return (v >> sds1ModeShift) & sdsModeMask, (v >> sds1SubModeShift) & sdsModeMask
	}
	return v & sdsModeMask, (v >> sds0SubModeShift) & sdsModeMask
}

func sdsForcedPowerDown(p20r0 uint16) bool {
	if p20r0&sdsForceRXEnBit != 0 && p20r0&sdsForceRXValBit == 0 {
		return true
	}
	if p20r0&sdsForcePDEnBit != 0 && p20r0&sdsForcePDValBit != 0 {
		return true
	}
	return p20r0&sdsForceClkEnBit != 0 && p20r0&sdsForceClkValBit == 0
}

func (a *ASIC) sdsLaneUp(sdsID uint32) bool {
	port := sdsLanePort(sdsID)
	if a.Regs[RegLinksSts]&(uint32(1)<<port) == 0 {
		return false
	}
	if mode, _ := a.sdsModeAndSubMode(sdsID); mode == sdsModeOff {
		return false
	}
	return !sdsForcedPowerDown(a.SDSRegs[(sdsID<<16)|(sdsPowerCtrlPage<<8)|sdsPowerCtrlReg])
}

func sdsModeIs1G(mode uint32) bool {
	switch mode {
	case sdsModeSGMII, sdsMode1000BaseX, sdsMode100BaseFX, sdsModeHSGMII, sdsMode2500BaseX:
		return true
	default:
		return false
	}
}

func (a *ASIC) syncSDSStatus(sdsID uint32) {
	base := (sdsID & 1) << 16
	var stat1G, stat10G uint16
	statSig := sdsSigRXIdle
	if a.sdsLaneUp(sdsID) {
		statSig = sdsSigNSQ
		if mode, _ := a.sdsModeAndSubMode(sdsID); sdsModeIs1G(mode) {
			stat1G = sds1GLinkUpVal
		} else {
			stat10G = sds10GLinkUpVal
		}
	}
	a.SDSRegs[base|(sds1GStatusPage<<8)|sds1GStatusReg] = stat1G
	a.SDSRegs[base|(sds10GStatusPage<<8)|sds10GStatusReg] = stat10G
	a.SDSRegs[base|(sdsSigStatusPage<<8)|sdsSigStatusReg] = statSig
}

// synthesizePHYSR synthesizes Clause 45 dev 31 reg 0xA434 (PHYSR) from live copper link state.
func (a *ASIC) synthesizePHYSR(phyID uint32) uint16 {
	if phyID >= CPUPort || ChipPortMask(a.chipID)>>phyID&1 == 0 {
		return 0
	}
	port := uint8(phyID)
	if _, isSDS := a.portSDSID(port); isSDS || !a.portAttached[port] {
		return 0
	}
	res := a.resolveCopperConfig(port)
	if !res.AdminEnabled || !res.LinkOK {
		return 0
	}
	spd := linkSpeedForPeer(res.Speed)
	val := physrLinkBit | uint16((spd&0x3)<<physrSpeedLShift) | uint16(((spd>>2)&0x3)<<physrSpeedHShift)
	if res.FullDuplex {
		val |= physrDuplexBit
		if res.TXPause {
			val |= physrTXPauseBit
		}
		if res.RXPause {
			val |= physrRXPauseBit
		}
	}
	return val
}

// isRTL8372Port3 reports whether port is chip port 3 on an RTL8372/RTL8372N, where the port can
// host either SDS 0 (SFP+) or an external 10GBASE-T PHY.
func (a *ASIC) isRTL8372Port3(port uint8) bool {
	return port == 3 && chip.ModelRTL8372.Matches(a.chipID)
}

// AdminEnabledMask returns the bitmask of valid chip ports that are not administratively disabled.
// CPUPort is always enabled.
func (a *ASIC) AdminEnabledMask() uint16 {
	return ChipPortMask(a.chipID) &^ a.portAdminDisabled
}

// PortAttachedMask returns the bitmask of valid front chip ports currently attached.
func (a *ASIC) PortAttachedMask() uint16 {
	valid := FrontPortMask(a.chipID)
	var mask uint16
	for p := range uint8(CPUPort) {
		if a.portAttached[p] && (valid>>p)&1 != 0 {
			mask |= 1 << p
		}
	}
	return mask
}

// LinkUpMask returns the bitmask of valid chip ports currently reporting link up,
// always including internal CPUPort.
func (a *ASIC) LinkUpMask() uint16 {
	return (uint16(a.Regs[RegLinksSts]) & ChipPortMask(a.chipID)) | cpuMask
}

// SetPortAttached marks front chip port p as physically attached or detached and refreshes its
// link status registers. Absent chip ports and CPUPort are ignored.
func (a *ASIC) SetPortAttached(port uint8, attached bool) {
	if !isFrontPort(port) {
		return
	}
	a.portAttached[port] = attached
	a.refreshPortStatus(port)
}

// SetPortPeerSpeed configures the simulated link partner speed for front chip port p and
// refreshes its link status registers.
func (a *ASIC) SetPortPeerSpeed(port uint8, speed soc.PortSpeed) {
	if !isFrontPort(port) {
		return
	}
	a.portPeerSpeed[port] = speed
	a.refreshPortStatus(port)
}

// refreshSDSLane recomputes status registers for the front chip port driven by SerDes lane sdsID.
func (a *ASIC) refreshSDSLane(sdsID uint32) {
	a.refreshPortStatus(sdsLanePort(sdsID))
}

// refreshAllFrontPorts recomputes status registers for every front chip port 0..8.
func (a *ASIC) refreshAllFrontPorts() {
	for p := range uint8(CPUPort) {
		a.refreshPortStatus(p)
	}
}

// portSDSID reports whether front chip port p is driven directly by an SFP SerDes (SDS 0 or SDS 1)
// rather than a Clause 45 copper PHY.
func (a *ASIC) portSDSID(p uint8) (uint32, bool) {
	smiMask := a.Regs[RegSMIPortMask]
	if p == 8 {
		return 1, smiMask&(1<<8) == 0 && !a.hasExtRTL8221B(8)
	}
	if a.isRTL8372Port3(p) {
		if smiMask&(1<<3) != 0 || a.hasExtRTL8221B(3) {
			return 0, false
		}
		sds0Mode, sds0SubMode := a.sdsModeAndSubMode(0)
		if sds0Mode == sdsModeUSXGMII && sds0SubMode != sdsSubModeQXGMII {
			return 0, false
		}
		if smiMask != 0 {
			return 0, true
		}
		return 0, sds0Mode != 0
	}
	return 0, false
}

// refreshPortStatus updates RegLinksSts, RegLinks/RegLinks89, RegLinksDuplex, RegLinksPause,
// RegLinksRXPause, and portAdminDisabled for front chip port p from its attachment state, simulated
// peer speed, and firmware-programmed PHY/SerDes configuration.
func (a *ASIC) refreshPortStatus(port uint8) {
	if !isFrontPort(port) {
		return
	}
	bit := uint32(1) << port
	spdReg, shift := RegLinks, 4*uint32(port)
	if port >= 8 {
		spdReg, shift = RegLinks89, 4*uint32(port-8)
	}

	// Absent chip ports (0..2 on RTL8372) never report link up.
	if ChipPortMask(a.chipID)>>port&1 == 0 {
		a.portAdminDisabled &^= 1 << port
		a.Regs[RegLinksSts] &^= bit | bit<<16
		a.Regs[spdReg] &^= 0xF << shift
		a.Regs[RegLinksDuplex] &^= bit
		a.Regs[RegLinksPause] &^= bit
		a.Regs[RegLinksRXPause] &^= bit
		if sdsID, ok := portToSDSLane(port); ok {
			a.syncSDSStatus(sdsID)
		}
		return
	}

	var adminEnabled, linkOK, fullDuplex, txPause, rxPause bool
	var speed uint32
	if sdsID, isSDS := a.portSDSID(port); isSDS {
		var flowCtrl bool
		adminEnabled, linkOK, speed, fullDuplex, flowCtrl = a.resolveSDSConfig(port, sdsID)
		txPause, rxPause = flowCtrl, flowCtrl
	} else {
		res := a.resolveCopperConfig(port)
		adminEnabled, linkOK, fullDuplex = res.AdminEnabled, res.LinkOK, res.FullDuplex
		txPause, rxPause = res.TXPause, res.RXPause
		if linkOK {
			speed = linkSpeedForPeer(res.Speed)
		}
	}

	if adminEnabled {
		a.portAdminDisabled &^= 1 << port
	} else {
		a.portAdminDisabled |= 1 << port
	}

	prevUp := (a.Regs[RegLinksSts] & bit) != 0
	nextUp := a.portAttached[port] && adminEnabled && linkOK
	if nextUp != prevUp {
		a.Regs[RegIntrLinkSts] |= bit
	}

	a.Regs[spdReg] &^= 0xF << shift
	if nextUp {
		a.Regs[RegLinksSts] |= bit | bit<<16
		a.Regs[spdReg] |= speed << shift
		if fullDuplex {
			a.Regs[RegLinksDuplex] |= bit
		} else {
			a.Regs[RegLinksDuplex] &^= bit
		}
		a.Regs[RegLinksPause] &^= bit
		a.Regs[RegLinksRXPause] &^= bit
		if fullDuplex {
			if txPause {
				a.Regs[RegLinksPause] |= bit
			}
			if rxPause {
				a.Regs[RegLinksRXPause] |= bit
			}
		}
	} else {
		a.Regs[RegLinksSts] &^= bit | bit<<16
		a.Regs[RegLinksDuplex] &^= bit
		a.Regs[RegLinksPause] &^= bit
		a.Regs[RegLinksRXPause] &^= bit
		if prevUp {
			a.flushLinkDownPort(port)
		}
	}
	if sdsID, ok := portToSDSLane(port); ok {
		a.syncSDSStatus(sdsID)
	}
}

func (a *ASIC) resolveSDSConfig(port uint8, sdsID uint32) (adminEnabled, linkOK bool, speed uint32, fullDuplex, flowCtrl bool) {
	mode, submode := a.sdsModeAndSubMode(sdsID)
	if mode == sdsModeOff || sdsForcedPowerDown(a.SDSRegs[(sdsID<<16)|(sdsPowerCtrlPage<<8)|sdsPowerCtrlReg]) {
		return false, false, 0, false, false
	}

	peer := a.portPeerSpeed[port]
	switch mode {
	case sdsMode100BaseFX:
		speed = linkSpeed100M
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0C00 != 0
	case sdsModeSGMII:
		if peer != soc.SpeedAuto {
			speed = linkSpeedForPeer(min(peer, soc.Speed1000M))
		} else {
			speed = linkSpeed1000M
		}
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0180 != 0
	case sdsMode1000BaseX:
		speed = linkSpeed1000M
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0180 != 0
	case sdsModeHSGMII:
		speed = linkSpeed2500M
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0180 != 0
	case sdsMode2500BaseX:
		speed = linkSpeed2500M
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0180 != 0
	case sdsModeUSXGMII:
		if submode == sdsSubModeQXGMII {
			if peer != soc.SpeedAuto {
				speed = linkSpeedForPeer(min(peer, soc.Speed2500M))
			} else {
				speed = linkSpeed2500M
			}
		} else if peer != soc.SpeedAuto {
			speed = linkSpeedForPeer(peer)
		} else {
			speed = linkSpeed10G
		}
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x1F<<8)|0x0B]&0x000C != 0
	case sdsMode10GBaseR, 0:
		if peer != soc.SpeedAuto {
			speed = linkSpeedForPeer(peer)
		} else {
			speed = linkSpeed10G
		}
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x1F<<8)|0x0B]&0x000C != 0
	default:
		if peer != soc.SpeedAuto {
			speed = linkSpeedForPeer(peer)
		} else {
			speed = linkSpeed10G
		}
	}
	return true, true, speed, true, flowCtrl
}

func (a *ASIC) resolveCopperConfig(port uint8) fabric.LinkResult {
	phy := uint32(port)
	phycr := a.PHYRegs[(phy<<24)|(31<<16)|0xA610]
	bmcr := a.PHYRegs[(phy<<24)|(31<<16)|0xA400]
	gbcr := a.PHYRegs[(phy<<24)|(31<<16)|0xA412]
	pma := a.PHYRegs[(phy<<24)|(1<<16)|0x0000]
	anCtrl, hasAN := a.PHYRegs[(phy<<24)|(7<<16)|0x0000]
	anAdv := a.PHYRegs[(phy<<24)|(7<<16)|0x0010]
	mgAdv := a.PHYRegs[(phy<<24)|(7<<16)|0x0020]

	var sdsPowerDown bool
	if sdsID, ok := a.copperPortSDSLane(port); ok {
		sdsPowerDown = sdsForcedPowerDown(a.SDSRegs[(sdsID<<16)|(sdsPowerCtrlPage<<8)|sdsPowerCtrlReg])
	}

	maxSpeed := soc.Speed2500M
	if a.isRTL8372Port3(port) && !a.hasExtRTL8221B(port) {
		maxSpeed = soc.Speed10G
	}
	return fabric.ResolveCopperLink(fabric.CopperConfig{
		PowerDown:        (phycr|bmcr|pma)&fabric.BMCRPowerDown != 0 || sdsPowerDown,
		ForcedMode:       hasAN && anCtrl&fabric.BMCRANEnable == 0,
		ForcedSpeedBits:  pma | bmcr,
		ForcedFullDuplex: bmcr&fabric.BMCRFullDuplex != 0,
		ANAR:             anAdv,
		GBCR:             gbcr,
		MGAdv:            mgAdv,
		MaxSpeed:         maxSpeed,
		DefaultSpeed:     soc.Speed2500M,
		PeerSpeed:        a.portPeerSpeed[port],
	})
}
