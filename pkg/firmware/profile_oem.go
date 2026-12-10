package firmware

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"slices"
)

// Known RTL837x board port-map layouts shared by OEM board resolution and silicon board defaults.
var (
	BoardSpec8GT1SFP = BoardSpec{Name: "8GT+1SFP", FrontToChip: []uint8{0, 1, 2, 3, 4, 5, 6, 7, 8}}
	BoardSpec4GT2SFP = BoardSpec{Name: "4GT+2SFP", FrontToChip: []uint8{4, 5, 6, 7, 8, 3}}
	BoardSpec4GT2XGT = BoardSpec{Name: "4GT+2XGT", FrontToChip: []uint8{4, 5, 6, 7, 3, 8}}
	BoardSpec5GT     = BoardSpec{Name: "5GT", FrontToChip: []uint8{4, 5, 6, 7, 3}}
)

func (s BoardSpec) clone() BoardSpec {
	return BoardSpec{
		Name:        s.Name,
		FrontToChip: slices.Clone(s.FrontToChip),
	}
}

type oemProfile struct{}

func (oemProfile) ID() ProfileID {
	return ProfileRealtekOEM
}

func (oemProfile) ValidateHeader(h RuntimeHeader) (bool, error) {
	if h.Magic == HeaderMagic {
		if h.Reserved != HeaderReserved {
			return true, fmt.Errorf("invalid header reserved: 0x%08x (expected 0x%08x)", h.Reserved, HeaderReserved)
		}
		return true, nil
	}
	if h.Magic>>16 == HeaderMagic>>16 {
		return true, fmt.Errorf("invalid header magic: 0x%08x (expected 0x%08x)", h.Magic, HeaderMagic)
	}
	return false, nil
}

func (p oemProfile) Match(_ []byte, _ ContainerKind, hdr *RuntimeHeader) bool {
	if hdr == nil {
		return false
	}
	matched, err := p.ValidateHeader(*hdr)
	return matched && err == nil
}

func (oemProfile) PopulateInfo(data []byte, info *ImageInfo) {
	info.ChipFamily = ChipFamilyRTL837x
	if info.Container == ContainerUpdate {
		info.Kind = ImageKindUpdate
	} else {
		info.Kind = ImageKindFullManaged
	}
	info.OTPAlgo = detectOTPAlgo(data)
	info.ExpectedChipID = detectRTL837xChipID(data)
	info.SerialBaud = 57600
	info.SerialPassword = detectSerialPassword(data)
	info.IP = detectRTL837xDefaultIP(data)

	if info.Kind == ImageKindFullManaged && len(data) >= ConfigWebDumbOffset+2 {
		info.MACOffset = ConfigMACOffset
		info.MAC = bytes.Clone(data[ConfigMACOffset : ConfigMACOffset+6])
		info.WebDumbMode = new([2]byte{data[ConfigWebDumbOffset], data[ConfigWebDumbOffset+1]})
		if len(data) >= ConfigUserIPOffset+4 &&
			binary.BigEndian.Uint32(data[ConfigUserOffset:ConfigUserOffset+4]) == ConfigMagic &&
			data[ConfigUserIPOffset] != 0x00 && data[ConfigUserIPOffset] != 0xFF {
			info.IP = net.IPv4(
				data[ConfigUserIPOffset],
				data[ConfigUserIPOffset+1],
				data[ConfigUserIPOffset+2],
				data[ConfigUserIPOffset+3],
			)
		}
	}
}

func (oemProfile) SeedExpandedNVRAM(full []byte, _ ImageInfo) error {
	// Populate default MAC at 0x1FC000 and Hasivo factory PSE config (valid=1, bt_no=1, power_bank=100W) at 0x1FC028.
	copy(full[ConfigMACOffset:ConfigMACOffset+6], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF})
	copy(full[ConfigHSPSEOffset:ConfigHSPSEOffset+9], []byte{0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x64})
	return nil
}

func (oemProfile) ProvisionFlash(raw []byte, info ImageInfo) (FlashImage, error) {
	img := defaultFlashImage(raw)
	if err := provisionOTP(&img, info.OTPAlgo); err != nil {
		return FlashImage{}, err
	}
	return img, nil
}

func (oemProfile) ResolveBoard(info ImageInfo) (BoardSpec, bool) {
	if info.Header != nil {
		switch info.Header.PayloadSum {
		case 0x0477CC16: // Hasivo PoE
			return BoardSpec4GT2SFP.clone(), true
		case 0x04889A82: // Horaco ZX310S-4T2XH v200.2.5
			return BoardSpec4GT2XGT.clone(), true
		case 0x03D09468: // SWTG115AS v2.0
			return BoardSpec5GT.clone(), true
		case 0x041DC260, 0x04516487, 0x037BF5AD: // SWTG118AS v2.0, SWTG018AS v2.0.1, Sirivision S25G2109F
			return BoardSpec8GT1SFP.clone(), true
		}
	}
	if info.SerialPassword == "Hs2021cfgmg" {
		return BoardSpec4GT2SFP.clone(), true
	}
	return BoardSpec{}, false
}

func (oemProfile) ReadLiveIP(xdata, flash []byte) (ip [4]byte, dhcpPending, ok bool) {
	magic := []byte{0x23, 0x79, 0x23, 0x79}
	foundInXDATA := false
	for rem := xdata; len(rem) >= 9; {
		_, after, found := bytes.Cut(rem, magic)
		if !found || len(after) < 5 {
			break
		}
		foundInXDATA = true
		ipBytes := [4]byte{after[1], after[2], after[3], after[4]}
		if ipBytes == [4]byte{0, 0, 0, 0} {
			dhcpPending = true
		} else if validLiveIP(ipBytes) {
			return ipBytes, false, true
		}
		rem = after
	}
	if foundInXDATA {
		return [4]byte{}, dhcpPending, false
	}

	if len(flash) >= ConfigUserIPOffset+4 &&
		binary.BigEndian.Uint32(flash[ConfigUserOffset:ConfigUserOffset+4]) == ConfigMagic {
		ipBytes := [4]byte{
			flash[ConfigUserIPOffset],
			flash[ConfigUserIPOffset+1],
			flash[ConfigUserIPOffset+2],
			flash[ConfigUserIPOffset+3],
		}
		if validLiveIP(ipBytes) {
			return ipBytes, false, true
		}
	}
	return [4]byte{}, false, false
}

func detectOTPAlgo(data []byte) OTPAlgo {
	if bytes.Contains(data, v1Key1) {
		return OTPAlgoV1_1
	}
	if bytes.Contains(data, v1Key2) {
		return OTPAlgoV1_2
	}
	// Look for Manipulate(state, 0x41) -> MOV B, #0x41; MUL AB (75 f0 41 a4)
	// and Manipulate(state, 0x29) -> MOV B, #0x29; MUL AB (75 f0 29 a4)
	if bytes.Contains(data, []byte{0x75, 0xf0, 0x41, 0xa4}) && bytes.Contains(data, []byte{0x75, 0xf0, 0x29, 0xa4}) {
		return OTPAlgoV2_1
	}
	return OTPAlgoNone
}

func detectRTL837xChipID(data []byte) uint32 {
	// In SWTG124AS / SWTG115AS (RTL8372 builds), dal_rtl8373_switch_init compares (reg[0x0004] >> 16) == 0x8373
	// and immediately returns 0x0010 (RT_ERR_CHIP_NOT_FOUND):
	// e4 7f 73 7e 83 fd fc 90 8a be 12 .. .. c3 12 .. .. 70 04 fe 7f 10 22
	idx := bytes.Index(data, []byte{0xe4, 0x7f, 0x73, 0x7e, 0x83, 0xfd, 0xfc})
	if idx >= 0 && idx+24 <= len(data) {
		if bytes.Contains(data[idx:idx+24], []byte{0x70, 0x04, 0xfe, 0x7f, 0x10, 0x22}) {
			return 0x83720000
		}
	}
	// RTL8372 / RTL8372N builds initialize the valid front-port mask to 0x01F8 (chip ports 3..8):
	// MOV A,#0x01; MOVX @DPTR,A; INC DPTR; MOV A,#0xF8; MOVX @DPTR,A; CLR A; MOV R7,#0xF8; MOV R6,#0x01; MOV R5,A; MOV R4,A
	if bytes.Contains(data, []byte{0x74, 0x01, 0xf0, 0xa3, 0x74, 0xf8, 0xf0, 0xe4, 0x7f, 0xf8, 0x7e, 0x01, 0xfd, 0xfc}) {
		return 0x83720000
	}
	if bytes.Contains(data, []byte("init_8372N_QC")) {
		return 0x83720000
	}
	return 0x83730000
}

func detectSerialPassword(data []byte) string {
	switch {
	case bytes.Contains(data, []byte("Switch321\x00")):
		return "Switch321"
	case bytes.Contains(data, []byte("Hs2021cfgmg\x00")):
		return "Hs2021cfgmg"
	}
	// Check for 0x5A-XORed password "\x16\x22\x71\x68\x6a\x69\x6f\x7c\x3b\x29\x2a" -> "Lx+2035&asp"
	xorTarget := []byte{0x16, 0x22, 0x71, 0x68, 0x6a, 0x69, 0x6f, 0x7c, 0x3b, 0x29, 0x2a}
	if bytes.Contains(data, xorTarget) {
		out := make([]byte, len(xorTarget))
		for i, b := range xorTarget {
			out[i] = b ^ 0x5a
		}
		return string(out)
	}
	return ""
}

func detectRTL837xDefaultIP(data []byte) net.IP {
	// 1. Search for compiled-in default sys_config struct: magic 0x23792379 followed by dhcp=0x00 and 4-byte IPv4.
	magic := []byte{0x23, 0x79, 0x23, 0x79, 0x00}
	search := data
	if len(search) > ConfigMACOffset {
		search = search[:ConfigMACOffset]
	}
	for rem := search; len(rem) >= 9; {
		_, after, ok := bytes.Cut(rem, magic)
		if !ok || len(after) < 4 {
			break
		}
		ip := after[:4]
		if ip[0] != 0 && ip[0] != 0xFF && !bytes.Equal(ip, []byte("RTL8")) {
			return net.IPv4(ip[0], ip[1], ip[2], ip[3])
		}
		rem = after
	}
	// 2. Search for Keil C51 MOVX @DPTR sequence initializing 192.168.x.y:
	// 74 c0 f0 a3 74 a8 f0 a3 74 <b2> f0 a3 74 <b3> f0
	movxPat := []byte{0x74, 0xc0, 0xf0, 0xa3, 0x74, 0xa8, 0xf0, 0xa3}
	if idx := bytes.Index(search, movxPat); idx >= 0 && idx+15 <= len(search) {
		rest := search[idx+8:]
		if rest[0] == 0x74 && rest[2] == 0xf0 && rest[3] == 0xa3 && rest[4] == 0x74 && rest[6] == 0xf0 {
			return net.IPv4(192, 168, rest[1], rest[5])
		}
	}
	return net.IPv4(192, 168, 2, 1)
}
