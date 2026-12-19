package soc

import (
	"bytes"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/board"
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
		b := board.Profile{Name: "8GT+1SFP", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8}}
		sink, err := NewPcapSink(&buf, nil, b, 10, 9)
		if err != nil {
			t.Fatalf("NewPcapSink: %v", err)
		}
		sink.Record(0, PcapInbound, 100, make([]byte, 60))
		sink.Record(9, PcapOutbound, 200, make([]byte, 60))
		sink.Record(10, PcapInbound, 300, make([]byte, 60)) // out of range, ignored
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
		b := board.Profile{Name: "8GT", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7}}
		sink, err := NewPcapSink(&buf, nil, b, 11, 10)
		if err != nil {
			t.Fatalf("NewPcapSink: %v", err)
		}
		sink.Record(10, PcapInbound, 400, make([]byte, 60))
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

func extractEPBTimestamps(t *testing.T, raw []byte) []uint64 {
	t.Helper()
	var out []uint64
	for off := 0; off+8 <= len(raw); {
		btype := binary.LittleEndian.Uint32(raw[off:])
		blen := int(binary.LittleEndian.Uint32(raw[off+4:]))
		if blen < 12 || off+blen > len(raw) || binary.LittleEndian.Uint32(raw[off+blen-4:]) != uint32(blen) {
			t.Fatalf("invalid pcap block len %d at %d", blen, off)
		}
		if btype == 6 {
			hi := binary.LittleEndian.Uint32(raw[off+12:])
			lo := binary.LittleEndian.Uint32(raw[off+16:])
			out = append(out, uint64(hi)<<32|uint64(lo))
		}
		off += blen
	}
	return out
}

func TestPcapSinkEmulatedTimestampsAndMonotonicity(t *testing.T) {
	var buf bytes.Buffer
	b := board.Profile{Name: "8GT", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7}}
	sink, err := NewPcapSink(&buf, nil, b, 10, 9)
	if err != nil {
		t.Fatalf("NewPcapSink: %v", err)
	}

	pkt := make([]byte, 60)
	sink.Record(0, PcapInbound, 0, pkt)
	sink.Record(0, PcapInbound, 250_000, pkt)
	sink.Record(0, PcapOutbound, 100_000, pkt) // backwards: must clamp to 250_000
	sink.Record(9, PcapInbound, 5_000_000_123, pkt)

	if err := sink.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := extractEPBTimestamps(t, buf.Bytes())
	want := []uint64{0, 250_000, 250_000, 5_000_000_123}
	if len(got) != len(want) {
		t.Fatalf("EPB count = %d (%v), want %d (%v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("EPB[%d] timestamp = %d, want %d", i, got[i], want[i])
		}
	}
}

type livePcapWriter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	notify chan struct{}
}

func (w *livePcapWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	w.mu.Unlock()
	select {
	case w.notify <- struct{}{}:
	default:
	}
	return n, err
}

func (w *livePcapWriter) snapshot() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bytes.Clone(w.buf.Bytes())
}

func TestPcapSinkFlushesLiveBeforeClose(t *testing.T) {
	b := board.Profile{Name: "8GT", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7}}

	t.Run("writer_flushed_immediately", func(t *testing.T) {
		lw := &livePcapWriter{notify: make(chan struct{}, 16)}
		sink, err := NewPcapSink(lw, nil, b, 10, 9)
		if err != nil {
			t.Fatalf("NewPcapSink: %v", err)
		}
		defer func() { _ = sink.Close() }()

		waitEPBs := func(want int) []uint64 {
			deadline := time.After(2 * time.Second)
			for {
				if ts := extractEPBTimestamps(t, lw.snapshot()); len(ts) >= want {
					return ts
				}
				select {
				case <-lw.notify:
				case <-deadline:
					t.Fatalf("timed out waiting for %d live-flushed EPBs before Close", want)
				}
			}
		}

		sink.Record(0, PcapInbound, 42, make([]byte, 60))
		ts1 := waitEPBs(1)
		if len(ts1) != 1 || ts1[0] != 42 {
			t.Fatalf("live EPB timestamps after first Record = %v, want [42]", ts1)
		}

		sink.Record(1, PcapOutbound, 84, make([]byte, 60))
		ts2 := waitEPBs(2)
		if len(ts2) != 2 || ts2[1] != 84 {
			t.Fatalf("live EPB timestamps after second Record = %v, want [42 84]", ts2)
		}
	})

	t.Run("file_visible_on_disk_before_close", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "live.pcapng")
		sink, err := OpenPcap(path, b, 10, 9)
		if err != nil {
			t.Fatalf("OpenPcap: %v", err)
		}
		defer func() { _ = sink.Close() }()

		sink.Record(2, PcapInbound, 1234, make([]byte, 60))

		deadline := time.Now().Add(2 * time.Second)
		for {
			raw, err := os.ReadFile(path)
			if err == nil {
				if ts := extractEPBTimestamps(t, raw); len(ts) == 1 && ts[0] == 1234 {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for live-flushed EPB in OpenPcap file before Close")
			}
			time.Sleep(time.Millisecond)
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

func TestNewFlashControllerOwnership(t *testing.T) {
	raw := []byte{0x00, 0x40, 0x80, 0xFE}
	media := FlashMedia{Data: bytes.Clone(raw)}
	fc := NewFlashController(media)
	if &fc.Data[0] != &media.Data[0] {
		t.Fatal("NewFlashController re-copied media.Data instead of taking ownership")
	}
	fc.Data[0] = 0xAA
	if raw[0] != 0x00 {
		t.Fatal("mutating FlashController.Data affected caller raw slice")
	}
}

func TestIndependentChecksumOffloadsAndReason(t *testing.T) {
	srcMAC := [6]byte{0x02, 0, 0, 0, 0, 1}
	dstMAC := [6]byte{0x02, 0, 0, 0, 0, 2}

	t.Run("ipv4_and_l4_split", func(t *testing.T) {
		f1 := makeUDPIPv4Frame(srcMAC, dstMAC, 12)
		ComputeIPv4Checksum(f1)
		if binary.BigEndian.Uint16(f1[14+10:14+12]) == 0 {
			t.Fatal("ComputeIPv4Checksum did not populate IPv4 checksum")
		}
		if binary.BigEndian.Uint16(f1[14+20+6:14+20+8]) != 0 {
			t.Fatal("ComputeIPv4Checksum unexpectedly modified UDP checksum")
		}

		f2 := makeUDPIPv4Frame(srcMAC, dstMAC, 12)
		ComputeL4Checksum(f2)
		if binary.BigEndian.Uint16(f2[14+10:14+12]) != 0 {
			t.Fatal("ComputeL4Checksum unexpectedly modified IPv4 checksum")
		}
		if binary.BigEndian.Uint16(f2[14+20+6:14+20+8]) == 0 {
			t.Fatal("ComputeL4Checksum did not populate UDP checksum")
		}
	})

	t.Run("ipv6_vlan_l4", func(t *testing.T) {
		payload := []byte("v6-udp-test")
		udpLen := 8 + len(payload)
		frame := make([]byte, 18+40+udpLen)
		copy(frame[0:6], dstMAC[:])
		copy(frame[6:12], srcMAC[:])
		binary.BigEndian.PutUint16(frame[12:14], 0x8100)
		binary.BigEndian.PutUint16(frame[14:16], 100)
		binary.BigEndian.PutUint16(frame[16:18], 0x86DD)
		ip := frame[18:]
		ip[0] = 0x60
		binary.BigEndian.PutUint16(ip[4:6], uint16(udpLen))
		ip[6] = 17
		ip[7] = 64
		copy(ip[8:24], net.ParseIP("2001:db8::1").To16())
		copy(ip[24:40], net.ParseIP("2001:db8::2").To16())
		udp := ip[40:]
		binary.BigEndian.PutUint16(udp[0:2], 5000)
		binary.BigEndian.PutUint16(udp[2:4], 5001)
		binary.BigEndian.PutUint16(udp[4:6], uint16(udpLen))
		copy(udp[8:], payload)

		ComputeL4Checksum(frame)
		if binary.BigEndian.Uint16(udp[6:8]) == 0 {
			t.Fatal("ComputeL4Checksum did not populate IPv6 UDP checksum")
		}
		_, _, l3Err, l4Err := ClassifyRXFrame(frame, false, false)
		if l3Err || l4Err {
			t.Fatalf("ClassifyRXFrame IPv6 VLAN UDP errs = (%v, %v), want false, false", l3Err, l4Err)
		}
	})

	t.Run("cpu_tag_reason", func(t *testing.T) {
		eth := makeTestFrame(dstMAC, srcMAC, 0x0806, 46)
		tagged := FormatCPUTaggedFrameWithReason(eth, 0x1F, 0x0020, 0x0003)
		if tagged[15] != 0x1F {
			t.Fatalf("CPU tag reason = 0x%02X, want 0x1F", tagged[15])
		}
		untagged, tag, ok := ParseCPUTag(tagged)
		if !ok || !bytes.Equal(untagged, eth) || tag.Flags != 0x0020 || tag.PortMask != 0x0003 {
			t.Fatalf("ParseCPUTag after reason = (%v, %+v)", ok, tag)
		}
	})
}

func TestClassifyRXFrame(t *testing.T) {
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0x02, 0, 0, 0, 0, 2}

	// Valid IPv4 UDP with 802.1Q C-VLAN tag and extra Ethernet padding.
	udp := makeUDPIPv4Frame(src, dst, 4)
	ComputeChecksums(udp)
	cvlanUDP := append(bytes.Clone(udp[:12]), 0x81, 0x00, 0x00, 0x05)
	cvlanUDP = append(cvlanUDP, udp[12:]...)
	cvlanUDP = append(cvlanUDP, make([]byte, 10)...) // trailing L2 pad
	f1, f2, l3Err, l4Err := ClassifyRXFrame(cvlanUDP, true, false)
	if l3Err || l4Err {
		t.Fatalf("valid C-VLAN UDP flagged err (%v, %v)", l3Err, l4Err)
	}
	if f1&RXDescITag == 0 || f1&RXDescOTag != 0 || (f1>>RXDescL2FmtShift)&3 != RXDescL2FmtEthII {
		t.Fatalf("flags1 = 0x%02X, want ITag + EthII", f1)
	}
	if f2&RXDescCPUTag == 0 || f2&RXDescL34FmtMask != RXDescL34UDP || f2&RXDescFrag != 0 {
		t.Fatalf("flags2 = 0x%02X, want CPUTag + L34UDP", f2)
	}

	// IPv4 UDP with checksum 0 (disabled per RFC 768) must not set L4Err; bad L3/L4 must set bits.
	udpNoCsum := makeUDPIPv4Frame(src, dst, 4)
	ComputeIPv4Checksum(udpNoCsum)
	if _, _, l3Err, l4Err = ClassifyRXFrame(udpNoCsum, false, false); l3Err || l4Err {
		t.Fatalf("IPv4 UDP csum=0 flagged err (%v, %v)", l3Err, l4Err)
	}
	udpBad := bytes.Clone(udp)
	udpBad[14+10] ^= 0xFF
	udpBad[14+20+6] ^= 0xFF
	f1, _, l3Err, l4Err = ClassifyRXFrame(udpBad, false, true)
	if !l3Err || !l4Err || f1&(RXDescL3CsumErr|RXDescL4CsumErr|RXDescOversize) != (RXDescL3CsumErr|RXDescL4CsumErr|RXDescOversize) {
		t.Fatalf("bad checksums/oversize = flags1=0x%02X l3=%v l4=%v", f1, l3Err, l4Err)
	}

	// IPv4 fragmented TCP: RXDescFrag set and L4 checksum error suppressed.
	fragTCP := make([]byte, 14+20+20)
	copy(fragTCP[0:6], dst[:])
	copy(fragTCP[6:12], src[:])
	binary.BigEndian.PutUint16(fragTCP[12:14], 0x0800)
	fragTCP[14] = 0x45
	binary.BigEndian.PutUint16(fragTCP[16:18], 40)
	binary.BigEndian.PutUint16(fragTCP[20:22], 0x2001) // MF + offset 1
	fragTCP[22] = 64
	fragTCP[23] = 6
	ComputeIPv4Checksum(fragTCP)
	f1, f2, l3Err, l4Err = ClassifyRXFrame(fragTCP, false, false)
	if l3Err || l4Err || f2&RXDescFrag == 0 || f2&RXDescL34FmtMask != RXDescL34TCP || f1&RXDescL4CsumErr != 0 {
		t.Fatalf("fragmented TCP got f1=0x%02X f2=0x%02X l3=%v l4=%v", f1, f2, l3Err, l4Err)
	}

	// 802.3 LLC (BPDU) and SNAP + S-VLAN.
	llc := make([]byte, 60)
	binary.BigEndian.PutUint16(llc[12:14], 38)
	llc[14], llc[15], llc[16] = 0x42, 0x42, 0x03
	f1, f2, _, _ = ClassifyRXFrame(llc, false, false)
	if (f1>>RXDescL2FmtShift)&3 != RXDescL2FmtLLC || f2&RXDescL34FmtMask != RXDescL34Unknown {
		t.Fatalf("LLC got f1=0x%02X f2=0x%02X", f1, f2)
	}

	snap := make([]byte, 60)
	binary.BigEndian.PutUint16(snap[12:14], 0x88A8)
	binary.BigEndian.PutUint16(snap[16:18], 36)
	snap[18], snap[19], snap[20] = 0xAA, 0xAA, 0x03
	binary.BigEndian.PutUint16(snap[24:26], 0x0806)
	f1, f2, _, _ = ClassifyRXFrame(snap, false, false)
	if f1&RXDescOTag == 0 || (f1>>RXDescL2FmtShift)&3 != RXDescL2FmtSNAP || f2&RXDescL34FmtMask != RXDescL34ARP {
		t.Fatalf("S-VLAN SNAP ARP got f1=0x%02X f2=0x%02X", f1, f2)
	}

	// Truncated IPv4/IPv6 headers and inconsistent lengths set l3Err / RXDescL3CsumErr.
	truncV4 := make([]byte, 14+12)
	binary.BigEndian.PutUint16(truncV4[12:14], 0x0800)
	truncV4[14] = 0x45
	if f1, _, l3Err, _ := ClassifyRXFrame(truncV4, false, false); !l3Err || f1&RXDescL3CsumErr == 0 {
		t.Fatalf("short IPv4 header: f1=0x%02X l3Err=%v", f1, l3Err)
	}
	overTotalV4 := makeUDPIPv4Frame(src, dst, 4)
	ComputeChecksums(overTotalV4)
	binary.BigEndian.PutUint16(overTotalV4[14+2:14+4], 200)
	ComputeIPv4Checksum(overTotalV4)
	if f1, _, l3Err, _ := ClassifyRXFrame(overTotalV4, false, false); !l3Err || f1&RXDescL3CsumErr == 0 {
		t.Fatalf("IPv4 totalLen > frame len: f1=0x%02X l3Err=%v", f1, l3Err)
	}
	underTotalV4 := makeUDPIPv4Frame(src, dst, 4)
	binary.BigEndian.PutUint16(underTotalV4[14+2:14+4], 12)
	ComputeIPv4Checksum(underTotalV4)
	if f1, _, l3Err, _ := ClassifyRXFrame(underTotalV4, false, false); !l3Err || f1&RXDescL3CsumErr == 0 {
		t.Fatalf("IPv4 totalLen < ihl: f1=0x%02X l3Err=%v", f1, l3Err)
	}
	truncV6 := make([]byte, 14+30)
	binary.BigEndian.PutUint16(truncV6[12:14], 0x86DD)
	truncV6[14] = 0x60
	if f1, _, l3Err, _ := ClassifyRXFrame(truncV6, false, false); !l3Err || f1&RXDescL3CsumErr == 0 {
		t.Fatalf("short IPv6 header: f1=0x%02X l3Err=%v", f1, l3Err)
	}
	overPayloadV6 := make([]byte, 14+40+8)
	binary.BigEndian.PutUint16(overPayloadV6[12:14], 0x86DD)
	overPayloadV6[14] = 0x60
	binary.BigEndian.PutUint16(overPayloadV6[14+4:14+6], 100)
	overPayloadV6[14+6] = 17
	if f1, _, l3Err, _ := ClassifyRXFrame(overPayloadV6, false, false); !l3Err || f1&RXDescL3CsumErr == 0 {
		t.Fatalf("IPv6 payloadLen > remaining bytes: f1=0x%02X l3Err=%v", f1, l3Err)
	}
}

func TestComputeL4ChecksumSkipsFragments(t *testing.T) {
	src := [6]byte{0x02, 0, 0, 0, 0, 1}
	dst := [6]byte{0x02, 0, 0, 0, 0, 2}

	for _, tc := range []struct {
		name string
		frag uint16
	}{
		{"first_fragment_mf", 0x2000},
		{"subsequent_fragment", 0x0001},
	} {
		f := makeUDPIPv4Frame(src, dst, 8)
		binary.BigEndian.PutUint16(f[14+6:14+8], tc.frag)
		f[14+20+6], f[14+20+7] = 0x12, 0x34
		before := bytes.Clone(f)
		ComputeL4Checksum(f)
		if !bytes.Equal(f, before) {
			t.Fatalf("%s: ComputeL4Checksum modified fragmented payload: got % X, want % X", tc.name, f[14+20:], before[14+20:])
		}
	}
}
