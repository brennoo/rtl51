package soc

import (
	"bytes"
	"encoding/binary"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
)

func TestParsePortSpeedAndString(t *testing.T) {
	cases := []struct {
		in   string
		want PortSpeed
		str  string
	}{
		{"", SpeedAuto, "auto"},
		{"auto", SpeedAuto, "auto"},
		{"10m", Speed10M, "10M"},
		{"100mbps", Speed100M, "100M"},
		{"1G", Speed1000M, "1000M"},
		{"2.5G", Speed2500M, "2500M"},
		{"5g", Speed5G, "5G"},
		{"10gbps", Speed10G, "10G"},
	}
	for _, tc := range cases {
		got, err := ParsePortSpeed(tc.in)
		if err != nil {
			t.Fatalf("ParsePortSpeed(%q): %v", tc.in, err)
		}
		if got != tc.want || got.String() != tc.str {
			t.Fatalf("ParsePortSpeed(%q) = (%v, %q), want (%v, %q)", tc.in, got, got.String(), tc.want, tc.str)
		}
	}
	if _, err := ParsePortSpeed("40G"); err == nil {
		t.Fatal("ParsePortSpeed(40G) succeeded, want error")
	}
}

func TestParsePortMapAndBoardProfile(t *testing.T) {
	const mask8372 = 0x01F8 // chip ports 3..8
	b, err := ParsePortMap("4,5,6,7,8,3", mask8372)
	if err != nil {
		t.Fatalf("ParsePortMap: %v", err)
	}
	if b.Name != "custom" || !slices.Equal(b.FrontToChip, []uint8{4, 5, 6, 7, 8, 3}) {
		t.Fatalf("BoardProfile = %+v", b)
	}
	if cp, ok := b.ChipPort(1); !ok || cp != 4 {
		t.Fatalf("ChipPort(1) = (%d, %v), want (4, true)", cp, ok)
	}
	if _, ok := b.ChipPort(0); ok {
		t.Fatal("ChipPort(0) = true, want false")
	}
	if fp, ok := b.FrontPort(3); !ok || fp != 6 {
		t.Fatalf("FrontPort(3) = (%d, %v), want (6, true)", fp, ok)
	}
	if _, ok := b.FrontPort(0); ok {
		t.Fatal("FrontPort(0) = true, want false")
	}

	for _, bad := range []string{"", "0,4,5", "4,4", "9", "16", "abc"} {
		if _, err := ParsePortMap(bad, mask8372); err == nil {
			t.Fatalf("ParsePortMap(%q) succeeded, want error", bad)
		}
	}
}

func TestCPUTagRoundTrip(t *testing.T) {
	eth := make([]byte, 60)
	copy(eth[0:6], []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	copy(eth[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01})
	binary.BigEndian.PutUint16(eth[12:14], 0x0806)

	tagged := FormatCPUTaggedFrame(eth, 0x0080, 0x8004)
	if len(tagged) != len(eth)+8 {
		t.Fatalf("len(tagged) = %d, want %d", len(tagged), len(eth)+8)
	}
	gotEth, tag, ok := ParseCPUTag(tagged)
	if !ok {
		t.Fatal("ParseCPUTag returned ok=false")
	}
	if !bytes.Equal(gotEth, eth) {
		t.Fatalf("untagged eth mismatch")
	}
	if tag.Flags != 0x0080 || tag.PortMask != 0x0004 || !tag.Allow {
		t.Fatalf("tag = %+v, want Flags=0x0080 PortMask=0x0004 Allow=true", tag)
	}
	if _, _, ok := ParseCPUTag(eth); ok {
		t.Fatal("ParseCPUTag accepted untagged frame")
	}
}

func TestComputeChecksums(t *testing.T) {
	buildIPv4UDP := func(vlan bool, udpPayload []byte) []byte {
		l3Off := 14
		if vlan {
			l3Off = 18
		}
		ipLen := 20 + 8 + len(udpPayload)
		frame := make([]byte, l3Off+ipLen)
		if vlan {
			binary.BigEndian.PutUint16(frame[12:14], 0x8100)
			binary.BigEndian.PutUint16(frame[14:16], 10)
			binary.BigEndian.PutUint16(frame[16:18], 0x0800)
		} else {
			binary.BigEndian.PutUint16(frame[12:14], 0x0800)
		}
		ip := frame[l3Off:]
		ip[0] = 0x45
		binary.BigEndian.PutUint16(ip[2:4], uint16(ipLen))
		ip[8] = 64
		ip[9] = 17
		copy(ip[12:16], net.IPv4(192, 168, 2, 1).To4())
		copy(ip[16:20], net.IPv4(192, 168, 2, 100).To4())
		udp := ip[20:]
		binary.BigEndian.PutUint16(udp[0:2], 67)
		binary.BigEndian.PutUint16(udp[2:4], 68)
		binary.BigEndian.PutUint16(udp[4:6], uint16(8+len(udpPayload)))
		copy(udp[8:], udpPayload)
		return frame
	}

	for _, vlan := range []bool{false, true} {
		frame := buildIPv4UDP(vlan, []byte("hello-soc"))
		ComputeChecksums(frame)
		l3Off := 14
		if vlan {
			l3Off = 18
		}
		ip := frame[l3Off:]
		if binary.BigEndian.Uint16(ip[10:12]) == 0 {
			t.Fatalf("vlan=%v: IPv4 checksum remained zero", vlan)
		}
		if onesComplementSum(ip[:20], 0) != 0 {
			t.Fatalf("vlan=%v: IPv4 header checksum failed verification", vlan)
		}
		l4 := ip[20:]
		if binary.BigEndian.Uint16(l4[6:8]) == 0 {
			t.Fatalf("vlan=%v: UDP checksum remained zero", vlan)
		}
		pseudo := pseudoHeaderSum(ip[12:16], ip[16:20], 17, len(l4))
		if onesComplementSum(l4, pseudo) != 0 {
			t.Fatalf("vlan=%v: UDP checksum failed verification", vlan)
		}
	}
}

func TestNewPcapSinkGenericTopology(t *testing.T) {
	extractIDBs := func(raw []byte) []string {
		var names []string
		for off := 0; off+8 <= len(raw); {
			btype := binary.LittleEndian.Uint32(raw[off:])
			blen := int(binary.LittleEndian.Uint32(raw[off+4:]))
			if blen < 12 || off+blen > len(raw) {
				t.Fatalf("invalid pcap block len %d at %d", blen, off)
			}
			if btype == 1 {
				// IDB: 16B header, opt_code=2 (2B), opt_len (2B), name...
				optLen := int(binary.LittleEndian.Uint16(raw[off+18:]))
				names = append(names, string(raw[off+20:off+20+optLen]))
			}
			off += blen
		}
		return names
	}

	t.Run("rtl837x_10_ports_cpu9", func(t *testing.T) {
		var buf bytes.Buffer
		board := BoardProfile{Name: "8GT+1SFP", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8}}
		sink, err := NewPcapSink(&buf, nil, board, 10, 9)
		if err != nil {
			t.Fatalf("NewPcapSink: %v", err)
		}
		sink.Record(0, PcapInbound, make([]byte, 60))
		sink.Record(9, PcapOutbound, make([]byte, 60))
		sink.Record(10, PcapInbound, make([]byte, 60)) // out of range, ignored
		if err := sink.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		ids := extractIDBs(buf.Bytes())
		if len(ids) != 10 || ids[9] != "cpu9" || ids[0] != "port1-chip0" {
			t.Fatalf("IDBs = %v", ids)
		}
	})

	t.Run("rtl8370b_11_ports_cpu10", func(t *testing.T) {
		var buf bytes.Buffer
		board := BoardProfile{Name: "8GT", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7}}
		sink, err := NewPcapSink(&buf, nil, board, 11, 10)
		if err != nil {
			t.Fatalf("NewPcapSink: %v", err)
		}
		sink.Record(10, PcapInbound, make([]byte, 60))
		if err := sink.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		raw := buf.Bytes()
		ids := extractIDBs(raw)
		if len(ids) != 11 || ids[10] != "cpu10" || !strings.HasPrefix(ids[8], "chip8") {
			t.Fatalf("IDBs = %v", ids)
		}
		// Verify EPB was emitted for port 10.
		epbCount := 0
		for off := 0; off+8 <= len(raw); {
			btype := binary.LittleEndian.Uint32(raw[off:])
			blen := int(binary.LittleEndian.Uint32(raw[off+4:]))
			if btype == 6 {
				epbCount++
			}
			off += blen
		}
		if epbCount != 1 {
			t.Fatalf("EPB count = %d, want 1", epbCount)
		}
	})
}

func TestParseEthernet(t *testing.T) {
	dst := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	src := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}

	t.Run("untagged", func(t *testing.T) {
		raw := testEthFrame(dst, src, -1, 0x0806)
		etype, tci, tagged, body, ok := ParseEthernet(raw)
		if !ok || tagged || tci != 0 || etype != 0x0806 || len(body) != len(raw)-12 {
			t.Fatalf("untagged = (0x%04X, 0x%04X, %v, len=%d, %v)", etype, tci, tagged, len(body), ok)
		}
	})

	t.Run("vlan_and_priority_tagged", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			tci  uint16
		}{
			{"vid_10", 0x000A},
			{"priority_only_vid_0", 0xA000},
		} {
			t.Run(tc.name, func(t *testing.T) {
				raw := testEthFrame(dst, src, int(tc.tci), 0x0800)
				etype, tci, tagged, body, ok := ParseEthernet(raw)
				if !ok || !tagged || tci != tc.tci || etype != 0x0800 || len(body) != len(raw)-16 {
					t.Fatalf("tagged = (0x%04X, 0x%04X, %v, len=%d, %v)", etype, tci, tagged, len(body), ok)
				}
			})
		}
	})

	t.Run("truncated", func(t *testing.T) {
		if _, _, _, _, ok := ParseEthernet(make([]byte, 13)); ok {
			t.Fatal("13-byte frame parsed cleanly, want ok=false")
		}
		tagged16 := make([]byte, 17)
		tagged16[12], tagged16[13] = 0x81, 0x00
		if _, _, _, _, ok := ParseEthernet(tagged16); ok {
			t.Fatal("17-byte 802.1Q frame parsed cleanly, want ok=false")
		}
	})
}

func TestNewFlashControllerFromImageOwnership(t *testing.T) {
	raw := []byte{0x00, 0x40, 0x80, 0xFE}
	img, err := firmware.ProvisionFlash(raw, firmware.ImageInfo{Profile: firmware.ProfileUnmanaged})
	if err != nil {
		t.Fatalf("ProvisionFlash: %v", err)
	}
	fc := NewFlashControllerFromImage(img)
	if &fc.Data[0] != &img.Data[0] {
		t.Fatal("NewFlashControllerFromImage re-copied img.Data instead of taking ownership")
	}
	fc.Data[0] = 0xAA
	if raw[0] != 0x00 {
		t.Fatal("mutating FlashController.Data affected caller raw slice")
	}
}
