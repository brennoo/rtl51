package rtl8367_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/netbridge"
	"github.com/brennoo/rtl51/pkg/rtl8367"
	"github.com/brennoo/rtl51/pkg/soc"
)

func buildSyntheticTXSoC(t *testing.T, chipID uint16, frame []byte) *rtl8367.SoC {
	t.Helper()
	pkt := make([]byte, 8+len(frame))
	pkt[6] = byte(len(frame) >> 8)
	pkt[7] = byte(len(frame))
	copy(pkt[8:], frame)
	words8 := byte((len(pkt) + 7) / 8)

	// 8051 code: DMA pkt from XDATA 0x0200 -> TX ring (0x8000), kick RegNICTXCMDR (0x1A0D)=1, then SJMP $.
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
		0x80, 0xFE, // SJMP $
	}
	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code)

	s, err := rtl8367.NewSoC(raw, firmware.ImageInfo{
		Kind:           firmware.ImageKindFullManaged,
		ExpectedChipID: uint32(chipID),
		IP:             []byte{192, 168, 0, 1},
		MAC:            []byte{0x02, 0x36, 0x70, 0x00, 0x00, 0x01},
	}, nil)
	if err != nil {
		t.Fatalf("NewSoC: %v", err)
	}
	copy(s.CPU.XDATA[0x0200:], pkt)
	return s
}

func TestRTL8367NetbridgeUDPAndPcap(t *testing.T) {
	arpSrcMAC := [6]byte{0x02, 0x36, 0x70, 0x00, 0x00, 0x01}
	arpReq := make([]byte, 60)
	copy(arpReq[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(arpReq[6:12], arpSrcMAC[:])
	binary.BigEndian.PutUint16(arpReq[12:14], 0x0806)
	binary.BigEndian.PutUint16(arpReq[14:16], 1)      // Ethernet
	binary.BigEndian.PutUint16(arpReq[16:18], 0x0800) // IPv4
	arpReq[18], arpReq[19] = 6, 4
	binary.BigEndian.PutUint16(arpReq[20:22], 1) // ARP Request
	copy(arpReq[22:28], arpSrcMAC[:])
	copy(arpReq[28:32], []byte{192, 168, 0, 1})
	copy(arpReq[38:42], []byte{192, 168, 0, 2})

	sA := buildSyntheticTXSoC(t, rtl8367.ChipIDRTL8370B, arpReq)
	sB := buildSyntheticTXSoC(t, rtl8367.ChipIDRTL8367C, arpReq)

	pcapPath := filepath.Join(t.TempDir(), "rtl8367.pcapng")
	pcapSink, err := soc.OpenPcap(pcapPath, sA.BoardProfile(), sA.NumChipPorts(), sA.CPUPort())
	if err != nil {
		t.Fatalf("OpenPcap: %v", err)
	}
	sA.SetPcap(pcapSink)

	bridge, err := netbridge.NewBridgeOnPort(sA, 0)
	if err != nil {
		t.Fatalf("NewBridgeOnPort: %v", err)
	}
	defer bridge.Close()

	// Pair port 1 on sA (0x6368) with port 1 on sB (0x6367) via UDP links.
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

	// Step sA so its DW8051 transmits the ARP request: sA learns CPUMAC(), delivers to bridge (front port 0) and linkA -> linkB -> sB CPU.
	sA.StepBatch(64)
	if mac, ok := sA.CPUMAC(); !ok || mac != arpSrcMAC {
		t.Fatalf("CPUMAC() = (%x, %v), want %x", mac, ok, arpSrcMAC)
	}

	deadline := time.Now().Add(3 * time.Second)
	for sB.ASIC.ReadReg16(rtl8367.RegNICRXRDRL) == 0 {
		sB.StepBatch(8)
		if time.Now().After(deadline) {
			t.Fatal("sB never received ARP frame forwarded across sA -> UDP -> sB")
		}
		time.Sleep(time.Millisecond)
	}

	// Verify pcapng captured 11 IDBs (0..9 + CPU port 10) and at least one EPB.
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
			s, err := rtl8367.NewSoC(raw, info, &uart)
			if err != nil {
				t.Fatalf("NewSoC: %v", err)
			}

			mgmtChip, ok := s.BoardProfile().ChipPort(1)
			if !ok {
				t.Fatalf("board %+v has no front port 1", s.BoardProfile())
			}
			bridge, err := netbridge.NewBridgeOnPort(s, mgmtChip)
			if err != nil {
				t.Fatalf("NewBridgeOnPort: %v", err)
			}
			defer bridge.Close()

			ctx, cancel := context.WithCancel(t.Context())
			var wg sync.WaitGroup
			wg.Go(func() {
				for ctx.Err() == nil {
					s.StepBatch(20_000)
					time.Sleep(time.Microsecond)
				}
			})
			defer func() {
				cancel()
				wg.Wait()
			}()

			// Wait for SignCheck Pass. and switch HTTP listener readiness.
			deadline := time.Now().Add(60 * time.Second)
			for !strings.Contains(uart.String(), "SignCheck Pass.") {
				if time.Now().After(deadline) {
					t.Fatalf("timed out before SignCheck Pass.:\n%s", uart.String())
				}
				time.Sleep(10 * time.Millisecond)
			}

			// If DHCP is active, wait for lease acquisition to settle.
			for time.Now().Before(deadline) {
				_, pending, _ := s.ReadConfigIP()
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
