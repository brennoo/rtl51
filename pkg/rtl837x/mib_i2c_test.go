package rtl837x

import "testing"

// readMIB runs INDIRECT_ACCESS_CTRL (0x0F60) for hardware MIB id hw on port and returns the two result
// words: 0x0F64 (high word of a 64-bit counter, or the even 32-bit counter) and 0x0F68 [SDK].
func readMIB(t *testing.T, a *ASIC, port uint8, hw uint32) (f64, f68 uint32) {
	t.Helper()
	a.WriteReg(RegStatGet, hw<<5|uint32(port)<<1|1)
	if a.Regs[RegStatGet]&1 != 0 {
		t.Fatal("ACC_CMD did not self-clear")
	}
	return a.Regs[RegStatVHigh], a.Regs[RegStatVLow]
}

func frameTo(dst [6]byte, n int) []byte {
	f := make([]byte, n)
	copy(f, dst[:])
	f[11] = 1
	return f
}

func TestPortMIBCounters(t *testing.T) {
	s := newAttachSoC(t)
	a := s.ASIC
	host := s.Attach(4)
	bcast := [6]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

	s.IngressFrame(4, frameTo(bcast, 60))                              // 64 octets on the wire with FCS
	s.IngressFrame(4, frameTo([6]byte{0x01, 0x00, 0x5E, 0, 0, 1}, 96)) // multicast, 100 octets
	s.IngressFrame(4, frameTo([6]byte{0x02, 0, 0, 0, 0, 9}, 196))      // unicast, 200 octets
	s.StepBatch(1)

	if hi, lo := readMIB(t, a, 4, 0); hi != 0 || lo != 64+100+200 {
		t.Errorf("ifInOctets = %d:%d, want 364", hi, lo)
	}
	for _, tc := range []struct {
		name string
		hw   uint32
		want uint32
	}{{"ifInUcastPkts", 2, 1}, {"ifInMulticastPkts", 3, 1}, {"ifInBroadcastPkts", 4, 1}, {"RxGoodCnt", 47, 3}} {
		if hi, lo := readMIB(t, a, 4, tc.hw); hi != 0 || lo != tc.want {
			t.Errorf("%s = %d:%d, want %d", tc.name, hi, lo, tc.want)
		}
	}
	// 32-bit pairs: enum 42 rx 64-octet frames (even, 0x0F64) shares hardware id 21 with enum 43 tx 65-127.
	if rx64, _ := readMIB(t, a, 4, 21); rx64 != 1 {
		t.Errorf("rx_etherStatsPkts64Octets = %d, want 1", rx64)
	}
	if rx65, _ := readMIB(t, a, 4, 22); rx65 != 1 { // enum 44 rx 65-127
		t.Errorf("rx_etherStatsPkts65to127Octets = %d, want 1", rx65)
	}
	if rx128, _ := readMIB(t, a, 4, 23); rx128 != 1 { // enum 46 rx 128-255
		t.Errorf("rx_etherStatsPkts128to255Octets = %d, want 1", rx128)
	}
	if hi, lo := readMIB(t, a, 5, 0); hi != 0 || lo != 0 {
		t.Errorf("port 5 ifInOctets = %d:%d, want 0", hi, lo)
	}

	// A frame the engine sends out of port 4 counts as transmitted there.
	before := len(host.RX)
	s.routeEgressLocked([]Egress{{Port: 4, SrcPort: 5, Frame: frameTo(bcast, 60)}})
	if len(host.RX) != before+1 {
		t.Fatal("egress frame not delivered")
	}
	if _, lo := readMIB(t, a, 4, 1); lo != 64 {
		t.Errorf("ifOutOctets = %d, want 64", lo)
	}
	if _, lo := readMIB(t, a, 4, 7); lo != 1 {
		t.Errorf("ifOutBroadcastPkts = %d, want 1", lo)
	}
	if _, lo := readMIB(t, a, 4, 46); lo != 1 {
		t.Errorf("TxGoodCnt = %d, want 1", lo)
	}

	// A 64-bit counter returns its high word in 0x0F64.
	a.MIB[4][mibIfInOctets] = 0x1_0000_0005
	if hi, lo := readMIB(t, a, 4, 0); hi != 1 || lo != 5 {
		t.Errorf("64-bit split = %d:%d, want 1:5", hi, lo)
	}

	a.WriteReg(RegStatPortReset, 1<<4|4) // RST_PORT_FLAG | port
	if hi, lo := readMIB(t, a, 4, 0); hi != 0 || lo != 0 {
		t.Errorf("ifInOctets after port reset = %d:%d", hi, lo)
	}
	a.MIB[5][mibIfInOctets] = 9
	a.WriteReg(RegStatReset, 1) // RST_GLB_MIB
	if _, lo := readMIB(t, a, 5, 0); lo != 0 {
		t.Errorf("ifInOctets after global reset = %d", lo)
	}
}

func TestEgressQueueOverflowCountsAsOutDiscard(t *testing.T) {
	s := newAttachSoC(t)
	s.Attach(4)
	f := frameTo([6]byte{0x02, 0, 0, 0, 0, 9}, 60)
	for range MaxPortQueueDepth + 3 {
		s.routeEgressLocked([]Egress{{Port: 4, SrcPort: 5, Frame: f}})
	}
	if out, _ := readMIB(t, s.ASIC, 4, 8); out != 3 { // enum 16 ifOutDiscards
		t.Errorf("ifOutDiscards = %d, want 3", out)
	}
}

// i2cXfer runs one transfer on I2C master 1: dev in I2C_MST1_CTRL1 bits 9:3, RWOP bit 2, byte count
// minus one in bits 19:16, trigger bit 0, I2C_FAIL bit 1 [SDK].
func i2cXfer(a *ASIC, dev byte, write bool, mem byte, n int, data uint32) (out uint32, failed bool) {
	a.Regs[RegI2CRegAddr] = uint32(mem)
	ctrl := uint32(1)<<20 | uint32(n-1)<<16 | uint32(dev)<<3 | 1
	if write {
		a.Regs[RegI2CData] = data
		ctrl |= 1 << 2
	}
	a.WriteReg(RegI2CCtrl, ctrl)
	return a.Regs[RegI2CData], a.Regs[RegI2CCtrl]&(1<<1) != 0
}

func TestI2CAnswersOnlyAtThePSEAddress(t *testing.T) {
	a := NewASIC(0)
	if got, failed := i2cXfer(a, 0x0D, false, 0x0C, 1, 0); failed || got != 0x91 {
		t.Fatalf("PSE device id at 0x0D = 0x%X failed=%v, want 0x91", got, failed)
	}
	if a.Regs[RegI2CCtrl]&1 != 0 {
		t.Fatal("I2C_TRIG did not self-clear")
	}
	// An empty SFP cage (0x50 module data, 0x51 diagnostics) and any other address do not ACK.
	for _, dev := range []byte{0x50, 0x51, 0x00, 0x20} {
		if got, failed := i2cXfer(a, dev, false, 0x0C, 1, 0); !failed || got != 0xFF {
			t.Errorf("read at 0x%02X = 0x%X failed=%v, want 0xFF and I2C_FAIL", dev, got, failed)
		}
	}
	if _, failed := i2cXfer(a, 0x50, true, 0x14, 1, 0x00); !failed || a.PSERegs[0x14] != 0x0F {
		t.Errorf("write at 0x50 reached the PSE (PSE[0x14]=0x%02X failed=%v)", a.PSERegs[0x14], failed)
	}
	// A following good transfer clears I2C_FAIL.
	if _, failed := i2cXfer(a, 0x0D, true, 0x14, 1, 0x05); failed || a.PSERegs[0x14] != 0x05 {
		t.Errorf("PSE write: PSE[0x14]=0x%02X failed=%v", a.PSERegs[0x14], failed)
	}
}

func TestI2CMultiByteRead(t *testing.T) {
	a := NewASIC(0)
	// Supply voltage 0x02 (high) and 0x03 (low): bytes arrive LSB-first in the data register.
	if got, failed := i2cXfer(a, 0x0D, false, 0x02, 2, 0); failed || got != 0xC814 {
		t.Fatalf("2-byte read = 0x%X failed=%v, want 0xC814", got, failed)
	}
}
