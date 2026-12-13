package rtl8367

import (
	"github.com/brennoo/rtl51/pkg/chip/regmap"
	"github.com/brennoo/rtl51/pkg/fabric"
)

// RMARegForIndex maps a 01:80:C2:00:00:xx tail byte (0x00..0x2F) to its RTL8367 RMA control register.
// Indices outside the individually addressable protocols share group representative registers.
func RMARegForIndex(xx uint8) (uint16, bool) {
	var offset uint16
	switch {
	case xx <= 0x03:
		offset = uint16(xx)
	case xx == 0x08, xx == 0x0D, xx == 0x0E:
		offset = uint16(xx)
	case xx <= 0x0F:
		offset = 0x04
	case xx <= 0x12:
		offset = uint16(xx)
	case xx == 0x18, xx == 0x1A:
		offset = uint16(xx)
	case xx <= 0x1F:
		offset = 0x13
	case xx <= 0x21:
		offset = uint16(xx)
	case xx <= 0x2F:
		offset = 0x22
	default:
		return 0, false
	}
	return RegRMACtrl00 + offset, true
}

// MSTI0RegAndShift returns the MSTI 0 control register (0x0A00 or 0x0A01) and 2-bit shift for port.
func MSTI0RegAndShift(port uint8) (uint16, uint8) {
	return RegMSTI0Ctrl0 + uint16(port>>3), (port & 7) * 2
}

// STPState returns port's MSTI 0 state; the CPU port always forwards.
func (a *ASIC) STPState(port uint8) fabric.STPState {
	if port == a.cpuPort {
		return fabric.STPForwarding
	}
	if port >= mibMaxPorts {
		return fabric.STPDisabled
	}
	reg, shift := MSTI0RegAndShift(port)
	return fabric.STPState((a.Regs[reg] >> shift) & 0x3)
}

// SetSTPState configures port's 2-bit MSTI 0 state in RegMSTI0Ctrl0..RegMSTI0Ctrl1.
func (a *ASIC) SetSTPState(port uint8, st fabric.STPState) {
	if port >= mibMaxPorts {
		return
	}
	reg, shift := MSTI0RegAndShift(port)
	a.Regs[reg] = (a.Regs[reg] &^ (0x3 << shift)) | ((uint16(st) & 0x3) << shift)
}

// ForwardingMask returns the bitmask of CPU + front ports currently in STPForwarding state.
func (a *ASIC) ForwardingMask() uint16 {
	m := uint16(1) << a.cpuPort
	for q := range uint8(mibMaxPorts) {
		if (a.frontPortMask>>q)&1 != 0 && a.STPState(q) == fabric.STPForwarding {
			m |= 1 << q
		}
	}
	return m
}

type rmaResult struct {
	matched      bool
	action       fabric.RMAAction
	portIsoLeaky bool
	vlanLeaky    bool
	keepFormat   bool
}

func (a *ASIC) evalRMA(f *fabric.Frame) rmaResult {
	kind, idx := fabric.ClassifyRMA(f.Dst())
	var reg uint16
	switch kind {
	case fabric.RMAReserved:
		if f.Etype == 0x88CC && a.Regs[RegRMALLDPEn]&regmap.RTL8367RMALLDPEnBit != 0 {
			reg = RegRMACtrlLLDP
		} else {
			r, ok := RMARegForIndex(idx)
			if !ok {
				return rmaResult{}
			}
			reg = r
		}
	case fabric.RMACDP:
		reg = RegRMACtrlCDP
	case fabric.RMACSSTP:
		reg = RegRMACtrlCSSTP
	default:
		return rmaResult{}
	}
	val := a.Regs[reg]
	return rmaResult{
		matched:      true,
		action:       fabric.RMAAction((val & regmap.RTL8367RMAOpMask) >> regmap.RTL8367RMAOpShift),
		portIsoLeaky: val&regmap.RTL8367RMAPortIsoLeakyBit != 0,
		vlanLeaky:    val&regmap.RTL8367RMAVLANLeakyBit != 0,
		keepFormat:   val&regmap.RTL8367RMAKeepFormatBit != 0,
	}
}
