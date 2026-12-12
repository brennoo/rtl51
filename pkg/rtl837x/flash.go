package rtl837x

import (
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/soc"
)

// RTL837x Flash Controller SFR addresses.
const (
	SFR_FLASH_EXEC        = soc.SFR_FLASH_EXEC
	SFR_FLASH_MODEB       = soc.SFR_FLASH_MODEB
	SFR_FLASH_CONF_DIV    = soc.SFR_FLASH_CONF_DIV
	SFR_FLASH_CONF_RCMD   = soc.SFR_FLASH_CONF_RCMD
	SFR_FLASH_DUMMYCYCLES = soc.SFR_FLASH_DUMMYCYCLES
	SFR_FLASH_TCONF       = soc.SFR_FLASH_TCONF
	SFR_FLASH_ADDR0       = soc.SFR_FLASH_ADDR0
	SFR_FLASH_ADDR8       = soc.SFR_FLASH_ADDR8
	SFR_FLASH_ADDR16      = soc.SFR_FLASH_ADDR16
	SFR_FLASH_DATA0       = soc.SFR_FLASH_DATA0
	SFR_FLASH_DATA8       = soc.SFR_FLASH_DATA8
	SFR_FLASH_DATA16      = soc.SFR_FLASH_DATA16
	SFR_FLASH_DATA24      = soc.SFR_FLASH_DATA24
	SFR_FLASH_CMD_R       = soc.SFR_FLASH_CMD_R
	SFR_FLASH_CMD         = soc.SFR_FLASH_CMD
	SFR_FLASH_CONFIG      = soc.SFR_FLASH_CONFIG
)

// SPI Flash command opcodes.
const (
	SPICmdWriteStatus  = soc.SPICmdWriteStatus
	SPICmdPageProgram  = soc.SPICmdPageProgram
	SPICmdReadData     = soc.SPICmdReadData
	SPICmdReadStatus   = soc.SPICmdReadStatus
	SPICmdWriteEnable  = soc.SPICmdWriteEnable
	SPICmdFastRead     = soc.SPICmdFastRead
	SPICmdSectorErase  = soc.SPICmdSectorErase
	SPICmdProgSecReg   = soc.SPICmdProgSecReg
	SPICmdEraseSecReg  = soc.SPICmdEraseSecReg
	SPICmdReadSecReg   = soc.SPICmdReadSecReg
	SPICmdReadUniqueID = soc.SPICmdReadUniqueID
	SPICmdBlockErase32 = soc.SPICmdBlockErase32
	SPICmdReadSFDP     = soc.SPICmdReadSFDP
	SPICmdChipErase    = soc.SPICmdChipErase
	SPICmdReadJEDECID  = soc.SPICmdReadJEDECID
	SPICmdFastReadDIO  = soc.SPICmdFastReadDIO
	SPICmdChipErase2   = soc.SPICmdChipErase2
	SPICmdBlockErase64 = soc.SPICmdBlockErase64
)

// FlashController emulates the RTL837x SPI NOR flash controller + 64-bit Unique ID + 1KB OTP Security Sector.
type FlashController = soc.FlashController

// NewFlashController creates an in-memory copy-on-write FlashController and pre-populates the UID and OTP Security Sector.
func NewFlashController(rawImage []byte, info firmware.ImageInfo) (*FlashController, error) {
	img, err := firmware.ProvisionFlash(rawImage, info)
	if err != nil {
		return nil, err
	}
	return soc.NewFlashController(soc.FlashMedia{
		Data:    img.Data,
		UID:     img.UID,
		OTP:     img.OTP,
		JEDECID: img.JEDECID,
		SFDP:    img.SFDP,
	}), nil
}
