package firmware

import (
	"path/filepath"
	"testing"
)

// The chip a build targets is detected from its RTL8373-rejecting ID check or, for builds without
// one, from the model string in the compiled-in default config.
func TestExpectedChipIDOfBundledImages(t *testing.T) {
	for file, want := range map[string]uint32{
		"SWTG118AS-v2.0.bin":                  0x83730000,
		"SWTG018AS-A-v2.0.1.bin":              0x83730000,
		"S25G2109F-240710EN-U.bin":            0x83730000,
		"SWTG118AS-v1.0-unmanaged.bin":        0x83730000,
		"SWTG115AS-v2.0.bin":                  0x83720000, // ID check
		"S600WP-4GT-2SX-SEV1.9.bin":           0x83720000, // ID check
		"HRRF_V200.2.5_ZX310S-4T2XH_0422.bin": 0x83720000, // model string only
	} {
		_, info, err := LoadReadOnly(filepath.Join("..", "..", "firmwares", file))
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if info.ExpectedChipID != want {
			t.Errorf("%s: ExpectedChipID = 0x%08X, want 0x%08X", file, info.ExpectedChipID, want)
		}
	}
}

func TestExpectedChipIDFromDefaultConfigModelString(t *testing.T) {
	image := func(model string) []byte {
		data := make([]byte, 0x100)
		copy(data[0x40:], "#y#y\x00"+model+"\x00V1.9.2\x00")
		return data
	}
	if got := detectExpectedChipID(image("RTL8372")); got != 0x83720000 {
		t.Errorf("RTL8372 model string: 0x%08X, want 0x83720000", got)
	}
	if got := detectExpectedChipID(image("RTL8373")); got != 0x83730000 {
		t.Errorf("RTL8373 model string: 0x%08X, want 0x83730000", got)
	}
	if got := detectExpectedChipID(make([]byte, 0x100)); got != 0x83730000 {
		t.Errorf("no signature: 0x%08X, want the RTL8373 default", got)
	}
}
