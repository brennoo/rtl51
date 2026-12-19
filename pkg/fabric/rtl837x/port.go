package rtl837x

import (
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// PortSpeed is a simulated link partner speed for an attached front port.
// Zero (SpeedAuto) advertises full multi-rate capability up to the port's native maximum.
type PortSpeed = soc.PortSpeed

const (
	SpeedAuto  = soc.SpeedAuto
	Speed10M   = soc.Speed10M
	Speed100M  = soc.Speed100M
	Speed1000M = soc.Speed1000M
	Speed2500M = soc.Speed2500M
	Speed5G    = soc.Speed5G
	Speed10G   = soc.Speed10G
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

// RegSDSModeSel (0x7B20) 5-bit SerDes mode encodings [PROBE].
const (
	sdsMode1000BaseX uint32 = 0x04
	sdsMode100BaseFX uint32 = 0x05
	sdsModeUSXGMII   uint32 = 0x0D
	sdsMode2500BaseX uint32 = 0x16
	sdsMode10GBaseR  uint32 = 0x1A
	sdsModeOff       uint32 = 0x1F
)

func linkSpeedForPeer(s PortSpeed) uint32 {
	switch s {
	case Speed10M:
		return linkSpeed10M
	case Speed100M:
		return linkSpeed100M
	case Speed1000M:
		return linkSpeed1000M
	case Speed2500M:
		return linkSpeed2500M
	case Speed5G:
		return linkSpeed5G
	case Speed10G:
		return linkSpeed10G
	default:
		return linkSpeed2500M
	}
}

func isFrontPort(port uint8) bool { return port < CPUPort }

func (a *ASIC) trunkOf(port uint8) uint16 {
	for g := range uint16(trkGroups) {
		mbr := uint16(a.Regs[RegTrkMbrCtrl+4*g]) & frontPorts
		if mbr>>port&1 != 0 {
			return mbr
		}
	}
	return 0
}

// sdsLanePort maps a switchcore SerDes lane (0 or 1) to its front chip port (3 or 8).
func sdsLanePort(sdsID uint32) uint8 {
	if sdsID&1 == 0 {
		return 3
	}
	return 8
}

// isRTL8372Port3 reports whether port is chip port 3 on an RTL8372/RTL8372N, where the port can
// host either SDS 0 (SFP+) or an external 10GBASE-T PHY.
func (a *ASIC) isRTL8372Port3(port uint8) bool {
	return port == 3 && chip.ModelRTL8372.Matches(a.Regs[RegModelNameInfo])
}

// AdminEnabledMask returns the bitmask of chip ports that are not administratively disabled.
// CPUPort is always enabled.
func (a *ASIC) AdminEnabledMask() uint16 {
	return allPorts &^ a.portAdminDisabled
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
func (a *ASIC) SetPortPeerSpeed(port uint8, speed PortSpeed) {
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
		return 1, smiMask&(1<<8) == 0
	}
	if a.isRTL8372Port3(p) {
		if smiMask&(1<<3) != 0 {
			return 0, false
		}
		sds0Mode := a.Regs[RegSDSModeSel] & 0x1F
		if sds0Mode == sdsModeUSXGMII {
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
	if ChipPortMask(a.Regs[RegModelNameInfo])>>port&1 == 0 {
		a.portAdminDisabled &^= 1 << port
		a.Regs[RegLinksSts] &^= bit | bit<<16
		a.Regs[spdReg] &^= 0xF << shift
		a.Regs[RegLinksDuplex] &^= bit
		a.Regs[RegLinksPause] &^= bit
		a.Regs[RegLinksRXPause] &^= bit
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
}

func (a *ASIC) resolveSDSConfig(port uint8, sdsID uint32) (adminEnabled, linkOK bool, speed uint32, fullDuplex, flowCtrl bool) {
	mode := a.Regs[RegSDSModeSel] & 0x1F
	if sdsID == 1 {
		mode = (a.Regs[RegSDSModeSel] >> 5) & 0x1F
	}
	if mode == sdsModeOff {
		return false, false, 0, false, false
	}

	peer := a.portPeerSpeed[port]
	switch mode {
	case sdsMode100BaseFX:
		speed = linkSpeed100M
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0C00 != 0
	case sdsMode1000BaseX:
		speed = linkSpeed1000M
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0180 != 0
	case sdsMode2500BaseX:
		speed = linkSpeed2500M
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x02<<8)|0x04]&0x0180 != 0
	case sdsMode10GBaseR, 0:
		if peer != SpeedAuto {
			speed = linkSpeedForPeer(peer)
		} else {
			speed = linkSpeed10G
		}
		flowCtrl = a.SDSRegs[(sdsID<<16)|(0x1F<<8)|0x0B]&0x000C != 0
	default:
		if peer != SpeedAuto {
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

	maxSpeed := Speed2500M
	if a.isRTL8372Port3(port) {
		maxSpeed = Speed10G
	}
	return fabric.ResolveCopperLink(fabric.CopperConfig{
		PowerDown:        (phycr|bmcr|pma)&fabric.BMCRPowerDown != 0,
		ForcedMode:       hasAN && anCtrl&fabric.BMCRANEnable == 0,
		ForcedSpeedBits:  pma | bmcr,
		ForcedFullDuplex: bmcr&fabric.BMCRFullDuplex != 0,
		ANAR:             anAdv,
		GBCR:             gbcr,
		MGAdv:            mgAdv,
		MaxSpeed:         maxSpeed,
		DefaultSpeed:     Speed2500M,
		PeerSpeed:        a.portPeerSpeed[port],
	})
}
