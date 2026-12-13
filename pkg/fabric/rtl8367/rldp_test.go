package rtl8367

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func TestRLDPMagicPackingAndDefaults(t *testing.T) {
	rawFab, err := NewFabric(fabric.Config{ChipID: uint32(ChipIDRTL8370B)}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("NewFabric: %v", err)
	}
	a := rawFab.(*Fabric).ASIC
	if got := a.ReadReg16(RegRLDPTxPortMask); got != RLDPTxMaskDefault {
		t.Fatalf("default RegRLDPTxPortMask = %#04x, want %#04x", got, RLDPTxMaskDefault)
	}

	// Verify register order matches tplink.save.bin@0x083eae..0x083ed2:
	// 0x18EA=magic[0:1], 0x18E9=magic[2:3], 0x18E8=magic[4:5].
	want := [6]byte{0x02, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE}
	a.SetRLDPMagic(want)
	if got := a.ReadReg16(RegRLDPMagicNum2); got != 0x02AA {
		t.Fatalf("RegRLDPMagicNum2 (0x18EA) = %#04x, want 0x02AA", got)
	}
	if got := a.ReadReg16(RegRLDPMagicNum1); got != 0xBBCC {
		t.Fatalf("RegRLDPMagicNum1 (0x18E9) = %#04x, want 0xBBCC", got)
	}
	if got := a.ReadReg16(RegRLDPMagicNum0); got != 0xDDEE {
		t.Fatalf("RegRLDPMagicNum0 (0x18E8) = %#04x, want 0xDDEE", got)
	}
	if got := a.RLDPMagic(); got != want {
		t.Fatalf("RLDPMagic() = %x, want %x", got, want)
	}
}

func TestRLDPProbesLoopDetectionAndPeriods(t *testing.T) {
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x10, 0x20, 0x30}
	cloneMAC := [6]byte{0x02, 0x50, 0x45, 0x10, 0x20, 0x31}
	magic := [6]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66}

	rawFab, err := NewFabric(fabric.Config{ChipID: uint32(ChipIDRTL8370B), SwitchMAC: swMAC}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("NewFabric: %v", err)
	}
	fab := rawFab.(*Fabric)
	a, sw := fab.ASIC, fab.Switch
	for _, p := range []uint8{0, 1, 2, 3} {
		fab.SetPortAttached(p, true)
	}

	// Disabled by default: SecondTick emits no probes.
	for range 3 {
		if out := fab.SecondTick(); len(out) != 0 {
			t.Fatalf("SecondTick while RLDP disabled = %+v, want nil", out)
		}
	}

	// Admin-disable port 1, clear port 2 from RegRLDPTxPortMask, STP-disable port 0 (bypassed by RLDP).
	a.writePHYOCP(1, OCPMIIBMCR, 0x1140|fabric.BMCRPowerDown)
	a.WriteReg16(RegRLDPTxPortMask, 0xFFFF&^(1<<2))
	a.WriteReg16(RegMSTI0Ctrl0, a.ReadReg16(RegMSTI0Ctrl0)&^0x0003) // port 0 MSTI0=Disabled
	a.SetRLDPMagic(magic)
	a.WriteReg16(RegRLDPRetryPeriodChk, 2000)
	a.WriteReg16(RegRLDPRetryPeriodLoop, 3000)
	a.WriteReg16(RegRLDPCtrl0, RLDPEnableBit)

	// Check-state period is 2s: tick 1 emits nothing, tick 2 emits probes on {0, 3}.
	if out := fab.SecondTick(); len(out) != 0 {
		t.Fatalf("chk tick 1 = %+v, want nil", out)
	}
	probes := fab.SecondTick()
	if got := egressPortMask(probes); got != (1<<0)|(1<<3) {
		t.Fatalf("probe egress mask = %#x, want ports 0+3 (%#x)", got, (1<<0)|(1<<3))
	}
	var probeFrom0 []byte
	for _, e := range probes {
		if len(e.Frame) != 60 || binary.BigEndian.Uint16(e.Frame[12:14]) != fabric.RLDPEtherType || e.Frame[14] != fabric.RLDPProto {
			t.Fatalf("malformed probe on port %d: %x", e.Port, e.Frame)
		}
		if e.Port == 0 {
			probeFrom0 = e.Frame
		}
	}

	// Attach explain tracer and verify own probe on port 3 is consumed and emits rldp-probe drop.
	var explainBuf bytes.Buffer
	fab.SetTracer(soc.NewTracer(&explainBuf, soc.TraceSwitch, soc.TraceJSONL))
	if out := fab.Ingress(3, probeFrom0); len(out) != 0 {
		t.Fatalf("own RLDP probe forwarded: %+v", out)
	}
	if !bytes.Contains(explainBuf.Bytes(), []byte("rldp-probe")) {
		t.Fatalf("expected rldp-probe explain event, got %s", explainBuf.String())
	}
	fab.SetTracer(nil)

	wantLooped := uint16((1 << 0) | (1 << 3))
	if got := a.ReadReg16(RegRLDPLoopPortMask); got != wantLooped {
		t.Fatalf("RegRLDPLoopPortMask = %#04x, want %#04x", got, wantLooped)
	}

	// Tagged or foreign-SA probes must not trigger RLDP consumption or mark loops.
	foreign := bytes.Clone(probeFrom0)
	copy(foreign[6:12], cloneMAC[:])
	if out := fab.Ingress(2, foreign); len(out) == 0 {
		t.Fatalf("foreign RLDP probe was consumed instead of forwarded")
	}
	if got := a.ReadReg16(RegRLDPLoopPortMask); got != wantLooped {
		t.Fatalf("foreign probe altered RegRLDPLoopPortMask = %#04x", got)
	}

	// Loop is now non-zero, so RLDPPeriodMS() switches to RegRLDPRetryPeriodLoop (3000ms = 3s).
	for tick := 1; tick <= 2; tick++ {
		if out := fab.SecondTick(); len(out) != 0 {
			t.Fatalf("loop-state tick %d emitted unexpectedly: %+v", tick, out)
		}
	}
	// Tick 3 preserves wantLooped for this period and clears seen for the next period.
	if out := fab.SecondTick(); len(out) == 0 {
		t.Fatal("expected probes on loop-state tick 3")
	}
	if got := a.ReadReg16(RegRLDPLoopPortMask); got != wantLooped {
		t.Fatalf("post-loop-period RegRLDPLoopPortMask = %#04x, want %#04x retained", got, wantLooped)
	}

	// Quiet 3s loop-state period clears RegRLDPLoopPortMask to 0.
	fab.SecondTick()
	fab.SecondTick()
	if out := fab.SecondTick(); len(out) == 0 {
		t.Fatal("expected probes after quiet loop-state period")
	}
	if got := a.ReadReg16(RegRLDPLoopPortMask); got != 0 {
		t.Fatalf("post-quiet RegRLDPLoopPortMask = %#04x, want 0", got)
	}

	// Disabling RLDP clears RegRLDPLoopPortMask and stops probes; Reset restores defaults.
	if out := sw.Ingress(3, probeFrom0); len(out) != 0 {
		t.Fatalf("re-injected probe = %+v, want nil", out)
	}
	a.WriteReg16(RegRLDPCtrl0, 0)
	if out := fab.SecondTick(); len(out) != 0 || a.ReadReg16(RegRLDPLoopPortMask) != 0 {
		t.Fatalf("disabled tick got (%+v, mask=%#04x), want (nil, 0)", out, a.ReadReg16(RegRLDPLoopPortMask))
	}
	a.WriteReg16(RegRLDPCtrl0, RLDPEnableBit)
	sw.Ingress(3, probeFrom0)
	fab.Reset()
	if got := a.ReadReg16(RegRLDPLoopPortMask); got != 0 {
		t.Fatalf("post-Reset RegRLDPLoopPortMask = %#04x, want 0", got)
	}
	if got := a.ReadReg16(RegRLDPTxPortMask); got != RLDPTxMaskDefault {
		t.Fatalf("post-Reset RegRLDPTxPortMask = %#04x, want %#04x", got, RLDPTxMaskDefault)
	}
}
