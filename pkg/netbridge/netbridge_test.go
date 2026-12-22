package netbridge

import (
	"bytes"
	json "encoding/json/v2"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brennoo/rtl51/internal/testfw"
	"github.com/brennoo/rtl51/pkg/fabric"
	"github.com/brennoo/rtl51/pkg/fabric/rtl837x"
	"github.com/brennoo/rtl51/pkg/firmware"
)

// httpClientTimeout is raised in netbridge_race_test.go, since -race slows the emulated CPU enough to need it.
var httpClientTimeout = 3 * time.Second

// checkMacFwdTable checks the forwarding table lists gVisor's MAC on a mapped port and that the
// pages around it render in full.
func checkMacFwdTable(t *testing.T, w *webClient, hostMAC net.HardwareAddr) {
	t.Helper()
	wantColon := strings.ToUpper(hostMAC.String())
	wantDash := strings.ReplaceAll(wantColon, ":", "-")
	for _, ep := range []string{"/info.cgi", "/mac.cgi?page=fwd_tbl", "/info.cgi"} {
		body := w.get(ep)
		if !strings.Contains(strings.ToLower(body), "</html>") {
			t.Fatalf("GET %s truncated response (missing </html>):\n%s", ep, body)
		}
		if ep != "/mac.cgi?page=fwd_tbl" {
			continue
		}
		if up := strings.ToUpper(body); !strings.Contains(up, wantColon) && !strings.Contains(up, wantDash) {
			t.Fatalf("GET %s missing gVisor's learned MAC %s:\n%s", ep, wantColon, body)
		}
		if strings.Contains(body, "<td></td>") || strings.Contains(body, "<td ></td>") {
			t.Fatalf("GET %s has empty table cell (unmapped port):\n%s", ep, body)
		}
	}
}

func TestWebUILoginAndFactoryCGI(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	for _, dumpPath := range []string{
		"../../firmwares/SWTG115AS-v2.0.bin",
		"../../firmwares/SWTG118AS-v2.0.bin",
		"../../firmwares/SWTG018AS-A-v2.0.1.bin",
		"../../firmwares/HRRF_V200.2.5_ZX310S-4T2XH_0422.bin",
	} {
		t.Run(filepath.Base(dumpPath), func(t *testing.T) {
			testWebUIOnDump(t, dumpPath)
		})
	}
}

// testWebUIOnDump drives the web UI like a browser on localhost: through StartTCPProxy, with
// unrelated cookies, and with the frameset's requests issued concurrently.
func testWebUIOnDump(t *testing.T, dumpPath string) {
	soc, serialLog, bridge := bootBridge(t, dumpPath)
	runCPUs(t, soc)
	w := newProxyWebClient(t, bridge)
	w.cookie = "other_localhost_session=xyz987; " + adminCookie

	if body := w.get("/login.cgi"); !strings.Contains(strings.ToLower(body), "login") {
		t.Fatalf("unexpected /login.cgi response: %q", body)
	}
	w.login()

	endpoints := []string{"/", "/menu.cgi", "/info.cgi", "/menu_ft.cgi", "/vlan.cgi?page=static"}
	if soc.Info.OTPAlgo == firmware.OTPAlgoV2_1 {
		endpoints = append(endpoints, "/panel.cgi", "/dhcp_snooping.cgi?page=dump")
	}
	var wg sync.WaitGroup
	for _, ep := range endpoints {
		wg.Go(func() {
			status, body, err := w.fetch(http.MethodGet, ep, "")
			if err != nil || status != http.StatusOK || len(body) < 200 || strings.Contains(body, `window.top.location.replace("/login.cgi")`) {
				t.Errorf("unexpected %s response: status=%d, err=%v, body=%q", ep, status, err, body)
			}
		})
	}
	wg.Wait()

	// Directly over gVisor: the proxy's fixed 10s deadline is too short for the large table under -race.
	checkMacFwdTable(t, newWebClient(t, bridge, soc.Info.IP.String()), bridge.HostMAC())
	if strings.Contains(serialLog.String(), "Error in getting pvid") {
		t.Fatalf("switch logged PVID error during HTTP traffic:\n%s", serialLog.String())
	}
}

func TestSirivisionWebUI(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	soc, _, bridge := bootBridge(t, "../../firmwares/S25G2109F-240710EN-U.bin")
	runCPUs(t, soc)
	// Through the proxy, so the Authorization header is checked to survive parsedHTTPRequest.format.
	// Sirivision has no /login.cgi and authenticates every request by basic auth.
	w := newProxyWebClient(t, bridge)
	for _, ep := range []string{"/", "/info.cgi", "/port.cgi", "/vlan.cgi?page=static", "/eee.cgi", "/mac_constraint.cgi", "/trunk.cgi?page=lacp", "/dhcp.cgi"} {
		if body := w.get(ep); len(body) < 200 {
			t.Fatalf("unexpected %s response: %q", ep, body)
		}
	}
	// Directly over gVisor: avoids the proxy's transfer deadline on slower runners or under -race.
	checkMacFwdTable(t, dialWebClient(t, bridge, bridge.SwitchIP().String()), bridge.HostMAC())
}

func TestTransceiverPageShowsAttachedSFPModule(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	soc, _, bridge := bootBridge(t, "../../firmwares/HRRF_V200.2.5_ZX310S-4T2XH_0422.bin")
	runCPUs(t, soc)
	w := newWebClient(t, bridge, soc.Info.IP.String())
	if body := w.get("/transceiver.cgi"); !strings.Contains(body, "Unknown") {
		t.Fatalf("empty cage rendered module data:\n%s", body)
	}
	soc.Attach(8) // Port 6: the SFP+ cage on SerDes 1
	waitFor(t, 30*time.Second, "the module on /transceiver.cgi", func() bool {
		body := w.get("/transceiver.cgi")
		for _, want := range []string{"SFP/SFP+", "LC", "10G Base-SR", "MultiMode", "850nm", "RTL51", "SFP-10G-SR", "EMU0000000000001"} {
			if !strings.Contains(body, want) {
				return false
			}
		}
		return true
	})
}

func TestHasivoPoEWebUI(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	soc, _, bridge := bootBridge(t, "../../firmwares/Hasivo-PoE-e59d1282.bin")
	runCPUs(t, soc)
	w := newWebClient(t, bridge, soc.Info.IP.String())
	for _, tc := range []struct{ endpoint, want string }{
		{"/pse_system.cgi", "pse_sys_pwr"},
		{"/pse_port.cgi", "PoE Port Status"},
	} {
		if body := w.get(tc.endpoint); !strings.Contains(body, tc.want) {
			t.Fatalf("unexpected %s response (want %q):\n%s", tc.endpoint, tc.want, body)
		}
	}
	checkMacFwdTable(t, w, bridge.HostMAC())
}

func TestIPCGIChangeAndDHCP(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	soc, _, bridge := bootBridge(t, swtg118)
	runCPUs(t, soc)
	// Through the proxy, which answers POST /ip.cgi itself when the IP change drops the connection.
	w := newProxyWebClient(t, bridge)
	w.login()

	// Static IP on a different /24, with gateway 192.168.1.1.
	w.post("/ip.cgi", "dhcp_state=0&ip=192.168.1.100&netmask=255.255.255.0&gateway=192.168.1.1&cmd=ip")
	if got := bridge.SwitchIP().String(); got != "192.168.1.100" {
		t.Fatalf("SwitchIP() after static IP change = %q, want %q", got, "192.168.1.100")
	}
	if body := w.get("/info.cgi"); !strings.Contains(body, "192.168.1.100") {
		t.Fatalf("unexpected /info.cgi body after static IP change:\n%s", body)
	}

	// With DHCP enabled the next request waits for the built-in DHCP server's lease.
	w.post("/ip.cgi", "dhcp_state=1&cmd=ip")
	if body := w.get("/info.cgi"); !strings.Contains(body, "192.168.1.100") {
		t.Fatalf("unexpected /info.cgi body after DHCP enable:\n%s", body)
	}
}

func TestDeriveHostIdentityDistinct(t *testing.T) {
	if got := deriveHostMAC([6]byte{}); got != defaultHostMAC {
		t.Fatalf("deriveHostMAC(zero) = %x, want %x", got, defaultHostMAC)
	}
	if got := deriveHostOctet([6]byte{}, 1); got != 254 {
		t.Fatalf("deriveHostOctet(zero, 1) = %d, want 254", got)
	}

	seenMAC := make(map[[6]byte]bool)
	seenOctet := make(map[byte]bool)
	for i := range 126 {
		swMAC := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, byte(i + 1)}
		hMAC := deriveHostMAC(swMAC)
		if hMAC[0]&1 != 0 || hMAC[0]&2 == 0 {
			t.Fatalf("host MAC %x is not locally-administered unicast", hMAC)
		}
		if hMAC == swMAC {
			t.Fatalf("host MAC %x collided with switch MAC", hMAC)
		}
		if seenMAC[hMAC] {
			t.Fatalf("duplicate host MAC %x for sequential switch MAC %x", hMAC, swMAC)
		}
		seenMAC[hMAC] = true

		oct := deriveHostOctet(swMAC, 1)
		if seenOctet[oct] {
			t.Fatalf("duplicate host octet %d for sequential switch MAC %x", oct, swMAC)
		}
		seenOctet[oct] = true
		if avoid := deriveHostOctet(swMAC, oct); avoid == oct {
			t.Fatalf("deriveHostOctet failed to avoid switch octet %d", oct)
		}
	}

	// Verify the two distinct built-in reference MACs get distinct host identities.
	macA := [6]byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	macB := [6]byte{0x1c, 0x2a, 0xa3, 0x2f, 0x02, 0x53}
	if deriveHostMAC(macA) == deriveHostMAC(macB) {
		t.Fatal("reference switch MACs collided on hostMAC")
	}
	if deriveHostOctet(macA, 34) == deriveHostOctet(macB, 1) {
		t.Fatal("reference switch MACs collided on hostOctet")
	}
}

func TestTwoSwitchesDualWebUISameImage(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	testfw.Require(t, swtg118)
	rawA, infoA, err := firmware.LoadReadOnly(swtg118)
	if err != nil {
		t.Fatalf("LoadReadOnly: %v", err)
	}
	macB, _ := net.ParseMAC("02:00:00:00:00:02")
	rawB, infoB, err := firmware.OverrideMAC(rawA, infoA, macB)
	if err != nil {
		t.Fatalf("OverrideMAC: %v", err)
	}

	socA, _ := bootImage(t, rawA, infoA)
	socB, _ := bootImage(t, rawB, infoB)

	bridgeA, err := NewBridge(socA, frontChip(t, socA, 1))
	if err != nil {
		t.Fatalf("NewBridge(A): %v", err)
	}
	t.Cleanup(bridgeA.Close)
	bridgeB, err := NewBridge(socB, frontChip(t, socB, 1))
	if err != nil {
		t.Fatalf("NewBridge(B): %v", err)
	}
	t.Cleanup(bridgeB.Close)

	if bridgeA.HostMAC().String() == bridgeB.HostMAC().String() {
		t.Fatalf("both bridges chose same host MAC %s", bridgeA.HostMAC())
	}
	if bridgeA.HostOctet() == bridgeB.HostOctet() {
		t.Fatalf("both bridges chose same host octet %d", bridgeA.HostOctet())
	}

	// Cable front port 2 on Switch A directly to front port 2 on Switch B while both share 10.10.1.34.
	t.Cleanup(ConnectPorts(t.Context(), socA, frontChip(t, socA, 2), socB, frontChip(t, socB, 2)))
	runCPUs(t, socA, socB)

	wA := newWebClient(t, bridgeA, "10.10.1.34")
	wB := newWebClient(t, bridgeB, "10.10.1.34")

	// Both Web UIs must remain isolated with zero ARP poisoning even before changing Switch B's IP.
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			body := wA.get("/info.cgi")
			if !strings.Contains(body, "10.10.1.34") || !strings.Contains(strings.ToUpper(body), "AA:BB:CC:DD:EE:FF") {
				t.Errorf("Switch A /info.cgi unexpected identity:\n%s", body)
			}
		})
		wg.Go(func() {
			body := wB.get("/info.cgi")
			if !strings.Contains(body, "10.10.1.34") || !strings.Contains(strings.ToUpper(body), "02:00:00:00:00:02") {
				t.Errorf("Switch B /info.cgi unexpected identity:\n%s", body)
			}
		})
	}
	wg.Wait()
}

func TestOverrideMACOnUpdateImage(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	testfw.Require(t, "../../firmwares/HRRF_V200.2.5_ZX310S-4T2XH_0422.bin")
	raw, info, err := firmware.LoadReadOnly("../../firmwares/HRRF_V200.2.5_ZX310S-4T2XH_0422.bin")
	if err != nil {
		t.Fatalf("LoadReadOnly: %v", err)
	}
	const wantMAC = "02:00:00:00:00:11"
	mac, _ := net.ParseMAC(wantMAC)
	patchedRaw, patchedInfo, err := firmware.OverrideMAC(raw, info, mac)
	if err != nil {
		t.Fatalf("OverrideMAC: %v", err)
	}
	soc, _ := bootImage(t, patchedRaw, patchedInfo)
	bridge, err := NewBridge(soc, frontChip(t, soc, 1))
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(bridge.Close)
	runCPUs(t, soc)

	w := newWebClient(t, bridge, bridge.SwitchIP().String())
	body := w.get("/info.cgi")
	wantUpper := strings.ToUpper(wantMAC)
	if up := strings.ToUpper(body); !strings.Contains(up, wantUpper) && !strings.Contains(up, strings.ReplaceAll(wantUpper, ":", "-")) {
		t.Fatalf("/info.cgi missing overridden MAC %s:\n%s", wantUpper, body)
	}
}

func TestRebootCGIRecoversCleanly(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	soc, serialLog, bridge := bootBridge(t, swtg118)
	runCPUs(t, soc)

	w := newProxyWebClient(t, bridge)
	w.login()

	// Exercise the Web UI before reboot so NIC rings, L2 table, MIB counters, and XDATA session state are populated.
	for range 10 {
		if body := w.get("/info.cgi"); !strings.Contains(strings.ToLower(body), "</html>") {
			t.Fatalf("pre-reboot /info.cgi truncated:\n%s", body)
		}
	}
	parsePort1Stats := func(body string) (txGood, rxGood uint64) {
		t.Helper()
		row := portCGIRow(body, "Port 1")
		cols := strings.Split(row, "|")
		if len(cols) < 6 {
			t.Fatalf("unexpected Port 1 stats row %q in:\n%s", row, body)
		}
		var err error
		if txGood, err = strconv.ParseUint(cols[3], 10, 64); err != nil {
			t.Fatalf("parse Port 1 TxGood %q: %v", cols[3], err)
		}
		if rxGood, err = strconv.ParseUint(cols[5], 10, 64); err != nil {
			t.Fatalf("parse Port 1 RxGood %q: %v", cols[5], err)
		}
		return txGood, rxGood
	}
	preStats := w.get("/port.cgi?page=stats")
	preTx, preRx := parsePort1Stats(preStats)
	if preTx == 0 || preRx == 0 {
		t.Fatalf("expected non-zero pre-reboot Port 1 counters, got tx=%d rx=%d", preTx, preRx)
	}

	// Trigger a software reboot via POST /reboot.cgi and wait for the switch to reset and finish rebooting.
	if body := w.post("/reboot.cgi", "cmd=reboot"); !strings.Contains(strings.ToLower(body), "reboot") {
		t.Fatalf("unexpected POST /reboot.cgi response:\n%s", body)
	}
	waitFor(t, 15*time.Second, "chip soft reset", func() bool {
		return soc.ResetCount() >= 1
	})
	waitFor(t, 30*time.Second, "second uboot prompt after reboot", func() bool {
		return strings.Count(serialLog.String(), "Please input uboot password") >= 2
	})

	// Re-authenticate after reboot (old XDATA session was cleared) and verify clean HTTP, MIB, and L2 recovery.
	var infoBody string
	waitFor(t, 15*time.Second, "post-reboot HTTP ready", func() bool {
		if _, _, err := w.fetch(http.MethodPost, "/login.cgi", "username=admin&password=admin&language=EN&Response=f6fdffe48c908deb0f4c3bd36c032e72"); err != nil {
			return false
		}
		status, body, err := w.fetch(http.MethodGet, "/info.cgi", "")
		if err != nil || status != http.StatusOK || !strings.Contains(strings.ToLower(body), "</html>") {
			return false
		}
		infoBody = body
		return true
	})
	if !strings.Contains(infoBody, soc.Info.IP.String()) {
		t.Fatalf("post-reboot /info.cgi missing switch IP %s:\n%s", soc.Info.IP, infoBody)
	}
	postStats := w.get("/port.cgi?page=stats")
	postTx, postRx := parsePort1Stats(postStats)
	if postTx == 0 || postRx == 0 || postTx >= preTx || postRx >= preRx {
		t.Fatalf("expected reset post-reboot Port 1 counters below pre-reboot (pre tx=%d rx=%d, post tx=%d rx=%d)",
			preTx, preRx, postTx, postRx)
	}
	var resyncs uint64
	soc.InspectFabric(func(f fabric.Fabric) {
		resyncs = f.(*rtl837x.Fabric).NIC.TXResyncs()
	})
	if resyncs != 0 {
		t.Fatalf("NIC TXResyncs = %d across reboot, want 0", resyncs)
	}
	checkMacFwdTable(t, newWebClient(t, bridge, bridge.SwitchIP().String()), bridge.HostMAC())
}

func TestWebUIFirmwareUpgrade(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}
	const hrrf191 = "../../firmwares/HRRF_V1.9.1_ZX-SWTGW218AS_0425.bin"
	testfw.Require(t, swtg118)
	testfw.Require(t, hrrf191)

	uploadBytes, err := os.ReadFile(hrrf191)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", hrrf191, err)
	}
	if len(uploadBytes) < 900<<10 {
		t.Fatalf("unexpectedly small upload fixture: %d bytes", len(uploadBytes))
	}

	soc, _, bridge := bootBridge(t, swtg118)
	runCPUs(t, soc)

	ln, err := bridge.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
	if err != nil {
		t.Fatalf("StartTCPProxy: %v", err)
	}

	tr := &http.Transport{DisableKeepAlives: false}
	defer tr.CloseIdleConnections()
	w := newRawWebClient(t, "http://"+ln.Addr().String(), tr)
	w.c.Timeout = max(2*time.Minute, 6*httpClientTimeout)
	w.login()

	origHdr := bytes.Clone(soc.FlashBytes()[0x1D000:0x1D014])

	// Enter the loader's HTTP firmware upgrade mode via POST /fwug.cgi.
	w.post("/fwug.cgi", "cmd=enter_loader")

	waitFor(t, max(30*time.Second, httpClientTimeout), "loader /httpug.cgi ready", func() bool {
		status, body, err := w.fetch(http.MethodGet, "/httpug.cgi", "")
		return err == nil && status == http.StatusOK && strings.Contains(body, "/httpupg.cgi?cmd=fw_upgrade")
	})

	var payload bytes.Buffer
	mw := multipart.NewWriter(&payload)
	if err := mw.SetBoundary("----rtl51fwupg"); err != nil {
		t.Fatalf("SetBoundary: %v", err)
	}
	part, err := mw.CreateFormFile("file", "upgrade.bin")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(uploadBytes); err != nil {
		t.Fatalf("Write multipart payload: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, w.base+"/httpupg.cgi?cmd=fw_upgrade", &payload)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Cookie", w.cookie)

	resp, err := w.c.Do(req)
	if err != nil {
		t.Fatalf("POST /httpupg.cgi?cmd=fw_upgrade: %v", err)
	}
	respBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("ReadAll upload response: %v", err)
	}
	respBody := string(respBytes)
	if resp.StatusCode != http.StatusOK || !strings.Contains(respBody, "Upgrade Successfully") {
		t.Fatalf("unexpected upgrade response: status=%d\n%s", resp.StatusCode, respBody)
	}

	gotHdr := soc.FlashBytes()[0x1D000:0x1D014]
	if bytes.Equal(gotHdr, origHdr) {
		t.Fatalf("flash runtime header at 0x1D000 did not change after upload")
	}
	if !bytes.Equal(gotHdr, uploadBytes[:20]) {
		t.Fatalf("flash runtime header at 0x1D000 = %x, want %x", gotHdr, uploadBytes[:20])
	}
}
func TestRTLPlaygroundWebUIAndJSONEndpoints(t *testing.T) {
	if testing.Short() {
		t.Skip("boots firmware")
	}

	cases := []struct {
		relPath      string
		wantCPU      string
		wantPorts    int
		wantVLAN1Hex string
	}{
		{
			relPath:      "../../firmwares/rtlplayground_v0_1_alpha_4c_2s.bin",
			wantCPU:      "Detecting CPU: RTL8372",
			wantPorts:    6,
			wantVLAN1Hex: "0x207e3f8",
		},
		{
			relPath:      "../../firmwares/rtlplayground_v0_1_alpha_5_8c_1s.bin",
			wantCPU:      "Detecting CPU: RTL8373",
			wantPorts:    9,
			wantVLAN1Hex: "0x207ffff",
		},
	}

	for _, tc := range cases {
		t.Run(filepath.Base(tc.relPath), func(t *testing.T) {
			soc, serialLog, bridge := bootBridge(t, tc.relPath)
			if !strings.Contains(serialLog.String(), tc.wantCPU) {
				t.Fatalf("serial boot log missing %q:\n%s", tc.wantCPU, serialLog.String())
			}
			runCPUs(t, soc)

			// Talk directly over gVisor first so JSON endpoints are covered without requiring localhost sockets.
			w := dialWebClient(t, bridge, bridge.SwitchIP().String())
			w.cookie = ""
			w.referer = false

			var infoResp struct {
				IPAddress  string `json:"ip_address"`
				IPGateway  string `json:"ip_gateway"`
				IPNetmask  string `json:"ip_netmask"`
				MACAddress string `json:"mac_address"`
				SWVer      string `json:"sw_ver"`
			}
			infoBody := w.get("/information.json")
			if err := json.Unmarshal([]byte(infoBody), &infoResp); err != nil {
				t.Fatalf("unmarshal /information.json (%q): %v", infoBody, err)
			}
			if infoResp.IPAddress != "192.168.10.247" || infoResp.IPGateway != "192.168.10.1" || infoResp.IPNetmask != "255.255.255.0" {
				t.Fatalf("unexpected /information.json network fields: %+v", infoResp)
			}
			if infoResp.MACAddress == "" || infoResp.SWVer == "" {
				t.Fatalf("unexpected /information.json identity fields: %+v", infoResp)
			}

			var portsResp []struct {
				PortNum int    `json:"portNum"`
				IsSFP   int    `json:"isSFP"`
				Enabled int    `json:"enabled"`
				Link    int    `json:"link"`
				TxG     string `json:"txG"`
				RxG     string `json:"rxG"`
			}
			statusBody := w.get("/status.json")
			if err := json.Unmarshal([]byte(statusBody), &portsResp); err != nil {
				t.Fatalf("unmarshal /status.json (%q): %v", statusBody, err)
			}
			if len(portsResp) != tc.wantPorts {
				t.Fatalf("/status.json returned %d ports, want %d: %s", len(portsResp), tc.wantPorts, statusBody)
			}
			foundUpMgmtPort := false
			for _, p := range portsResp {
				if p.PortNum == 1 && p.Link == 5 && p.TxG != "0x00" && p.RxG != "0x00" {
					foundUpMgmtPort = true
				}
			}
			if !foundUpMgmtPort {
				t.Fatalf("/status.json missing link-up port 1 with live MIB counters: %s", statusBody)
			}

			var vlanResp struct {
				Members string `json:"members"`
				Name    string `json:"name"`
			}
			vlanBody := w.get("/vlan.json?vid=1")
			if err := json.Unmarshal([]byte(vlanBody), &vlanResp); err != nil {
				t.Fatalf("unmarshal /vlan.json?vid=1 (%q): %v", vlanBody, err)
			}
			if vlanResp.Members != tc.wantVLAN1Hex {
				t.Fatalf("/vlan.json?vid=1 members = %q, want %q", vlanResp.Members, tc.wantVLAN1Hex)
			}

			// Verify remaining JSON endpoints and Web UI index page.
			for _, ep := range []string{"/counters.json?port=1", "/eee.json", "/mirror.json"} {
				body := w.get(ep)
				var raw any
				if err := json.Unmarshal([]byte(body), &raw); err != nil {
					t.Fatalf("GET %s returned invalid JSON (%q): %v", ep, body, err)
				}
			}
			if html := w.get("/"); !strings.Contains(html, "<html") {
				t.Fatalf("GET / did not return HTML:\n%s", html)
			}

			// Execute a live CLI command via POST /cmd and confirm the ASIC VLAN table reflects it.
			status, _, err := w.fetch(http.MethodPost, "/cmd", "vlan 100 1,2\n")
			if err != nil || status != http.StatusOK {
				t.Fatalf("POST /cmd failed: status=%d err=%v", status, err)
			}
			vlan100Body := w.get("/vlan.json?vid=100")
			if err := json.Unmarshal([]byte(vlan100Body), &vlanResp); err != nil {
				t.Fatalf("unmarshal /vlan.json?vid=100 (%q): %v", vlan100Body, err)
			}
			if vlanResp.Members == "0x0" || vlanResp.Members == "0x00" || vlanResp.Members == "" {
				t.Fatalf("POST /cmd did not create VLAN 100: %s", vlan100Body)
			}

			// Also verify requests through StartTCPProxy (the path used by rtl51 boot -http).
			pw := newProxyWebClient(t, bridge)
			pw.cookie = ""
			proxyInfo := pw.get("/information.json")
			if !strings.Contains(proxyInfo, `"ip_address":"192.168.10.247"`) {
				t.Fatalf("proxy GET /information.json unexpected body: %q", proxyInfo)
			}
		})
	}
}
