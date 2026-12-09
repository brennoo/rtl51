package soc

import (
	"bytes"
	"testing"

	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
)

func TestCodeBankerCommonCodeIsolationAndReset(t *testing.T) {
	raw := bytes.Repeat([]byte{0xFF}, 0x20000)
	raw[0], raw[1] = 0x00, 0x40
	raw[2] = 0x11

	fc, err := NewFlashController(raw, firmware.ImageInfo{})
	if err != nil {
		t.Fatalf("NewFlashController: %v", err)
	}
	banker := NewCodeBanker(fc)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)

	if got := banker.ReadCode(0x0000); got != 0x11 {
		t.Fatalf("initial ReadCode(0x0000) = 0x%02X, want 0x11", got)
	}
	fc.Data[2] = 0x99
	if got := banker.ReadCode(0x0000); got != 0x11 {
		t.Fatalf("CommonCode mutated without Reset: got 0x%02X, want 0x11", got)
	}
	banker.Reset()
	if got := banker.ReadCode(0x0000); got != 0x99 {
		t.Fatalf("ReadCode(0x0000) after Reset = 0x%02X, want 0x99", got)
	}
}

func TestCodeBankerPSBANKBounds(t *testing.T) {
	raw2M := bytes.Repeat([]byte{0xFF}, 0x200000)
	raw2M[0], raw2M[1] = 0x00, 0x40
	raw2M[0x004000] = 0xB1
	raw2M[0x0F8000] = 0x40
	raw2M[0x1F4000] = 0x55

	fc2M, err := NewFlashController(raw2M, firmware.ImageInfo{})
	if err != nil {
		t.Fatalf("NewFlashController(2M): %v", err)
	}
	b2M := NewCodeBanker(fc2M)
	c2M := mcs51.NewCPU(b2M.ReadCode)
	b2M.AttachCPU(c2M)

	for _, tc := range []struct {
		psbank byte
		want   byte
	}{
		{0x00, 0x00},
		{0x01, 0xB1},
		{0x40, 0x40},
		{0x55, 0x55},
		{0x56, 0xB1},
		{0xFF, 0xB1},
	} {
		c2M.SetRawSFR(mcs51.SFR_PSBANK, tc.psbank)
		if got := b2M.ReadCode(0x4000); got != tc.want {
			t.Errorf("2M PSBANK=0x%02X: ReadCode(0x4000) = 0x%02X, want 0x%02X", tc.psbank, got, tc.want)
		}
	}

	// Non-power-of-two image (192 KB -> enclosing 256 KB mask 0x3FFFF):
	// Bank 5 lands in unpopulated tail [0x30000, 0x40000) -> 0xFF.
	raw192K := bytes.Repeat([]byte{0xEE}, 0x30000)
	raw192K[0], raw192K[1] = 0x00, 0x40
	raw192K[0x004000] = 0xA5
	fc192K, err := NewFlashController(raw192K, firmware.ImageInfo{})
	if err != nil {
		t.Fatalf("NewFlashController(192K): %v", err)
	}
	b192K := NewCodeBanker(fc192K)
	c192K := mcs51.NewCPU(b192K.ReadCode)
	b192K.AttachCPU(c192K)

	c192K.SetRawSFR(mcs51.SFR_PSBANK, 0x05)
	if got := b192K.ReadCode(0x4000); got != 0xFF {
		t.Fatalf("192K PSBANK=0x05 unpopulated tail = 0x%02X, want 0xFF", got)
	}
	c192K.SetRawSFR(mcs51.SFR_PSBANK, 0x0B)
	if got := b192K.ReadCode(0xC000); got != 0xA5 {
		t.Fatalf("192K PSBANK=0x0B PC=0xC000 wrap = 0x%02X, want 0xA5", got)
	}
}

func TestCodeBankerLIFOStack(t *testing.T) {
	banker := NewCodeBanker(nil)
	cpu := mcs51.NewCPU(banker.ReadCode)
	banker.AttachCPU(cpu)

	cpu.WriteDirect(SFR_BANK_RET, 0x02)
	cpu.WriteDirect(SFR_BANK_RET, 0x03)
	cpu.WriteDirect(SFR_BANK_RET, 0x05)
	if got := banker.StackDepth(); got != 3 {
		t.Fatalf("StackDepth = %d, want 3", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x05 {
		t.Fatalf("pop 1 = 0x%02X, want 0x05", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x03 {
		t.Fatalf("pop 2 = 0x%02X, want 0x03", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x02 {
		t.Fatalf("pop 3 = 0x%02X, want 0x02", got)
	}
	if got := cpu.ReadDirect(SFR_BANK_RET); got != 0x02 {
		t.Fatalf("empty stack fallback = 0x%02X, want 0x02", got)
	}

	for i := range MaxBankStackDepth + 16 {
		cpu.WriteDirect(SFR_BANK_RET, byte(i+1))
	}
	if got := banker.StackDepth(); got != MaxBankStackDepth {
		t.Fatalf("StackDepth capped = %d, want %d", got, MaxBankStackDepth)
	}
	banker.Reset()
	if got := banker.StackDepth(); got != 0 {
		t.Fatalf("StackDepth after Reset = %d, want 0", got)
	}
}
