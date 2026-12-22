package netbridge

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/machine"
	"github.com/brennoo/rtl51/pkg/soc"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/link/ethernet"
	"gvisor.dev/gvisor/pkg/tcpip/network/arp"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

// countingReader wraps an io.Reader and counts total bytes read.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// repeatByteReader streams an unbounded number of a single byte.
type repeatByteReader byte

func (b repeatByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(b)
	}
	return len(p), nil
}

// errReader always returns an error without reading.
type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func readAndNormalizeTestRequest(r io.Reader, switchIP netip.Addr) ([]byte, error) {
	hbr := &headerBoundReader{r: r, remaining: maxHTTPHeaderBytes}
	req, err := readHTTPRequestFromBuf(bufio.NewReaderSize(hbr, 4096), nil, 0, hbr.endHeader)
	if err != nil {
		return nil, err
	}
	return req.format(switchIP, nil), nil
}

func TestReadAndNormalizeHTTPRequestSizeLimit(t *testing.T) {
	swIP := netip.MustParseAddr("10.10.1.34")

	t.Run("exact_headers_at_limit", func(t *testing.T) {
		prefix := "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Pad: "
		suffix := "\r\n\r\n"
		padLen := maxHTTPHeaderBytes - len(prefix) - len(suffix)
		raw := prefix + strings.Repeat("a", padLen) + suffix
		if len(raw) != maxHTTPHeaderBytes {
			t.Fatalf("len(raw) = %d, want %d", len(raw), maxHTTPHeaderBytes)
		}

		got, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP)
		if err != nil {
			t.Fatalf("unexpected error at exact limit: %v", err)
		}
		if !bytes.Contains(got, []byte("Referer: http://10.10.1.34/\r\n")) {
			t.Fatalf("missing dynamic default Referer in normalized request:\n%s", got)
		}
	})

	t.Run("large_firmware_upload_900kb", func(t *testing.T) {
		const uploadSize = 950 << 10
		hdr := fmt.Sprintf("POST /httpupg.cgi?cmd=fw_upgrade HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: %d\r\n\r\n", uploadSize)
		body := strings.Repeat("f", uploadSize)
		got, err := readAndNormalizeTestRequest(strings.NewReader(hdr+body), swIP)
		if err != nil {
			t.Fatalf("unexpected error on 950 KB upload: %v", err)
		}
		_, gotBody, ok := bytes.Cut(got, []byte("\r\n\r\n"))
		if !ok || string(gotBody) != body {
			t.Fatalf("body mismatch: ok=%v len=%d want=%d", ok, len(gotBody), len(body))
		}
	})

	t.Run("exact_headers_and_body_at_limit", func(t *testing.T) {
		hdrPrefix := "POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: "
		// Solve for body length so len(hdr) + bodyLen == maxHTTPRequestBytes.
		bodyLen := maxHTTPRequestBytes - len(hdrPrefix) - len("5242880\r\n\r\n")
		hdr := fmt.Sprintf("%s%d\r\n\r\n", hdrPrefix, bodyLen)
		bodyLen = maxHTTPRequestBytes - len(hdr)
		hdr = fmt.Sprintf("%s%d\r\n\r\n", hdrPrefix, bodyLen)
		body := strings.Repeat("b", bodyLen)
		raw := hdr + body
		if len(raw) != maxHTTPRequestBytes {
			t.Fatalf("len(raw) = %d, want %d", len(raw), maxHTTPRequestBytes)
		}

		got, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP)
		if err != nil {
			t.Fatalf("unexpected error at exact header+body limit: %v", err)
		}
		_, gotBody, ok := bytes.Cut(got, []byte("\r\n\r\n"))
		if !ok || string(gotBody) != body {
			t.Fatalf("body mismatch: ok=%v len=%d want=%d", ok, len(gotBody), len(body))
		}
	})

	t.Run("headers_exceed_limit", func(t *testing.T) {
		cr := &countingReader{
			r: io.MultiReader(
				strings.NewReader("GET /info.cgi HTTP/1.1\r\nX-Big: "),
				repeatByteReader('x'),
			),
		}
		_, err := readAndNormalizeTestRequest(cr, swIP)
		if !errors.Is(err, errRequestTooLarge) {
			t.Fatalf("err = %v, want %v", err, errRequestTooLarge)
		}
		if cr.n > maxHTTPHeaderBytes+1 {
			t.Fatalf("read %d bytes, expected bounded read <= %d", cr.n, maxHTTPHeaderBytes+1)
		}
	})

	t.Run("content_length_exceeds_limit_immediately", func(t *testing.T) {
		hdr := fmt.Sprintf("POST /upload.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: %d\r\n\r\n", maxHTTPRequestBytes)
		// Body reader would fail with unexpected error if readAndNormalizeTestRequest tried to read it.
		r := io.MultiReader(strings.NewReader(hdr), errReader{err: errors.New("should not read body")})
		_, err := readAndNormalizeTestRequest(r, swIP)
		if !errors.Is(err, errRequestTooLarge) {
			t.Fatalf("err = %v, want %v", err, errRequestTooLarge)
		}
	})

	t.Run("content_length_overflow", func(t *testing.T) {
		hdr := "POST /upload.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 99999999999999999999999999999\r\n\r\n"
		_, err := readAndNormalizeTestRequest(strings.NewReader(hdr), swIP)
		if !errors.Is(err, errRequestTooLarge) {
			t.Fatalf("err = %v, want %v", err, errRequestTooLarge)
		}
	})

	t.Run("body_exceeds_limit_by_one", func(t *testing.T) {
		hdrPrefix := "POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: "
		bodyLen := maxHTTPRequestBytes + 1 - len(hdrPrefix) - len("5242880\r\n\r\n")
		hdr := fmt.Sprintf("%s%d\r\n\r\n", hdrPrefix, bodyLen)
		bodyLen = maxHTTPRequestBytes + 1 - len(hdr)
		hdr = fmt.Sprintf("%s%d\r\n\r\n", hdrPrefix, bodyLen)
		raw := hdr + strings.Repeat("c", bodyLen)
		if len(raw) != maxHTTPRequestBytes+1 {
			t.Fatalf("len(raw) = %d, want %d", len(raw), maxHTTPRequestBytes+1)
		}

		_, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP)
		if !errors.Is(err, errRequestTooLarge) {
			t.Fatalf("err = %v, want %v", err, errRequestTooLarge)
		}
	})
}

func TestNormalizeHTTPHeadersDynamicReferer(t *testing.T) {
	cases := []struct {
		name      string
		hdr       string
		switchIP  netip.Addr
		wantRef   string
		wantCount int
	}{
		{
			name:      "injects_non_default_switch_ip",
			hdr:       "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nUser-Agent: test\r\n\r\n",
			switchIP:  netip.MustParseAddr("10.10.1.34"),
			wantRef:   "Referer: http://10.10.1.34/\r\n",
			wantCount: 1,
		},
		{
			name:      "injects_updated_switch_ip",
			hdr:       "GET /menu_ft.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\n\r\n",
			switchIP:  netip.MustParseAddr("192.168.1.100"),
			wantRef:   "Referer: http://192.168.1.100/\r\n",
			wantCount: 1,
		},
		{
			name:      "invalid_ip_falls_back_to_default",
			hdr:       "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\n\r\n",
			switchIP:  netip.Addr{},
			wantRef:   "Referer: http://192.168.2.1/\r\n",
			wantCount: 1,
		},
		{
			name:      "unspecified_ip_falls_back_to_default",
			hdr:       "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\n\r\n",
			switchIP:  netip.MustParseAddr("0.0.0.0"),
			wantRef:   "Referer: http://192.168.2.1/\r\n",
			wantCount: 1,
		},
		{
			name:      "ipv6_falls_back_to_default",
			hdr:       "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\n\r\n",
			switchIP:  netip.MustParseAddr("2001:db8::1"),
			wantRef:   "Referer: http://192.168.2.1/\r\n",
			wantCount: 1,
		},
		{
			name:      "ipv4_mapped_ipv6_unmaps_to_ipv4",
			hdr:       "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\n\r\n",
			switchIP:  netip.MustParseAddr("::ffff:10.10.1.34"),
			wantRef:   "Referer: http://10.10.1.34/\r\n",
			wantCount: 1,
		},
		{
			name:      "preserves_explicit_client_referer",
			hdr:       "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nReferer: http://127.0.0.1:8080/menu.cgi\r\n\r\n",
			switchIP:  netip.MustParseAddr("10.10.1.34"),
			wantRef:   "Referer: http://127.0.0.1:8080/menu.cgi\r\n",
			wantCount: 1,
		},
		{
			name:      "preserves_lowercase_explicit_client_referer",
			hdr:       "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nreferer: http://custom.example/page\r\n\r\n",
			switchIP:  netip.MustParseAddr("10.10.1.34"),
			wantRef:   "Referer: http://custom.example/page\r\n",
			wantCount: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parseHTTPRequestHeaders([]byte(tc.hdr))
			if err != nil {
				t.Fatalf("parseHTTPRequestHeaders: %v", err)
			}
			got := string(req.format(tc.switchIP, nil))
			if !strings.Contains(got, tc.wantRef) {
				t.Fatalf("normalized request missing %q:\n%s", tc.wantRef, got)
			}
			if n := strings.Count(strings.ToLower(got), "referer:"); n != tc.wantCount {
				t.Fatalf("Referer header count = %d, want %d:\n%s", n, tc.wantCount, got)
			}
			if strings.Contains(got, "User-Agent:") {
				t.Fatalf("expected User-Agent to be stripped:\n%s", got)
			}
		})
	}
}

func TestProxyRejectsOversizeRequestsWith413(t *testing.T) {
	soc := newSyntheticSoC(t)
	b, err := NewBridge(soc, frontChip(t, soc, 1))
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(b.Close)

	ln, err := b.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
	if err != nil {
		t.Fatalf("StartTCPProxy: %v", err)
	}

	check413 := func(t *testing.T, writeReq func(conn net.Conn)) {
		t.Helper()
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		writeDone := make(chan struct{})
		go func() {
			defer close(writeDone)
			writeReq(conn)
		}()

		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status code = %d, want %d", resp.StatusCode, http.StatusRequestEntityTooLarge)
		}
		if resp.Status != "413 Content Too Large" {
			t.Fatalf("status = %q, want %q", resp.Status, "413 Content Too Large")
		}
		if !resp.Close {
			t.Fatalf("expected Connection: close, headers = %v", resp.Header)
		}
		// Ensure the proxy cleanly closes the write side (FIN -> EOF) after sending 413.
		if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
			t.Fatalf("expected EOF after 413 response, got err=%v", err)
		}
		<-writeDone
	}

	t.Run("oversize_headers", func(t *testing.T) {
		payload := "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Huge: " + strings.Repeat("A", maxHTTPHeaderBytes) + "\r\n\r\n"
		check413(t, func(conn net.Conn) {
			_, _ = io.WriteString(conn, payload)
		})
	})

	t.Run("oversize_content_length_without_body", func(t *testing.T) {
		// Send only the headers declaring a 10 MiB body and never send the body;
		// the proxy must respond with 413 immediately instead of waiting for the 10s read deadline.
		hdr := "POST /upload.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 10485760\r\n\r\n"
		check413(t, func(conn net.Conn) {
			_, _ = io.WriteString(conn, hdr)
		})
	})

	t.Run("oversize_body", func(t *testing.T) {
		hdr := fmt.Sprintf("POST /upload.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: %d\r\n\r\n", maxHTTPRequestBytes+1024)
		// Write enough body bytes (< max413DrainBytes) so the proxy drains cleanly and sends FIN -> EOF.
		check413(t, func(conn net.Conn) {
			_, _ = io.WriteString(conn, hdr+strings.Repeat("B", 128<<10))
		})
	})

	t.Run("oversize_5mb_body_returns_413", func(t *testing.T) {
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		body := strings.Repeat("B", maxHTTPRequestBytes+1024)
		payload := fmt.Sprintf("POST /upload.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		go func() {
			_, _ = io.WriteString(conn, payload)
		}()

		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close {
			t.Fatalf("got status=%d close=%v, want 413 close=true", resp.StatusCode, resp.Close)
		}
		if _, err := br.ReadByte(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("unexpected trailing read err=%v", err)
		}
	})

	t.Run("oversize_body_sequential_write_before_read", func(t *testing.T) {
		// Write an oversize Content-Length POST body (< max413DrainBytes) before reading the response;
		// half-close + drain must prevent a kernel TCP RST from clobbering the 413 response.
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		hdr := fmt.Sprintf("POST /upload.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: %d\r\n\r\n", maxHTTPRequestBytes+1024)
		if _, err := io.WriteString(conn, hdr+strings.Repeat("C", 128<<10)); err != nil {
			t.Fatalf("Write: %v", err)
		}

		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close {
			t.Fatalf("got status=%d close=%v, want 413 close=true", resp.StatusCode, resp.Close)
		}
		if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
			t.Fatalf("expected EOF after 413 response, got err=%v", err)
		}
	})

	t.Run("oversize_header_sequential_write_before_read", func(t *testing.T) {
		// Write an oversize request exceeding the header limit before reading the response;
		// half-close + drain must prevent a kernel TCP RST from clobbering the 413 response.
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		payload := "GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Huge: " + strings.Repeat("C", maxHTTPHeaderBytes+16*1024) + "\r\n\r\n"
		if _, err := io.WriteString(conn, payload); err != nil {
			t.Fatalf("Write: %v", err)
		}

		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("status code = %d, want %d", resp.StatusCode, http.StatusRequestEntityTooLarge)
		}
		if !resp.Close {
			t.Fatalf("expected Connection: close, headers = %v", resp.Header)
		}
		if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
			t.Fatalf("expected EOF after 413 response, got err=%v", err)
		}
	})
}

// fakeSwitchHTTP attaches a gVisor TCP server on port 80 to a synthetic SoC port,
// recording each raw HTTP request forwarded by Bridge.StartTCPProxy.
type fakeSwitchHTTP struct {
	stack        *stack.Stack
	chanEP       *channel.Endpoint
	attach       *soc.Attachment
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	reqs         chan string
	extraRespHdr string
}

func startFakeSwitchHTTP(t *testing.T, soc *machine.Machine, chipPort uint8, initialIP [4]byte) *fakeSwitchHTTP {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol, arp.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	mac := [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x99}
	chanEP := channel.New(256, 1500, tcpip.LinkAddress(mac[:]))
	if err := s.CreateNIC(nicID, ethernet.New(chanEP)); err != nil {
		t.Fatalf("CreateNIC: %v", err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: nicID}})

	f := &fakeSwitchHTTP{
		stack:  s,
		chanEP: chanEP,
		attach: soc.Attach(chipPort),
		reqs:   make(chan string, 8),
	}
	f.addIP(t, initialIP)

	ln, err := gonet.ListenTCP(s, tcpip.FullAddress{NIC: nicID, Port: 80}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	f.cancel = cancel
	context.AfterFunc(ctx, func() { _ = ln.Close() })

	f.wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case frame := <-f.attach.RX:
				pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
					Payload: buffer.MakeWithData(bytes.Clone(frame)),
				})
				chanEP.InjectInbound(0, pkt)
				pkt.DecRef()
			}
		}
	})
	f.wg.Go(func() {
		for {
			pkt := chanEP.ReadContext(ctx)
			if pkt == nil {
				return
			}
			view := pkt.ToView()
			raw := bytes.Clone(view.AsSlice())
			view.Release()
			pkt.DecRef()
			soc.IngressFrame(chipPort, raw)
		}
	})
	f.wg.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			f.wg.Go(func() {
				defer conn.Close()
				stopConn := context.AfterFunc(ctx, func() { _ = conn.Close() })
				defer stopConn()
				_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
				br := bufio.NewReader(conn)
				req, err := readHTTPRequestFromBuf(br, conn, 10*time.Second, nil)
				if err == nil && len(req.raw) > 0 {
					full := append(bytes.Clone(req.raw), req.body...)
					select {
					case f.reqs <- string(full):
					case <-ctx.Done():
					}
				}
				_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n"+f.extraRespHdr+"Connection: close\r\n\r\nok")
			})
		}
	})

	t.Cleanup(func() {
		cancel()
		chanEP.Close()
		f.wg.Wait()
		s.Close()
		soc.Detach(chipPort)
	})
	return f
}

func (f *fakeSwitchHTTP) addIP(t *testing.T, ip [4]byte) {
	t.Helper()
	err := f.stack.AddProtocolAddress(nicID, tcpip.ProtocolAddress{
		Protocol: ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{
			Address:   tcpip.AddrFrom4(ip),
			PrefixLen: 24,
		},
	}, stack.AddressProperties{})
	if err != nil {
		t.Fatalf("AddProtocolAddress(%v): %v", ip, err)
	}
}

func TestProxyDynamicDefaultReferer(t *testing.T) {
	soc := newSyntheticSoC(t)
	soc.Info.IP = net.IPv4(10, 10, 1, 34)

	fakeSw := startFakeSwitchHTTP(t, soc, 0, [4]byte{10, 10, 1, 34})
	b, err := NewBridge(soc, 1)
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(b.Close)

	// Pump the synthetic SoC forwarding engine so Ethernet frames flow between port 0 and port 1.
	runCPUs(t, soc)

	ln, err := b.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
	if err != nil {
		t.Fatalf("StartTCPProxy: %v", err)
	}

	sendReq := func(rawReq string) (string, error) {
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			return "", fmt.Errorf("Dial: %w", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.WriteString(conn, rawReq); err != nil {
			return "", fmt.Errorf("Write: %w", err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			return "", fmt.Errorf("ReadResponse: %w", err)
		}
		defer resp.Body.Close()
		if _, err := io.ReadAll(resp.Body); err != nil {
			return "", fmt.Errorf("ReadBody: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("unexpected status: %s", resp.Status)
		}
		select {
		case got := <-fakeSw.reqs:
			return got, nil
		case <-time.After(2 * time.Second):
			return "", errors.New("timed out waiting for forwarded request")
		}
	}
	send := func(rawReq string) string {
		t.Helper()
		got, err := sendReq(rawReq)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// 1. Initial non-192.168.2.1 switch IP is used for synthesized default Referer.
	got := send("GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	if !strings.Contains(got, "Referer: http://10.10.1.34/\r\n") {
		t.Fatalf("expected default Referer http://10.10.1.34/, got:\n%s", got)
	}

	// 2. Explicit client Referer is preserved as-is.
	got = send("GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nReferer: http://127.0.0.1:8080/menu.cgi\r\n\r\n")
	if !strings.Contains(got, "Referer: http://127.0.0.1:8080/menu.cgi\r\n") {
		t.Fatalf("expected explicit client Referer to be preserved, got:\n%s", got)
	}
	if strings.Contains(got, "http://10.10.1.34/") {
		t.Fatalf("unexpected synthesized Referer alongside explicit client Referer:\n%s", got)
	}

	// 3. After learning a new switch IP (e.g. via /ip.cgi), synthesized default Referer tracks it.
	newIP := [4]byte{192, 168, 1, 100}
	fakeSw.addIP(t, newIP)
	b.learnSwitchIP(newIP)
	got = send("GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
	if !strings.Contains(got, "Referer: http://192.168.1.100/\r\n") {
		t.Fatalf("expected updated default Referer http://192.168.1.100/, got:\n%s", got)
	}

	// 4. A request queued behind proxyMu while the switch IP changes uses the post-change IP
	//    rather than a stale SwitchIP snapshot taken when the connection was accepted.
	b.proxyMu.Lock()
	type queuedResult struct {
		got string
		err error
	}
	queuedDone := make(chan queuedResult, 1)
	go func() {
		got, err := sendReq("GET /info.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n")
		queuedDone <- queuedResult{got: got, err: err}
	}()
	// Give handleProxyConn a moment to accept, read the request, and block on proxyMu.
	time.Sleep(50 * time.Millisecond)
	queuedIP := [4]byte{10, 20, 30, 40}
	fakeSw.addIP(t, queuedIP)
	b.learnSwitchIP(queuedIP)
	b.proxyMu.Unlock()

	res := <-queuedDone
	if res.err != nil {
		t.Fatal(res.err)
	}
	if !strings.Contains(res.got, "Referer: http://10.20.30.40/\r\n") {
		t.Fatalf("expected queued request Referer http://10.20.30.40/, got:\n%s", res.got)
	}
}

func TestNormalizeHTTPHeadersPreservesSessionCookie(t *testing.T) {
	swIP := netip.MustParseAddr("192.168.10.247")
	raw := "GET /information.json HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nCookie: session=0123456789abcdef\r\nUser-Agent: test\r\n\r\n"
	got, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP)
	if err != nil {
		t.Fatalf("readAndNormalizeTestRequest: %v", err)
	}
	if !bytes.Contains(got, []byte("Cookie: session=0123456789abcdef\r\n")) {
		t.Fatalf("RTLPlayground session cookie was not preserved:\n%s", got)
	}
}

func TestNormalizeHTTPHeadersCookieIsolation(t *testing.T) {
	swIP := netip.MustParseAddr("192.168.0.1")
	cases := []struct {
		name      string
		allowed   []string
		cookieHdr string
		want      string // empty means Cookie header must be omitted
	}{
		{
			name:      "preferred_H_P_SSID_amid_stale_admin_and_other",
			allowed:   []string{"H_P_SSID"},
			cookieHdr: "admin=deadbeef; H_P_SSID=tplink_abc; foo=bar",
			want:      "Cookie: H_P_SSID=tplink_abc\r\n",
		},
		{
			name:      "preferred_H_P_SSID_reversed_order",
			allowed:   []string{"H_P_SSID"},
			cookieHdr: "H_P_SSID=tplink_abc; admin=deadbeef",
			want:      "Cookie: H_P_SSID=tplink_abc\r\n",
		},
		{
			name:      "preferred_multiple_switch_cookies_without_clobbering",
			allowed:   []string{"H_P_SSID", "uiLang"},
			cookieHdr: "admin=deadbeef; H_P_SSID=tplink_abc; foo=bar; uiLang=en",
			want:      "Cookie: H_P_SSID=tplink_abc; uiLang=en\r\n",
		},
		{
			name:      "preferred_session_amid_stale_admin",
			allowed:   []string{"session"},
			cookieHdr: "admin=deadbeef; session=0123456789abcdef",
			want:      "Cookie: session=0123456789abcdef\r\n",
		},
		{
			name:      "preferred_H_P_SSID_drops_only_stale_admin",
			allowed:   []string{"H_P_SSID"},
			cookieHdr: "admin=deadbeef",
			want:      "",
		},
		{
			name:      "fallback_extracts_exact_admin_over_H_P_SSID",
			allowed:   nil,
			cookieHdr: "H_P_SSID=tplink_abc; admin=f6fdffe48c908deb0f4c3bd36c032e72; other=1",
			want:      "Cookie: admin=f6fdffe48c908deb0f4c3bd36c032e72\r\n",
		},
		{
			name:      "fallback_exact_name_no_substring_match",
			allowed:   nil,
			cookieHdr: "my_admin=bad; H_P_SSID=tplink_abc",
			want:      "Cookie: H_P_SSID=tplink_abc\r\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := "GET / HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nCookie: " + tc.cookieHdr + "\r\n\r\n"
			req, err := parseHTTPRequestHeaders([]byte(raw))
			if err != nil {
				t.Fatalf("parseHTTPRequestHeaders: %v", err)
			}
			got := string(req.format(swIP, tc.allowed))
			if tc.want == "" {
				if strings.Contains(got, "Cookie:") {
					t.Fatalf("expected Cookie header to be omitted, got:\n%s", got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("expected %q, got:\n%s", tc.want, got)
			}
		})
	}
}

func TestProxyLearnsSetCookieAndIsolatesSessionCookie(t *testing.T) {
	soc := newSyntheticSoC(t)
	soc.Info.IP = net.IPv4(192, 168, 0, 1)
	fakeSw := startFakeSwitchHTTP(t, soc, 0, [4]byte{192, 168, 0, 1})
	fakeSw.extraRespHdr = "Set-Cookie: H_P_SSID=tplink_999;Max-Age=600\r\nSet-Cookie: uiLang=en\r\n"
	b, err := NewBridge(soc, 1)
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(b.Close)
	runCPUs(t, soc)

	ln, err := b.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
	if err != nil {
		t.Fatalf("StartTCPProxy: %v", err)
	}
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	baseURL := "http://" + ln.Addr().String()

	doReq := func(method, path, cookie string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		select {
		case got := <-fakeSw.reqs:
			return got
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for fakeSwitchHTTP request for %s %s", method, path)
			return ""
		}
	}

	// 1. Login response sets both H_P_SSID and uiLang; neither should clobber the other.
	doReq(http.MethodPost, "/logon.cgi", "admin=deadbeef")
	wantNames := []string{"H_P_SSID", "uiLang"}
	if got := b.sessionCookieNames(); !slices.Equal(got, wantNames) {
		t.Fatalf("learned sessionCookieNames = %v, want %v", got, wantNames)
	}

	// 2. Next request carries stale admin= and unrelated cookies alongside H_P_SSID and uiLang;
	// only switch-issued cookies must be forwarded.
	req2 := doReq(http.MethodGet, "/", "admin=deadbeef; H_P_SSID=tplink_999; other=1; uiLang=en")
	if !strings.Contains(req2, "Cookie: H_P_SSID=tplink_999; uiLang=en\r\n") || strings.Contains(req2, "admin=") || strings.Contains(req2, "other=") {
		t.Fatalf("expected isolated switch cookies, got:\n%s", req2)
	}

	// 3. Request carrying only stale admin= must omit Cookie completely.
	req3 := doReq(http.MethodGet, "/", "admin=deadbeef")
	if strings.Contains(req3, "Cookie:") {
		t.Fatalf("expected stale admin= cookie to be omitted, got:\n%s", req3)
	}
}

func TestProxyKeepAliveConnectionReuse(t *testing.T) {
	soc := newSyntheticSoC(t)
	soc.Info.IP = net.IPv4(10, 10, 1, 34)
	fakeSw := startFakeSwitchHTTP(t, soc, 0, [4]byte{10, 10, 1, 34})
	b, err := NewBridge(soc, 1)
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(b.Close)
	runCPUs(t, soc)

	ln, err := b.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
	if err != nil {
		t.Fatalf("StartTCPProxy: %v", err)
	}

	t.Run("raw_conn_multiple_requests_and_close", func(t *testing.T) {
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		br := bufio.NewReader(conn)

		for i := range 3 {
			req := fmt.Sprintf("GET /info.cgi?n=%d HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", i)
			if _, err := io.WriteString(conn, req); err != nil {
				t.Fatalf("Write req %d: %v", i, err)
			}
			resp, err := http.ReadResponse(br, nil)
			if err != nil {
				t.Fatalf("ReadResponse req %d: %v", i, err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatalf("ReadAll req %d: %v", i, err)
			}
			if resp.StatusCode != http.StatusOK || string(body) != "ok" {
				t.Fatalf("req %d: status=%d body=%q", i, resp.StatusCode, body)
			}
			if !slices.Equal(resp.TransferEncoding, []string{"chunked"}) {
				t.Fatalf("req %d: TransferEncoding=%v, want [chunked]", i, resp.TransferEncoding)
			}
			if resp.Close {
				t.Fatalf("req %d: expected keep-alive, got Connection: close", i)
			}
			<-fakeSw.reqs
		}

		// Idle keep-alive connection must not hold proxyMu or mark Bridge as Busy.
		busyDeadline := time.Now().Add(200 * time.Millisecond)
		for b.Busy() && time.Now().Before(busyDeadline) {
			time.Sleep(time.Millisecond)
		}
		if b.Busy() {
			t.Fatal("Bridge.Busy() = true while keep-alive connection is idle")
		}
		secondClient := &http.Client{
			Transport: &http.Transport{DisableKeepAlives: true},
			Timeout:   5 * time.Second,
		}
		secondResp, err := secondClient.Get("http://" + ln.Addr().String() + "/second.cgi")
		if err != nil {
			t.Fatalf("second client GET while first idle: %v", err)
		}
		secondResp.Body.Close()
		<-fakeSw.reqs

		// Fourth request on the original connection with Connection: close terminates it cleanly.
		if _, err := io.WriteString(conn, "GET /bye.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n"); err != nil {
			t.Fatalf("Write close req: %v", err)
		}
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse close req: %v", err)
		}
		_, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if !resp.Close {
			t.Fatalf("expected Connection: close on 4th response, headers=%v", resp.Header)
		}
		if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
			t.Fatalf("expected EOF after Connection: close, got err=%v", err)
		}
		<-fakeSw.reqs
	})

	t.Run("http_client_reuses_connection", func(t *testing.T) {
		tr := &http.Transport{DisableKeepAlives: false}
		defer tr.CloseIdleConnections()
		client := &http.Client{Transport: tr, Timeout: 5 * time.Second}

		var reused []bool
		for i := range 3 {
			trace := &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) {
					reused = append(reused, info.Reused)
				},
			}
			req, err := http.NewRequestWithContext(httptrace.WithClientTrace(t.Context(), trace), http.MethodGet, fmt.Sprintf("http://%s/p%d", ln.Addr().String(), i), nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("Do req %d: %v", i, err)
			}
			_, _ = io.ReadAll(resp.Body)
			resp.Body.Close()
			<-fakeSw.reqs
		}
		if len(reused) != 3 || reused[0] || !reused[1] || !reused[2] {
			t.Fatalf("expected [false true true] connection reuse, got %v", reused)
		}
	})
}

func TestProxyForwards900KBFirmwareUpload(t *testing.T) {
	soc := newSyntheticSoC(t)
	soc.Info.IP = net.IPv4(10, 10, 1, 34)
	fakeSw := startFakeSwitchHTTP(t, soc, 0, [4]byte{10, 10, 1, 34})
	b, err := NewBridge(soc, 1)
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(b.Close)
	runCPUs(t, soc)

	ln, err := b.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
	if err != nil {
		t.Fatalf("StartTCPProxy: %v", err)
	}

	const uploadSize = 950 << 10
	payload := strings.Repeat("U", uploadSize)
	client := &http.Client{Timeout: max(30*time.Second, httpClientTimeout)}
	resp, err := client.Post("http://"+ln.Addr().String()+"/httpupg.cgi?cmd=fw_upgrade", "application/octet-stream", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("POST 950 KB upload: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("unexpected upload response: status=%d body=%q", resp.StatusCode, body)
	}

	select {
	case got := <-fakeSw.reqs:
		_, gotBody, ok := strings.Cut(got, "\r\n\r\n")
		if !ok || gotBody != payload {
			t.Fatalf("forwarded upload body mismatch: ok=%v len=%d want=%d", ok, len(gotBody), len(payload))
		}
	case <-time.After(max(10*time.Second, httpClientTimeout)):
		t.Fatal("timed out waiting for forwarded 950 KB upload")
	}
}

func TestStreamSwitchResponseTruncatedAndStreaming(t *testing.T) {
	t.Run("truncated_close_delimited_on_read_error", func(t *testing.T) {
		swConn := io.MultiReader(
			strings.NewReader("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\npartial"),
			errReader{err: errors.New("i/o timeout")},
		)
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, true, nil, nil)
		if canReuse {
			t.Fatal("canReuse = true after mid-stream read error, want false")
		}
		if bytes.HasSuffix(out.Bytes(), []byte("0\r\n\r\n")) {
			t.Fatalf("truncated chunked stream emitted final zero chunk:\n%q", out.String())
		}
		resp, err := http.ReadResponse(bufio.NewReader(&out), nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()
		if _, err := io.ReadAll(resp.Body); err == nil {
			t.Fatal("expected body read error on truncated chunked stream, got nil")
		}
	})

	t.Run("truncated_content_length_returns_non_reusable", func(t *testing.T) {
		swConn := strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nshort")
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, true, nil, nil)
		if canReuse {
			t.Fatal("canReuse = true on short Content-Length body, want false")
		}
		resp, err := http.ReadResponse(bufio.NewReader(&out), nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()
		if _, err := io.ReadAll(resp.Body); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("expected io.ErrUnexpectedEOF, got %v", err)
		}
	})

	t.Run("valid_content_length_preserves_framing_and_keep_alive", func(t *testing.T) {
		swConn := strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello")
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, true, nil, nil)
		if !canReuse {
			t.Fatal("canReuse = false on valid Content-Length response, want true")
		}
		resp, err := http.ReadResponse(bufio.NewReader(&out), nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if resp.ContentLength != 5 || len(resp.TransferEncoding) != 0 || resp.Close || string(body) != "hello" {
			t.Fatalf("unexpected response: cl=%d te=%v close=%v body=%q", resp.ContentLength, resp.TransferEncoding, resp.Close, body)
		}
	})

	t.Run("streams_chunks_before_upstream_eof", func(t *testing.T) {
		swRead, swWrite := io.Pipe()
		clientRead, clientWrite := io.Pipe()
		defer clientRead.Close()

		reuseCh := make(chan bool, 1)
		go func() {
			defer clientWrite.Close()
			reuseCh <- streamSwitchResponseWithCookie(swRead, clientWrite, false, false, true, true, nil, nil)
		}()

		go func() {
			_, _ = io.WriteString(swWrite, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\nfirst-")
		}()

		resp, err := http.ReadResponse(bufio.NewReader(clientRead), nil)
		if err != nil {
			t.Fatalf("ReadResponse before EOF: %v", err)
		}
		defer resp.Body.Close()

		firstBuf := make([]byte, len("first-"))
		if _, err := io.ReadFull(resp.Body, firstBuf); err != nil {
			t.Fatalf("ReadFull first chunk before upstream EOF: %v", err)
		}
		if string(firstBuf) != "first-" {
			t.Fatalf("first chunk = %q, want %q", firstBuf, "first-")
		}

		// Complete upstream response and verify remainder + keep-alive reuse.
		go func() {
			_, _ = io.WriteString(swWrite, "second")
			_ = swWrite.Close()
		}()

		rest, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll rest: %v", err)
		}
		if string(rest) != "second" {
			t.Fatalf("rest = %q, want %q", rest, "second")
		}
		if !<-reuseCh {
			t.Fatal("expected canReuse = true after clean EOF")
		}
	})

	t.Run("duplicate_conflicting_content_length_strips_cl_and_closes", func(t *testing.T) {
		swConn := strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 5\r\nContent-Length: 10\r\n\r\nhello")
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, true, nil, nil)
		if canReuse {
			t.Fatal("canReuse = true on conflicting Content-Length headers, want false")
		}
		resp, err := http.ReadResponse(bufio.NewReader(&out), nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if !resp.Close || len(resp.Header.Values("Content-Length")) != 0 || string(body) != "hello" {
			t.Fatalf("unexpected response: close=%v cl=%v body=%q", resp.Close, resp.Header.Values("Content-Length"), body)
		}
	})

	t.Run("duplicate_identical_content_length_deduplicates", func(t *testing.T) {
		swConn := strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 5\r\nContent-Length: 5\r\n\r\nhello")
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, true, nil, nil)
		if !canReuse {
			t.Fatal("canReuse = false on identical Content-Length headers, want true")
		}
		resp, err := http.ReadResponse(bufio.NewReader(&out), nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if resp.Close || resp.ContentLength != 5 || len(resp.Header.Values("Content-Length")) != 1 || string(body) != "hello" {
			t.Fatalf("unexpected response: close=%v cl=%d vals=%v body=%q", resp.Close, resp.ContentLength, resp.Header.Values("Content-Length"), body)
		}
	})

	t.Run("chunked_with_extension_and_trailer_reuses_connection", func(t *testing.T) {
		swConn := strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: X-Trailer\r\n\r\n5;ext=1\r\nhello\r\n0;last=yes\r\nX-Trailer: ok\r\n\r\n")
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, true, nil, nil)
		if !canReuse {
			t.Fatal("canReuse = false on valid chunked response with extension and trailer, want true")
		}
		resp, err := http.ReadResponse(bufio.NewReader(&out), nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if resp.Close || string(body) != "hello" || resp.Trailer.Get("X-Trailer") != "ok" {
			t.Fatalf("unexpected chunked response: close=%v body=%q trailer=%v", resp.Close, body, resp.Trailer)
		}
	})

	t.Run("chunked_truncated_before_terminator_closes", func(t *testing.T) {
		swConn := strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n")
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, true, nil, nil)
		if canReuse {
			t.Fatal("canReuse = true on truncated chunked stream, want false")
		}
	})

	t.Run("no_body_strips_stale_transfer_encoding", func(t *testing.T) {
		var combined bytes.Buffer

		// 204 No Content carrying a stale Transfer-Encoding: chunked (and Content-Length).
		canReuse204 := streamSwitchResponseWithCookie(
			strings.NewReader("HTTP/1.1 204 No Content\r\nTransfer-Encoding: chunked\r\nContent-Length: 5\r\n\r\n"),
			&combined, false, false, true, true, nil, nil,
		)
		// HEAD response carrying a stale Transfer-Encoding: chunked alongside Content-Length: 12.
		canReuseHEAD := streamSwitchResponseWithCookie(
			strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nContent-Length: 12\r\n\r\n"),
			&combined, false, true, true, true, nil, nil,
		)
		// Followed on the same connection by a normal 200 OK body to prove framing stayed in sync.
		canReuse200 := streamSwitchResponseWithCookie(
			strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"),
			&combined, false, false, true, true, nil, nil,
		)
		if !canReuse204 || !canReuseHEAD || !canReuse200 {
			t.Fatalf("expected all responses reusable, got 204=%v HEAD=%v 200=%v", canReuse204, canReuseHEAD, canReuse200)
		}

		br := bufio.NewReader(&combined)
		r1, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse 204: %v", err)
		}
		b1, err := io.ReadAll(r1.Body)
		r1.Body.Close()
		if err != nil || r1.StatusCode != http.StatusNoContent || len(r1.TransferEncoding) != 0 || len(r1.Header.Values("Content-Length")) != 0 || len(b1) != 0 {
			t.Fatalf("unexpected 204: status=%d te=%v cl=%v body=%q err=%v", r1.StatusCode, r1.TransferEncoding, r1.Header.Values("Content-Length"), b1, err)
		}

		headReq, _ := http.NewRequest(http.MethodHead, "http://127.0.0.1/", nil)
		r2, err := http.ReadResponse(br, headReq)
		if err != nil {
			t.Fatalf("ReadResponse HEAD: %v", err)
		}
		b2, err := io.ReadAll(r2.Body)
		r2.Body.Close()
		if err != nil || r2.StatusCode != http.StatusOK || len(r2.TransferEncoding) != 0 || r2.ContentLength != 12 || len(b2) != 0 {
			t.Fatalf("unexpected HEAD: status=%d te=%v cl=%d body=%q err=%v", r2.StatusCode, r2.TransferEncoding, r2.ContentLength, b2, err)
		}

		r3, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse 200: %v", err)
		}
		b3, err := io.ReadAll(r3.Body)
		r3.Body.Close()
		if err != nil || r3.StatusCode != http.StatusOK || string(b3) != "ok" {
			t.Fatalf("unexpected 200: status=%d body=%q err=%v", r3.StatusCode, b3, err)
		}
	})

	t.Run("chunked_oversized_cumulative_trailers_closes", func(t *testing.T) {
		var sb strings.Builder
		sb.WriteString("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n")
		line := "X-Pad: " + strings.Repeat("a", 1024) + "\r\n"
		for sb.Len() < maxHTTPHeaderBytes+2048 {
			sb.WriteString(line)
		}
		sb.WriteString("\r\n")
		var out bytes.Buffer
		if streamSwitchResponseWithCookie(strings.NewReader(sb.String()), &out, false, false, true, true, nil, nil) {
			t.Fatal("expected canReuse = false when cumulative trailers exceed maxHTTPHeaderBytes")
		}
	})

	t.Run("chunked_upstream_dechunked_for_http10_client", func(t *testing.T) {
		swConn := strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: X-Trailer\r\n\r\n5;ext=1\r\nhello\r\n6\r\n world\r\n0\r\nX-Trailer: ok\r\n\r\n")
		var out bytes.Buffer
		canReuse := streamSwitchResponseWithCookie(swConn, &out, false, false, true, false, nil, nil)
		if canReuse {
			t.Fatal("canReuse = true for HTTP/1.0 client receiving chunked upstream, want false")
		}
		resp, err := http.ReadResponse(bufio.NewReader(&out), nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if !resp.Close || len(resp.TransferEncoding) != 0 || resp.Header.Get("Transfer-Encoding") != "" || resp.Header.Get("Trailer") != "" || string(body) != "hello world" {
			t.Fatalf("unexpected HTTP/1.0 de-chunked response: close=%v te=%v hdrTE=%q hdrTrailer=%q body=%q",
				resp.Close, resp.TransferEncoding, resp.Header.Get("Transfer-Encoding"), resp.Header.Get("Trailer"), body)
		}
	})
}

func TestScaledTransferTimeout(t *testing.T) {
	if got := scaledTransferTimeout(1024); got != 30*time.Second {
		t.Fatalf("scaledTransferTimeout(1 KiB) = %v, want 30s", got)
	}
	if got := scaledTransferTimeout(maxHTTPHeaderBytes); got != 30*time.Second {
		t.Fatalf("scaledTransferTimeout(64 KiB) = %v, want 30s", got)
	}
	if got := scaledTransferTimeout(950 << 10); got <= 30*time.Second {
		t.Fatalf("scaledTransferTimeout(950 KiB) = %v, want > 30s", got)
	}
	if got := scaledTransferTimeout(10 << 20); got != maxUploadTransferTimeout {
		t.Fatalf("scaledTransferTimeout(10 MiB) = %v, want %v", got, maxUploadTransferTimeout)
	}
}

func TestProxyTransferTimeoutGating(t *testing.T) {
	if got := proxyTransferTimeout([]byte("POST /ip.cgi HTTP/1.1\r\n\r\n")); got != 400*time.Millisecond {
		t.Fatalf("POST /ip.cgi timeout = %v, want 400ms", got)
	}
	nonUpgrade := make([]byte, 1500<<10)
	copy(nonUpgrade, "POST /port.cgi HTTP/1.1\r\n\r\n")
	if got := proxyTransferTimeout(nonUpgrade); got != 30*time.Second {
		t.Fatalf("large non-upgrade POST timeout = %v, want 30s", got)
	}
	fwUpgrade := make([]byte, 950<<10)
	copy(fwUpgrade, "POST /httpupg.cgi?cmd=fw_upgrade HTTP/1.1\r\n\r\n")
	if got := proxyTransferTimeout(fwUpgrade); got <= 30*time.Second {
		t.Fatalf("POST /httpupg.cgi timeout = %v, want > 30s", got)
	}
}

func TestReadAndNormalizeDuplicateAndInvalidContentLength(t *testing.T) {
	swIP := netip.MustParseAddr("10.10.1.34")

	t.Run("conflicting_duplicate_content_length", func(t *testing.T) {
		raw := "POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 5\r\nContent-Length: 10\r\n\r\nhello"
		if _, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP); !errors.Is(err, errInvalidRequest) {
			t.Fatalf("err = %v, want %v", err, errInvalidRequest)
		}
	})

	t.Run("negative_and_non_numeric_content_length", func(t *testing.T) {
		for _, cl := range []string{"-1", "abc", "5, 5"} {
			raw := fmt.Sprintf("POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: %s\r\n\r\n", cl)
			if _, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP); !errors.Is(err, errInvalidRequest) {
				t.Fatalf("Content-Length %q: err = %v, want %v", cl, err, errInvalidRequest)
			}
		}
	})

	t.Run("identical_duplicate_content_length_deduplicated", func(t *testing.T) {
		raw := "POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 5\r\nContent-Length: 5\r\n\r\nhello"
		got, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n := bytes.Count(got, []byte("Content-Length:")); n != 1 {
			t.Fatalf("Content-Length count = %d, want 1:\n%s", n, got)
		}
		if !bytes.HasSuffix(got, []byte("\r\n\r\nhello")) {
			t.Fatalf("missing body:\n%s", got)
		}
	})

	t.Run("proxy_returns_400_on_conflicting_content_length", func(t *testing.T) {
		soc := newSyntheticSoC(t)
		b, err := NewBridge(soc, frontChip(t, soc, 1))
		if err != nil {
			t.Fatalf("NewBridge: %v", err)
		}
		t.Cleanup(b.Close)

		ln, err := b.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
		if err != nil {
			t.Fatalf("StartTCPProxy: %v", err)
		}

		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

		req := "POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 5\r\nContent-Length: 10\r\n\r\nhello"
		if _, err := io.WriteString(conn, req); err != nil {
			t.Fatalf("Write: %v", err)
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("ReadResponse: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusBadRequest || !resp.Close {
			t.Fatalf("got status=%d close=%v, want 400 close=true", resp.StatusCode, resp.Close)
		}
		if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
			t.Fatalf("expected EOF after 400 response, got err=%v", err)
		}
	})
}

func TestProxyRejectsRequestTransferEncodingWith501(t *testing.T) {
	swIP := netip.MustParseAddr("10.10.1.34")

	for _, raw := range []string{
		"POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n0\r\n\r\n",
		"POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nTransfer-Encoding: chunked\r\nContent-Length: 5\r\n\r\nhello",
	} {
		if _, err := readAndNormalizeTestRequest(strings.NewReader(raw), swIP); !errors.Is(err, errUnsupportedTransferEncoding) {
			t.Fatalf("err = %v, want %v", err, errUnsupportedTransferEncoding)
		}
	}

	soc := newSyntheticSoC(t)
	b, err := NewBridge(soc, frontChip(t, soc, 1))
	if err != nil {
		t.Fatalf("NewBridge: %v", err)
	}
	t.Cleanup(b.Close)

	ln, err := b.StartTCPProxy(t.Context(), "127.0.0.1:0", 80)
	if err != nil {
		t.Fatalf("StartTCPProxy: %v", err)
	}

	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	req := "POST /port.cgi HTTP/1.1\r\nHost: 127.0.0.1\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n0\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatalf("Write: %v", err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("ReadResponse: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotImplemented || !resp.Close {
		t.Fatalf("got status=%d close=%v, want 501 close=true", resp.StatusCode, resp.Close)
	}
	if _, err := br.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after 501 response, got err=%v", err)
	}
}
