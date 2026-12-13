package rtl8367

import (
	"github.com/brennoo/rtl51/pkg/fabric"
)

// UnknownMCBehavior encodes per-port action for unknown multicast packets not matching an RMA or LUT entry.
type UnknownMCBehavior uint8

const (
	UnknMCFlood          UnknownMCBehavior = 0
	UnknMCDrop           UnknownMCBehavior = 1
	UnknMCTrap           UnknownMCBehavior = 2
	UnknMCDropExcludeRMA UnknownMCBehavior = 3
)

// IGMPPortCtrlReg returns the per-port IGMP control register (0x1C05..0x1C0C for ports 0..7,
// 0x1CB0..0x1CB2 for ports 8..10).
func IGMPPortCtrlReg(port uint8) uint16 {
	if port >= 8 {
		return RegIGMPExtPort0Ctrl + uint16(port-8)
	}
	return RegIGMPPort0Ctrl + uint16(port)
}

// IGMPAction returns port's configured action for proto (defaults to flood/ASIC fallthrough).
func (a *ASIC) IGMPAction(port uint8, proto fabric.IGMPProtocol) fabric.IGMPAction {
	if port >= mibMaxPorts {
		return fabric.IGMPActionFlood
	}
	shift, ok := proto.Shift()
	if !ok {
		return fabric.IGMPActionFlood
	}
	return fabric.IGMPAction((a.Regs[IGMPPortCtrlReg(port)] >> shift) & 0x3)
}

// SetIGMPAction updates port's 2-bit IGMP/MLD protocol action in IGMP_PORTn_CONTROL.
func (a *ASIC) SetIGMPAction(port uint8, proto fabric.IGMPProtocol, act fabric.IGMPAction) {
	if port >= mibMaxPorts {
		return
	}
	shift, ok := proto.Shift()
	if !ok {
		return
	}
	reg := IGMPPortCtrlReg(port)
	a.Regs[reg] = (a.Regs[reg] &^ (0x3 << shift)) | ((uint16(act) & 0x3) << shift)
}

// UnknownMCBehavior returns port's configured behavior for unknown non-RMA multicast frames.
func (a *ASIC) UnknownMCBehavior(port uint8, da [6]byte, etype uint16) UnknownMCBehavior {
	if port >= mibMaxPorts {
		return UnknMCFlood
	}
	var reg uint16
	switch {
	case etype == 0x0800 && fabric.IsIPv4MulticastMAC(da[:]):
		reg = RegUnknIP4MCBehavior0 + uint16(port>>3)
	case etype == 0x86DD && fabric.IsIPv6MulticastMAC(da[:]):
		reg = RegUnknIP6MCBehavior0 + uint16(port>>3)
	case port >= 8:
		reg = RegUnknL2MCBehavior1
	default:
		reg = RegUnknL2MCBehavior0
	}
	shift := 2 * (port & 7)
	return UnknownMCBehavior((a.Regs[reg] >> shift) & 0x3)
}

// FloodMask returns the global flood port mask for the frame's traffic class (broadcast,
// unknown multicast, or unknown unicast).
func (a *ASIC) FloodMask(da [6]byte) uint16 {
	switch {
	case fabric.IsBroadcastMAC(da):
		return a.Regs[RegBCFloodMask] & PortIsolationDefault
	case fabric.IsMulticastMAC(da):
		return a.Regs[RegUnknMCFloodMask] & PortIsolationDefault
	default:
		return a.Regs[RegUnknUCFloodMask] & PortIsolationDefault
	}
}
