package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"strings"

	"github.com/brennoo/rtl51/pkg/chip"
	"github.com/brennoo/rtl51/pkg/firmware"
)

type inspectHeaderJSON struct {
	Magic              uint32 `json:"magic"`
	Length             uint32 `json:"length"`
	HeaderSum          uint32 `json:"header_sum"`
	ComputedHeaderSum  uint32 `json:"computed_header_sum"`
	PayloadSum         uint32 `json:"payload_sum"`
	ComputedPayloadSum uint32 `json:"computed_payload_sum"`
	Reserved           uint32 `json:"reserved"`
	ChecksumValid      bool   `json:"checksum_valid"`
}

type inspectModelJSON struct {
	ID            uint32 `json:"id"`
	Name          string `json:"name"`
	FrontPorts    uint8  `json:"front_ports"`
	CPUPort       uint8  `json:"cpu_port"`
	NumChipPorts  uint8  `json:"num_chip_ports"`
	FrontPortMask uint16 `json:"front_port_mask"`
	MaxSpeedMbps  uint32 `json:"max_speed_mbps"`
}

type inspectCapJSON struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Notes  string `json:"notes,omitempty"`
}

type inspectChipSpecJSON struct {
	Family       string            `json:"family"`
	DisplayName  string            `json:"display_name"`
	RegWidth     uint8             `json:"reg_width"`
	RegBusKind   string            `json:"reg_bus_kind"`
	ReferenceDoc string            `json:"reference_doc"`
	Model        *inspectModelJSON `json:"model,omitzero"`
	Capabilities []inspectCapJSON  `json:"capabilities"`
}

type inspectDocument struct {
	Path            string                  `json:"path"`
	Size            int                     `json:"size"`
	ActiveFlashSize int                     `json:"active_flash_size"`
	Container       string                  `json:"container,omitempty"`
	ImageKind       string                  `json:"image_kind"`
	Profile         string                  `json:"profile,omitempty"`
	ChipFamily      string                  `json:"chip_family,omitempty"`
	ExpectedChipID  uint32                  `json:"expected_chip_id,omitzero"`
	OTPAlgo         string                  `json:"otp_algo,omitempty"`
	SerialBaud      int                     `json:"serial_baud,omitzero"`
	SerialPassword  string                  `json:"serial_password,omitempty"`
	Board           string                  `json:"board,omitempty"`
	MAC             string                  `json:"mac,omitempty"`
	IP              string                  `json:"ip,omitempty"`
	WebDumbMode     string                  `json:"web_dumb_mode,omitempty"`
	Factory         *firmware.FactoryInfo   `json:"factory,omitzero"`
	SignCheck       *firmware.SignCheckInfo `json:"signcheck,omitzero"`
	Warnings        []string                `json:"warnings,omitempty"`
	Header          *inspectHeaderJSON      `json:"header,omitzero"`
	ChipSpec        *inspectChipSpecJSON    `json:"chip_spec,omitzero"`
}

func buildInspectDocument(info firmware.ImageInfo) inspectDocument {
	doc := inspectDocument{
		Path:            info.Path,
		Size:            info.Size,
		ActiveFlashSize: info.ActiveFlashSize,
		Container:       info.Container.String(),
		ImageKind:       info.Kind.String(),
		Profile:         string(info.Profile),
		ChipFamily:      string(info.ChipFamily),
		ExpectedChipID:  info.ExpectedChipID,
		SerialBaud:      info.SerialBaud,
		SerialPassword:  info.SerialPassword,
		Board:           info.BoardName,
		Factory:         info.Factory,
		SignCheck:       info.SignCheck,
		Warnings:        info.Warnings,
	}
	if info.OTPAlgo != firmware.OTPAlgoNone {
		doc.OTPAlgo = info.OTPAlgo.String()
	}
	if len(info.MAC) == 6 {
		doc.MAC = info.MAC.String()
	}
	if len(info.IP) > 0 {
		doc.IP = info.IP.String()
	}
	if info.WebDumbMode != nil {
		doc.WebDumbMode = fmt.Sprintf("0x%02X 0x%02X", info.WebDumbMode[0], info.WebDumbMode[1])
	}
	if info.Header != nil {
		doc.Header = &inspectHeaderJSON{
			Magic:              info.Header.Magic,
			Length:             info.Header.Length,
			HeaderSum:          info.Header.HeaderSum,
			ComputedHeaderSum:  info.ComputedHeaderSum,
			PayloadSum:         info.Header.PayloadSum,
			ComputedPayloadSum: info.ComputedPayloadSum,
			Reserved:           info.Header.Reserved,
			ChecksumValid:      info.ChecksumValid,
		}
	}
	if spec, ok := chip.SpecForFamily(info.ChipFamily); ok {
		cs := &inspectChipSpecJSON{
			Family:       string(spec.Family),
			DisplayName:  spec.DisplayName,
			RegWidth:     spec.RegWidth,
			RegBusKind:   spec.RegBusKind,
			ReferenceDoc: spec.ReferenceDoc,
			Capabilities: make([]inspectCapJSON, 0, 22),
		}
		if model, ok := chip.ModelByID(info.ChipFamily, info.ExpectedChipID); ok {
			cs.Model = &inspectModelJSON{
				ID:            model.ID,
				Name:          model.Name,
				FrontPorts:    model.FrontPorts,
				CPUPort:       model.CPUPort,
				NumChipPorts:  model.NumChipPorts,
				FrontPortMask: model.FrontPortMask,
				MaxSpeedMbps:  model.MaxSpeedMbps,
			}
		}
		for feat := range chip.AllFeatures() {
			if sup, ok := spec.Caps.Get(feat.ID); ok {
				cs.Capabilities = append(cs.Capabilities, inspectCapJSON{
					ID:     string(feat.ID),
					Name:   feat.Name,
					Status: string(sup.Status),
					Notes:  sup.Notes,
				})
			}
		}
		doc.ChipSpec = cs
	}
	return doc
}

func writeInspectJSON(w io.Writer, info firmware.ImageInfo) error {
	if err := json.MarshalWrite(w, buildInspectDocument(info), jsontext.WithIndent("  ")); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

func writeInspectText(w io.Writer, info firmware.ImageInfo) {
	fmt.Fprintf(w, "Path:              %s\n", info.Path)
	fmt.Fprintf(w, "Size:              %d bytes (0x%06X)\n", info.Size, info.Size)
	fmt.Fprintf(w, "Active Flash Size: %d bytes (0x%06X)\n", info.ActiveFlashSize, info.ActiveFlashSize)
	fmt.Fprintf(w, "Image Kind:        %s\n", info.Kind)
	if info.Profile != "" {
		fmt.Fprintf(w, "Profile:           %s\n", info.Profile)
	}
	if info.ChipFamily != "" {
		fmt.Fprintf(w, "Chip Family:       %s\n", info.ChipFamily)
	}
	if info.ExpectedChipID != 0 {
		fmt.Fprintf(w, "Chip ID:           0x%08X\n", info.ExpectedChipID)
	}
	if info.OTPAlgo != firmware.OTPAlgoNone {
		fmt.Fprintf(w, "OTP Security Algo: %s\n", info.OTPAlgo)
	}
	if info.Factory != nil {
		if info.Factory.Model != "" {
			fmt.Fprintf(w, "Factory Model:     %s\n", info.Factory.Model)
		}
		if info.Factory.HardwareVersion != "" {
			fmt.Fprintf(w, "Hardware Version:  %s\n", info.Factory.HardwareVersion)
		}
		if info.Factory.FirmwareVersion != "" {
			fmt.Fprintf(w, "Firmware Version:  %s\n", info.Factory.FirmwareVersion)
		}
	}
	if info.SignCheck != nil {
		fmt.Fprintf(w, "SignCheck:         %s (%d RSA-1024 key blob(s))\n", info.SignCheck.Status, info.SignCheck.PublicKeyBlobs)
		if len(info.SignCheck.PublicKeyOffsets) > 0 {
			offs := make([]string, len(info.SignCheck.PublicKeyOffsets))
			for i, off := range info.SignCheck.PublicKeyOffsets {
				offs[i] = fmt.Sprintf("0x%06X", off)
			}
			fmt.Fprintf(w, "SignCheck Keys:    %s\n", strings.Join(offs, ", "))
		}
		if info.SignCheck.PatchedOnBoot {
			fmt.Fprintf(w, "Patched on Boot:   yes (in-memory only; input file unchanged)\n")
		} else if info.SignCheck.PublicKeyBlobs > 0 {
			fmt.Fprintf(w, "Patched on Boot:   no\n")
		}
	}
	for _, warn := range info.Warnings {
		fmt.Fprintf(w, "Warning:           %s\n", warn)
	}
	fmt.Fprintf(w, "Serial Baudrate:   %d 8N1\n", info.SerialBaud)
	if info.SerialPassword != "" {
		fmt.Fprintf(w, "Serial Password:   %s\n", info.SerialPassword)
	}
	if info.BoardName != "" {
		fmt.Fprintf(w, "Board:             %s\n", info.BoardName)
	}
	if len(info.MAC) == 6 {
		fmt.Fprintf(w, "MAC Address:       %s\n", info.MAC)
	}
	if len(info.IP) > 0 {
		fmt.Fprintf(w, "IPv4 Address:      %s\n", info.IP)
	}
	if info.WebDumbMode != nil {
		fmt.Fprintf(w, "Web/Dumb Mode:     0x%02X 0x%02X\n", info.WebDumbMode[0], info.WebDumbMode[1])
	}
	if info.Header != nil {
		fmt.Fprintf(w, "Runtime Header:\n")
		fmt.Fprintf(w, "  Magic:           0x%08X\n", info.Header.Magic)
		fmt.Fprintf(w, "  Length:          0x%08X (%d)\n", info.Header.Length, info.Header.Length)
		fmt.Fprintf(w, "  Header Sum:      0x%08X (computed: 0x%08X)\n", info.Header.HeaderSum, info.ComputedHeaderSum)
		fmt.Fprintf(w, "  Payload Sum:     0x%08X (computed: 0x%08X)\n", info.Header.PayloadSum, info.ComputedPayloadSum)
		fmt.Fprintf(w, "  Reserved:        0x%08X\n", info.Header.Reserved)
		fmt.Fprintf(w, "  Checksum Valid:  %v\n", info.ChecksumValid)
	}
	if spec, ok := chip.SpecForFamily(info.ChipFamily); ok {
		fmt.Fprintf(w, "Chip Spec:\n")
		fmt.Fprintf(w, "  Family:          %s (%s)\n", spec.Family, spec.DisplayName)
		fmt.Fprintf(w, "  Register Bus:    %s\n", spec.RegBusKind)
		if model, ok := chip.ModelByID(info.ChipFamily, info.ExpectedChipID); ok {
			fmt.Fprintf(w, "  Silicon Model:   %s (%d front ports, CPU port %d, mask 0x%04X, max %d Mbps)\n",
				model.Name, model.FrontPorts, model.CPUPort, model.FrontPortMask, model.MaxSpeedMbps)
		}
		fmt.Fprintf(w, "  Reference Doc:   docs/%s\n", spec.ReferenceDoc)
		fmt.Fprintf(w, "  Capabilities:\n")
		statuses := []chip.SupportStatus{
			chip.StatusSupported,
			chip.StatusPartial,
			chip.StatusStubbed,
			chip.StatusUnsupported,
			chip.StatusNotApplicable,
		}
		for _, status := range statuses {
			var ids []string
			for feat := range chip.AllFeatures() {
				if sup, ok := spec.Caps.Get(feat.ID); ok && sup.Status == status {
					ids = append(ids, string(feat.ID))
				}
			}
			if len(ids) > 0 {
				fmt.Fprintf(w, "    %-13s  %s\n", string(status)+":", strings.Join(ids, ", "))
			}
		}
	}
}
