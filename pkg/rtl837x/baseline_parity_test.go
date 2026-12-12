package rtl837x

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/firmware"
)

func TestFlashProvisioningParity(t *testing.T) {
	allFF := bytes.Repeat([]byte{0xFF}, 1024)
	cases := []struct {
		name    string
		algo    firmware.OTPAlgo
		wantUID [8]byte
		hexOTP  bool
	}{
		{name: "none", algo: firmware.OTPAlgoNone, wantUID: firmware.DefaultUIDV1},
		{name: "v1_1", algo: firmware.OTPAlgoV1_1, wantUID: firmware.DefaultUIDV1},
		{name: "v1_2", algo: firmware.OTPAlgoV1_2, wantUID: firmware.DefaultUIDV1},
		{name: "v2_1", algo: firmware.OTPAlgoV2_1, wantUID: firmware.DefaultUIDV2, hexOTP: true},
		{name: "v2_2", algo: firmware.OTPAlgoV2_2, wantUID: firmware.DefaultUIDV2, hexOTP: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte{0x00, 0x40, 0x80, 0xFE}
			rawSnap := bytes.Clone(raw)

			fc, err := NewFlashController(raw, firmware.ImageInfo{OTPAlgo: tc.algo})
			if err != nil {
				t.Fatalf("NewFlashController: %v", err)
			}
			if !bytes.Equal(raw, rawSnap) {
				t.Fatal("NewFlashController mutated input slice")
			}
			fc.Data[0] = 0xAA
			if raw[0] != 0x00 {
				t.Fatal("mutating fc.Data affected caller input slice")
			}
			if fc.UID != tc.wantUID {
				t.Fatalf("UID = %x, want %x", fc.UID, tc.wantUID)
			}

			var wantOTP [1024]byte
			copy(wantOTP[:], allFF)
			if tc.algo != firmware.OTPAlgoNone {
				otpBytes, err := firmware.GenerateOTP(tc.algo, tc.wantUID)
				if err != nil {
					t.Fatalf("GenerateOTP: %v", err)
				}
				if tc.hexOTP {
					hex.Encode(wantOTP[:64], otpBytes)
				} else {
					copy(wantOTP[:], otpBytes)
				}
			}
			if fc.OTP != wantOTP {
				t.Fatalf("OTP mismatch for %s:\ngot:  %x\nwant: %x", tc.name, fc.OTP[:80], wantOTP[:80])
			}
		})
	}
}

func TestDefaultBoardParity(t *testing.T) {
	cases := []struct {
		name      string
		info      firmware.ImageInfo
		wantName  string
		wantPorts []uint8
	}{
		{
			name:      "rtlplayground_named",
			info:      firmware.ImageInfo{BoardName: "CustomBoard", BoardPortMap: []uint8{4, 5, 6, 7, 3}},
			wantName:  "CustomBoard",
			wantPorts: []uint8{4, 5, 6, 7, 3},
		},
		{
			name:      "rtlplayground_unnamed",
			info:      firmware.ImageInfo{BoardPortMap: []uint8{0, 1, 2, 3}},
			wantName:  "rtlplayground",
			wantPorts: []uint8{0, 1, 2, 3},
		},
		{
			name:      "payload_hasivo_poe",
			info:      firmware.ImageInfo{Header: &firmware.RuntimeHeader{PayloadSum: 0x0477CC16}},
			wantName:  Board4GT2SFP.Name,
			wantPorts: Board4GT2SFP.FrontToChip,
		},
		{
			name:      "payload_horaco_4t2xh",
			info:      firmware.ImageInfo{Header: &firmware.RuntimeHeader{PayloadSum: 0x04889A82}},
			wantName:  Board4GT2XGT.Name,
			wantPorts: Board4GT2XGT.FrontToChip,
		},
		{
			name:      "payload_swtg115as",
			info:      firmware.ImageInfo{Header: &firmware.RuntimeHeader{PayloadSum: 0x03D09468}},
			wantName:  Board5GT.Name,
			wantPorts: Board5GT.FrontToChip,
		},
		{
			name:      "payload_swtg118as",
			info:      firmware.ImageInfo{Header: &firmware.RuntimeHeader{PayloadSum: 0x041DC260}},
			wantName:  Board8GT1SFP.Name,
			wantPorts: Board8GT1SFP.FrontToChip,
		},
		{
			name:      "payload_swtg018as",
			info:      firmware.ImageInfo{Header: &firmware.RuntimeHeader{PayloadSum: 0x04516487}},
			wantName:  Board8GT1SFP.Name,
			wantPorts: Board8GT1SFP.FrontToChip,
		},
		{
			name:      "payload_sirivision_s25g",
			info:      firmware.ImageInfo{Header: &firmware.RuntimeHeader{PayloadSum: 0x037BF5AD}},
			wantName:  Board8GT1SFP.Name,
			wantPorts: Board8GT1SFP.FrontToChip,
		},
		{
			name:      "hasivo_serial_password_overrides_8373",
			info:      firmware.ImageInfo{ExpectedChipID: 0x83730000, SerialPassword: "Hs2021cfgmg"},
			wantName:  Board4GT2SFP.Name,
			wantPorts: Board4GT2SFP.FrontToChip,
		},
		{
			name:      "chip_8372",
			info:      firmware.ImageInfo{ExpectedChipID: 0x83720000},
			wantName:  Board4GT2SFP.Name,
			wantPorts: Board4GT2SFP.FrontToChip,
		},
		{
			name:      "chip_8372n",
			info:      firmware.ImageInfo{ExpectedChipID: 0x83727000},
			wantName:  Board4GT2SFP.Name,
			wantPorts: Board4GT2SFP.FrontToChip,
		},
		{
			name:      "chip_8373_default",
			info:      firmware.ImageInfo{ExpectedChipID: 0x83730000},
			wantName:  Board8GT1SFP.Name,
			wantPorts: Board8GT1SFP.FrontToChip,
		},
		{
			name:      "zero_info_fallback",
			info:      firmware.ImageInfo{},
			wantName:  Board8GT1SFP.Name,
			wantPorts: Board8GT1SFP.FrontToChip,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DefaultBoard(tc.info)
			if got.Name != tc.wantName || !slices.Equal(got.FrontToChip, tc.wantPorts) {
				t.Fatalf("DefaultBoard = %+v, want Name=%q Ports=%v", got, tc.wantName, tc.wantPorts)
			}
		})
	}

	realImages := []struct {
		relPath string
		want    BoardProfile
	}{
		{"SWTG118AS-v1.0-unmanaged.bin", Board8GT1SFP},
		{"SWTG024AS-v2-RTL8372N.bin", Board4GT2SFP},
		{"SWTG118AS-v2.0.bin", Board8GT1SFP},
		{"SWTG115AS-v2.0.bin", Board5GT},
		{"SWTG018AS-A-v2.0.1.bin", Board8GT1SFP},
		{"SWTG124AS-v1.9.bin", Board4GT2SFP},
		{"HRRF_V1.9.1_ZX-SWTGW218AS_0425.bin", Board8GT1SFP},
		{"C6_RF_V1.9.1_ZX-SWTG124AS_0318.bin", Board4GT2SFP},
		{"RF_V1.9_HR-SWTGW124AS_0104.bin", Board4GT2SFP},
		{"S25G2109F-240710EN-U.bin", Board8GT1SFP},
		{"HRRF_V200.2.5_ZX310S-4T2XH_0422.bin", Board4GT2XGT},
		{"HRRF_V200.1.31_ZX310S-4T2XT_0202_en.bin", Board4GT2SFP},
		{"Hasivo-PoE-e59d1282.bin", Board4GT2SFP},
		{"rtlplayground_v0_1_alpha_4c_2s.bin", Board4GT2SFP},
		{"rtlplayground_v0_1_alpha_5_8c_1s.bin", Board8GT1SFP},
	}
	for _, tc := range realImages {
		t.Run("firmware/"+tc.relPath, func(t *testing.T) {
			p := filepath.Join("..", "..", "firmwares", tc.relPath)
			testfw.Require(t, p)
			_, info, err := firmware.LoadReadOnly(p)
			if err != nil {
				t.Fatalf("LoadReadOnly: %v", err)
			}
			got := DefaultBoard(info)
			if got.Name != tc.want.Name || !slices.Equal(got.FrontToChip, tc.want.FrontToChip) {
				t.Fatalf("DefaultBoard(%s) = %+v, want %+v", tc.relPath, got, tc.want)
			}
		})
	}

	t.Run("no_backing_slice_aliasing_with_pkg_board", func(t *testing.T) {
		pairs := []struct {
			name string
			got  BoardProfile
			src  board.Profile
		}{
			{"Board8GT1SFP", Board8GT1SFP, board.HRUI8GT1SFP},
			{"Board4GT2SFP", Board4GT2SFP, board.HRUI4GT2SFP},
			{"Board4GT2XGT", Board4GT2XGT, board.HRUI4GT2XGT},
			{"Board5GT", Board5GT, board.HRUI5GT},
		}
		for _, p := range pairs {
			if &p.got.FrontToChip[0] == &p.src.FrontToChip[0] {
				t.Errorf("%s aliases backing array of pkg/board profile", p.name)
			}
		}
	})
}

func TestReadConfigIPParity(t *testing.T) {
	new2MManagedSoC := func(t *testing.T) *SoC {
		t.Helper()
		raw := bytes.Repeat([]byte{0xFF}, 0x200000)
		raw[0], raw[1] = 0x00, 0x40
		hdr := firmware.RuntimeHeader{
			Magic:    firmware.HeaderMagic,
			Length:   firmware.PayloadBlock1Length + firmware.PayloadBlock2Length + firmware.HeaderLength,
			Reserved: firmware.HeaderReserved,
		}.Encode()
		copy(raw[firmware.FullPayloadBlock3Offset:], hdr[:])
		sealed, _, err := firmware.UpdateChecksum(raw)
		if err != nil {
			t.Fatalf("UpdateChecksum: %v", err)
		}
		info, err := firmware.Inspect(sealed, "")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		s, err := NewSoC(sealed, info, nil)
		if err != nil {
			t.Fatalf("NewSoC: %v", err)
		}
		return s
	}

	writeCfg := func(dst []byte, dhcp byte, ip [4]byte) {
		binary.BigEndian.PutUint32(dst[0:4], firmware.ConfigMagic)
		dst[4] = dhcp
		copy(dst[5:9], ip[:])
	}

	t.Run("empty_xdata_and_flash", func(t *testing.T) {
		s := new2MManagedSoC(t)
		ip, pending, ok := s.ReadConfigIP()
		if ok || pending || ip != ([4]byte{}) {
			t.Fatalf("got (%v, %v, %v), want (0.0.0.0, false, false)", ip, pending, ok)
		}
	})

	t.Run("flash_user_config_ip", func(t *testing.T) {
		s := new2MManagedSoC(t)
		writeCfg(s.Flash.Data[firmware.ConfigUserOffset:], 0, [4]byte{10, 20, 30, 40})
		ip, pending, ok := s.ReadConfigIP()
		if !ok || pending || ip != ([4]byte{10, 20, 30, 40}) {
			t.Fatalf("got (%v, %v, %v), want (10.20.30.40, false, true)", ip, pending, ok)
		}
	})

	t.Run("flash_invalid_endpoint_ips_rejected", func(t *testing.T) {
		for _, bad := range [][4]byte{
			{0, 0, 0, 0},
			{192, 168, 2, 0},
			{192, 168, 2, 255},
			{255, 255, 255, 255},
		} {
			s := new2MManagedSoC(t)
			writeCfg(s.Flash.Data[firmware.ConfigUserOffset:], 0, bad)
			ip, pending, ok := s.ReadConfigIP()
			if ok || pending || ip != ([4]byte{}) {
				t.Fatalf("bad IP %v: got (%v, %v, %v), want false", bad, ip, pending, ok)
			}
		}
	})

	t.Run("xdata_zero_ip_signals_dhcp_pending_over_flash", func(t *testing.T) {
		s := new2MManagedSoC(t)
		writeCfg(s.Flash.Data[firmware.ConfigUserOffset:], 0, [4]byte{10, 20, 30, 40})
		writeCfg(s.CPU.XDATA[0x0400:], 1, [4]byte{0, 0, 0, 0})
		ip, pending, ok := s.ReadConfigIP()
		if ok || !pending || ip != ([4]byte{}) {
			t.Fatalf("got (%v, %v, %v), want (0.0.0.0, true, false)", ip, pending, ok)
		}
	})

	t.Run("xdata_valid_ip", func(t *testing.T) {
		s := new2MManagedSoC(t)
		writeCfg(s.CPU.XDATA[0x0800:], 0, [4]byte{172, 16, 5, 9})
		ip, pending, ok := s.ReadConfigIP()
		if !ok || pending || ip != ([4]byte{172, 16, 5, 9}) {
			t.Fatalf("got (%v, %v, %v), want (172.16.5.9, false, true)", ip, pending, ok)
		}
	})

	t.Run("xdata_second_struct_resolves_after_zero_first", func(t *testing.T) {
		s := new2MManagedSoC(t)
		writeCfg(s.CPU.XDATA[0x0200:], 1, [4]byte{0, 0, 0, 0})
		writeCfg(s.CPU.XDATA[0x0600:], 0, [4]byte{192, 168, 99, 2})
		ip, pending, ok := s.ReadConfigIP()
		if !ok || pending || ip != ([4]byte{192, 168, 99, 2}) {
			t.Fatalf("got (%v, %v, %v), want (192.168.99.2, false, true)", ip, pending, ok)
		}
	})
}

func TestOverrideMACParity(t *testing.T) {
	newMAC, _ := net.ParseMAC("02:11:22:33:44:55")

	t.Run("empty_mac_noop", func(t *testing.T) {
		raw := []byte{0x00, 0x40, 0x80, 0xFE}
		info := firmware.ImageInfo{Path: "noop.bin", Kind: firmware.ImageKindFullUnmanaged}
		gotRaw, gotInfo, err := OverrideMAC(raw, info, nil)
		if err != nil {
			t.Fatalf("OverrideMAC(nil): %v", err)
		}
		if !bytes.Equal(gotRaw, raw) || gotInfo.Path != info.Path {
			t.Fatalf("unexpected change on empty mac")
		}
	})

	t.Run("unmanaged_rejected", func(t *testing.T) {
		raw := bytes.Repeat([]byte{0xFF}, 0x80000)
		raw[0], raw[1] = 0x00, 0x40
		info, err := firmware.Inspect(raw, "unmanaged.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		_, _, err = OverrideMAC(raw, info, newMAC)
		if err == nil || !strings.Contains(err.Error(), "unmanaged") {
			t.Fatalf("got err=%v, want unmanaged error", err)
		}
	})

	t.Run("rtlplayground_without_offset_rejected", func(t *testing.T) {
		raw := bytes.Repeat([]byte{0xFF}, 0x80000)
		raw[0], raw[1] = 0x00, 0x40
		copy(raw[0x100:], []byte("A minimal prompt to explore the RTL8372"))
		info, err := firmware.Inspect(raw, "rp.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		_, _, err = OverrideMAC(raw, info, newMAC)
		if err == nil || !strings.Contains(err.Error(), "without a flash MAC offset") {
			t.Fatalf("got err=%v, want without a flash MAC offset error", err)
		}
	})

	t.Run("rtlplayground_with_offset_patched", func(t *testing.T) {
		const macOff = 0x7FC00
		raw := bytes.Repeat([]byte{0xFF}, 0x80000)
		raw[0], raw[1] = 0x00, 0x40
		copy(raw[0x100:], []byte("A minimal prompt to explore the RTL8372"))
		info, err := firmware.Inspect(raw, "rp-mac.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		info.MACOffset = macOff
		snap := bytes.Clone(raw)

		patched, gotInfo, err := OverrideMAC(raw, info, newMAC)
		if err != nil {
			t.Fatalf("OverrideMAC: %v", err)
		}
		if !bytes.Equal(raw, snap) {
			t.Fatal("OverrideMAC mutated input slice")
		}
		if !bytes.Equal(patched[macOff:macOff+6], newMAC) {
			t.Fatalf("patched[%#x] = %x, want %x", macOff, patched[macOff:macOff+6], newMAC)
		}
		if gotInfo.Path != "rp-mac.bin" {
			t.Fatalf("got Path=%q, want rp-mac.bin", gotInfo.Path)
		}
	})

	t.Run("oem_full_managed_patched", func(t *testing.T) {
		raw := bytes.Repeat([]byte{0xFF}, 0x200000)
		raw[0], raw[1] = 0x00, 0x40
		hdr := firmware.RuntimeHeader{
			Magic:    firmware.HeaderMagic,
			Length:   firmware.PayloadBlock1Length + firmware.PayloadBlock2Length + firmware.HeaderLength,
			Reserved: firmware.HeaderReserved,
		}.Encode()
		copy(raw[firmware.FullPayloadBlock3Offset:], hdr[:])
		sealed, _, err := firmware.UpdateChecksum(raw)
		if err != nil {
			t.Fatalf("UpdateChecksum: %v", err)
		}
		info, err := firmware.Inspect(sealed, "full-managed.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		patched, gotInfo, err := OverrideMAC(sealed, info, newMAC)
		if err != nil {
			t.Fatalf("OverrideMAC: %v", err)
		}
		if !bytes.Equal(gotInfo.MAC, newMAC) || !gotInfo.ChecksumValid || gotInfo.Path != "full-managed.bin" {
			t.Fatalf("gotInfo = %+v, want MAC=%s ChecksumValid=true Path=full-managed.bin", gotInfo, newMAC)
		}
		if !bytes.Equal(patched[firmware.ConfigMACOffset:firmware.ConfigMACOffset+6], newMAC) {
			t.Fatalf("MAC at ConfigMACOffset = %x, want %x", patched[firmware.ConfigMACOffset:firmware.ConfigMACOffset+6], newMAC)
		}
	})

	t.Run("oem_update_expanded_and_patched", func(t *testing.T) {
		size := firmware.UpdatePayloadBlock3Offset + firmware.HeaderLength + 16
		raw := bytes.Repeat([]byte{0xFF}, size)
		hdr := firmware.RuntimeHeader{
			Magic:    firmware.HeaderMagic,
			Length:   uint32(size - firmware.HeaderLength),
			Reserved: firmware.HeaderReserved,
		}.Encode()
		copy(raw[:firmware.HeaderLength], hdr[:])
		copy(raw[firmware.UpdatePayloadBlock3Offset:], hdr[:])
		sealed, _, err := firmware.UpdateChecksum(raw)
		if err != nil {
			t.Fatalf("UpdateChecksum: %v", err)
		}
		info, err := firmware.Inspect(sealed, "update.bin")
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		patched, gotInfo, err := OverrideMAC(sealed, info, newMAC)
		if err != nil {
			t.Fatalf("OverrideMAC: %v", err)
		}
		if len(patched) != 0x200000 || gotInfo.Kind != firmware.ImageKindFullManaged || !gotInfo.ChecksumValid {
			t.Fatalf("unexpected expanded result: len=0x%X info=%+v", len(patched), gotInfo)
		}
		if gotInfo.Path != "update.bin" {
			t.Fatalf("got Path=%q, want update.bin", gotInfo.Path)
		}
		if !bytes.Equal(gotInfo.MAC, newMAC) {
			t.Fatalf("got MAC=%v, want %v", gotInfo.MAC, newMAC)
		}
		wantPSE := []byte{0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x64}
		if !bytes.Equal(patched[firmware.ConfigHSPSEOffset:firmware.ConfigHSPSEOffset+9], wantPSE) {
			t.Fatalf("Hasivo PSE config = %x, want %x", patched[firmware.ConfigHSPSEOffset:firmware.ConfigHSPSEOffset+9], wantPSE)
		}
	})
}
