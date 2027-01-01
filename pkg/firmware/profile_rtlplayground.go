package firmware

import (
	"bytes"
	"encoding/binary"
	"net"
	"slices"

	"github.com/brennoo/rtl51/pkg/chip"
)

const (
	rtlPlaygroundDefaultConfigOffset = 0x06f000
	rtlPlaygroundConfigOffset        = 0x070000
	rtlPlaygroundConfigLength        = 0x001000
	rtlPlaygroundMinFlashSize        = 0x200000 // 2 MB W25Q16JV physical SPI NOR capacity

	rtlPlaygroundMachineSize = 162 // full SDCC struct machine through mac_flash_offset, flash_sio, mdi_cfg
)

type rtlPlaygroundProfile struct{}

func (rtlPlaygroundProfile) ID() ProfileID {
	return ProfileRTLPlayground
}

func (rtlPlaygroundProfile) Match(data []byte, kind ContainerKind, hdr *RuntimeHeader) bool {
	return kind == ContainerFull && hdr == nil && isRTLPlayground(data)
}

func (rtlPlaygroundProfile) LegitimateWriteSectors(_ ImageInfo) []FlashSectorRange {
	return []FlashSectorRange{
		{Start: rtlPlaygroundDefaultConfigOffset, Length: 0x1000, Purpose: "default-config"},
		{Start: rtlPlaygroundConfigOffset, Length: 0x1000, Purpose: "user-config"},
	}
}

// ProvisionFlash pads RTLPlayground images smaller than 2 MB to rtlPlaygroundMinFlashSize with
// erased 0xFF bytes without recording a FlashPatch (representing physical W25Q16JV chip capacity).
// Confirmed: rtlplayground_v0_1_alpha_4c_2s.bin@0x217a reads 0x100000 for a staged 0x00 0x40 OTA
// image (and erases 0x100000 on bad checksum at @0x243d), which would alias 0x000000 on a 512 KB chip.
func (rtlPlaygroundProfile) ProvisionFlash(raw []byte, info ImageInfo) (FlashImage, error) {
	img := defaultFlashImage(raw, info.Patches)
	if len(img.Data) < rtlPlaygroundMinFlashSize {
		padded := make([]byte, rtlPlaygroundMinFlashSize)
		copy(padded, img.Data)
		for i := len(img.Data); i < len(padded); i++ {
			padded[i] = 0xFF
		}
		img.Data = padded
	}
	if err := provisionOTP(&img, info.OTPAlgo); err != nil {
		return FlashImage{}, err
	}
	return img, nil
}

func (rtlPlaygroundProfile) PopulateInfo(data []byte, info *ImageInfo) {
	info.Kind = ImageKindFullRTLPlayground
	info.ChipFamily = chip.FamilyRTL837x
	populateOTP(data, info)
	info.SerialBaud = 115200
	info.IP = detectRTLPlaygroundIP(data)
	if name, chipID, portMap, macOff, ok := parseRTLPlaygroundMachine(data); ok {
		info.BoardName = name
		info.ExpectedChipID = chipID
		info.BoardPortMap = portMap
		if macOff != 0 && int(macOff)+6 <= len(data) {
			info.MACOffset = int(macOff)
			if mac := data[macOff : macOff+6]; isValidUnicastMAC(mac) {
				info.MAC = bytes.Clone(mac)
			}
		}
	} else {
		info.ExpectedChipID = detectRTLPlaygroundChipID(data)
	}
}

func isRTLPlayground(data []byte) bool {
	return bytes.Contains(data, []byte("A minimal prompt to explore the RTL8372")) ||
		(bytes.Contains(data, []byte("/information.json")) && bytes.Contains(data, []byte("Detecting CPU:")))
}

func detectRTLPlaygroundIP(data []byte) net.IP {
	for _, off := range []int{rtlPlaygroundConfigOffset, rtlPlaygroundDefaultConfigOffset} {
		if len(data) <= off {
			continue
		}
		end := min(len(data), off+rtlPlaygroundConfigLength)
		cfg := data[off:end]
		if nul := bytes.IndexAny(cfg, "\x00\xff"); nul >= 0 {
			cfg = cfg[:nul]
		}
		for line := range bytes.SplitSeq(cfg, []byte("\n")) {
			fields := bytes.Fields(line)
			if len(fields) >= 2 && bytes.Equal(fields[0], []byte("ip")) {
				if ip := net.ParseIP(string(fields[1])).To4(); ip != nil {
					return ip
				}
			}
		}
	}
	return net.IPv4(192, 168, 2, 2)
}

func detectRTLPlaygroundChipID(data []byte) uint32 {
	// v0_1_alpha 4c_2s sets nSFPPorts = 2 (MOV A,#2; MOVX @DPTR,A; MOV SFR_DATA_24..0,#0,0,0x55,0x55),
	// which is an RTL8372 4-copper + 2-SFP configuration.
	bank0 := data
	if len(bank0) > 0x4002 {
		bank0 = bank0[:0x4002]
	}
	if bytes.Contains(bank0, []byte{0x74, 0x02, 0xf0, 0x75, 0xa4, 0x00, 0x75, 0xa5, 0x00, 0x75, 0xa6, 0x55, 0x75, 0xa7, 0x55}) {
		return chip.IDRTL8372
	}
	return chip.IDRTL8373
}

func validGPIOPin(p byte) bool {
	return p <= 63 || p == 0xFF
}

func validSDSSetting(b []byte) bool {
	if len(b) < 6 {
		return false
	}
	switch b[0] {
	case 0: // SDS_UNUSED
		return b[1] == 0 && b[2] == 0 && b[3] == 0 && b[4] == 0 && b[5] == 0
	case 1: // SDS_SFP: pin_detect, pin_los, pin_tx_disable, i2c, 1B union pad
		return validGPIOPin(b[1]) && validGPIOPin(b[2]) && validGPIOPin(b[3]) && b[5] == 0
	case 2: // SDS_EPHY: type (0..2), phy_addr (0..31), reset_pin, 2B __code pointer
		return b[1] <= 2 && b[2] <= 31 && validGPIOPin(b[3])
	case 3: // SDS_FIXED_LINK: mode, 4B union pad
		return b[2] == 0 && b[3] == 0 && b[4] == 0 && b[5] == 0
	default:
		return false
	}
}

// parseRTLPlaygroundMachine extracts board name, chip ID, front-to-chip port map, and validated
// mac_flash_offset from RTLPlayground's `__code const struct machine machine` placed in Bank 0 (HOME).
// Validates the full 162-byte descriptor layout (through mac_flash_offset, flash_sio, mdi_cfg) and requires
// a unique match across Bank 0; ambiguous or missing descriptors return ok=false so callers fall back safely.
func parseRTLPlaygroundMachine(data []byte) (name string, chipID uint32, portMap []uint8, macOffset uint32, ok bool) {
	if len(data) < 2+rtlPlaygroundMachineSize {
		return "", 0, nil, 0, false
	}
	bank0 := data[2:min(len(data), 0x4002)]
	var foundName string
	var foundChip uint32
	var foundMap []uint8
	var foundMACOff uint32
	matches := 0

	for i := 0; i+rtlPlaygroundMachineSize <= len(bank0); i++ {
		rec := bank0[i : i+rtlPlaygroundMachineSize]
		is8373 := rec[30]
		if is8373 > 1 {
			continue
		}
		if !validSDSSetting(rec[40:46]) || !validSDSSetting(rec[46:52]) {
			continue
		}
		if !validGPIOPin(rec[52]) || (rec[53]&0xC0) != 0 {
			continue
		}
		ledSetsOK := true
		for _, s := range rec[54:63] {
			if s > 3 {
				ledSetsOK = false
				break
			}
		}
		if !ledSetsOK {
			continue
		}
		if rec[127] > 1 {
			continue
		}
		if rec[127] == 0 && slices.ContainsFunc(rec[128:156], func(b byte) bool { return b != 0 }) {
			continue
		}
		macOff := binary.LittleEndian.Uint32(rec[156:160])
		if macOff != 0 && (macOff < 0x40000 || macOff >= 0x400000) {
			continue
		}
		if rec[160] > 1 { // flash_sio: 0 or 1
			continue
		}
		if rec[161] != 0 && (rec[161]&0xF0) != 0x10 { // mdi_cfg: 0 or MDI_CFG_SET (0x10..0x1F)
			continue
		}

		l2p := rec[31:40]
		if is8373 == 0 && (l2p[0] != 0xFF || l2p[1] != 0xFF || l2p[2] != 0xFF) {
			continue
		}
		var seen [10]bool
		var frontToChip [10]uint8
		maxFront := 0
		validCount := 0
		valid := true
		for chip, front := range l2p {
			if front == 0xFF {
				continue
			}
			if front < 1 || front > 9 || seen[front] {
				valid = false
				break
			}
			seen[front] = true
			frontToChip[front] = uint8(chip)
			validCount++
			if int(front) > maxFront {
				maxFront = int(front)
			}
		}
		if !valid || validCount != maxFront || validCount < 4 {
			continue
		}
		if is8373 == 1 && l2p[0] == 0xFF && l2p[1] == 0xFF && l2p[2] == 0xFF {
			continue
		}

		// Validate NUL-padded printable ASCII machine_name[30] starting with an alphanumeric character.
		rawName := rec[0:30]
		c0 := rawName[0]
		if !((c0 >= 'A' && c0 <= 'Z') || (c0 >= 'a' && c0 <= 'z') || (c0 >= '0' && c0 <= '9')) {
			continue
		}
		nulIdx := bytes.IndexByte(rawName, 0)
		if nulIdx < 3 {
			continue
		}
		nameOK := true
		for j, b := range rawName {
			if j < nulIdx {
				if b < 0x20 || b > 0x7E {
					nameOK = false
					break
				}
			} else if b != 0 {
				nameOK = false
				break
			}
		}
		if !nameOK {
			continue
		}

		matches++
		if matches > 1 {
			return "", 0, nil, 0, false
		}
		pm := make([]uint8, validCount)
		for f := 1; f <= validCount; f++ {
			pm[f-1] = frontToChip[f]
		}
		id := chip.IDRTL8372
		if is8373 == 1 {
			id = chip.IDRTL8373
		}
		foundName = string(rawName[:nulIdx])
		foundChip = id
		foundMap = pm
		foundMACOff = macOff
	}
	if matches != 1 {
		return "", 0, nil, 0, false
	}
	return foundName, foundChip, foundMap, foundMACOff, true
}
