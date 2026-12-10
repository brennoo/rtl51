package rtl8367

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/firmware"
)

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
			s, err := NewSoC(raw, info, &uart)
			if err != nil {
				t.Fatalf("NewSoC: %v", err)
			}

			for s.Cycles() < maxBootCycles {
				s.StepBatch(batchSteps)
				if strings.Contains(uart.String(), "SignCheck Pass.") {
					return
				}
			}
			t.Fatalf("UART output did not reach \"SignCheck Pass.\" within %d cycles:\n%s", maxBootCycles, uart.String())
		})
	}
}
