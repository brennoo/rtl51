package fabric

import (
	"testing"

	"github.com/brennoo/rtl51/pkg/soc"
)

func TestResolveCopperLinkPowerDown(t *testing.T) {
	res := ResolveCopperLink(CopperConfig{
		PowerDown: true,
		ANAR:      ANARSpeedMask | ANARPause,
		GBCR:      GBCR1000Full,
	})
	if res != (LinkResult{}) {
		t.Fatalf("PowerDown = %+v, want zero LinkResult", res)
	}
}

func TestResolveCopperLinkForcedMode(t *testing.T) {
	cases := []struct {
		name   string
		bits   uint16
		full   bool
		wantSp soc.PortSpeed
	}{
		{"10M Half", 0, false, soc.Speed10M},
		{"10M Full", 0, true, soc.Speed10M},
		{"100M Half", BMCRSpeedLSB, false, soc.Speed100M},
		{"100M Full", BMCRSpeedLSB, true, soc.Speed100M},
		{"1000M Half", BMCRSpeedMSB, false, soc.Speed1000M},
		{"1000M Full", BMCRSpeedMSB, true, soc.Speed1000M},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := ResolveCopperLink(CopperConfig{
				ForcedMode:       true,
				ForcedSpeedBits:  tc.bits,
				ForcedFullDuplex: tc.full,
				// AN pause/speed bits must be ignored in forced mode.
				ANAR: ANARPause | ANARAsymPause | ANAR10Full,
				GBCR: GBCR1000Full,
			})
			want := LinkResult{
				AdminEnabled: true,
				LinkOK:       true,
				Speed:        tc.wantSp,
				FullDuplex:   tc.full,
				NWay:         false,
				TXPause:      false,
				RXPause:      false,
			}
			if res != want {
				t.Fatalf("got %+v, want %+v", res, want)
			}
		})
	}
}

func TestResolveCopperLinkAutoNegotiation(t *testing.T) {
	t.Run("PriorityAndMaxSpeedCap", func(t *testing.T) {
		allAdv := CopperConfig{
			ANAR: ANARSpeedMask,
			GBCR: GBCRMask,
			MGAdv: MGAdv10G |
				MGAdv5G |
				MGAdv2500M,
			MaxSpeed: soc.Speed1000M,
		}
		if res := ResolveCopperLink(allAdv); !res.LinkOK || res.Speed != soc.Speed1000M || !res.FullDuplex || !res.NWay {
			t.Fatalf("1G cap = %+v, want 1000M Full NWay", res)
		}

		allAdv.MaxSpeed = soc.Speed2500M
		if res := ResolveCopperLink(allAdv); !res.LinkOK || res.Speed != soc.Speed2500M {
			t.Fatalf("2.5G cap = %+v, want 2500M", res)
		}

		allAdv.MaxSpeed = soc.Speed10G
		if res := ResolveCopperLink(allAdv); !res.LinkOK || res.Speed != soc.Speed10G {
			t.Fatalf("10G cap = %+v, want 10G", res)
		}
	})

	t.Run("PeerSpeedCappingAndMismatch", func(t *testing.T) {
		cfg := CopperConfig{
			ANAR:     ANAR100Full | ANAR100Half,
			GBCR:     GBCR1000Full,
			MaxSpeed: soc.Speed1000M,
		}
		cfg.PeerSpeed = soc.Speed100M
		if res := ResolveCopperLink(cfg); !res.LinkOK || res.Speed != soc.Speed100M || !res.FullDuplex {
			t.Fatalf("100M peer = %+v, want 100M Full", res)
		}

		// Advertise only 1G to a 100M peer -> link down, admin still enabled.
		cfg.ANAR = 0
		res := ResolveCopperLink(cfg)
		if !res.AdminEnabled || res.LinkOK || !res.NWay {
			t.Fatalf("AN mismatch = %+v, want AdminEnabled=true LinkOK=false NWay=true", res)
		}
	})

	t.Run("EmptyAdvDefaultVsLinkDown", func(t *testing.T) {
		down := ResolveCopperLink(CopperConfig{MaxSpeed: soc.Speed1000M})
		if !down.AdminEnabled || down.LinkOK || !down.NWay {
			t.Fatalf("empty adv without DefaultSpeed = %+v, want link down", down)
		}

		up := ResolveCopperLink(CopperConfig{
			MaxSpeed:     soc.Speed2500M,
			DefaultSpeed: soc.Speed2500M,
		})
		if !up.AdminEnabled || !up.LinkOK || up.Speed != soc.Speed2500M || !up.FullDuplex || !up.NWay {
			t.Fatalf("empty adv with DefaultSpeed=2.5G = %+v, want 2500M Full", up)
		}

		upPeer := ResolveCopperLink(CopperConfig{
			MaxSpeed:     soc.Speed2500M,
			DefaultSpeed: soc.Speed2500M,
			PeerSpeed:    soc.Speed1000M,
		})
		if !upPeer.LinkOK || upPeer.Speed != soc.Speed1000M {
			t.Fatalf("empty adv with PeerSpeed=1G = %+v, want 1000M", upPeer)
		}

		// PeerSpeed higher than MaxSpeed must clamp to MaxSpeed even in default-speed fallback.
		clamped := ResolveCopperLink(CopperConfig{
			MaxSpeed:     soc.Speed2500M,
			DefaultSpeed: soc.Speed2500M,
			PeerSpeed:    soc.Speed10G,
		})
		if !clamped.LinkOK || clamped.Speed != soc.Speed2500M {
			t.Fatalf("empty adv PeerSpeed=10G MaxSpeed=2.5G = %+v, want 2500M", clamped)
		}
		unclamped10G := ResolveCopperLink(CopperConfig{
			MaxSpeed:     soc.Speed10G,
			DefaultSpeed: soc.Speed2500M,
			PeerSpeed:    soc.Speed10G,
		})
		if !unclamped10G.LinkOK || unclamped10G.Speed != soc.Speed10G {
			t.Fatalf("empty adv PeerSpeed=10G MaxSpeed=10G = %+v, want 10G", unclamped10G)
		}

		// Pause resolution on empty-adv fallback mirrors IEEE 802.3 Table 28B-3 rules.
		for _, tc := range []struct {
			name   string
			anar   uint16
			peer   PeerPause
			wantTX bool
			wantRX bool
		}{
			{"Pause/Auto", ANARPause, PeerPauseAuto, true, true},
			{"Pause+AsymPause/Auto", ANARPause | ANARAsymPause, PeerPauseAuto, true, true},
			{"AsymPause/Auto", ANARAsymPause, PeerPauseAuto, true, false},
			{"Pause+AsymPause/Asym", ANARPause | ANARAsymPause, PeerPauseAsym, false, true},
			{"Pause/None", ANARPause | ANARAsymPause, PeerPauseNone, false, false},
		} {
			res := ResolveCopperLink(CopperConfig{
				ANAR:         tc.anar,
				MaxSpeed:     soc.Speed2500M,
				DefaultSpeed: soc.Speed2500M,
				PeerPause:    tc.peer,
			})
			if !res.LinkOK || res.TXPause != tc.wantTX || res.RXPause != tc.wantRX {
				t.Fatalf("empty adv %s = %+v, want TX=%v RX=%v", tc.name, res, tc.wantTX, tc.wantRX)
			}
		}
	})

	t.Run("PauseResolution", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			anar     uint16
			peer     PeerPause
			wantFull bool
			wantTX   bool
			wantRX   bool
		}{
			{"Sym/Auto", ANAR100Full | ANARPause, PeerPauseAuto, true, true, true},
			{"Sym+Asym/Auto", ANAR100Full | ANARPause | ANARAsymPause, PeerPauseAuto, true, true, true},
			{"Asym/Auto", ANAR100Full | ANARAsymPause, PeerPauseAuto, true, true, false},
			{"Sym/Sym", ANAR100Full | ANARPause, PeerPauseSym, true, true, true},
			{"Asym/Sym", ANAR100Full | ANARAsymPause, PeerPauseSym, true, false, false},
			{"Sym/Asym", ANAR100Full | ANARPause, PeerPauseAsym, true, false, false},
			{"Sym+Asym/Asym", ANAR100Full | ANARPause | ANARAsymPause, PeerPauseAsym, true, false, true},
			{"Asym/Asym", ANAR100Full | ANARAsymPause, PeerPauseAsym, true, false, false},
			{"Sym+Asym/None", ANAR100Full | ANARPause | ANARAsymPause, PeerPauseNone, true, false, false},
			{"HalfDuplex/Auto", ANAR100Half | ANARPause | ANARAsymPause, PeerPauseAuto, false, false, false},
		} {
			res := ResolveCopperLink(CopperConfig{
				ANAR:      tc.anar,
				MaxSpeed:  soc.Speed1000M,
				PeerPause: tc.peer,
			})
			if !res.LinkOK || res.FullDuplex != tc.wantFull || res.TXPause != tc.wantTX || res.RXPause != tc.wantRX {
				t.Fatalf("%s = %+v, want Full=%v TX=%v RX=%v", tc.name, res, tc.wantFull, tc.wantTX, tc.wantRX)
			}
		}
	})
}
