package machine

import (
	"bytes"
	"encoding/binary"
	"net"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/mcs51"
)

const uBootPrompt = "Please input uboot password"

func bootUntil(t *testing.T, m *Machine, log *bytes.Buffer, want string, max, n int) {
	t.Helper()
	for range max {
		m.StepBatch(n)
		if strings.Contains(log.String(), want) {
			return
		}
	}
	t.Fatalf("did not reach %q (cycles=%d, PC=0x%04x, PSBANK=0x%02x)\nSerial output:\n%s",
		want, m.CPU.Cycles, m.CPU.PC, m.CPU.RawSFR(0x96), log.String())
}

func newFirmwareMachine(t *testing.T, path string) (*Machine, *bytes.Buffer) {
	t.Helper()
	testfw.Require(t, path)
	raw, info, err := firmware.LoadReadOnly(path)
	if err != nil {
		t.Fatalf("LoadReadOnly failed: %v", err)
	}
	var log bytes.Buffer
	m, err := New(raw, info, Options{SerialOut: &log})
	if err != nil {
		t.Fatalf("machine.New failed: %v", err)
	}
	return m, &log
}

func checkVLAN1(t *testing.T, m *Machine, want uint32) {
	t.Helper()
	f := m.Fabric.(*rtl837x.Fabric)
	if got := f.ASIC.VLANTable[1]; got != want {
		t.Fatalf("VLANTable[1] = 0x%08X, want 0x%08X", got, want)
	}
}

func TestBootSWTG118ASV2(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	cases := []struct {
		relPath    string
		wantPrompt string
		loginPass  string
		postLogin  string
		wantVLAN1  uint32
	}{
		{
			relPath:    "SWTG118AS-v1.0-unmanaged.bin",
			wantPrompt: "RTL8371B start",
			loginPass:  "?\r",
			postLogin:  "RTL8371B:",
		},
		{
			relPath:    "SWTG024AS-v2-RTL8372N.bin",
			wantPrompt: "RTL8371B start",
			loginPass:  "?\r",
			postLogin:  "RTL8371B:",
		},
		{
			relPath:    "SWTG124AS-v1.9.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Switch321\r",
			postLogin:  "Login OK.",
		},
		{
			relPath:    "SWTG118AS-v2.0.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Switch321\r",
			postLogin:  "Login OK.",
			wantVLAN1:  0x0207FFFF,
		},
		{
			relPath:    "SWTG115AS-v2.0.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Switch321\r",
			postLogin:  "Login OK.",
			wantVLAN1:  0x0207E3F8,
		},
		{
			relPath:    "SWTG018AS-A-v2.0.1.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Lx+2035&asp\r",
			postLogin:  "Login OK.",
			wantVLAN1:  0x0207FFFF,
		},
		{
			relPath:    "HRRF_V1.9.1_ZX-SWTGW218AS_0425.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Switch321\r",
			postLogin:  "Login OK.",
		},
		{
			relPath:    "C6_RF_V1.9.1_ZX-SWTG124AS_0318.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Switch321\r",
			postLogin:  "Login OK.",
		},
		{
			relPath:    "RF_V1.9_HR-SWTGW124AS_0104.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Switch321\r",
			postLogin:  "Login OK.",
		},
		{
			relPath:    "HRRF_V200.2.5_ZX310S-4T2XH_0422.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Lx+2035&asp\r",
			postLogin:  "Login OK.",
			wantVLAN1:  0x0207E3F8,
		},
		{
			relPath:    "HRRF_V200.1.31_ZX310S-4T2XT_0202_en.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Lx+2035&asp\r",
			postLogin:  "Login OK.",
		},
		{
			relPath:    "Hasivo-PoE-e59d1282.bin",
			wantPrompt: uBootPrompt,
			loginPass:  "Hs2021cfgmg\r",
			postLogin:  "Login OK.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.relPath, func(t *testing.T) {
			m, serialLog := newFirmwareMachine(t, "../../firmwares/"+tc.relPath)
			const batch = 100_000
			bootUntil(t, m, serialLog, tc.wantPrompt, 1500, batch)
			if tc.loginPass == "" {
				return
			}
			for range 300 {
				m.StepBatch(batch)
			}
			if strings.Contains(serialLog.String(), "Error in getting pvid") {
				t.Fatalf("background loop printed pvid error:\n%s", serialLog.String())
			}
			if strings.Contains(serialLog.String(), "Error CHIP_MODE") {
				t.Fatalf("boot printed CHIP_MODE error:\n%s", serialLog.String())
			}
			if tc.wantVLAN1 != 0 {
				checkVLAN1(t, m, tc.wantVLAN1)
			}
			if tc.relPath == "SWTG118AS-v2.0.bin" || tc.relPath == "HRRF_V200.2.5_ZX310S-4T2XH_0422.bin" {
				f := m.Fabric.(*rtl837x.Fabric)
				if _, ok := f.ASIC.PHYRegs[(4<<24)|(31<<16)|0xA610]; !ok {
					t.Fatalf("%s did not write copper PHY port 4 MMD 31 0xA610 via SMI", tc.relPath)
				}
			}
			m.SendSerial([]byte(tc.loginPass))
			bootUntil(t, m, serialLog, tc.postLogin, 200, batch)
		})
	}
}

func TestBootStandaloneUpdateImage(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	testfw.Require(t, "../../firmwares/SWTG118AS-v2.0.bin")
	raw, info, err := firmware.LoadReadOnly("../../firmwares/SWTG118AS-v2.0.bin")
	if err != nil {
		t.Fatalf("LoadReadOnly failed: %v", err)
	}
	hdrBytes := raw[firmware.FullPayloadBlock3Offset : firmware.FullPayloadBlock3Offset+firmware.HeaderLength]
	b1 := raw[firmware.FullPayloadBlock1Offset : firmware.FullPayloadBlock1Offset+firmware.PayloadBlock1Length]
	b2 := raw[firmware.FullPayloadBlock2Offset : firmware.FullPayloadBlock2Offset+firmware.PayloadBlock2Length]
	b3Len := int(info.Header.Length) - (firmware.PayloadBlock1Length + firmware.PayloadBlock2Length)
	b3 := raw[firmware.FullPayloadBlock3Offset : firmware.FullPayloadBlock3Offset+b3Len]

	updateImg := make([]byte, 0, firmware.HeaderLength+len(b1)+len(b2)+len(b3))
	updateImg = append(updateImg, hdrBytes...)
	updateImg = append(updateImg, b1...)
	updateImg = append(updateImg, b2...)
	updateImg = append(updateImg, b3...)

	updInfo, err := firmware.Inspect(updateImg, "synthetic-update.bin")
	if err != nil || updInfo.Kind != firmware.ImageKindUpdate || !updInfo.ChecksumValid {
		t.Fatalf("Inspect(updateImg) = %+v, err=%v", updInfo, err)
	}

	var serialLog bytes.Buffer
	m, err := New(updateImg, updInfo, Options{SerialOut: &serialLog})
	if err != nil {
		t.Fatalf("machine.New(updateImg) failed: %v", err)
	}
	bootUntil(t, m, &serialLog, uBootPrompt, 1200, 100_000)
}

func TestInspectSirivision(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	m, serialLog := newFirmwareMachine(t, "../../firmwares/S25G2109F-240710EN-U.bin")
	if m.Info.OTPAlgo != firmware.OTPAlgoV1_2 {
		t.Fatalf("expected OTPAlgoV1_2, got %v", m.Info.OTPAlgo)
	}
	bootUntil(t, m, serialLog, "calibrate Pass!", 2500, 50_000)
	for range 50 {
		m.StepBatch(50_000)
	}
	checkVLAN1(t, m, 0x0207FFFF)
}

func TestInspectHasivoPSE(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	m, serialLog := newFirmwareMachine(t, "../../firmwares/Hasivo-PoE-e59d1282.bin")
	bootUntil(t, m, serialLog, uBootPrompt, 1500, 50_000)
	out := serialLog.String()
	for _, want := range []string{
		"ChipID:0 POE_MSG_GET_DEV_ALIVE pse = 1",
		"ChipID:0 POE_MSG_GET_PORT_ENABLE pse = 1",
		"Detection result is 1",
		"haisi_pse_cfg.bt_no=1.",
		"haisi_pse_cfg.power_bank=100.",
		"sal_poe_config_restore()...OK",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in Hasivo serial output:\n%s", want, out)
		}
	}
	for range 50 {
		m.StepBatch(50_000)
	}
	checkVLAN1(t, m, 0x0207FFFF)
}

func TestSoCInterruptDrivenUARTTX(t *testing.T) {
	var code [128]byte
	copy(code[0x0000:], []byte{0x02, 0x00, 0x30})
	copy(code[mcs51.VecSerial:], []byte{
		0x30, 0x99, 0x04,
		0xC2, 0x99,
		0xD2, 0x00,
		0x32,
	})
	copy(code[0x0030:], []byte{
		0x75, mcs51.SFR_T2CON, 0x34,
		0x75, mcs51.SFR_RCAP2H, 0xFF,
		0x75, mcs51.SFR_RCAP2L, 0xFF,
		0x75, mcs51.SFR_SCON, 0x50,
		0x75, mcs51.SFR_IE, 0x90,
		0xC2, 0x00,
		0x75, mcs51.SFR_SBUF, 'O',
		0x30, 0x00, 0xFD,
		0xC2, 0x00,
		0x75, mcs51.SFR_SBUF, 'K',
		0x30, 0x00, 0xFD,
		0x80, 0xFE,
	})

	raw := bytes.Repeat([]byte{0xFF}, 0x80000)
	raw[0], raw[1] = 0x00, 0x40
	copy(raw[2:], code[:])
	var out bytes.Buffer
	m, err := New(raw, firmware.ImageInfo{
		Kind:           firmware.ImageKindFullRTLPlayground,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8373,
	}, Options{SerialOut: &out})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.StepBatch(400)
	if got := out.String(); got != "OK" {
		t.Fatalf("serial output = %q, want %q (PC=0x%04X SCON=0x%02X)", got, "OK", m.CPU.PC, m.CPU.RawSFR(mcs51.SFR_SCON))
	}

	var vendorCode [128]byte
	copy(vendorCode[0x0000:], []byte{0x02, 0x00, 0x30})
	copy(vendorCode[mcs51.VecSerial:], []byte{
		0x05, 0x30,
		0x32,
	})
	copy(vendorCode[0x0030:], []byte{
		0x75, mcs51.SFR_T2CON, 0x34,
		0x75, mcs51.SFR_RCAP2H, 0xFF,
		0x75, mcs51.SFR_RCAP2L, 0xFF,
		0x75, mcs51.SFR_SCON, 0x50,
		0x75, mcs51.SFR_IE, 0x80, // EA=1, ES0=0 (polled TX)
		0xC2, 0x99, // CLR TI
		0x75, mcs51.SFR_SBUF, 'V',
		0x30, 0x99, 0xFD, // JNB TI, $
		0x80, 0xFE,
	})
	vendorRaw := bytes.Repeat([]byte{0xFF}, 0x80000)
	vendorRaw[0], vendorRaw[1] = 0x00, 0x40
	copy(vendorRaw[2:], vendorCode[:])
	var vendorOut bytes.Buffer
	vendorM, err := New(vendorRaw, firmware.ImageInfo{
		Profile:        firmware.ProfileRealtekOEM,
		Kind:           firmware.ImageKindFullManaged,
		ChipFamily:     chip.FamilyRTL837x,
		ExpectedChipID: chip.IDRTL8373,
	}, Options{SerialOut: &vendorOut})
	if err != nil {
		t.Fatalf("New(vendor): %v", err)
	}
	vendorM.StepBatch(200)
	if got := vendorOut.String(); got != "V" {
		t.Fatalf("vendor serial output = %q, want %q", got, "V")
	}
	if vendorM.CPU.IRAM[0x30] != 0 {
		t.Fatalf("vendor TX triggered VecSerial %d times, want 0", vendorM.CPU.IRAM[0x30])
	}
	if vendorM.CPU.RawSFR(mcs51.SFR_SCON)&0x02 == 0 {
		t.Fatal("vendor SCON.1 (TI) was not set after TX frame completion")
	}
}

func TestOverrideMACOnRTLPlayground(t *testing.T) {
	newMAC := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x42}

	img := bytes.Repeat([]byte{0xFF}, 0x80000)
	img[0], img[1] = 0x00, 0x40
	copy(img[0x100:], []byte("A minimal prompt to explore the RTL8372"))
	const machOff = 0x2000
	clear(img[machOff : machOff+162])
	copy(img[machOff:machOff+30], "Test RTLP Board")
	img[machOff+30] = 0
	copy(img[machOff+31:machOff+40], []byte{0xFF, 0xFF, 0xFF, 6, 1, 2, 3, 4, 5})
	img[machOff+40] = 1
	img[machOff+41], img[machOff+42], img[machOff+43] = 36, 0xFF, 0xFF
	img[machOff+46] = 1
	img[machOff+47], img[machOff+48], img[machOff+49] = 38, 0xFF, 0xFF
	img[machOff+52] = 48

	infoNoMAC, err := firmware.Inspect(img, "no-mac.bin")
	if err != nil {
		t.Fatalf("Inspect(no-mac): %v", err)
	}
	if _, _, err := firmware.OverrideMAC(img, infoNoMAC, newMAC); err == nil {
		t.Fatal("OverrideMAC succeeded on RTLPlayground image with mac_flash_offset=0, want error")
	}

	const customOff = 0x7FC00
	binary.LittleEndian.PutUint32(img[machOff+156:], customOff)
	infoWithMAC, err := firmware.Inspect(img, "with-mac.bin")
	if err != nil {
		t.Fatalf("Inspect(with-mac): %v", err)
	}
	patched, patchedInfo, err := firmware.OverrideMAC(img, infoWithMAC, newMAC)
	if err != nil {
		t.Fatalf("OverrideMAC(with-mac): %v", err)
	}
	if !bytes.Equal(patched[customOff:customOff+6], newMAC) || !bytes.Equal(patchedInfo.MAC, newMAC) {
		t.Fatalf("patched MAC at 0x%X = %x (info.MAC=%v), want %v", customOff, patched[customOff:customOff+6], patchedInfo.MAC, newMAC)
	}
}

func TestBootRTLPlayground(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	cases := []struct {
		relPath   string
		wantCPU   string
		wantVLAN1 uint32
	}{
		{
			relPath:   "rtlplayground_v0_1_alpha_4c_2s.bin",
			wantCPU:   "Detecting CPU: RTL8372",
			wantVLAN1: 0x0207E3F8,
		},
		{
			relPath:   "rtlplayground_v0_1_alpha_5_8c_1s.bin",
			wantCPU:   "Detecting CPU: RTL8373",
			wantVLAN1: 0x0207FFFF,
		},
	}
	for _, tc := range cases {
		t.Run(tc.relPath, func(t *testing.T) {
			m, serialLog := newFirmwareMachine(t, "../../firmwares/"+tc.relPath)
			const batch = 250_000
			bootUntil(t, m, serialLog, "\n> ", 1800, batch)
			if !strings.Contains(serialLog.String(), tc.wantCPU) {
				t.Fatalf("missing %q in serial log:\n%s", tc.wantCPU, serialLog.String())
			}
			checkVLAN1(t, m, tc.wantVLAN1)

			before := serialLog.Len()
			m.SendSerial([]byte("stat\r"))
			for range 100 {
				m.StepBatch(batch)
				if strings.Contains(serialLog.String()[before:], "TxGood") {
					return
				}
			}
			t.Fatalf("serial 'stat' command did not print port table:\n%s", serialLog.String()[before:])
		})
	}
}
