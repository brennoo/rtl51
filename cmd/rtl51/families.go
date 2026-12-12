package main

import (
	"fmt"
	"io"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/firmware"
	"github.com/brennoo/rtl51/pkg/rtl8367"
	"github.com/brennoo/rtl51/pkg/rtl837x"
	"github.com/brennoo/rtl51/pkg/soc"
)

type socCtor func(raw []byte, info firmware.ImageInfo, serialOut io.Writer) (soc.SoC, error)

var socFactories = map[chip.Family]socCtor{
	chip.FamilyRTL837x: func(raw []byte, info firmware.ImageInfo, serialOut io.Writer) (soc.SoC, error) {
		return rtl837x.NewSoC(raw, info, serialOut)
	},
	chip.FamilyRTL8367: func(raw []byte, info firmware.ImageInfo, serialOut io.Writer) (soc.SoC, error) {
		return rtl8367.NewSoC(raw, info, serialOut)
	},
}

func newSoCForImage(raw []byte, info firmware.ImageInfo, serialOut io.Writer) (soc.SoC, error) {
	ctor, ok := socFactories[info.ChipFamily]
	if !ok {
		return nil, fmt.Errorf("unsupported chip family %q", info.ChipFamily)
	}
	return ctor(raw, info, serialOut)
}
