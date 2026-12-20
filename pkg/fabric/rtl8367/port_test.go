package rtl8367

import (
	"bytes"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/soc"
)

func directPHYReg(phy uint8, ocpAddr uint16) (msb0, reg uint16) {
	msb0 = (ocpAddr >> 10) & GPHYOCPMSB0DirectMask
	reg = GPHYDirectBase |
		((ocpAddr << 2) & IndrectAccessOCP9_6Mask) |
		((uint16(phy) << 5) & IndrectAccessPHYNumMask) |
		((ocpAddr >> 1) & IndrectAccessOCP5_1Mask)
	return msb0, reg
}

func TestGPHYDefaultsAndWindowCoherence(t *testing.T) {
	var buf bytes.Buffer
	tr := soc.NewTracer(&buf, soc.TracePHY, soc.TraceText)

	var a asm8051
	// Read defaults on PHY 1 via direct window (0x1D15 defaults to 0x0A69 -> prefix 0xA400).
	_, bmcrReg := directPHYReg(1, OCPMIIBMCR)
	_, bmsrReg := directPHYReg(1, OCPMIIBMSR)
	_, anarReg := directPHYReg(1, OCPMIIANAR)
	_, gbcrReg := directPHYReg(1, OCPMIIGBCR)
	a.readReg16ToXDATA(RegGPHYOCPMSB0, 0x0000)
	a.readReg16ToXDATA(bmcrReg, 0x0002)
	a.readReg16ToXDATA(bmsrReg, 0x0004)
	a.readReg16ToXDATA(anarReg, 0x0006)
	a.readReg16ToXDATA(gbcrReg, 0x0008)

	// Write ANAR via direct window, read back via indirect bridge.
	a.writeReg16(anarReg, fabric.ANARSpeedMask|fabric.ANARPause|fabric.ANARSelector)
	a.readPHYOCP(1, OCPMIIANAR, 0x000A)

	// Write GBCR via indirect bridge, read back via direct window (first reset direct MSB bits [5:0] to 0x29).
	a.writePHYOCP(1, OCPMIIGBCR, fabric.GBCR1000Half)
	a.writeReg16(RegGPHYOCPMSB0, GPHYOCPMSB0Default)
	a.readReg16ToXDATA(gbcrReg, 0x000C)

	// Switch only direct MSB bits [5:0] to 0x2E (prefix 0xB800) while leaving indirect bits [11:6] at 0x29.
	a.writeReg16(RegGPHYOCPMSB0, (0x29<<6)|0x2E)
	_, patchCtrlDirect := directPHYReg(2, OCPPatchCtrl)
	_, patchStatusDirect := directPHYReg(2, OCPPatchStatus)
	a.writeReg16(patchCtrlDirect, OCPPatchReqBit)
	a.readReg16ToXDATA(patchStatusDirect, 0x000E)

	// Direct window page >0 (0x221A -> 0xA4B4) while direct MSB is 0x29.
	msb, ocpA4B4Direct := directPHYReg(1, 0xA4B4)
	a.writeReg16(RegGPHYOCPMSB0, (0x29<<6)|msb)
	a.writeReg16(ocpA4B4Direct, 0x03E8)
	a.readPHYOCP(1, 0xA4B4, 0x0010)
	a.halt()

	h := newTestCPUHarness(t, ChipIDRTL8370B, a.b)
	h.Fabric.SetTracer(tr)
	h.step(2048)

	readWord := func(off int) uint16 {
		return uint16(h.CPU.XDATA[off])<<8 | uint16(h.CPU.XDATA[off+1])
	}

	if got := readWord(0x0000); got != GPHYOCPMSB0Default {
		t.Fatalf("RegGPHYOCPMSB0 = 0x%04X, want 0x%04X", got, GPHYOCPMSB0Default)
	}
	if got := readWord(0x0002); got != 0x1140 {
		t.Fatalf("default BMCR = 0x%04X, want 0x1140", got)
	}
	if got := readWord(0x0004); got != fabric.BMSRCapabilityMask {
		t.Fatalf("link-down BMSR = 0x%04X, want 0x%04X", got, fabric.BMSRCapabilityMask)
	}
	if got := readWord(0x0006); got != (fabric.ANARSpeedMask | fabric.ANARSelector) {
		t.Fatalf("default ANAR = 0x%04X, want 0x%04X", got, fabric.ANARSpeedMask|fabric.ANARSelector)
	}
	if got := readWord(0x0008); got != fabric.GBCR1000Full {
		t.Fatalf("default GBCR = 0x%04X, want 0x%04X", got, fabric.GBCR1000Full)
	}
	wantANAR := fabric.ANARSpeedMask | fabric.ANARPause | fabric.ANARSelector
	if got := readWord(0x000A); got != wantANAR {
		t.Fatalf("indirect read ANAR = 0x%04X, want 0x%04X", got, wantANAR)
	}
	if got := readWord(0x000C); got != fabric.GBCR1000Half {
		t.Fatalf("direct read GBCR = 0x%04X, want 0x%04X", got, fabric.GBCR1000Half)
	}
	if got := readWord(0x000E); got&OCPPatchReadyBit == 0 {
		t.Fatalf("direct write OCP 0xB820 -> 0xB800 = 0x%04X, want patch_ready bit set", got)
	}
	if got := readWord(0x0010); got != 0x03E8 {
		t.Fatalf("direct page-2 OCP 0xA4B4 via 0x221A = 0x%04X, want 0x03E8", got)
	}

	traceOut := buf.String()
	if !strings.Contains(traceOut, "[phy]") || !strings.Contains(traceOut, "ocp") {
		t.Fatalf("expected TracePHY OCP events, got:\n%s", traceOut)
	}
}

func TestPortSpeedDuplexPauseAndBMSR(t *testing.T) {
	f, err := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B)}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := f.ASIC
	const p = uint8(2)
	_, bmcrReg := directPHYReg(p, OCPMIIBMCR)
	_, bmsrReg := directPHYReg(p, OCPMIIBMSR)
	_, anarReg := directPHYReg(p, OCPMIIANAR)
	_, gbcrReg := directPHYReg(p, OCPMIIGBCR)

	if PortStatusRXPauseBit != 0x0020 || PortStatusTXPauseBit != 0x0040 || PortStatusNWayBit != 0x0080 {
		t.Fatalf("PortStatus bits = (RXPause=0x%04X TXPause=0x%04X NWay=0x%04X), want (0x0020, 0x0040, 0x0080)",
			PortStatusRXPauseBit, PortStatusTXPauseBit, PortStatusNWayBit)
	}

	f.SetPortAttached(p, true)
	want1G := PortStatusSpeed1000M | PortStatusDuplexBit | PortStatusNWayBit | PortStatusLinkBit
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != want1G || got != 0x0096 {
		t.Fatalf("initial attached status = 0x%04X, want 0x%04X (0x0096, reserved bit 3 clear)", got, want1G)
	}
	// IEEE 802.3 BMSR.2 is latch-low: first read after coming up reports LinkStatus=0 and clears
	// the latch, second and subsequent reads report LinkStatus=1.
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRANComplete {
		t.Fatalf("first BMSR read after link-up = 0x%04X, want LinkStatus=0 ANComplete=1", got)
	}
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRLinkStatus|fabric.BMSRANComplete {
		t.Fatalf("second BMSR read after link-up = 0x%04X, want LinkStatus=1 ANComplete=1", got)
	}
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRLinkStatus|fabric.BMSRANComplete {
		t.Fatalf("third BMSR read after link-up = 0x%04X, want steady LinkStatus=1", got)
	}

	// Brief detach/re-attach without polling in between still latches BMSR.2 low for the next read.
	f.SetPortAttached(p, false)
	f.SetPortAttached(p, true)
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRANComplete {
		t.Fatalf("first BMSR read after link flap = 0x%04X, want latch-low 0", got)
	}
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRLinkStatus|fabric.BMSRANComplete {
		t.Fatalf("second BMSR read after link flap = 0x%04X, want LinkStatus=1", got)
	}

	// Symmetric pause (ANARPause 0x0400) -> both TXPause and RXPause set.
	a.WriteReg16(anarReg, fabric.ANARSpeedMask|fabric.ANARPause|fabric.ANARSelector)
	wantSym := want1G | PortStatusTXPauseBit | PortStatusRXPauseBit
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != wantSym || got != 0x00F6 {
		t.Fatalf("symmetric pause status = 0x%04X, want 0x%04X (0x00F6)", got, wantSym)
	}

	// Asymmetric pause only (0x0800) -> TXPause set (bit 6), RXPause clear (bit 5), reserved bit 3 clear.
	a.WriteReg16(anarReg, fabric.ANARSpeedMask|fabric.ANARAsymPause|fabric.ANARSelector)
	wantAsym := want1G | PortStatusTXPauseBit
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != wantAsym || got != 0x00D6 {
		t.Fatalf("asymmetric pause status = 0x%04X, want 0x%04X (0x00D6)", got, wantAsym)
	}

	// Restrict to 100M Half with pause bits set -> half duplex never negotiates pause.
	a.WriteReg16(gbcrReg, 0)
	a.WriteReg16(anarReg, fabric.ANAR100Half|fabric.ANARPause|fabric.ANARSelector)
	want100Half := PortStatusSpeed100M | PortStatusNWayBit | PortStatusLinkBit
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != want100Half {
		t.Fatalf("100M half status = 0x%04X, want 0x%04X", got, want100Half)
	}

	// AN mismatch: advertise 1000M only to a 100M peer -> link drops while admin stays enabled.
	f.SetPortSpeed(p, soc.Speed100M)
	a.WriteReg16(anarReg, fabric.ANARSelector)
	a.WriteReg16(gbcrReg, fabric.GBCR1000Full)
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != 0 {
		t.Fatalf("AN mismatch status = 0x%04X, want 0", got)
	}
	if a.AdminEnabledMask()>>p&1 == 0 {
		t.Fatal("AN mismatch wrongly cleared AdminEnabledMask")
	}

	// Forced 100M Full clears NWay bit in both PORT_STATUS and BMSR, and clears pause bits.
	f.SetPortSpeed(p, soc.SpeedAuto)
	a.WriteReg16(anarReg, fabric.ANARSpeedMask|fabric.ANARPause|fabric.ANARSelector)
	a.WriteReg16(bmcrReg, fabric.BMCRSpeedLSB|fabric.BMCRFullDuplex)
	wantForced := PortStatusSpeed100M | PortStatusDuplexBit | PortStatusLinkBit
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != wantForced || got != 0x0015 {
		t.Fatalf("forced 100M Full status = 0x%04X, want 0x%04X (0x0015)", got, wantForced)
	}
	// Prior AN mismatch dropped link, so first read sees latch-low 0 and second sees LinkStatus=1.
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask {
		t.Fatalf("first forced BMSR read = 0x%04X, want latch-low 0 & ANComplete clear", got)
	}
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRLinkStatus {
		t.Fatalf("second forced BMSR read = 0x%04X, want LinkStatus=1 & ANComplete clear", got)
	}

	// Restart AN self-clears bit 9, PowerDown drops link, BMSR writes ignored, BMCR Reset restores defaults.
	a.WriteReg16(bmcrReg, fabric.BMCRANEnable|fabric.BMCRPowerDown|fabric.BMCRRestartAN)
	if got := a.ReadReg16(bmcrReg); got != (fabric.BMCRANEnable | fabric.BMCRPowerDown) {
		t.Fatalf("BMCR after power-down + restart = 0x%04X, want 0x1800", got)
	}
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != 0 {
		t.Fatalf("power-down status = 0x%04X, want 0", got)
	}
	a.WriteReg16(bmsrReg, 0xFFFF)
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask {
		t.Fatalf("BMSR after write = 0x%04X, want read-only %04X", got, fabric.BMSRCapabilityMask)
	}
	a.WriteReg16(bmcrReg, fabric.BMCRReset)
	if got := a.ReadReg16(bmcrReg); got != 0x1140 {
		t.Fatalf("BMCR after Reset = 0x%04X, want 0x1140", got)
	}
	if got := a.ReadReg16(RegPort0Status + uint16(p)); got != want1G {
		t.Fatalf("status after BMCR Reset = 0x%04X, want 0x%04X", got, want1G)
	}
	// BMCR Reset latched BMSR.2 low across reset: first read clears latch, second read reports link up.
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRANComplete {
		t.Fatalf("first BMSR read after BMCR Reset = 0x%04X, want latch-low 0", got)
	}
	if got := a.ReadReg16(bmsrReg); got != fabric.BMSRCapabilityMask|fabric.BMSRLinkStatus|fabric.BMSRANComplete {
		t.Fatalf("second BMSR read after BMCR Reset = 0x%04X, want LinkStatus=1", got)
	}
}

func TestSwitchAdminDisabledGating(t *testing.T) {
	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	macC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0C}
	swMAC := [6]byte{0x02, 0x50, 0x45, 0x10, 0x85, 0x01}
	bpduMAC := [6]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}
	bcastMAC := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	f, err := New(fabric.Config{ChipID: uint32(ChipIDRTL8370B), SwitchMAC: swMAC}, fabric.Callbacks{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for p := range uint8(4) {
		f.SetPortAttached(p, true)
	}

	// Learn macC on port 1 while port 1 is enabled.
	f.Ingress(1, makeEthFrame(bcastMAC, macC, 0x0806))
	prePkts := f.ASIC.ReadMIB32(1, MIBOffIfInBroadcastPkts)

	// Power down port 1 via direct BMCR.
	_, bmcr1 := directPHYReg(1, OCPMIIBMCR)
	f.ASIC.WriteReg16(bmcr1, 0x1140|fabric.BMCRPowerDown)
	if f.IngressActive(1) {
		t.Fatal("IngressActive(1) = true while admin-disabled")
	}

	// Ingress frames on disabled port 1 drop silently without RX MIB bump or SMAC learning.
	if out := f.Ingress(1, makeEthFrame(bcastMAC, macA, 0x0806)); len(out) != 0 {
		t.Fatalf("disabled port 1 forwarded broadcast: %+v", out)
	}
	if out := f.Ingress(1, makeEthFrame(bpduMAC, macA, 0x0026)); len(out) != 0 {
		t.Fatalf("disabled port 1 trapped BPDU: %+v", out)
	}
	if got := f.ASIC.ReadMIB32(1, MIBOffIfInBroadcastPkts); got != prePkts {
		t.Fatalf("disabled port 1 incremented RX MIB: %d -> %d", prePkts, got)
	}
	if _, learned := f.ASIC.LookupL2Unicast(macA, 0, 0, false); learned {
		t.Fatal("disabled port 1 learned macA")
	}

	// Flood from port 0 excludes disabled port 1.
	for _, e := range f.Ingress(0, makeEthFrame(bcastMAC, macB, 0x0806)) {
		if e.Port == 1 {
			t.Fatal("broadcast flooded to disabled port 1")
		}
	}

	// Known unicast pointing to admin-disabled port 1 drops rather than flooding.
	if out := f.Ingress(0, makeEthFrame(macC, macB, 0x0800)); len(out) != 0 {
		t.Fatalf("unicast to disabled port 1 = %+v, want empty", out)
	}

	// CPUTX (!Allow, Allow, untagged) never egresses disabled port 1.
	if out := f.CPUTX(makeEthFrame(macC, swMAC, 0x0800), soc.CPUTag{PortMask: 1 << 1}, true); len(out) != 0 {
		t.Fatalf("CPUTX !Allow egressed disabled port 1: %+v", out)
	}
	// Known unicast to disabled port 1 with Allow=true and (1<<1)|(1<<2) falls back to allowed active port 2 only.
	if out := f.CPUTX(makeEthFrame(macC, swMAC, 0x0800), soc.CPUTag{PortMask: (1 << 1) | (1 << 2), Allow: true}, true); len(out) != 1 || out[0].Port != 2 {
		t.Fatalf("CPUTX Allow = %+v, want [Port:2]", out)
	}
	for _, e := range f.CPUTX(makeEthFrame(bcastMAC, swMAC, 0x0806), soc.CPUTag{}, false) {
		if e.Port == 1 {
			t.Fatal("untagged CPUTX egressed disabled port 1")
		}
	}

	// Reset restores admin-enabled state while preserving attachment and peer speed.
	f.SetPortSpeed(1, soc.Speed100M)
	f.Reset()
	if !f.IngressActive(1) {
		t.Fatal("IngressActive(1) = false after Reset")
	}
	wantPostReset := PortStatusSpeed100M | PortStatusDuplexBit | PortStatusNWayBit | PortStatusLinkBit
	if got := f.ASIC.ReadReg16(RegPort0Status + 1); got != wantPostReset {
		t.Fatalf("post-Reset PORT1_STATUS = 0x%04X, want 0x%04X", got, wantPostReset)
	}
}
