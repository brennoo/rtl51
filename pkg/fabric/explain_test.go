package fabric

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"

	"github.com/brennoo/rtl51/pkg/soc"
)

func TestExplainFormatAndEmit(t *testing.T) {
	if got := FormatMAC([]byte{0x02, 0x0A, 0x0B}); got != "00:00:00:00:00:00" {
		t.Fatalf("short FormatMAC = %q", got)
	}

	exp := Explain{
		Family:     "rtl837x",
		SrcPort:    3,
		DA:         FormatMAC([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}),
		SA:         FormatMAC([]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}),
		Classified: 10,
		Action:     ActionFlood,
		MemberMask: 0x0218,
		EgressPorts: []EgressDecision{
			{Port: 4, Tagged: false},
			{Port: 9, Tagged: true, VID: 10},
		},
	}

	var nilTracer *soc.Tracer
	exp.Emit(nilTracer)

	var textBuf bytes.Buffer
	trText := soc.NewTracer(&textBuf, soc.TraceSwitch, soc.TraceText)
	exp.Emit(trText)
	if !strings.Contains(textBuf.String(), "rtl837x src=p3 02:00:00:00:00:01->ff:ff:ff:ff:ff:ff vid=10 action=flood out=[p4:untag,p9:tag:10]") {
		t.Fatalf("unexpected text explain: %q", textBuf.String())
	}

	var jsonBuf bytes.Buffer
	trJSON := soc.NewTracer(&jsonBuf, soc.TraceSwitch, soc.TraceJSONL)
	exp.Emit(trJSON)
	var decoded struct {
		Category string  `json:"category"`
		Op       string  `json:"op"`
		Fields   Explain `json:"fields"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(jsonBuf.Bytes()), &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v (raw=%q)", err, jsonBuf.String())
	}
	if decoded.Category != "switch" || decoded.Op != "flood" || decoded.Fields.Classified != 10 || len(decoded.Fields.EgressPorts) != 2 {
		t.Fatalf("unexpected decoded JSONL: %+v", decoded)
	}
}
