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
		0x75, rtl8367.SFR_NIC_DATA_H, 0x02,
		0x75, rtl8367.SFR_NIC_DATA_L, 0x00,
		0x75, rtl8367.SFR_NIC_RING_H, 0x80,
		0x75, rtl8367.SFR_NIC_RING_L, 0x00,
		0x75, rtl8367.SFR_NIC_CTRL, words8,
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

func TestBootTPLinkSignCheckPass(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping long firmware boot test in -short mode")
	}

	fixtures := []string{
		"TL-SG108E_V5_Flash.bin",
		"SG108PE(UN) 5.0_1.0.1 Build 20260929 Rel.57069_up.bin",
		"TL-SG108Ev4.0_en_1.0.0_[20211021-rel.58928]_up.bin",
		"TL-SG105E(UN) 5.0_1.0.0 Build 20250710 Rel.71066_up.bin",
		"TL-SG105Ev4_en_1.0.0_[20181120-rel40476]_up.bin",
	}

	const maxBootCycles = 50_000_000
	const batchSteps = 50_000

	for _, relPath := range fixtures {
		t.Run(relPath, func(t *testing.T) {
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

			for m.Cycles() < maxBootCycles {
				m.StepBatch(batchSteps)
				if strings.Contains(uart.String(), "SignCheck Pass.") {
					return
				}
			}
			t.Fatalf("UART output did not reach \"SignCheck Pass.\" within %d cycles:\n%s", maxBootCycles, uart.String())
		})
	}
}

func TestBootTPLinkDHCPAndHTTP(t *testing.T) {
	if testing.Short() {
		t.Skip("boots full firmware with netbridge HTTP/DHCP")
	}

	fixtures := []string{
		"TL-SG108E_V5_Flash.bin",
		"SG108PE(UN) 5.0_1.0.1 Build 20260929 Rel.57069_up.bin",
		"TL-SG108Ev4.0_en_1.0.0_[20211021-rel.58928]_up.bin",
		"TL-SG105E(UN) 5.0_1.0.0 Build 20250710 Rel.71066_up.bin",
		"TL-SG105Ev4_en_1.0.0_[20181120-rel40476]_up.bin",
	}

	for _, relPath := range fixtures {
		t.Run(relPath, func(t *testing.T) {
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

			mgmtChip, ok := m.BoardProfile().ChipPort(1)
			if !ok {
				t.Fatalf("board %+v has no front port 1", m.BoardProfile())
			}
			bridge, err := netbridge.NewBridge(m, mgmtChip)
			if err != nil {
				t.Fatalf("NewBridge: %v", err)
			}
			defer bridge.Close()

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
			for !strings.Contains(uart.String(), "SignCheck Pass.") {
				if time.Now().After(deadline) {
					t.Fatalf("timed out before SignCheck Pass.:\n%s", uart.String())
				}
				time.Sleep(10 * time.Millisecond)
			}

			for time.Now().Before(deadline) {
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

			client := &http.Client{Timeout: 10 * time.Second}
			resp, err := client.Get("http://" + ln.Addr().String() + "/")
			if err != nil {
				t.Fatalf("HTTP GET /: %v", err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK || len(body) == 0 {
				t.Fatalf("HTTP status=%d bodyLen=%d", resp.StatusCode, len(body))
			}
		})
	}
}
