package machine_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl8367"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/machine"
	"github.com/brennoo/rtl51/pkg/mcs51"
	"github.com/brennoo/rtl51/pkg/netbridge"
	"github.com/brennoo/rtl51/pkg/soc"
)

func buildSyntheticRTL8367TXMachine(t *testing.T, chipID uint16, frame []byte) *machine.Machine {
	t.Helper()
	pkt := make([]byte, 8+len(frame))
	pkt[6] = byte(len(frame) >> 8)
	pkt[7] = byte(len(frame))
	copy(pkt[8:], frame)
	words8 := byte((len(pkt) + 7) / 8)

	code := []byte{
		0x75, soc.SFR_NIC_DATA_H, 0x02,
		0x75, soc.SFR_NIC_DATA_L, 0x00,
		0x75, soc.SFR_NIC_RING_H, 0x80 | byte(rtl8367.NICRXRingBytes>>8),
		0x75, soc.SFR_NIC_RING_L, 0x00,
		0x75, soc.SFR_NIC_CTRL, words8,
		0x75, soc.SFR_REG_ADDRH, byte(rtl8367.RegNICTXCMDR >> 8),
		0x75, soc.SFR_REG_ADDRL, byte(rtl8367.RegNICTXCMDR & 0xFF),
		0x75, soc.SFR_REG_WR_H, 0x00,
		0x75, soc.SFR_REG_WR_L, 0x01,
		0x75, soc.SFR_EXEC_GO, soc.ExecWriteReg,
		0x80, 0xFE,
	}
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code)

	m, err := machine.New(raw, firmware.ImageInfo{
		Profile:        firmware.ProfileTPLinkEasySmart,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(chipID),
		IP:             []byte{192, 168, 0, 1},
		MAC:            []byte{0x02, 0x36, 0x70, 0x00, 0x00, 0x01},
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}
	copy(m.CPU.XDATA[0x0200:], pkt)
	return m
}

func TestRTL8367BoardDefaultsAndSoftResetViaReg1322(t *testing.T) {
	m5, err := machine.New(bytes.Repeat([]byte{0xFF}, 0x80000), firmware.ImageInfo{
		Profile:        firmware.ProfileTPLinkEasySmart,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(rtl8367.ChipIDRTL8367C),
	}, machine.Options{})
	if err != nil {
		t.Fatalf("New(RTL8367C): %v", err)
	}
	if b5 := m5.BoardProfile(); b5.Name != "5GT" || !slices.Equal(b5.FrontToChip, []uint8{0, 1, 2, 3, 4}) {
		t.Fatalf("RTL8367C Board = %+v, want 5GT", b5)
	}

	m8, err := machine.New(bytes.Repeat([]byte{0xFF}, 0x80000), firmware.ImageInfo{
		Profile:        firmware.ProfileTPLinkEasySmart,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
	}, machine.Options{})
	if err != nil {
		t.Fatalf("New(RTL8370B): %v", err)
	}
	if b8 := m8.BoardProfile(); b8.Name != "8GT" || !slices.Equal(b8.FrontToChip, []uint8{0, 1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("RTL8370B Board = %+v, want 8GT", b8)
	}

	var prog []byte
	emit := func(b ...byte) { prog = append(prog, b...) }
	movImm := func(addr, val byte) { emit(0x75, addr, val) }
	writeReg := func(reg, val uint16) {
		movImm(soc.SFR_REG_ADDRH, byte(reg>>8))
		movImm(soc.SFR_REG_ADDRL, byte(reg))
		movImm(soc.SFR_REG_WR_H, byte(val>>8))
		movImm(soc.SFR_REG_WR_L, byte(val))
		movImm(soc.SFR_EXEC_GO, soc.ExecWriteReg)
	}
	storeX := func(direct byte, xaddr uint16) {
		emit(0x90, byte(xaddr>>8), byte(xaddr), 0xE5, direct, 0xF0)
	}
	for _, b := range []byte("BOOT\n") {
		movImm(mcs51.SFR_SBUF, b)
	}
	writeReg(rtl8367.RegMagicID, rtl8367.MagicIDUnlock)
	movImm(soc.SFR_REG_ADDRH, byte(rtl8367.RegChipID>>8))
	movImm(soc.SFR_REG_ADDRL, byte(rtl8367.RegChipID&0xFF))
	emit(0xD2, soc.SFR_EXEC_GO) // SETB 0xA0
	storeX(soc.SFR_REG_RD_H, 0x0020)
	storeX(soc.SFR_REG_RD_L, 0x0021)

	movImm(soc.SFR_REG_ADDRH, byte(rtl8367.RegDW8051Rdy>>8))
	movImm(soc.SFR_REG_ADDRL, byte(rtl8367.RegDW8051Rdy&0xFF))
	movImm(soc.SFR_EXEC_GO, soc.ExecReadReg)
	storeX(soc.SFR_REG_RD_H, 0x0022)
	storeX(soc.SFR_REG_RD_L, 0x0023)

	emit(0x90, 0x00, 0x30, 0x74, 0xA5, 0xF0)
	movImm(0x40, 0x5A)
	writeReg(rtl8367.RegDW8051Rdy, 0x0011)
	writeReg(rtl8367.RegChipReset, rtl8367.SwitchResetBit)
	movImm(soc.SFR_REG_ADDRH, byte(rtl8367.RegChipReset>>8))
	movImm(soc.SFR_REG_ADDRL, byte(rtl8367.RegChipReset&0xFF))
	movImm(soc.SFR_EXEC_GO, soc.ExecReadReg)
	storeX(soc.SFR_REG_RD_H, 0x0024)
	storeX(soc.SFR_REG_RD_L, 0x0025)
	for range 64 {
		emit(0x00)
	}
	writeReg(rtl8367.RegChipReset, rtl8367.DW8051ResetBit)
	emit(0x80, 0xFE)

	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], prog)

	var uart bytes.Buffer
	m, err := machine.New(raw, firmware.ImageInfo{
		Profile:        firmware.ProfileTPLinkEasySmart,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(rtl8367.ChipIDRTL8367C),
	}, machine.Options{SerialOut: &uart})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}
	f := m.Fabric.(*rtl8367.Fabric)
	switchResets := 0
	origSwitchReset := f.ASIC.OnSwitchReset
	f.ASIC.OnSwitchReset = func() {
		switchResets++
		if origSwitchReset != nil {
			origSwitchReset()
		}
	}
	m.Attach(1)
	m.Flash.Data[0x7FF00] = 0x77

	for m.ResetCount() == 0 && m.Cycles() < 5000 {
		m.StepBatch(1)
	}
	if m.ResetCount() != 1 || switchResets != 1 {
		t.Fatalf("ResetCount=%d switchResets=%d, want 1 and 1", m.ResetCount(), switchResets)
	}
	if m.CPU.IRAM[0x40] != 0 || m.CPU.XDATA[0x0030] != 0 {
		t.Fatal("IRAM or XDATA not cleared on softReset")
	}
	cyclesAtReset := m.Cycles()
	if m.CyclesSinceReset() >= cyclesAtReset {
		t.Fatalf("CyclesSinceReset=%d, want < %d", m.CyclesSinceReset(), cyclesAtReset)
	}
	if got := f.ASIC.ReadReg16(rtl8367.RegDW8051Rdy); got != rtl8367.DW8051RdyDefault {
		t.Fatalf("RegDW8051Rdy after softReset = 0x%04X, want 0x%04X", got, rtl8367.DW8051RdyDefault)
	}
	if m.Flash.Data[0x7FF00] != 0x77 {
		t.Fatalf("Flash.Data[0x7FF00] lost: 0x%02X", m.Flash.Data[0x7FF00])
	}
	if got := f.ASIC.ReadReg16(rtl8367.RegPort0Status + 1); got&rtl8367.PortStatusLinkBit == 0 {
		t.Fatalf("port 1 link lost across softReset: 0x%04X", got)
	}

	m.StepBatch(80)
	if uart.String() != "BOOT\nBOOT\n" {
		t.Fatalf("UART = %q, want %q", uart.String(), "BOOT\nBOOT\n")
	}
	if got := binary.BigEndian.Uint16(m.CPU.XDATA[0x0020:]); got != rtl8367.ChipIDRTL8367C {
		t.Fatalf("post-reset SETB 0xA0 ChipID = 0x%04X, want 0x%04X", got, rtl8367.ChipIDRTL8367C)
	}
	if got := binary.BigEndian.Uint16(m.CPU.XDATA[0x0022:]); got != rtl8367.DW8051RdyDefault {
		t.Fatalf("post-reset RegDW8051Rdy = 0x%04X, want 0x%04X", got, rtl8367.DW8051RdyDefault)
	}
	if got := binary.BigEndian.Uint16(m.CPU.XDATA[0x0024:]); got != 0 {
		t.Fatalf("SwitchResetBit did not self-clear: 0x%04X", got)
	}
}

func TestRTL8367NetbridgeUDPAndPcap(t *testing.T) {
	arpSrcMAC := [6]byte{0x02, 0x36, 0x70, 0x00, 0x00, 0x01}
	arpReq := make([]byte, 60)
	copy(arpReq[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(arpReq[6:12], arpSrcMAC[:])
	binary.BigEndian.PutUint16(arpReq[12:14], 0x0806)
	binary.BigEndian.PutUint16(arpReq[14:16], 1)
	binary.BigEndian.PutUint16(arpReq[16:18], 0x0800)
	arpReq[18], arpReq[19] = 6, 4
	binary.BigEndian.PutUint16(arpReq[20:22], 1)
	copy(arpReq[22:28], arpSrcMAC[:])
	copy(arpReq[28:32], []byte{192, 168, 0, 1})
	copy(arpReq[38:42], []byte{192, 168, 0, 2})

	sA := buildSyntheticRTL8367TXMachine(t, rtl8367.ChipIDRTL8370B, arpReq)
	sB := buildSyntheticRTL8367TXMachine(t, rtl8367.ChipIDRTL8367C, arpReq)

	pcapPath := filepath.Join(t.TempDir(), "rtl8367.pcapng")
	pcapSink, err := soc.OpenPcap(pcapPath, sA.BoardProfile(), sA.NumChipPorts(), sA.CPUPort())
	if err != nil {
		t.Fatalf("OpenPcap: %v", err)
	}
	sA.SetPcap(pcapSink)

	bridge, err := netbridge.NewBridge(sA, 0)
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	defer bridge.Close()

	linkB, err := netbridge.StartUDPLink(t.Context(), sB, 1, "127.0.0.1:0", "")
	if err != nil {
		t.Fatalf("StartUDPLink(B): %v", err)
	}
	defer linkB.Close()
	linkA, err := netbridge.StartUDPLink(t.Context(), sA, 1, "127.0.0.1:0", linkB.Addr().String())
	if err != nil {
		t.Fatalf("StartUDPLink(A): %v", err)
	}
	defer linkA.Close()

	sA.StepBatch(64)
	if mac, ok := sA.CPUMAC(); !ok || mac != arpSrcMAC {
		t.Fatalf("CPUMAC() = (%x, %v), want %x", mac, ok, arpSrcMAC)
	}

	deadline := time.Now().Add(3 * time.Second)
	fB := sB.Fabric.(*rtl8367.Fabric)
	for fB.ASIC.ReadReg16(rtl8367.RegNICRXRDRL) == 0 {
		sB.StepBatch(8)
		if time.Now().After(deadline) {
			t.Fatal("sB never received ARP frame forwarded across sA -> UDP -> sB")
		}
		time.Sleep(time.Millisecond)
	}

	sA.SetPcap(nil)
	if err := pcapSink.Close(); err != nil {
		t.Fatalf("pcapSink.Close: %v", err)
	}
	pcapRaw, err := os.ReadFile(pcapPath)
	if err != nil {
		t.Fatalf("ReadFile(pcap): %v", err)
	}
	if len(pcapRaw) < 28 || binary.LittleEndian.Uint32(pcapRaw) != 0x0A0D0D0A {
		t.Fatal("missing pcapng SHB")
	}
	var idbs, epbs int
	for off := 0; off+8 <= len(pcapRaw); {
		btype := binary.LittleEndian.Uint32(pcapRaw[off:])
		blen := int(binary.LittleEndian.Uint32(pcapRaw[off+4:]))
		if blen < 12 || off+blen > len(pcapRaw) {
			t.Fatalf("corrupt pcapng block at %d (len=%d)", off, blen)
		}
		switch btype {
		case 1:
			idbs++
		case 6:
			epbs++
		}
		off += blen
	}
	if idbs != int(sA.NumChipPorts()) || idbs != 11 {
		t.Fatalf("pcap IDBs = %d, want 11", idbs)
	}
	if epbs == 0 {
		t.Fatal("pcap recorded zero enhanced packet blocks")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Contains(s string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Contains(b.buf.Bytes(), []byte(s))
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TP-Link v4/v5 RSA-1024 SignCheck prints "SignCheck Pass." within ~424-465M DW8051 cycles
// (observed at 450M-464M on TL-SG108E v4.0 tplink.save.bin); 600M provides ~30% headroom.
const tplinkSignCheckMaxCycles = 600_000_000

func TestBootTPLinkSignCheckPass(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping long firmware boot test in -short mode")
	}

	fixtures := []string{
		"SG108PE(UN) 5.0_1.0.1 Build 20260929 Rel.57069_up.bin",
		"TL-SG108Ev4.0_en_1.0.0_[20211021-rel.58928]_up.bin",
		"TL-SG105E(UN) 5.0_1.0.0 Build 20250710 Rel.71066_up.bin",
		"TL-SG105Ev4_en_1.0.0_[20181120-rel40476]_up.bin",
	}

	const batchSteps = 50_000

	for _, relPath := range fixtures {
		t.Run(relPath, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join("..", "..", "firmwares", relPath)
			testfw.Require(t, p)

			raw, info, err := firmware.LoadReadOnly(p)
			if err != nil {
				t.Fatalf("LoadReadOnly: %v", err)
			}

			var uart bytes.Buffer
			m, err := machine.New(raw, info, machine.Options{SerialOut: &uart})
			if err != nil {
				t.Fatalf("machine.New: %v", err)
			}

			for m.Cycles() < tplinkSignCheckMaxCycles {
				m.StepBatch(batchSteps)
				if bytes.Contains(uart.Bytes(), []byte("SignCheck Pass.")) {
					return
				}
			}
			t.Fatalf("UART output did not reach \"SignCheck Pass.\" within %d cycles:\n%s", tplinkSignCheckMaxCycles, uart.String())
		})
	}
}

func TestBootTPLinkDHCPAndHTTP(t *testing.T) {
	if testing.Short() {
		t.Skip("boots full firmware with netbridge HTTP/DHCP")
	}

	fixtures := []string{
		"SG108PE(UN) 5.0_1.0.1 Build 20260929 Rel.57069_up.bin",
		"TL-SG108Ev4.0_en_1.0.0_[20211021-rel.58928]_up.bin",
		"TL-SG105E(UN) 5.0_1.0.0 Build 20250710 Rel.71066_up.bin",
		"TL-SG105Ev4_en_1.0.0_[20181120-rel40476]_up.bin",
	}

	for _, relPath := range fixtures {
		t.Run(relPath, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join("..", "..", "firmwares", relPath)
			testfw.Require(t, p)

			raw, info, err := firmware.LoadReadOnly(p)
			if err != nil {
				t.Fatalf("LoadReadOnly: %v", err)
			}

			var uart syncBuffer
			m, err := machine.New(raw, info, machine.Options{SerialOut: &uart})
			if err != nil {
				t.Fatalf("machine.New: %v", err)
			}

			mgmtChip, ok := m.BoardProfile().ChipPort(1)
			if !ok {
				t.Fatalf("board %+v has no front port 1", m.BoardProfile())
			}
			bridge, err := netbridge.NewBridge(m, mgmtChip)
			if err != nil {
				t.Fatalf("NewBridge: %v", err)
			}
			defer bridge.Close()

			// Step synchronously to "SignCheck Pass." with a deterministic cycle budget so
			// RSA-1024 verification is immune to wall-clock slowdowns (e.g., under -race).
			passed := false
			for m.Cycles() < tplinkSignCheckMaxCycles {
				m.StepBatch(50_000)
				if uart.Contains("SignCheck Pass.") {
					passed = true
					break
				}
			}
			if !passed {
				t.Fatalf("UART output did not reach \"SignCheck Pass.\" within %d cycles:\n%s", tplinkSignCheckMaxCycles, uart.String())
			}

			ctx, cancel := context.WithCancel(t.Context())
			var wg sync.WaitGroup
			wg.Go(func() {
				for ctx.Err() == nil {
					m.StepBatch(20_000)
					time.Sleep(time.Microsecond)
				}
			})
			defer func() {
				cancel()
				wg.Wait()
			}()

			deadline := time.Now().Add(60 * time.Second)
			for time.Until(deadline) > 0 {
				_, pending, _ := m.ReadConfigIP()
				if !pending {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}

			ln, err := bridge.StartTCPProxy(ctx, "127.0.0.1:0", 80)
			if err != nil {
				t.Fatalf("StartTCPProxy: %v", err)
			}
			defer ln.Close()

			client := &http.Client{
				Timeout:   30 * time.Second,
				Transport: &http.Transport{DisableKeepAlives: true},
			}
			var lastErr error
			var lastStatus, lastBodyLen int
			for time.Until(deadline) > 0 {
				resp, err := client.Get("http://" + ln.Addr().String() + "/")
				if err != nil {
					lastErr = err
				} else {
					body, readErr := io.ReadAll(resp.Body)
					resp.Body.Close()
					lastStatus = resp.StatusCode
					lastBodyLen = len(body)
					if readErr == nil && resp.StatusCode == http.StatusOK && len(body) > 0 {
						return
					}
					lastErr = readErr
				}
				time.Sleep(100 * time.Millisecond)
			}
			t.Fatalf("HTTP GET / did not succeed before deadline: status=%d bodyLen=%d err=%v\n%s", lastStatus, lastBodyLen, lastErr, uart.String())
		})
	}
}

func TestRTL8367PortMIBAccountingAndDrops(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	raw[2] = 0x80 // SJMP $
	raw[3] = 0xFE

	m, err := machine.New(raw, firmware.ImageInfo{
		Profile:        firmware.ProfileTPLinkEasySmart,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
	}, machine.Options{})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}
	a := m.Fabric.(*rtl8367.Fabric).ASIC
	m.Attach(0)
	att1 := m.Attach(1)
	m.Attach(2)
	m.Attach(3)

	macA := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A}
	macB := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0B}
	mkFrame := func(dst, src [6]byte, n int, etype uint16) []byte {
		f := make([]byte, n)
		copy(f[0:6], dst[:])
		copy(f[6:12], src[:])
		binary.BigEndian.PutUint16(f[12:14], etype)
		return f
	}

	// Seed macB on port 1.
	m.IngressFrame(1, mkFrame(macA, macB, 60, 0x0800))
	m.StepBatch(1)
	for len(att1.RX) > 0 {
		<-att1.RX
	}

	// Forwarded unicast (60B), multicast (96B), and broadcast (120B) from port 0.
	m.IngressFrame(0, mkFrame(macB, macA, 60, 0x0800))
	m.IngressFrame(0, mkFrame([6]byte{0x01, 0x00, 0x5E, 0x01, 0x02, 0x03}, macA, 96, 0x0800))
	m.IngressFrame(0, mkFrame([6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, macA, 120, 0x0806))
	m.StepBatch(1)

	if got := a.ReadMIB64(0, rtl8367.MIBOffIfInOctets); got != 64+100+124 {
		t.Fatalf("port 0 ifInOctets = %d, want %d", got, 64+100+124)
	}
	if got := a.ReadMIB32(0, rtl8367.MIBOffEtherStatsPkts64); got != 1 {
		t.Fatalf("port 0 pkts64 = %d, want 1", got)
	}
	if got := a.ReadMIB32(0, rtl8367.MIBOffEtherStatsPkts65to127); got != 2 {
		t.Fatalf("port 0 pkts65to127 = %d, want 2", got)
	}
	if got := a.ReadMIB64(1, rtl8367.MIBOffIfOutOctets); got != 64+100+124 {
		t.Fatalf("port 1 ifOutOctets = %d, want %d", got, 64+100+124)
	}
	if got := a.ReadMIB32(1, rtl8367.MIBOffIfOutUcastPkts); got != 1 {
		t.Fatalf("port 1 ifOutUcastPkts = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, rtl8367.MIBOffIfOutMulticastPkts); got != 1 {
		t.Fatalf("port 1 ifOutMulticastPkts = %d, want 1", got)
	}
	if got := a.ReadMIB32(1, rtl8367.MIBOffIfOutBroadcastPkts); got != 1 {
		t.Fatalf("port 1 ifOutBroadcastPkts = %d, want 1", got)
	}

	// Admin-disable port 2, flood ingress queue on disabled port 2 (counts no RX/dropEvents),
	// flood ingress queue on enabled port 3 (counts etherStatsDropEvents + dot1dTpPortInDiscards),
	// and flood egress attachment att1 (counts ifOutDiscards on port 1).
	a.WriteReg16(rtl8367.GPHYDirectBase|(2<<5), 0x1140|fabric.BMCRPowerDown)
	for range soc.MaxPortQueueDepth + 3 {
		m.IngressFrame(2, mkFrame(macB, macA, 60, 0x0800))
		m.IngressFrame(3, mkFrame(macB, macA, 60, 0x0800))
	}
	if got := a.ReadMIB32(2, rtl8367.MIBOffEtherStatsDropEvents); got != 0 {
		t.Fatalf("admin-disabled port 2 etherStatsDropEvents = %d, want 0", got)
	}
	if got := a.ReadMIB32(3, rtl8367.MIBOffEtherStatsDropEvents); got != 3 {
		t.Fatalf("port 3 etherStatsDropEvents = %d, want 3", got)
	}
	if got := a.ReadMIB32(3, rtl8367.MIBOffDot1dTpPortInDiscards); got != 3 {
		t.Fatalf("port 3 dot1dTpPortInDiscards = %d, want 3", got)
	}
	// Drain queued port-3 frames before overflowing att1 via port 0.
	m.StepBatch(1)
	for len(att1.RX) > 0 {
		<-att1.RX
	}
	preOutDisc1 := a.ReadMIB32(1, rtl8367.MIBOffIfOutDiscards)
	for range cap(att1.RX) + 2 {
		m.IngressFrame(0, mkFrame(macB, macA, 60, 0x0800))
		m.StepBatch(1)
	}
	if got := a.ReadMIB32(1, rtl8367.MIBOffIfOutDiscards) - preOutDisc1; got != 2 {
		t.Fatalf("port 1 ifOutDiscards delta = %d, want 2", got)
	}
}

func TestRTL8367ResetModesClearAllVolatileState(t *testing.T) {
	macSw := [6]byte{0x02, 0x36, 0x70, 0xAA, 0xBB, 0xCC}
	macPeer := [6]byte{0x02, 0x36, 0x70, 0x00, 0x00, 0x05}
	macStatic := [6]byte{0x02, 0x11, 0x22, 0x33, 0x44, 0x55}

	for _, tc := range []struct {
		name           string
		resetBit       uint16
		wantSoftReset  bool
		wantTraceOp    string
		preserveDW8051 bool
	}{
		{name: "SwitchResetBit", resetBit: rtl8367.SwitchResetBit, wantSoftReset: false, wantTraceOp: "switch-reset", preserveDW8051: true},
		{name: "ChipResetBit", resetBit: rtl8367.ChipResetBit, wantSoftReset: true, wantTraceOp: "soft-reset", preserveDW8051: false},
		{name: "DW8051ResetBit", resetBit: rtl8367.DW8051ResetBit, wantSoftReset: true, wantTraceOp: "soft-reset", preserveDW8051: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := bytes.Repeat([]byte{0xFF}, 0x80000)
			raw[0], raw[1] = 0x00, 0x40
			raw[2] = 0x80 // SJMP $
			raw[3] = 0xFE
			const markerOff = 0x30210
			raw[markerOff] = 0x5A

			var traceBuf bytes.Buffer
			tr := soc.NewTracer(&traceBuf, soc.TraceReset, soc.TraceJSONL)
			m, err := machine.New(raw, firmware.ImageInfo{
				Profile:        firmware.ProfileTPLinkEasySmart,
				Kind:           firmware.ImageKindFullManaged,
				ChipFamily:     chip.FamilyRTL8367,
				ExpectedChipID: uint32(rtl8367.ChipIDRTL8370B),
			}, machine.Options{Tracer: tr})
			if err != nil {
				t.Fatalf("machine.New: %v", err)
			}
			f := m.Fabric.(*rtl8367.Fabric)
			a := f.ASIC

			att1 := m.Attach(1)
			m.Attach(2)
			m.SetPortSpeed(1, soc.Speed100M)
			m.StepBatch(16)
			cyclesBefore := m.Cycles()

			// Dirty switchcore state across every L2/VLAN/LAG/IGMP/RLDP/PHY/MIB/NIC subsystem.
			a.WriteReg16(rtl8367.RegDW8051Rdy, 0x0011)
			a.WriteReg16(rtl8367.RegVLANCtrl, rtl8367.VLANCtrlEnableBit)
			a.WriteReg16(rtl8367.RegVLANIngress, 0x07FF)
			a.WriteReg16(rtl8367.RegTableWriteData0, 0x0007)
			a.WriteReg16(rtl8367.RegTableAccessAddr, 100)
			a.WriteReg16(rtl8367.RegTableAccessCtrl, rtl8367.TableCmdWrite|rtl8367.TableTypeCVLAN)
			rec := rtl8367.EncodeL2Unicast(macStatic, 100, 0, true, 1, true, 0)
			for i := range uint16(6) {
				a.WriteReg16(rtl8367.RegTableWriteData0+i, rec[i])
			}
			a.WriteReg16(rtl8367.RegTableAccessCtrl, rtl8367.TableCmdWrite|rtl8367.TableTypeL2)
			a.WriteReg16(rtl8367.RegLUTPort0LearnLimit+1, 5)
			a.WriteReg16(rtl8367.RegLUTCfg, 0x00F8)
			a.WriteReg16(rtl8367.RegPortIsolationBase+1, 0x0001)
			a.WriteReg16(rtl8367.RegMSTI0Ctrl0, 0x0000)
			a.WriteReg16(rtl8367.RegRMACtrl00, 0x0100)
			a.WriteReg16(rtl8367.RegPortTrunkGroupMask, 0x0003)
			a.WriteReg16(rtl8367.RegPortTrunkCtrl, 0x0007)
			a.SetIGMPAction(1, fabric.IGMPv2, fabric.IGMPActionDrop)
			a.WriteReg16(rtl8367.RegUnknIP4MCBehavior0, 0x0055)
			a.WriteReg16(rtl8367.RegUnknUCFloodMask, 0x0002)
			a.WriteReg16(rtl8367.RegRLDPRetryPeriodChk, 1000)
			a.SetRLDPMagic(macSw)
			a.WriteReg16(rtl8367.RegRLDPTxPortMask, 0x0003)
			a.WriteReg16(rtl8367.RegRLDPCtrl0, rtl8367.RLDPEnableBit)
			f.Switch.MAC = macSw
			probes := f.SecondTick()
			for _, e := range probes {
				if e.Port == 1 {
					f.Ingress(2, e.Frame)
					break
				}
			}
			a.WriteReg16(rtl8367.GPHYDirectBase|(2<<5), 0x1140|fabric.BMCRPowerDown)
			a.CountRX(1, make([]byte, 64))
			f.InjectCPURX(make([]byte, 60), 1, 0)
			m.CPU.PC = 0x0002
			m.CPU.IRAM[0x40] = 0xA5
			m.CPU.XDATA[0x0042] = 0x5A

			// Trigger reset via split indirect 16-bit SFR register bus.
			a.WriteReg16(rtl8367.RegChipReset, tc.resetBit)
			m.StepBatch(4)

			if got := a.ReadReg16(rtl8367.RegChipReset); got != 0 {
				t.Fatalf("RegChipReset = %#04x, want 0", got)
			}
			if got := a.ReadReg16(rtl8367.RegDW8051Rdy); got != rtl8367.DW8051RdyDefault {
				t.Fatalf("RegDW8051Rdy = %#04x, want %#04x", got, rtl8367.DW8051RdyDefault)
			}
			if a.VLANEnabled() || a.ReadReg16(rtl8367.RegVLANIngress) != 0 {
				t.Fatal("VLAN control/ingress not cleared on reset")
			}
			if mbr, _, _, _ := a.CVLANEntry(100); mbr != 0 {
				t.Fatalf("CVLAN[100] mbr = %#x, want 0", mbr)
			}
			if _, ok := a.LookupL2Unicast(macStatic, 100, 0, true); ok {
				t.Fatal("static LUT entry survived reset")
			}
			if got := a.PortLearnLimit(1); got != rtl8367.LUTMaxEntries {
				t.Fatalf("PortLearnLimit(1) = %d, want %d", got, rtl8367.LUTMaxEntries)
			}
			if got := a.ReadReg16(rtl8367.RegLUTCfg); got != 0 {
				t.Fatalf("RegLUTCfg = %#04x, want 0", got)
			}
			if got := a.PortIsolationMask(1); got != rtl8367.PortIsolationDefault {
				t.Fatalf("PortIsolationMask(1) = %#04x, want %#04x", got, rtl8367.PortIsolationDefault)
			}
			if got := a.STPState(1); got != fabric.STPForwarding {
				t.Fatalf("STPState(1) = %v, want Forwarding", got)
			}
			if got := a.ReadReg16(rtl8367.RegRMACtrl00); got != 0x0080 {
				t.Fatalf("RegRMACtrl00 = %#04x, want 0x0080", got)
			}
			if got := a.TrunkMembers(0); got != 0 {
				t.Fatalf("TrunkMembers(0) = %#04x, want 0", got)
			}
			if got := a.IGMPAction(1, fabric.IGMPv2); got != fabric.IGMPActionASIC {
				t.Fatalf("IGMPAction(1, IGMPv2) = %v, want ASIC default", got)
			}
			if got := a.ReadReg16(rtl8367.RegUnknIP4MCBehavior0); got != 0 {
				t.Fatalf("RegUnknIP4MCBehavior0 = %#04x, want 0", got)
			}
			if got := a.ReadReg16(rtl8367.RegUnknUCFloodMask); got != rtl8367.PortIsolationDefault {
				t.Fatalf("RegUnknUCFloodMask = %#04x, want %#04x", got, rtl8367.PortIsolationDefault)
			}
			if a.RLDPEnabled() || a.ReadReg16(rtl8367.RegRLDPLoopPortMask) != 0 || a.ReadReg16(rtl8367.RegRLDPTxPortMask) != rtl8367.RLDPTxMaskDefault {
				t.Fatalf("RLDP state survived reset: en=%v loop=%#04x tx=%#04x", a.RLDPEnabled(), a.ReadReg16(rtl8367.RegRLDPLoopPortMask), a.ReadReg16(rtl8367.RegRLDPTxPortMask))
			}
			if !f.IngressActive(2) {
				t.Fatal("port 2 remained admin-disabled after reset")
			}
			if got := a.ReadMIB32(1, rtl8367.MIBOffIfInUcastPkts); got != 0 {
				t.Fatalf("port 1 MIB ifInUcastPkts = %d, want 0", got)
			}
			if got := f.NIC.Core().RXQueueLen(); got != 0 {
				t.Fatalf("NIC RXQueueLen = %d, want 0", got)
			}

			// Preserved across all reset modes: flash NVRAM, attachments, peer speed, and monotonic Cycles.
			if got := m.FlashBytes(); got[markerOff] != 0x5A {
				t.Fatalf("flash marker = %#02x, want 0x5A", got[markerOff])
			}
			if st := a.ReadReg16(rtl8367.RegPort0Status + 1); st&rtl8367.PortStatusLinkBit == 0 || (st&rtl8367.PortStatusSpeedMask) != rtl8367.PortStatusSpeed100M {
				t.Fatalf("port 1 status after reset = %#04x, want link-up 100M", st)
			}
			if m.Cycles() <= cyclesBefore {
				t.Fatalf("CPU.Cycles did not stay monotonic: before=%d after=%d", cyclesBefore, m.Cycles())
			}

			// Verify post-reset traffic works cleanly through preserved attachments.
			for len(att1.RX) > 0 {
				<-att1.RX
			}
			bcast := make([]byte, 60)
			copy(bcast[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
			copy(bcast[6:12], macPeer[:])
			binary.BigEndian.PutUint16(bcast[12:14], 0x0806)
			m.IngressFrame(2, bcast)
			m.StepBatch(1)
			select {
			case <-att1.RX:
			default:
				t.Fatal("port 1 attachment did not receive post-reset broadcast")
			}

			// Check DW8051 state and TraceReset event separation between switch-only vs soft-reset.
			if tc.wantSoftReset {
				if m.ResetCount() != 1 || m.CPU.IRAM[0x40] != 0 || m.CPU.XDATA[0x0042] != 0 {
					t.Fatalf("soft-reset failed to reset DW8051: resets=%d iram=%#x xdata=%#x", m.ResetCount(), m.CPU.IRAM[0x40], m.CPU.XDATA[0x0042])
				}
			} else {
				if m.ResetCount() != 0 || m.CPU.IRAM[0x40] != 0xA5 || m.CPU.XDATA[0x0042] != 0x5A {
					t.Fatalf("switch-only reset unexpectedly modified DW8051 state: resets=%d iram=%#x xdata=%#x", m.ResetCount(), m.CPU.IRAM[0x40], m.CPU.XDATA[0x0042])
				}
			}
			if !strings.Contains(traceBuf.String(), tc.wantTraceOp) {
				t.Fatalf("trace log %q missing %q", traceBuf.String(), tc.wantTraceOp)
			}
		})
	}
}

func TestRTL8367NICResetBitPreservesSwitchcoreAndCPU(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	raw[2] = 0x80 // SJMP $
	raw[3] = 0xFE

	var traceBuf bytes.Buffer
	tr := soc.NewTracer(&traceBuf, soc.TraceReset, soc.TraceJSONL)
	m, err := machine.New(raw, firmware.ImageInfo{
		Profile:        firmware.ProfileTPLinkEasySmart,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL8367,
		ExpectedChipID: uint32(rtl8367.ChipIDRTL8367C),
	}, machine.Options{Tracer: tr})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}
	f := m.Fabric.(*rtl8367.Fabric)
	a := f.ASIC

	// Configure stock TP-Link ring bounds (rxStop=0x02FF, txStop=0x03FE), dirty switchcore, MIB, CPU, and NIC.
	a.WriteReg16(rtl8367.RegNICRXBuffCtrlL, 0xFF)
	a.WriteReg16(rtl8367.RegNICRXBuffCtrlH, 0x02)
	a.WriteReg16(rtl8367.RegNICTXBuffCtrlL, 0xFE)
	a.WriteReg16(rtl8367.RegNICTXBuffCtrlH, 0x03)
	a.WriteReg16(rtl8367.RegVLANCtrl, rtl8367.VLANCtrlEnableBit)
	mac := [6]byte{0x02, 0x36, 0x70, 0x12, 0x34, 0x56}
	rec := rtl8367.EncodeL2Unicast(mac, 1, 0, true, 1, true, 0)
	for i := range uint16(6) {
		a.WriteReg16(rtl8367.RegTableWriteData0+i, rec[i])
	}
	a.WriteReg16(rtl8367.RegTableAccessCtrl, rtl8367.TableCmdWrite|rtl8367.TableTypeL2)
	a.CountRX(1, make([]byte, 64))
	f.InjectCPURX(make([]byte, 60), 1, 0)

	m.CPU.PC = 0x0002
	m.CPU.IRAM[0x40] = 0xA5
	m.CPU.XDATA[0x0042] = 0x5A

	a.WriteReg16(rtl8367.RegChipReset, rtl8367.NICResetBit)

	if got := a.ReadReg16(rtl8367.RegChipReset); got != 0 {
		t.Fatalf("RegChipReset = %#04x, want 0", got)
	}
	if f.NIC.Core().RXQueueLen() != 0 || a.ReadReg16(rtl8367.RegNICIMS) != 0 {
		t.Fatalf("NIC state not cleared: rxQueue=%d ims=%#04x", f.NIC.Core().RXQueueLen(), a.ReadReg16(rtl8367.RegNICIMS))
	}
	if got := (a.ReadReg16(rtl8367.RegNICTXBuffCtrlH) << 8) | a.ReadReg16(rtl8367.RegNICTXBuffCtrlL); got != 0x03FE {
		t.Fatalf("txStop after NICResetBit = %#04x, want 0x03FE", got)
	}
	if got := (a.ReadReg16(rtl8367.RegNICRXBuffCtrlH) << 8) | a.ReadReg16(rtl8367.RegNICRXBuffCtrlL); got != 0x02FF {
		t.Fatalf("rxStop after NICResetBit = %#04x, want 0x02FF", got)
	}
	if got := (a.ReadReg16(rtl8367.RegNICCTXCPRH) << 8) | a.ReadReg16(rtl8367.RegNICCTXCPRL); got != 0x0300 {
		t.Fatalf("TX slot pointer after NICResetBit = %#04x, want 0x0300", got)
	}
	if !a.VLANEnabled() {
		t.Fatal("VLAN control cleared by NICResetBit")
	}
	if _, ok := a.LookupL2Unicast(mac, 1, 0, true); !ok {
		t.Fatal("L2 LUT entry cleared by NICResetBit")
	}
	if got := a.ReadMIB32(1, rtl8367.MIBOffIfInUcastPkts); got != 1 {
		t.Fatalf("MIB counter cleared by NICResetBit: got %d, want 1", got)
	}
	if m.ResetCount() != 0 || m.CPU.PC != 0x0002 || m.CPU.IRAM[0x40] != 0xA5 || m.CPU.XDATA[0x0042] != 0x5A {
		t.Fatalf("CPU state altered by NICResetBit: resets=%d pc=%#04x iram=%#02x xdata=%#02x",
			m.ResetCount(), m.CPU.PC, m.CPU.IRAM[0x40], m.CPU.XDATA[0x0042])
	}
	if !strings.Contains(traceBuf.String(), `"nic-reset"`) {
		t.Fatalf("trace log %q missing nic-reset", traceBuf.String())
	}
}
