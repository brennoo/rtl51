package firmware

import (
	"bytes"
	"fmt"
	"net"
	"slices"

	"github.com/brennoo/rtl51/pkg/board"
	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/mcs51"
)

var oemConfigMagic = [4]byte{0x23, 0x79, 0x23, 0x79}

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
	if h.Magic>>16 == HeaderMagic>>16 && h.Magic&0xFFFFF000 != tplinkMagicNonPoEPrefix {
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
	info.ChipFamily = chip.FamilyRTL837x
	if info.Container == ContainerUpdate {
		info.Kind = ImageKindUpdate
	} else {
		info.Kind = ImageKindFullManaged
	}
	populateOTP(data, info)
	info.ExpectedChipID = detectRTL837xChipID(data)
	info.SerialBaud = 57600
	info.SerialPassword = detectSerialPassword(data)
	info.IP = detectRTL837xDefaultIP(data)

	if info.Kind == ImageKindFullManaged && len(data) >= configWebDumbOffset+2 {
		info.MACOffset = ConfigMACOffset
		if mac := data[ConfigMACOffset : ConfigMACOffset+6]; isValidUnicastMAC(mac) {
			info.MAC = bytes.Clone(mac)
		}
		info.WebDumbMode = new([2]byte{data[configWebDumbOffset], data[configWebDumbOffset+1]})
		if ip, _, ok := readFlashConfigIP(oemConfigMagic, data, ConfigUserOffset, false, false); ok {
			info.IP = net.IPv4(ip[0], ip[1], ip[2], ip[3])
		}
	}
}

func (oemProfile) SeedExpandedNVRAM(full []byte, _ ImageInfo) ([]FlashPatch, error) {
	// Populate default MAC at 0x1FC000 and Hasivo factory PSE config (valid=1, bt_no=1, power_bank=100W) at 0x1FC028.
	copy(full[ConfigMACOffset:ConfigMACOffset+6], []byte{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF})
	copy(full[configHSPSEOffset:configHSPSEOffset+9], []byte{0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x64})
	return []FlashPatch{
		{
			Kind:    FlashPatchSeededMAC,
			Offset:  ConfigMACOffset,
			Length:  6,
			Summary: fmt.Sprintf("seeded default MAC AA:BB:CC:DD:EE:FF at flash 0x%06X..0x%06X", ConfigMACOffset, ConfigMACOffset+5),
		},
		{
			Kind:    FlashPatchSeededPSE,
			Offset:  configHSPSEOffset,
			Length:  9,
			Summary: fmt.Sprintf("seeded default Hasivo PSE config at flash 0x%06X..0x%06X", configHSPSEOffset, configHSPSEOffset+8),
		},
	}, nil
}

func (oemProfile) LegitimateWriteSectors(_ ImageInfo) []FlashSectorRange {
	return []FlashSectorRange{
		{Start: 0x1F9000, Length: 0x2000, Purpose: "oem-logo-nvram"},
		{Start: 0x1FC000, Length: 0x1000, Purpose: "factory-mac-nvram"},
		{Start: 0x1FD000, Length: 0x1000, Purpose: "factory-branding-nvram"},
		{Start: 0x1FE000, Length: 0x2000, Purpose: "user-config-nvram"},
	}
}

func (oemProfile) ProvisionFlash(raw []byte, info ImageInfo) (FlashImage, error) {
	img := defaultFlashImage(raw, info.Patches)
	img.SecRegZeroAlias = true
	if err := provisionOTP(&img, info.OTPAlgo); err != nil {
		return FlashImage{}, err
	}
	return img, nil
}

func (oemProfile) ResolveBoard(info ImageInfo) (board.Profile, bool) {
	if info.Header != nil {
		switch info.Header.PayloadSum {
		case 0x0477CC16: // Hasivo PoE
			return board.HRUI4GT2SFP.Clone(), true
		case 0x04889A82: // Horaco ZX310S-4T2XH v200.2.5
			return board.HRUI4GT2XGT.Clone(), true
		case 0x03D09468: // SWTG115AS v2.0
			return board.HRUI5GT.Clone(), true
		case 0x041DC260, 0x04516487, 0x037BF5AD: // SWTG118AS v2.0, SWTG018AS v2.0.1, Sirivision S25G2109F
			return board.HRUI8GT1SFP.Clone(), true
		}
	}
	if info.SerialPassword == "Hs2021cfgmg" {
		return board.HRUI4GT2SFP.Clone(), true
	}
	return board.Profile{}, false
}

func (oemProfile) ReadLiveIP(xdata, flash []byte) (ip [4]byte, dhcpPending, ok bool) {
	return scanLiveIP(oemConfigMagic, false, xdata, flash, ConfigUserOffset)
}

var (
	// v2Key1MOVXTemplate is the Keil C51 XDATA key template ("R@oi2NneW^#*MpZj") emitted before
	// runtime byte tweaks produce v2Key1 ("S@gi0PneW^#*T1Zb"), observed in SWTG018AS-A-v2.0.1.bin@0xdd695
	// and HRRF_V200.1.31 / HRRF_V200.2.5@0xc46a7.
	v2Key1MOVXTemplate = movxImmPattern([]byte("R@oi2NneW^#*MpZj"))
	v2Key1MOVX         = movxImmPattern(v2Key1)
	v2Key2MOVX         = movxImmPattern(v2Key2)

	swtgManipulate41 = []byte{0x75, 0xf0, 0x41, 0xa4} // MOV B,#0x41; MUL AB
	swtgManipulate29 = []byte{0x75, 0xf0, 0x29, 0xa4} // MOV B,#0x29; MUL AB
)

// movxImmPattern encodes seq as Keil C51's MOV A,#b[i]; MOVX @DPTR,A; INC DPTR sequence.
func movxImmPattern(seq []byte) []byte {
	pat := make([]byte, 0, len(seq)*4-1)
	for i, b := range seq {
		if i > 0 {
			pat = append(pat, 0xa3) // INC DPTR
		}
		pat = append(pat, 0x74, b, 0xf0) // MOV A, #b; MOVX @DPTR, A
	}
	return pat
}

// runtimeCodeSlice returns the active runtime code slice of data, excluding any 4 KB bootloader
// prefix on headed full dumps and trailing NVRAM / post-payload flash. When commonOnly is true,
// the slice is further restricted to the unbanked Common Code window (< 0x4000) where XIP SPI
// flash routines execute.
func runtimeCodeSlice(data []byte, container ContainerKind, hdr *RuntimeHeader, commonOnly bool) ([]byte, error) {
	var b3Len int
	if hdr != nil && (container == ContainerUpdate || container == ContainerFull) {
		var ok bool
		b3Len, ok = payloadBlock3BodyLen(hdr.Length)
		if !ok {
			return nil, fmt.Errorf("payload block 3 out of bounds (headerLen=0x%x, size=0x%x)", hdr.Length, len(data))
		}
	}
	var start, end int
	switch container {
	case ContainerUpdate:
		start = UpdatePayloadBlock1Offset
		if commonOnly {
			end = UpdatePayloadBlock1Offset + PayloadBlock1Length
		} else if hdr != nil {
			end = UpdatePayloadBlock3Offset + HeaderLength + b3Len
		} else {
			end = len(data)
		}
	case ContainerFull:
		if hdr != nil {
			start = FullPayloadBlock1Offset
			if commonOnly {
				end = FullPayloadBlock1Offset + PayloadBlock1Length
			} else {
				end = min(ConfigMACOffset, FullPayloadBlock3Offset+HeaderLength+b3Len)
			}
		} else {
			start = 2
			if commonOnly {
				end = 2 + 0x4000
			} else {
				end = ConfigMACOffset
			}
		}
	default:
		return data, nil
	}
	end = min(len(data), end)
	if end <= start {
		return nil, nil
	}
	return data[start:end], nil
}

func runtimeCommonCode(data []byte, container ContainerKind, hdr *RuntimeHeader) ([]byte, error) {
	return runtimeCodeSlice(data, container, hdr, true)
}

func runtimeCodeBytes(data []byte, container ContainerKind, hdr *RuntimeHeader) ([]byte, error) {
	return runtimeCodeSlice(data, container, hdr, false)
}

// classifyV2UIDRead steps through common on exact 8051 instruction boundaries using mcs51.InstructionLen
// to inspect validated SPI 0x4B (Read Unique ID) transactions that explicitly program SFR_FLASH_DUMMYCYCLES
// (0x9D). OTPAlgoV2_1 sets 0x9D = 0x0E (shr=26) across every explicit UID-read transfer, whereas explicit
// non-0x0E dummy counts indicate OTPAlgoV2_2 (shr=0). Transactions that leave 0x9D unwritten return ok=false.
func classifyV2UIDRead(common []byte) (OTPAlgo, bool) {
	var (
		dummyReads []byte
		hasCmd4B   bool
		hasTConf   bool
		hasDummy   bool
		dummy      byte
	)
	resetTxn := func() {
		hasCmd4B = false
		hasTConf = false
		hasDummy = false
		dummy = 0
	}

	for pos := 0; pos < len(common); {
		op := common[pos]
		n := mcs51.InstructionLen(op)
		if pos+n > len(common) {
			break
		}
		inst := common[pos : pos+n]
		pos += n

		switch {
		case op == 0x22 || op == 0x32 || op == 0x02 || op == 0x73 || op == 0x80 || op&0x1f == 0x01:
			// Unconditional control-flow exit (RET, RETI, LJMP, JMP @A+DPTR, SJMP, AJMP) ends basic block.
			resetTxn()
		case n == 3 && op == 0x75 && inst[1] == 0xb1: // MOV SFR_FLASH_CMD_R, #cmd
			hasCmd4B = inst[2] == 0x4b
		case n == 3 && op == 0x75 && inst[1] == 0x9e: // MOV SFR_FLASH_TCONF, #tconf
			hasTConf = inst[2] == 0x04 || inst[2] == 0x08
		case n == 3 && op == 0x75 && inst[1] == 0x9d: // MOV SFR_FLASH_DUMMYCYCLES, #dummy
			hasDummy = true
			dummy = inst[2]
		case (n == 2 && op == 0xd2 && inst[1] == 0x82) || // SETB SFR_FLASH_EXEC.2 (GO)
			(n == 3 && (op == 0x75 || op == 0x43) && inst[1] == 0x80 && inst[2]&0x04 != 0): // MOV/ORL SFR_FLASH_EXEC, #GO
			if hasCmd4B && hasTConf && hasDummy {
				dummyReads = append(dummyReads, dummy)
			}
			resetTxn()
		}
	}
	if len(dummyReads) == 0 {
		return OTPAlgoNone, false
	}
	if slices.ContainsFunc(dummyReads, func(d byte) bool { return d != 0x0e }) {
		return OTPAlgoV2_2, true
	}
	return OTPAlgoV2_1, true
}

func containsAny(haystack []byte, needles ...[]byte) bool {
	for _, needle := range needles {
		if bytes.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

// findModifiedAESCipher locates swtgAES128EncryptBlock by requiring Manipulate(state, 0x41)
// and Manipulate(state, 0x29) within the same translation-unit window (observed 0x621 bytes apart
// in Keil C51 builds SWTG018AS-A@0xdc6ac..0xdcccd and HRRF_V200.*@0xc36be..0xc3cdf), avoiding
// false anchors on unrelated 65-byte (0x41) struct multiplications elsewhere in banked code.
func findModifiedAESCipher(code []byte) int {
	const maxPairDist = 0x1000
	for base := 0; base < len(code); {
		rel := bytes.Index(code[base:], swtgManipulate41)
		if rel < 0 {
			return -1
		}
		idx := base + rel
		win := code[max(0, idx-maxPairDist):min(len(code), idx+maxPairDist)]
		if bytes.Contains(win, swtgManipulate29) {
			return idx
		}
		base = idx + len(swtgManipulate41)
	}
	return -1
}

func detectOTPAlgo(data []byte, container ContainerKind, hdr *RuntimeHeader) (OTPAlgo, error) {
	code, err := runtimeCodeBytes(data, container, hdr)
	if err != nil {
		return OTPAlgoNone, err
	}
	common, err := runtimeCommonCode(data, container, hdr)
	if err != nil {
		return OTPAlgoNone, err
	}
	// Preserve whole-image scanning for V1 16-byte NIST AES keys in case a V1 build embeds its key
	// in the 4 KB bootloader or trailing flash outside the active runtime payload window.
	if bytes.Contains(data, v1Key1) {
		return OTPAlgoV1_1, nil
	}
	if bytes.Contains(data, v1Key2) {
		return OTPAlgoV1_2, nil
	}
	aesIdx := findModifiedAESCipher(code)
	if aesIdx < 0 {
		return OTPAlgoNone, nil
	}

	// Scope key inspection to the OTP module surrounding swtgAES128EncryptBlock first, and check V2_1
	// signatures and explicit shr=26 (0x0E) UID reads ahead of V2_2 so incidental strings cannot hijack V2_1.
	const otpModuleRadius = 0x4000
	otpMod := code[max(0, aesIdx-otpModuleRadius):min(len(code), aesIdx+otpModuleRadius)]
	uidAlgo, hasUID := classifyV2UIDRead(common)

	if containsAny(otpMod, v2Key1, v2Key1MOVX, v2Key1MOVXTemplate) {
		return OTPAlgoV2_1, nil
	}
	if hasUID && uidAlgo == OTPAlgoV2_1 {
		return OTPAlgoV2_1, nil
	}
	if containsAny(otpMod, v2Key2, v2Key2MOVX) {
		return OTPAlgoV2_2, nil
	}
	if containsAny(code, v2Key1, v2Key1MOVX, v2Key1MOVXTemplate) {
		return OTPAlgoV2_1, nil
	}
	if hasUID {
		return uidAlgo, nil
	}
	if containsAny(code, v2Key2, v2Key2MOVX) {
		return OTPAlgoV2_2, nil
	}
	return OTPAlgoV2_1, nil
}

func detectRTL837xChipID(data []byte) uint32 {
	// In SWTG124AS / SWTG115AS (RTL8372 builds), dal_rtl8373_switch_init compares (reg[0x0004] >> 16) == 0x8373
	// and immediately returns 0x0010 (RT_ERR_CHIP_NOT_FOUND):
	// e4 7f 73 7e 83 fd fc 90 8a be 12 .. .. c3 12 .. .. 70 04 fe 7f 10 22
	idx := bytes.Index(data, []byte{0xe4, 0x7f, 0x73, 0x7e, 0x83, 0xfd, 0xfc})
	if idx >= 0 && idx+24 <= len(data) {
		if bytes.Contains(data[idx:idx+24], []byte{0x70, 0x04, 0xfe, 0x7f, 0x10, 0x22}) {
			return chip.IDRTL8372
		}
	}
	// RTL8372 / RTL8372N builds initialize the valid front-port mask to 0x01F8 (chip ports 3..8):
	// MOV A,#0x01; MOVX @DPTR,A; INC DPTR; MOV A,#0xF8; MOVX @DPTR,A; CLR A; MOV R7,#0xF8; MOV R6,#0x01; MOV R5,A; MOV R4,A
	if bytes.Contains(data, []byte{0x74, 0x01, 0xf0, 0xa3, 0x74, 0xf8, 0xf0, 0xe4, 0x7f, 0xf8, 0x7e, 0x01, 0xfd, 0xfc}) {
		return chip.IDRTL8372
	}
	if bytes.Contains(data, []byte("init_8372N_QC")) {
		return chip.IDRTL8372
	}
	return chip.IDRTL8373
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
