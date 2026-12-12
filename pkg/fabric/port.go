package fabric

import (
	"cmp"

	"github.com/brennoo/rtl51/pkg/soc"
)

// IEEE 802.3 Clause 22 / Clause 45 copper PHY MII register bit definitions shared across families.
const (
	// BMCR (Basic Mode Control Register, MII reg 0 / OCP 0xA400).
	BMCRReset      uint16 = 0x8000
	BMCRSpeedLSB   uint16 = 0x2000
	BMCRANEnable   uint16 = 0x1000
	BMCRPowerDown  uint16 = 0x0800
	BMCRRestartAN  uint16 = 0x0200
	BMCRFullDuplex uint16 = 0x0100
	BMCRSpeedMSB   uint16 = 0x0040
	BMCRSpeedMask  uint16 = BMCRSpeedLSB | BMCRSpeedMSB

	// BMSR (Basic Mode Status Register, MII reg 1 / OCP 0xA402).
	BMSR100Full    uint16 = 0x4000
	BMSR100Half    uint16 = 0x2000
	BMSR10Full     uint16 = 0x1000
	BMSR10Half     uint16 = 0x0800
	BMSRExtStatus  uint16 = 0x0100
	BMSRMFPreamble uint16 = 0x0040
	BMSRANComplete uint16 = 0x0020
	BMSRANAbility  uint16 = 0x0008
	BMSRLinkStatus uint16 = 0x0004
	BMSRExtCap     uint16 = 0x0001
	// BMSRCapabilityMask holds static ability bits for 10/100/1000BASE-T GPHYs.
	BMSRCapabilityMask uint16 = BMSR100Full | BMSR100Half | BMSR10Full | BMSR10Half |
		BMSRExtStatus | BMSRMFPreamble | BMSRANAbility | BMSRExtCap

	// ANAR (Auto-Negotiation Advertisement Register, MII reg 4 / OCP 0xA408 / MMD 7 reg 0x0010).
	ANARAsymPause uint16 = 0x0800
	ANARPause     uint16 = 0x0400
	ANAR100Full   uint16 = 0x0100
	ANAR100Half   uint16 = 0x0080
	ANAR10Full    uint16 = 0x0040
	ANAR10Half    uint16 = 0x0020
	ANARSpeedMask uint16 = ANAR100Full | ANAR100Half | ANAR10Full | ANAR10Half
	ANARSelector  uint16 = 0x0001

	// GBCR (1000BASE-T Control Register, MII reg 9 / OCP 0xA412).
	GBCR1000Full uint16 = 0x0200
	GBCR1000Half uint16 = 0x0100
	GBCRMask     uint16 = GBCR1000Full | GBCR1000Half

	// Multi-Gigabit Auto-Negotiation Advertisement (MMD 7 reg 0x0020).
	MGAdv10G   uint16 = 0x1000
	MGAdv5G    uint16 = 0x0100
	MGAdv2500M uint16 = 0x0080
)

// PeerPause models the simulated link partner's IEEE 802.3 PAUSE / ASM_DIR advertisements.
type PeerPause uint8

const (
	// PeerPauseAuto advertises both PAUSE and ASM_DIR (full pause capability), matching SpeedAuto.
	PeerPauseAuto PeerPause = iota
	// PeerPauseNone advertises neither PAUSE nor ASM_DIR.
	PeerPauseNone
	// PeerPauseSym advertises symmetric PAUSE only.
	PeerPauseSym
	// PeerPauseAsym advertises asymmetric pause (ASM_DIR) only.
	PeerPauseAsym
)

// CopperConfig describes the programmed PHY control and advertisement state plus simulated peer speed.
type CopperConfig struct {
	PowerDown        bool
	ForcedMode       bool
	ForcedSpeedBits  uint16
	ForcedFullDuplex bool
	ANAR             uint16
	GBCR             uint16
	MGAdv            uint16
	MaxSpeed         soc.PortSpeed // Defaults to soc.Speed1000M when zero (SpeedAuto).
	DefaultSpeed     soc.PortSpeed // If non-zero, fallback speed when no advertisement bits are set.
	PeerSpeed        soc.PortSpeed
	PeerPause        PeerPause
}

// LinkResult holds the resolved admin state, link-up state, negotiated speed/duplex, and pause resolution.
type LinkResult struct {
	AdminEnabled bool
	LinkOK       bool
	Speed        soc.PortSpeed
	FullDuplex   bool
	NWay         bool
	TXPause      bool
	RXPause      bool
}

// ResolveCopperLink computes link status, speed, duplex, NWay mode, and IEEE 802.3 pause resolution
// from standardized copper PHY configuration registers and a simulated link partner speed.
func ResolveCopperLink(cfg CopperConfig) LinkResult {
	if cfg.PowerDown {
		return LinkResult{}
	}
	if cfg.ForcedMode {
		var spd soc.PortSpeed
		switch cfg.ForcedSpeedBits & BMCRSpeedMask {
		case BMCRSpeedMSB:
			spd = soc.Speed1000M
		case BMCRSpeedLSB:
			spd = soc.Speed100M
		default:
			spd = soc.Speed10M
		}
		return LinkResult{
			AdminEnabled: true,
			LinkOK:       true,
			Speed:        spd,
			FullDuplex:   cfg.ForcedFullDuplex,
			NWay:         false,
		}
	}

	maxSpd := cmp.Or(cfg.MaxSpeed, soc.Speed1000M)
	caps := []struct {
		speed      soc.PortSpeed
		fullDuplex bool
		advertised bool
	}{
		{soc.Speed10G, true, cfg.MGAdv&MGAdv10G != 0},
		{soc.Speed5G, true, cfg.MGAdv&MGAdv5G != 0},
		{soc.Speed2500M, true, cfg.MGAdv&MGAdv2500M != 0},
		{soc.Speed1000M, true, cfg.GBCR&GBCR1000Full != 0},
		{soc.Speed1000M, false, cfg.GBCR&GBCR1000Half != 0},
		{soc.Speed100M, true, cfg.ANAR&ANAR100Full != 0},
		{soc.Speed100M, false, cfg.ANAR&ANAR100Half != 0},
		{soc.Speed10M, true, cfg.ANAR&ANAR10Full != 0},
		{soc.Speed10M, false, cfg.ANAR&ANAR10Half != 0},
	}

	hasAdv := false
	for _, c := range caps {
		if c.speed > maxSpd || !c.advertised {
			continue
		}
		hasAdv = true
		if cfg.PeerSpeed == soc.SpeedAuto || c.speed <= cfg.PeerSpeed {
			txP, rxP := resolvePause(cfg.ANAR, cfg.PeerPause, c.fullDuplex)
			return LinkResult{
				AdminEnabled: true,
				LinkOK:       true,
				Speed:        c.speed,
				FullDuplex:   c.fullDuplex,
				NWay:         true,
				TXPause:      txP,
				RXPause:      rxP,
			}
		}
	}

	if !hasAdv && cfg.DefaultSpeed != soc.SpeedAuto {
		txP, rxP := resolvePause(cfg.ANAR, cfg.PeerPause, true)
		return LinkResult{
			AdminEnabled: true,
			LinkOK:       true,
			Speed:        min(cmp.Or(cfg.PeerSpeed, cfg.DefaultSpeed), maxSpd),
			FullDuplex:   true,
			NWay:         true,
			TXPause:      txP,
			RXPause:      rxP,
		}
	}

	return LinkResult{
		AdminEnabled: true,
		LinkOK:       false,
		NWay:         true,
	}
}

// resolvePause implements IEEE 802.3 Table 28B-3 PAUSE resolution between the local ANAR bits
// and the modeled link partner pause advertisements; half-duplex links never negotiate pause.
func resolvePause(localANAR uint16, peer PeerPause, fullDuplex bool) (txPause, rxPause bool) {
	if !fullDuplex {
		return false, false
	}
	localPause := localANAR&ANARPause != 0
	localAsm := localANAR&ANARAsymPause != 0

	var peerPause, peerAsm bool
	switch peer {
	case PeerPauseAuto:
		peerPause, peerAsm = true, true
	case PeerPauseSym:
		peerPause = true
	case PeerPauseAsym:
		peerAsm = true
	}

	switch {
	case localPause && peerPause:
		return true, true
	case !localPause && localAsm && peerPause && peerAsm:
		return true, false
	case localPause && localAsm && !peerPause && peerAsm:
		return false, true
	default:
		return false, false
	}
}
