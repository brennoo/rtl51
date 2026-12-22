package rtl8367

import (
	"fmt"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// EncodeCVLAN packs member mask, untag mask, FID/MSTI, and IVL flag into 4 16-bit CVLAN table words.
func EncodeCVLAN(mbr, untag uint16, fid uint8, ivl bool) [4]uint16 {
	var w [4]uint16
	w[0] = (mbr & 0x00FF) | ((untag & 0x00FF) << 8)
	w[1] = uint16(fid & 0x0F)
	if ivl {
		w[1] |= CVLANIVLBit
	}
	w[2] = ((mbr >> 8) & 0x0007) | (((untag >> 8) & 0x0007) << 3)
	return w
}

// DecodeCVLAN unpacks 4 16-bit CVLAN table words into member mask, untag mask, FID/MSTI, and IVL flag.
func DecodeCVLAN(w [4]uint16) (mbr, untag uint16, fid uint8, ivl bool) {
	mbr = (w[0] & 0x00FF) | ((w[2] & 0x0007) << 8)
	untag = ((w[0] >> 8) & 0x00FF) | (((w[2] >> 3) & 0x0007) << 8)
	fid = uint8(w[1] & 0x0F)
	ivl = w[1]&CVLANIVLBit != 0
	return mbr, untag, fid, ivl
}

// CVLANEntry returns the decoded 4K CVLAN entry for 12-bit vid.
func (a *ASIC) CVLANEntry(vid uint16) (mbr, untag uint16, fid uint8, ivl bool) {
	return DecodeCVLAN(a.CVLAN[vid&0x0FFF])
}

// VLANEnabled reports whether 802.1Q VLAN filtering/tagging is enabled in RegVLANCtrl (0x07A8 bit 0).
func (a *ASIC) VLANEnabled() bool {
	return a.Regs[RegVLANCtrl]&VLANCtrlEnableBit != 0
}

// PortPVID returns the 12-bit default VLAN ID configured for chip port via RegVLANPVIDCtrl0..5
// and the 32-entry VLAN Member Configuration table (0x0728..0x07A7).
func (a *ASIC) PortPVID(port uint8) uint16 {
	if port >= mibMaxPorts {
		return 0
	}
	idx := (a.Regs[RegVLANPVIDCtrl0+uint16(port>>1)] >> (8 * (port & 1))) & 0x1F
	return a.Regs[RegVLANMemberCfgBase+4*idx+3] & 0x0FFF
}

// PortAcceptFrameType returns the 802.1Q ingress accepted frame type configured for chip port.
func (a *ASIC) PortAcceptFrameType(port uint8) fabric.AcceptFrameType {
	if port >= mibMaxPorts {
		return fabric.AcceptAll
	}
	raw := a.Regs[RegVLANAcceptFrameType0+uint16(port>>3)] >> (2 * (port & 7))
	return fabric.AcceptFrameType(raw & 0x3)
}

// PortEgressTagMode returns the per-port egress tag mode from RegPort0MiscCfg (0x000E + (port<<5)) bits [5:4].
func (a *ASIC) PortEgressTagMode(port uint8) fabric.EgressTagMode {
	if port >= mibMaxPorts {
		return fabric.EgressTagOriginal
	}
	reg := RegPort0MiscCfg + (uint16(port) << 5)
	return fabric.EgressTagMode((a.Regs[reg] & PortMiscCfgEgressModeMask) >> PortMiscCfgEgressModeShift)
}

// PortIsolationMask returns the 11-bit allowed egress port mask configured for chip port.
func (a *ASIC) PortIsolationMask(port uint8) uint16 {
	if port >= mibMaxPorts {
		return 0
	}
	return a.Regs[RegPortIsolationBase+uint16(port)] & PortIsolationDefault
}

func (a *ASIC) execTableAccess(ctrl uint16) {
	tblType := ctrl & TableTypeMask
	isWrite := ctrl&TableCmdWrite != 0

	switch tblType {
	case TableTypeCVLAN:
		a.Regs[RegTableAccessStatus] = 0
		vid := a.Regs[RegTableAccessAddr] & 0x0FFF
		if isWrite {
			for i := range uint16(4) {
				a.CVLAN[vid][i] = a.Regs[RegTableWriteData0+i]
			}
		} else {
			for i := range uint16(4) {
				a.Regs[RegTableReadData0+i] = a.CVLAN[vid][i]
			}
		}
		return
	case TableTypeL2:
		a.handleL2TableAccess(ctrl)
		return
	}

	a.Regs[RegTableAccessStatus] = 0
	if a.unsupported != nil {
		op := "read"
		if isWrite {
			op = "write"
		}
		detail := fmt.Sprintf("unmodeled indirect table %s type=%d addr=0x%04X", op, tblType, a.Regs[RegTableAccessAddr])
		soc.ReportUnsupported(a.unsupported, "rtl8367-table", fmt.Sprintf("type=%d", tblType), detail, a.cpu)
	}
	if !isWrite {
		for i := range uint16(10) {
			a.Regs[RegTableReadData0+i] = 0
		}
	}
}
