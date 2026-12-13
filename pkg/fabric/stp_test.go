package fabric

import "testing"

func TestIsBPDU(t *testing.T) {
	if !IsBPDU([]byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00}) {
		t.Fatal("expected 01:80:C2:00:00:00 to be recognized as BPDU")
	}
	for _, tc := range [][]byte{
		{0x01, 0x80, 0xC2, 0x00, 0x00, 0x01},
		{0x01, 0x80, 0xC2, 0x00, 0x00, 0x0E},
		{0x01, 0x80, 0xC2, 0x00, 0x00},
		{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF},
	} {
		if IsBPDU(tc) {
			t.Fatalf("IsBPDU(%x) = true, want false", tc)
		}
	}
}

func TestClassifyRMA(t *testing.T) {
	tests := []struct {
		name      string
		dst       []byte
		wantKind  RMAKind
		wantIndex uint8
	}{
		{
			name:      "BPDU",
			dst:       []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x00},
			wantKind:  RMAReserved,
			wantIndex: 0x00,
		},
		{
			name:      "LACP/Pause range",
			dst:       []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x02},
			wantKind:  RMAReserved,
			wantIndex: 0x02,
		},
		{
			name:      "LLDP",
			dst:       []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x0E},
			wantKind:  RMAReserved,
			wantIndex: 0x0E,
		},
		{
			name:      "Upper reserved bound",
			dst:       []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x2F},
			wantKind:  RMAReserved,
			wantIndex: 0x2F,
		},
		{
			name:     "Out of reserved range",
			dst:      []byte{0x01, 0x80, 0xC2, 0x00, 0x00, 0x30},
			wantKind: RMANone,
		},
		{
			name:     "CDP",
			dst:      []byte{0x01, 0x00, 0x0C, 0xCC, 0xCC, 0xCC},
			wantKind: RMACDP,
		},
		{
			name:     "CSSTP",
			dst:      []byte{0x01, 0x00, 0x0C, 0xCC, 0xCC, 0xCD},
			wantKind: RMACSSTP,
		},
		{
			name:     "Unicast",
			dst:      []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55},
			wantKind: RMANone,
		},
		{
			name:     "Short slice",
			dst:      []byte{0x01, 0x80, 0xC2, 0x00, 0x00},
			wantKind: RMANone,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kind, idx := ClassifyRMA(tc.dst)
			if kind != tc.wantKind || idx != tc.wantIndex {
				t.Fatalf("ClassifyRMA(%x) = (%v, %#02x), want (%v, %#02x)", tc.dst, kind, idx, tc.wantKind, tc.wantIndex)
			}
		})
	}
}
