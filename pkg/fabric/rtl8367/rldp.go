package rtl8367

import (
	"encoding/binary"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

// RLDPEnabled reports whether hardware RLDP probe generation/detection is enabled in RLDP_CTRL0 (0x18E0).
func (a *ASIC) RLDPEnabled() bool {
	return a.Regs[RegRLDPCtrl0]&RLDPEnableBit != 0
}

// RLDPMagic unpacks the 6-byte RLDP magic identifier from RLDP_MAGIC_NUM2:1:0 (0x18EA..0x18E8).
func (a *ASIC) RLDPMagic() [6]byte {
	var magic [6]byte
	binary.BigEndian.PutUint16(magic[0:2], a.Regs[RegRLDPMagicNum2])
	binary.BigEndian.PutUint16(magic[2:4], a.Regs[RegRLDPMagicNum1])
	binary.BigEndian.PutUint16(magic[4:6], a.Regs[RegRLDPMagicNum0])
	return magic
}

// SetRLDPMagic writes a 6-byte RLDP magic identifier across RLDP_MAGIC_NUM2:1:0 (0x18EA..0x18E8).
func (a *ASIC) SetRLDPMagic(magic [6]byte) {
	a.Regs[RegRLDPMagicNum2] = binary.BigEndian.Uint16(magic[0:2])
	a.Regs[RegRLDPMagicNum1] = binary.BigEndian.Uint16(magic[2:4])
	a.Regs[RegRLDPMagicNum0] = binary.BigEndian.Uint16(magic[4:6])
}

// RLDPPeriodMS returns the active RLDP check interval in milliseconds, using RLDP_RETRY_PERIOD_LOOPSTATE
// when a loop is currently latched in RLDP_LOOP_PMSK (and non-zero) and RLDP_RETRY_PERIOD_CHKSTATE otherwise.
func (a *ASIC) RLDPPeriodMS() uint32 {
	if a.Regs[RegRLDPLoopPortMask] != 0 && a.Regs[RegRLDPRetryPeriodLoop] != 0 {
		return uint32(a.Regs[RegRLDPRetryPeriodLoop])
	}
	return uint32(a.Regs[RegRLDPRetryPeriodChk])
}

// RLDPTxMask returns the mask of attached, admin-enabled front ports eligible to transmit RLDP probes.
func (a *ASIC) RLDPTxMask() uint16 {
	return a.frontPortMask & a.AdminEnabledMask() & a.AttachedFrontMask() & a.Regs[RegRLDPTxPortMask]
}

// RLDPTick advances the 1 Hz RLDP check timer, updates RLDP_LOOP_PMSK (0x18F1) when a check period
// completes or RLDP is disabled, and emits untagged RLDP probes for eligible front ports.
func (s *Switch) RLDPTick() []soc.Egress {
	if !s.asic.RLDPEnabled() {
		s.rldp.Reset()
		s.asic.Regs[RegRLDPLoopPortMask] = 0
		return nil
	}
	magic := s.asic.RLDPMagic()
	looped, out, update := s.rldp.Tick(true, s.asic.RLDPPeriodMS(), s.asic.RLDPTxMask(), s.SwitchMAC(), magic[:], s.cpuPort, maxFrontPorts)
	if update {
		s.asic.Regs[RegRLDPLoopPortMask] = looped
	}
	return out
}

func (s *Switch) rldpReceive(srcPort uint8, f *fabric.Frame) bool {
	if !s.asic.RLDPEnabled() || f.Tagged || f.Etype != fabric.RLDPEtherType {
		return false
	}
	magic := s.asic.RLDPMagic()
	looped, consumed := s.rldp.Receive(true, srcPort, f, s.SwitchMAC(), magic[:], s.frontMask)
	if consumed {
		s.asic.Regs[RegRLDPLoopPortMask] |= looped
	}
	return consumed
}
