package main

import (
	"bytes"
	"encoding/json/v2"
	"net"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/firmware"
)

func TestInspectTextAndJSONCapabilityAware(t *testing.T) {
	t.Run("tplink_hides_otp_and_shows_factory_signcheck_and_spec", func(t *testing.T) {
		info := firmware.ImageInfo{
			Path:            "sg108e.bin",
			Size:            0x200000,
			ActiveFlashSize: 0x200000,
			Container:       firmware.ContainerFull,
			Profile:         firmware.ProfileTPLinkEasySmart,
			ChipFamily:      chip.FamilyRTL8367,
			Kind:            firmware.ImageKindFullManaged,
			OTPAlgo:         firmware.OTPAlgoNone,
			ExpectedChipID:  uint32(chip.IDRTL8370B),
			SerialBaud:      38400,
			MAC:             net.HardwareAddr{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF},
			IP:              net.IPv4(192, 168, 0, 1),
			Factory: &firmware.FactoryInfo{
				Model:           "TL-SG108E",
				HardwareVersion: "TL-SG108E 5.0",
				FirmwareVersion: "1.0.0",
			},
			SignCheck: &firmware.SignCheckInfo{
				PublicKeyBlobs:   1,
				PublicKeyOffsets: []int{0x1D054},
				SignaturePresent: true,
				PatchedOnBoot:    true,
				Status:           "present (re-signed on boot)",
			},
		}

		var text bytes.Buffer
		writeInspectText(&text, info)
		out := text.String()
		if strings.Contains(out, "OTP Security Algo") {
			t.Fatalf("unexpected OTP line for TP-Link image:\n%s", out)
		}
		for _, want := range []string{
			"Factory Model:     TL-SG108E",
			"Hardware Version:  TL-SG108E 5.0",
			"Firmware Version:  1.0.0",
			"SignCheck:         present (re-signed on boot) (1 RSA-1024 key blob(s))",
			"SignCheck Keys:    0x01D054",
			"Patched on Boot:   yes (in-memory only; input file unchanged)",
			"Chip Spec:",
			"16-bit split",
			"RTL8370B (8 front ports, CPU port 10, mask 0x00FF, max 1000 Mbps)",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("text output missing %q:\n%s", want, out)
			}
		}

		var jsonBuf bytes.Buffer
		if err := writeInspectJSON(&jsonBuf, info); err != nil {
			t.Fatalf("writeInspectJSON: %v", err)
		}
		var decoded inspectDocument
		if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v\nraw=%s", err, jsonBuf.String())
		}
		if decoded.OTPAlgo != "" || decoded.Factory == nil || decoded.Factory.Model != "TL-SG108E" ||
			decoded.SignCheck == nil || decoded.SignCheck.Status != "present (re-signed on boot)" ||
			!decoded.SignCheck.PatchedOnBoot || len(decoded.SignCheck.PublicKeyOffsets) != 1 ||
			decoded.SignCheck.PublicKeyOffsets[0] != 0x1D054 ||
			decoded.ChipSpec == nil || decoded.ChipSpec.Model == nil || decoded.ChipSpec.Model.CPUPort != 10 {
			t.Fatalf("unexpected JSON document: %+v", decoded)
		}
	})

	t.Run("rtl837x_oem_shows_otp_and_spec", func(t *testing.T) {
		info := firmware.ImageInfo{
			Path:               "oem.bin",
			Size:               0x100000,
			ActiveFlashSize:    0x100000,
			Container:          firmware.ContainerUpdate,
			Profile:            firmware.ProfileRealtekOEM,
			ChipFamily:         chip.FamilyRTL837x,
			Kind:               firmware.ImageKindUpdate,
			OTPAlgo:            firmware.OTPAlgoV2_1,
			ExpectedChipID:     chip.IDRTL8372,
			SerialBaud:         57600,
			ComputedHeaderSum:  0x123,
			ComputedPayloadSum: 0x456,
			ChecksumValid:      true,
			Header: &firmware.RuntimeHeader{
				Magic:      firmware.HeaderMagic,
				Length:     0x100000,
				HeaderSum:  0x123,
				PayloadSum: 0x456,
				Reserved:   firmware.HeaderReserved,
			},
		}

		var text bytes.Buffer
		writeInspectText(&text, info)
		out := text.String()
		for _, want := range []string{
			"OTP Security Algo: " + firmware.OTPAlgoV2_1.String(),
			"Register Bus:    32-bit shared",
			"RTL8372 / RTL8372N (6 front ports, CPU port 9, mask 0x01F8, max 10000 Mbps)",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("text output missing %q:\n%s", want, out)
			}
		}

		var jsonBuf bytes.Buffer
		if err := writeInspectJSON(&jsonBuf, info); err != nil {
			t.Fatalf("writeInspectJSON: %v", err)
		}
		var decoded inspectDocument
		if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if decoded.OTPAlgo == "" || decoded.ChipSpec == nil || len(decoded.ChipSpec.Capabilities) == 0 ||
			decoded.ChipSpec.Model == nil || decoded.ChipSpec.Model.FrontPortMask != 0x01F8 {
			t.Fatalf("unexpected RTL837x JSON document: %+v", decoded)
		}
	})

	t.Run("warnings_and_multi_key_unpatched_signcheck_in_text_and_json", func(t *testing.T) {
		info := firmware.ImageInfo{
			Path:            "bad_up.bin",
			Size:            0x200000,
			ActiveFlashSize: 0x200000,
			Container:       firmware.ContainerUpdate,
			Profile:         firmware.ProfileTPLinkEasySmart,
			ChipFamily:      chip.FamilyRTL8367,
			Kind:            firmware.ImageKindUpdate,
			ExpectedChipID:  uint32(chip.IDRTL8370B),
			SerialBaud:      38400,
			SignCheck: &firmware.SignCheckInfo{
				PublicKeyBlobs:   2,
				PublicKeyOffsets: []int{0x1D054, 0x1D194},
				PatchedOnBoot:    false,
				Status:           "pubkey-present (unbootable update: payload block 3 length exceeds available)",
			},
			Warnings: []string{"unbootable update layout: payload block 3 length exceeds available"},
		}

		var text bytes.Buffer
		writeInspectText(&text, info)
		out := text.String()
		for _, want := range []string{
			"SignCheck Keys:    0x01D054, 0x01D194",
			"Patched on Boot:   no",
			"Warning:           unbootable update layout: payload block 3 length exceeds available",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("text output missing %q:\n%s", want, out)
			}
		}

		var jsonBuf bytes.Buffer
		if err := writeInspectJSON(&jsonBuf, info); err != nil {
			t.Fatalf("writeInspectJSON: %v", err)
		}
		var decoded inspectDocument
		if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if len(decoded.Warnings) != 1 || !strings.Contains(decoded.Warnings[0], "unbootable update layout") ||
			decoded.SignCheck == nil || decoded.SignCheck.PatchedOnBoot {
			t.Fatalf("unexpected JSON document: %+v", decoded)
		}
	})
}
