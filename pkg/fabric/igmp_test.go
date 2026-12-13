package fabric

import (
	"encoding/binary"
	"testing"
)

func buildIGMPTestFrame(ihlWords uint8, proto byte, payload []byte) Frame {
	ihl := int(ihlWords) * 4
	total := ihl + len(payload)
	raw := make([]byte, max(60, 14+total))
	copy(raw[0:6], []byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0x01})
	copy(raw[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A})
	binary.BigEndian.PutUint16(raw[12:14], 0x0800)
	l3 := raw[14:]
	l3[0] = (4 << 4) | (ihlWords & 0x0F)
	binary.BigEndian.PutUint16(l3[2:4], uint16(total))
	l3[9] = proto
	copy(l3[ihl:], payload)
	f, _ := ParseFrame(raw)
	return f
}

func buildMLDTestFrame(hopByHop bool, icmpType byte, payloadLen int) Frame {
	hdrLen := 40
	hbhLen := 0
	if hopByHop {
		hbhLen = 8
	}
	l3Len := hdrLen + hbhLen + payloadLen
	raw := make([]byte, max(64, 14+l3Len))
	copy(raw[0:6], []byte{0x33, 0x33, 0x00, 0x00, 0x00, 0x01})
	copy(raw[6:12], []byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x0A})
	binary.BigEndian.PutUint16(raw[12:14], 0x86DD)
	l3 := raw[14:]
	l3[0] = 0x60
	binary.BigEndian.PutUint16(l3[4:6], uint16(hbhLen+payloadLen))
	off := 40
	if hopByHop {
		l3[6] = 0
		l3[off] = 58 // ICMPv6
		l3[off+1] = 0
		off += 8
	} else {
		l3[6] = 58
	}
	l3[off] = icmpType
	f, _ := ParseFrame(raw)
	return f
}

func TestClassifyIGMPMLD(t *testing.T) {
	tests := []struct {
		name      string
		f         *Frame
		want      IGMPProtocol
		wantShift uint8
		wantOK    bool
	}{
		{"nil", nil, IGMPProtoNone, 0, false},
		{"IGMPv1 report", func() *Frame { f := buildIGMPTestFrame(6, 2, make([]byte, 8)); f.Body[2+24] = 0x12; return &f }(), IGMPv1, 0, true},
		{"IGMPv2 report", func() *Frame { f := buildIGMPTestFrame(5, 2, make([]byte, 8)); f.Body[2+20] = 0x16; return &f }(), IGMPv2, 2, true},
		{"IGMPv2 leave", func() *Frame { f := buildIGMPTestFrame(5, 2, make([]byte, 8)); f.Body[2+20] = 0x17; return &f }(), IGMPv2, 2, true},
		{"IGMPv3 report", func() *Frame { f := buildIGMPTestFrame(5, 2, make([]byte, 12)); f.Body[2+20] = 0x22; return &f }(), IGMPv3, 4, true},
		{"IGMPv1 query", func() *Frame { f := buildIGMPTestFrame(5, 2, make([]byte, 8)); f.Body[2+20] = 0x11; return &f }(), IGMPv1, 0, true},
		{"IGMPv2 query", func() *Frame {
			f := buildIGMPTestFrame(5, 2, []byte{0x11, 100, 0, 0, 0, 0, 0, 0})
			return &f
		}(), IGMPv2, 2, true},
		{"IGMPv3 query", func() *Frame {
			p := make([]byte, 12)
			p[0], p[1] = 0x11, 100
			f := buildIGMPTestFrame(5, 2, p)
			return &f
		}(), IGMPv3, 4, true},
		{"UDP not IGMP", func() *Frame { f := buildIGMPTestFrame(5, 17, make([]byte, 8)); f.Body[2+20] = 0x16; return &f }(), IGMPProtoNone, 0, false},
		{"bad IHL", func() *Frame { f := buildIGMPTestFrame(4, 2, make([]byte, 8)); return &f }(), IGMPProtoNone, 0, false},
		{"MLDv1 report", func() *Frame { f := buildMLDTestFrame(true, 131, 24); return &f }(), MLDv1, 6, true},
		{"MLDv1 done", func() *Frame { f := buildMLDTestFrame(false, 132, 24); return &f }(), MLDv1, 6, true},
		{"MLDv2 report", func() *Frame { f := buildMLDTestFrame(true, 143, 24); return &f }(), MLDv2, 8, true},
		{"MLDv1 query", func() *Frame { f := buildMLDTestFrame(true, 130, 24); return &f }(), MLDv1, 6, true},
		{"MLDv2 query", func() *Frame { f := buildMLDTestFrame(true, 130, 28); return &f }(), MLDv2, 8, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyIGMPMLD(tc.f)
			if got != tc.want {
				t.Fatalf("ClassifyIGMPMLD() = %v, want %v", got, tc.want)
			}
			sh, ok := got.Shift()
			if ok != tc.wantOK || sh != tc.wantShift {
				t.Fatalf("Shift() = (%d, %v), want (%d, %v)", sh, ok, tc.wantShift, tc.wantOK)
			}
		})
	}
}

func TestMulticastMACHelpers(t *testing.T) {
	if !IsIPv4MulticastMAC([]byte{0x01, 0x00, 0x5E, 0x00, 0x00, 0x01}) {
		t.Fatal("expected 01:00:5E MAC to match IsIPv4MulticastMAC")
	}
	if IsIPv4MulticastMAC([]byte{0x01, 0x00, 0x5F, 0x00, 0x00, 0x01}) || IsIPv4MulticastMAC([]byte{0x01, 0x00, 0x5E}) {
		t.Fatal("unexpected IsIPv4MulticastMAC match")
	}
	if !IsIPv6MulticastMAC([]byte{0x33, 0x33, 0x00, 0x00, 0x00, 0x01}) {
		t.Fatal("expected 33:33 MAC to match IsIPv6MulticastMAC")
	}
	if IsIPv6MulticastMAC([]byte{0x33, 0x34, 0x00, 0x00, 0x00, 0x01}) {
		t.Fatal("unexpected IsIPv6MulticastMAC match")
	}
}
