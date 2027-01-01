package rtl8367

import (
	"fmt"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func (a *ASIC) initPHYDefaults(phy uint8) {
	if phy < maxFrontPorts {
		a.bmsrLinkLatchedLow |= 1 << phy
	}
	base := uint32(phy) << 16
	a.PHYOCP[base|uint32(OCPMIIBMCR)] = fabric.BMCRANEnable | fabric.BMCRFullDuplex | fabric.BMCRSpeedMSB // 0x1140
	a.PHYOCP[base|uint32(OCPMIIPHYID1)] = 0x001C
	a.PHYOCP[base|uint32(OCPMIIPHYID2)] = 0xC942
	a.PHYOCP[base|uint32(OCPMIIANAR)] = fabric.ANARSpeedMask | fabric.ANARSelector // 0x01E1
	a.PHYOCP[base|uint32(OCPMIIGBCR)] = fabric.GBCR1000Full                        // 0x0200
	a.PHYOCP[base|uint32(OCPPHYStatus)] = 0x0003
}

// AdminEnabledMask returns the bitmask of chip ports that are not administratively disabled.
// The CPU port is always enabled.
func (a *ASIC) AdminEnabledMask() uint16 {
	return (a.frontPortMask | (1 << a.cpuPort)) &^ a.portAdminDisabled
}

// SetPortAttached sets whether an external peer is attached to front chip port p and refreshes link status.
func (a *ASIC) SetPortAttached(port uint8, attached bool) {
	if !a.isValidFrontPort(port) {
		return
	}
	if attached {
		a.attachedMask |= 1 << port
	} else {
		a.attachedMask &^= 1 << port
	}
	a.refreshPortStatus(port)
}

// PortAttachedMask returns the bitmask of physical front chip ports currently attached.
func (a *ASIC) PortAttachedMask() uint16 {
	return a.attachedMask
}

// LinkUpMask returns the bitmask of valid chip ports currently reporting link up,
// always including internal cpuPort.
func (a *ASIC) LinkUpMask() uint16 {
	mask := uint16(1) << a.cpuPort
	for p := range uint8(maxFrontPorts) {
		if (a.frontPortMask>>p)&1 != 0 && a.Regs[RegPort0Status+uint16(p)]&PortStatusLinkBit != 0 {
			mask |= 1 << p
		}
	}
	return mask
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
	return port < 16 && (a.frontPortMask>>port)&1 != 0
}

func (a *ASIC) refreshAllFrontPorts() {
	for p := range uint8(maxFrontPorts) {
		if (a.frontPortMask>>p)&1 != 0 {
			a.refreshPortStatus(p)
		}
	}
}

func (a *ASIC) refreshPortStatus(port uint8) {
	if !a.isValidFrontPort(port) {
		return
	}
	prevUp := a.Regs[RegPort0Status+uint16(port)]&PortStatusLinkBit != 0
	base := uint32(port) << 16
	bmcr := a.PHYOCP[base|uint32(OCPMIIBMCR)]
	anar := a.PHYOCP[base|uint32(OCPMIIANAR)]
	gbcr := a.PHYOCP[base|uint32(OCPMIIGBCR)]

	res := fabric.ResolveCopperLink(fabric.CopperConfig{
		PowerDown:        bmcr&fabric.BMCRPowerDown != 0,
		ForcedMode:       bmcr&fabric.BMCRANEnable == 0,
		ForcedSpeedBits:  bmcr,
		ForcedFullDuplex: bmcr&fabric.BMCRFullDuplex != 0,
		ANAR:             anar,
		GBCR:             gbcr,
		MaxSpeed:         soc.Speed1000M,
		PeerSpeed:        a.portPeerSpeed[port],
	})

	if res.AdminEnabled {
		a.portAdminDisabled &^= 1 << port
	} else {
		a.portAdminDisabled |= 1 << port
	}

	if (a.attachedMask>>port)&1 == 0 || !res.AdminEnabled || !res.LinkOK {
		a.Regs[RegPort0Status+uint16(port)] = 0
		a.bmsrLinkLatchedLow |= 1 << port
		if prevUp {
			a.Regs[RegPortLinkDownInd] |= 1 << port
			a.Regs[RegIntrStatus] |= IntrLinkChangeBit
			if a.Regs[RegLUTCfg]&LUTCfgLinkDownAgeoutBit != 0 {
				a.FlushL2(fabric.FlushFilter{PortMask: 1 << port})
			}
		}
		return
	}
	if !prevUp {
		a.Regs[RegPortLinkUpInd] |= 1 << port
		a.Regs[RegIntrStatus] |= IntrLinkChangeBit
	}

	var status uint16
	switch res.Speed {
	case soc.Speed10M:
		status = PortStatusSpeed10M
	case soc.Speed100M:
		status = PortStatusSpeed100M
	default:
		status = PortStatusSpeed1000M
	}
	status |= PortStatusLinkBit
	if res.FullDuplex {
		status |= PortStatusDuplexBit
	}
	if res.NWay {
		status |= PortStatusNWayBit
	}
	if res.TXPause {
		status |= PortStatusTXPauseBit
	}
	if res.RXPause {
		status |= PortStatusRXPauseBit
	}
	a.Regs[RegPort0Status+uint16(port)] = status
}

func (a *ASIC) decodeDirectPHYAddr(reg uint16) (phy uint8, ocpAddr uint16) {
	phy = uint8((reg & IndrectAccessPHYNumMask) >> 5)
	ocpAddr = ((a.Regs[RegGPHYOCPMSB0] & GPHYOCPMSB0DirectMask) << 10) |
		((reg & IndrectAccessOCP9_6Mask) >> 2) |
		((reg & IndrectAccessOCP5_1Mask) << 1)
	return phy, ocpAddr
}

func (a *ASIC) emitPHYTrace(op string, key uint32, val uint16) {
	tr := a.Tracer()
	if !tr.Enabled(soc.TracePHY) {
		return
	}
	tr.Emit(soc.TracePHY, soc.TraceEvent{
		Op:       op,
		Target:   "ocp",
		Addr:     key,
		HasAddr:  true,
		Value:    uint32(val),
		HasValue: true,
	})
}

func (a *ASIC) setPHYOCP(key uint32, val uint16) {
	if !fabric.SetBoundedMapU32U16(a.PHYOCP, key, val, maxPHYOCPEntries) && a.unsupported != nil {
		soc.ReportUnsupported(a.unsupported, "rtl8367-phy", "phy-ocp-cap", fmt.Sprintf("key=0x%08X", key), a.cpu)
	}
}

func (a *ASIC) setPHYRTCTSRAM(key uint32, val uint16) {
	if !fabric.SetBoundedMapU32U16(a.PHYRTCTSRAM, key, val, maxPHYRTCTSRAMEntries) && a.unsupported != nil {
		soc.ReportUnsupported(a.unsupported, "rtl8367-phy", "phy-rtct-cap", fmt.Sprintf("key=0x%08X", key), a.cpu)
	}
}

func (a *ASIC) readPHYOCP(phy uint8, ocpAddr uint16) uint16 {
	if phy >= maxFrontPorts {
		if a.unsupported != nil {
			soc.ReportUnsupportedKind(a.unsupported, soc.UnsupportedRead, "rtl8367-phy", "phy-out-of-range", fmt.Sprintf("phy=%d ocp=0x%04X", phy, ocpAddr), a.cpu)
		}
		return 0
	}
	key := (uint32(phy) << 16) | uint32(ocpAddr)
	var val uint16
	if ocpAddr == OCPMIIBMSR {
		val = fabric.BMSRCapabilityMask
		if a.isValidFrontPort(phy) {
			st := a.Regs[RegPort0Status+uint16(phy)]
			liveUp := st&PortStatusLinkBit != 0
			if liveUp {
				if st&PortStatusNWayBit != 0 {
					val |= fabric.BMSRANComplete
				}
				// IEEE 802.3 Clause 22 BMSR.2 (Link Status) latches low on link down and clears
				// only after being read while link is live.
				if a.bmsrLinkLatchedLow&(1<<phy) == 0 {
					val |= fabric.BMSRLinkStatus
				}
				a.bmsrLinkLatchedLow &^= 1 << phy
			} else {
				a.bmsrLinkLatchedLow |= 1 << phy
			}
		}
	} else if ocpAddr == OCPRTCTSRAMData {
		sramAddr := a.PHYOCP[(uint32(phy)<<16)|uint32(OCPRTCTSRAMAddr)]
		val = a.PHYRTCTSRAM[(uint32(phy)<<16)|uint32(sramAddr)]
	} else {
		val = a.PHYOCP[key]
	}
	a.emitPHYTrace("read", key, val)
	return val
}

func (a *ASIC) writePHYOCP(phy uint8, ocpAddr, val uint16) {
	if phy >= maxFrontPorts {
		if a.unsupported != nil {
			soc.ReportUnsupported(a.unsupported, "rtl8367-phy", "phy-out-of-range", fmt.Sprintf("phy=%d ocp=0x%04X", phy, ocpAddr), a.cpu)
		}
		return
	}
	key := (uint32(phy) << 16) | uint32(ocpAddr)
	a.emitPHYTrace("write", key, val)

	switch ocpAddr {
	case OCPMIIBMCR:
		if val&fabric.BMCRReset != 0 {
			a.initPHYDefaults(phy)
		} else {
			a.setPHYOCP(key, val&^(fabric.BMCRReset|fabric.BMCRRestartAN))
		}
		a.refreshPortStatus(phy)
	case OCPMIIBMSR:
		// BMSR is read-only per IEEE 802.3.
	case OCPMIIANAR, OCPMIIGBCR:
		a.setPHYOCP(key, val)
		a.refreshPortStatus(phy)
	case OCPPatchCtrl:
		a.setPHYOCP(key, val)
		statusKey := (uint32(phy) << 16) | uint32(OCPPatchStatus)
		if val&OCPPatchReqBit != 0 {
			a.setPHYOCP(statusKey, a.PHYOCP[statusKey]|OCPPatchReadyBit)
		} else {
			a.setPHYOCP(statusKey, a.PHYOCP[statusKey]&^OCPPatchReadyBit)
		}
	case OCPRTCTSRAMData:
		sramAddr := a.PHYOCP[(uint32(phy)<<16)|uint32(OCPRTCTSRAMAddr)]
		a.setPHYRTCTSRAM((uint32(phy)<<16)|uint32(sramAddr), val)
	case OCPRTCTCtrl:
		if val&0x0001 != 0 {
			// Hardware RTCT: mark done (bit 15) and populate 4 pair status/length words at 0x802A/0x802C.
			a.setPHYOCP(key, val|0x8000)
			attached := a.isValidFrontPort(phy) && (a.attachedMask>>phy)&1 != 0
			base := uint32(phy) << 16
			for pair := range uint32(4) {
				if attached {
					a.setPHYRTCTSRAM(base|0x802A+pair*4, 0x0060) // Done | OK
					a.setPHYRTCTSRAM(base|0x802C+pair*4, 0x0000)
				} else {
					a.setPHYRTCTSRAM(base|0x802A+pair*4, 0x0048) // Done | Open
					a.setPHYRTCTSRAM(base|0x802C+pair*4, 0x0021) // ~0.4 m open jack (1.25 cm/LSB)
				}
			}
		} else {
			a.setPHYOCP(key, val)
		}
	default:
		a.setPHYOCP(key, val)
	}
}
