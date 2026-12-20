package netbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

const nicID tcpip.NICID = 1

var defaultHostMAC = [6]byte{0x02, 0x00, 0x5e, 0x10, 0x00, 0xfe}

// deriveHostMAC picks a deterministic locally-administered unicast MAC for a bridge's gVisor host.
// Deriving it from the switch's MAC ensures two cabled switches with distinct MACs never flap
// their management hosts in each other's L2 tables.
func deriveHostMAC(switchMAC [6]byte) [6]byte {
	if switchMAC == ([6]byte{}) {
		return defaultHostMAC
	}
	h := fnv.New32a()
	h.Write(switchMAC[:5])
	s := h.Sum32()
	mac := [6]byte{0x02, 0x00, byte(s >> 24), byte(s >> 16), byte(s >> 8), switchMAC[5] ^ 0x55}
	if mac == switchMAC {
		mac[5] ^= 0x01
	}
	return mac
}

// deriveHostOctet picks the last IPv4 octet for a bridge's gVisor host on each subnet.
// Sequential switch MACs map to distinct octets in 128..253 so two cabled switches on the same /24
// do not collide on a shared management host IP (falling back to 254 if avoid matches).
func deriveHostOctet(switchMAC [6]byte, avoid byte) byte {
	if switchMAC == ([6]byte{}) {
		if avoid == 254 {
			return 253
		}
		return 254
	}
	h := fnv.New32a()
	h.Write(switchMAC[:5])
	octet := byte(128 + (h.Sum32()+uint32(switchMAC[5]))%126)
	if octet == avoid {
		return 254
	}
	return octet
}

// Bridge connects a gVisor user-space TCP/IP stack (ARP + IPv4 + ICMP + TCP)
// to an emulated switch SoC as a host on a front port, via the forwarding engine.
type Bridge struct {
	soc       soc.NetHost
	mgmtPort  uint8
	hostMAC   [6]byte
	hostOctet byte
	attach    *soc.Attachment
	stack     *stack.Stack
	chanEP    *channel.Endpoint
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup

	mu            sync.RWMutex
	proxyMu       sync.Mutex
	activeHTTP    atomic.Int32
	switchIP      netip.Addr
	activeDialIP  [4]byte
	cookieNames   []string
	configuredSub map[[3]byte]bool
}

func (b *Bridge) sessionCookieNames() []string {
	b.mu.RLock()
	names := b.cookieNames
	b.mu.RUnlock()
	return names
}

func (b *Bridge) learnSessionCookie(name string) {
	if name == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.cookieNames) >= maxLearnedCookieNames || slices.Contains(b.cookieNames, name) {
		return
	}
	b.cookieNames = append(slices.Clone(b.cookieNames), name)
}

// Busy reports whether the TCP proxy is actively forwarding a request to the switch.
func (b *Bridge) Busy() bool {
	return b.activeHTTP.Load() > 0
}

// HostMAC returns the Ethernet MAC address used by this bridge's gVisor management host.
func (b *Bridge) HostMAC() net.HardwareAddr {
	return bytes.Clone(b.hostMAC[:])
}

// HostOctet returns the last IPv4 octet used by this bridge's gVisor host on configured /24 subnets.
func (b *Bridge) HostOctet() byte {
	return b.hostOctet
}

// NewBridge creates a gVisor L2/L3/L4 network bridge attached to chipPort on s's forwarding engine.
func NewBridge(s soc.NetHost, chipPort uint8) (*Bridge, error) {
	st := stack.New(stack.Options{
		NetworkProtocols: []stack.NetworkProtocolFactory{
			ipv4.NewProtocol,
			arp.NewProtocol,
		},
		TransportProtocols: []stack.TransportProtocolFactory{
			tcp.NewProtocol,
			udp.NewProtocol,
			icmp.NewProtocol4,
		},
	})

	initialIP := netip.MustParseAddr("192.168.2.1")
	if ip4, ok := s.DefaultIP(); ok {
		initialIP = netip.AddrFrom4(ip4)
	}
	initBytes := initialIP.As4()
	swMAC := s.SwitchMAC()
	hMAC := deriveHostMAC(swMAC)
	hOctet := deriveHostOctet(swMAC, initBytes[3])

	chanEP := channel.New(512, 1500, tcpip.LinkAddress(hMAC[:]))
	ethEP := ethernet.New(chanEP)
	if err := st.CreateNIC(nicID, ethEP); err != nil {
		return nil, fmt.Errorf("CreateNIC failed: %v", err)
	}

	// Enable promiscuous/spoofing so we can communicate across any /24 subnet the switch config restores.
	st.SetPromiscuousMode(nicID, true)
	st.SetSpoofing(nicID, true)

	b := &Bridge{
		soc:           s,
		mgmtPort:      chipPort,
		hostMAC:       hMAC,
		hostOctet:     hOctet,
		attach:        s.Attach(chipPort),
		stack:         st,
		chanEP:        chanEP,
		switchIP:      initialIP,
		configuredSub: make(map[[3]byte]bool),
	}

	// Configure only this switch's initial subnet; other subnets are added lazily as this switch's CPU uses them.
	b.ensureSubnet([3]byte(initBytes[:3]))

	st.SetRouteTable([]tcpip.Route{
		{
			Destination: header.IPv4EmptySubnet,
			NIC:         nicID,
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	b.ctx = ctx
	b.cancel = cancel

	// Pump frames the engine sends out the bridge port -> gVisor RX.
	b.wg.Go(func() {
		b.rxLoop(ctx)
	})

	// Pump gVisor TX -> the engine's ingress on the bridge port.
	b.wg.Go(func() {
		b.txLoop(ctx)
	})

	return b, nil
}

func (b *Bridge) ensureSubnet(prefix [3]byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.configuredSub[prefix] {
		return
	}
	b.configuredSub[prefix] = true
	hostAddr := tcpip.AddrFrom4([4]byte{prefix[0], prefix[1], prefix[2], b.hostOctet})
	protoAddr := tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{Address: hostAddr, PrefixLen: 24},
	}
	_ = b.stack.AddProtocolAddress(nicID, protoAddr, stack.AddressProperties{})
}

func (b *Bridge) onSwitchTXFrame(ethFrame []byte) {
	if len(ethFrame) < 14 {
		return
	}
	frame := bytes.Clone(ethFrame)
	// gVisor is a single untagged host, so every VLAN the bridge port carries merges onto it.
	if len(frame) >= 18 && binary.BigEndian.Uint16(frame[12:14]) == 0x8100 {
		frame = append(frame[:12], frame[16:]...)
	}
	// The bridge talks only to its own switch CPU; fall back to acceptFromHost only when
	// the switch has no known MAC (e.g., synthetic unmanaged test SoCs).
	cpuMAC, ok := b.soc.CPUMAC()
	if !ok {
		if swMAC := b.soc.SwitchMAC(); swMAC != ([6]byte{}) {
			cpuMAC, ok = swMAC, true
		}
	}
	if !ok {
		if b.acceptFromHost(frame) {
			b.injectInbound(frame)
		}
		return
	}
	if !bytes.Equal(frame[6:12], cpuMAC[:]) {
		return
	}
	etherType := binary.BigEndian.Uint16(frame[12:14])
	switch etherType {
	case 0x0806: // ARP: learn switch's sender IPv4 address at offset 14+14 = 28..32
		if len(frame) >= 42 {
			arpOp := binary.BigEndian.Uint16(frame[20:22])
			senderMAC := frame[22:28]
			ip4 := [4]byte(frame[28:32])
			targetIP := [4]byte(frame[38:42])
			if ip4 != [4]byte{0, 0, 0, 0} {
				b.learnSwitchIP(ip4)
			}
			// If the switch ARPs for a non-host gateway (e.g. .1 after an IP change in ip.cgi),
			// reply immediately with hostMAC so uIP can transmit across subnets without dropping.
			// Skip when targetIP is already gVisor's host address to avoid duplicate ARP replies.
			hostIP := [4]byte{ip4[0], ip4[1], ip4[2], b.hostOctet}
			if arpOp == 1 && ip4 != [4]byte{0, 0, 0, 0} && targetIP != ip4 && targetIP != hostIP {
				reply := make([]byte, 42)
				copy(reply[0:6], senderMAC)
				copy(reply[6:12], b.hostMAC[:])
				binary.BigEndian.PutUint16(reply[12:14], 0x0806)
				binary.BigEndian.PutUint16(reply[14:16], 1)      // Ethernet
				binary.BigEndian.PutUint16(reply[16:18], 0x0800) // IPv4
				reply[18] = 6
				reply[19] = 4
				binary.BigEndian.PutUint16(reply[20:22], 2) // ARP Reply
				copy(reply[22:28], b.hostMAC[:])
				copy(reply[28:32], targetIP[:])
				copy(reply[32:38], senderMAC)
				copy(reply[38:42], ip4[:])
				b.soc.IngressFrame(b.mgmtPort, reply)
			}
		}
	case 0x0800: // IPv4: learn switch's source IPv4 address at offset 14+12 = 26..30
		if len(frame) >= 34 {
			ip4 := [4]byte(frame[26:30])
			dstIP := [4]byte(frame[30:34])
			if ip4 != [4]byte{0, 0, 0, 0} {
				b.learnSwitchIP(ip4)
			}
			if reply := b.handleSwitchDHCP(frame); len(reply) > 0 {
				b.soc.IngressFrame(b.mgmtPort, reply)
				return
			}
			// If the switch changed its IP mid-connection (e.g. inside POST /ip.cgi),
			// translate the TCP response packet's source IP back to the dialed IP so the
			// existing gVisor TCP socket receives the HTTP response cleanly.
			b.mu.RLock()
			dialIP := b.activeDialIP
			b.mu.RUnlock()
			if frame[23] == 6 && ip4 != [4]byte{0, 0, 0, 0} &&
				dialIP != [4]byte{0, 0, 0, 0} && ip4 != dialIP &&
				dstIP == [4]byte{dialIP[0], dialIP[1], dialIP[2], b.hostOctet} {
				copy(frame[26:30], dialIP[:])
				recomputeIPv4TCPChecksum(frame)
			}
		}
	}
	b.injectInbound(frame)
}

// acceptFromHost reports whether a frame from a host other than the switch CPU is addressed to gVisor.
// The NIC is promiscuous, so without this gVisor would answer ARP and IPv4 for any address.
func (b *Bridge) acceptFromHost(frame []byte) bool {
	if frame[0]&1 == 0 && !bytes.Equal(frame[0:6], b.hostMAC[:]) {
		return false
	}
	var dst [4]byte
	switch binary.BigEndian.Uint16(frame[12:14]) {
	case 0x0806:
		if len(frame) < 42 {
			return false
		}
		if dst = [4]byte(frame[38:42]); dst[3] != b.hostOctet {
			return false
		}
	case 0x0800:
		if len(frame) < 34 {
			return false
		}
		dst = [4]byte(frame[30:34])
		if dst == [4]byte{255, 255, 255, 255} {
			return true
		}
		if dst[3] != b.hostOctet && dst[3] != 255 {
			return false
		}
	default:
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.configuredSub[[3]byte(dst[:3])]
}

func (b *Bridge) injectInbound(frame []byte) {
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
		Payload: buffer.MakeWithData(frame),
	})
	b.chanEP.InjectInbound(0, pkt)
	pkt.DecRef()
}

// checksum returns the RFC 1071 Internet checksum of bufs seeded with initial; all but the last buf must be even-length.
func checksum(initial uint32, bufs ...[]byte) uint16 {
	sum := initial
	for _, b := range bufs {
		for ; len(b) >= 2; b = b[2:] {
			sum += uint32(binary.BigEndian.Uint16(b))
		}
		if len(b) == 1 {
			sum += uint32(b[0]) << 8
		}
	}
	for sum>>16 != 0 {
		sum = sum&0xFFFF + sum>>16
	}
	return ^uint16(sum)
}

func recomputeIPv4TCPChecksum(eth []byte) {
	if len(eth) < 34 {
		return
	}
	ip := eth[14:]
	ihl := int(ip[0]&0x0F) * 4
	if ihl < 20 || len(ip) < ihl {
		return
	}
	totalLen := int(binary.BigEndian.Uint16(ip[2:4]))
	if totalLen < ihl || totalLen > len(ip) {
		totalLen = len(ip)
	}
	clear(ip[10:12])
	binary.BigEndian.PutUint16(ip[10:12], checksum(0, ip[:ihl]))

	if ip[9] == 6 && totalLen >= ihl+20 { // TCP
		l4 := ip[ihl:totalLen]
		clear(l4[16:18])
		binary.BigEndian.PutUint16(l4[16:18], checksum(6+uint32(len(l4)), ip[12:20], l4))
	}
}

func (b *Bridge) handleSwitchDHCP(eth []byte) []byte {
	if len(eth) < 14+20+8+240 {
		return nil
	}
	ip := eth[14:]
	ihl := int(ip[0]&0x0F) * 4
	if ip[9] != 17 || len(ip) < ihl+8+240 {
		return nil
	}
	udp := ip[ihl:]
	srcPort := binary.BigEndian.Uint16(udp[0:2])
	dstPort := binary.BigEndian.Uint16(udp[2:4])
	if srcPort != 68 || dstPort != 67 {
		return nil
	}
	bootp := udp[8:]
	if bootp[0] != 1 || binary.BigEndian.Uint32(bootp[236:240]) != 0x63825363 {
		return nil
	}

	var msgType byte
	opts := bootp[240:]
	for i := 0; i < len(opts); {
		opt := opts[i]
		if opt == 0xFF {
			break
		}
		if opt == 0x00 {
			i++
			continue
		}
		if i+1 >= len(opts) {
			break
		}
		l := int(opts[i+1])
		if i+2+l > len(opts) {
			break
		}
		if opt == 53 && l >= 1 {
			msgType = opts[i+2]
		}
		i += 2 + l
	}

	var replyType byte
	switch msgType {
	case 1: // DHCPDISCOVER -> DHCPOFFER
		replyType = 2
	case 3: // DHCPREQUEST -> DHCPACK
		replyType = 5
	default:
		return nil
	}

	b.mu.RLock()
	assignIP := b.switchIP.As4()
	b.mu.RUnlock()
	if assignIP[3] == b.hostOctet || assignIP[3] == 0 {
		assignIP[3] = 1
	}
	b.ensureSubnet([3]byte(assignIP[:3]))
	if replyType == 5 {
		b.learnSwitchIP(assignIP)
	}
	serverIP := [4]byte{assignIP[0], assignIP[1], assignIP[2], b.hostOctet}
	routerIP := [4]byte{assignIP[0], assignIP[1], assignIP[2], 1}
	if assignIP[3] == 1 {
		routerIP[3] = b.hostOctet
	}

	const bootpLen = 300
	const udpLen = 8 + bootpLen
	const ipLen = 20 + udpLen
	out := make([]byte, 14+ipLen)

	// Ethernet header: broadcast destination (since switch sets BOOTP broadcast flag 0x8000)
	copy(out[0:6], "\xff\xff\xff\xff\xff\xff")
	copy(out[6:12], b.hostMAC[:])
	binary.BigEndian.PutUint16(out[12:14], 0x0800)

	// IPv4 header
	outIP := out[14:]
	outIP[0] = 0x45
	binary.BigEndian.PutUint16(outIP[2:4], ipLen)
	outIP[8] = 64
	outIP[9] = 17 // UDP
	copy(outIP[12:16], serverIP[:])
	copy(outIP[16:20], []byte{255, 255, 255, 255})
	binary.BigEndian.PutUint16(outIP[10:12], checksum(0, outIP[:20]))

	// UDP header
	outUDP := outIP[20:]
	binary.BigEndian.PutUint16(outUDP[0:2], 67)
	binary.BigEndian.PutUint16(outUDP[2:4], 68)
	binary.BigEndian.PutUint16(outUDP[4:6], udpLen)

	// BOOTP payload
	outBOOTP := outUDP[8:]
	outBOOTP[0] = 2                     // BOOTREPLY
	outBOOTP[1] = 1                     // Ethernet
	outBOOTP[2] = 6                     // MAC length
	copy(outBOOTP[4:8], bootp[4:8])     // xid
	copy(outBOOTP[10:12], bootp[10:12]) // flags
	copy(outBOOTP[16:20], assignIP[:])  // yiaddr
	copy(outBOOTP[20:24], serverIP[:])  // siaddr
	copy(outBOOTP[28:44], bootp[28:44]) // chaddr
	binary.BigEndian.PutUint32(outBOOTP[236:240], 0x63825363)

	// DHCP Options
	copy(outBOOTP[240:], []byte{
		53, 1, replyType,
		54, 4, serverIP[0], serverIP[1], serverIP[2], serverIP[3],
		51, 4, 0x00, 0x01, 0x51, 0x80, // 86400s lease
		1, 4, 255, 255, 255, 0, // Subnet mask
		3, 4, routerIP[0], routerIP[1], routerIP[2], routerIP[3],
		255,
	})

	csum := checksum(17+udpLen, outIP[12:20], outUDP[:udpLen])
	if csum == 0 {
		csum = 0xFFFF
	}
	binary.BigEndian.PutUint16(outUDP[6:8], csum)

	return out
}

func (b *Bridge) learnSwitchIP(ip4 [4]byte) {
	addr := netip.AddrFrom4(ip4)
	b.mu.RLock()
	curr := b.switchIP
	b.mu.RUnlock()
	if curr != addr {
		b.ensureSubnet([3]byte(ip4[:3]))
		b.mu.Lock()
		b.switchIP = addr
		b.mu.Unlock()
	}
}

// SwitchIP returns the currently active IPv4 address of the emulated switch.
func (b *Bridge) SwitchIP() netip.Addr {
	if ipBytes, _, ok := b.soc.ReadConfigIP(); ok {
		b.learnSwitchIP(ipBytes)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.switchIP
}

func (b *Bridge) txLoop(ctx context.Context) {
	for {
		pkt := b.chanEP.ReadContext(ctx)
		if pkt == nil {
			return
		}
		view := pkt.ToView()
		raw := bytes.Clone(view.AsSlice())
		view.Release()
		pkt.DecRef()
		b.soc.IngressFrame(b.mgmtPort, raw)
	}
}

// rxLoop delivers frames the engine sends out the bridge port into gVisor's receive path.
func (b *Bridge) rxLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-b.attach.RX:
			b.onSwitchTXFrame(frame)
		}
	}
}

// DialSwitchTCP dials a TCP port (e.g., port 80) on the emulated switch through the gVisor stack.
func (b *Bridge) DialSwitchTCP(ctx context.Context, port uint16) (net.Conn, error) {
	conn, _, err := b.dialSwitchTCP(ctx, port)
	return conn, err
}

func (b *Bridge) dialSwitchTCP(ctx context.Context, port uint16) (net.Conn, netip.Addr, error) {
	// If the switch is in the middle of a DHCP handshake (configCache IP == 0.0.0.0),
	// wait briefly for the built-in DHCP server to complete the lease.
	for range 100 {
		if _, dhcpPending, _ := b.soc.ReadConfigIP(); dhcpPending {
			select {
			case <-ctx.Done():
				return nil, netip.Addr{}, ctx.Err()
			case <-time.After(10 * time.Millisecond):
				continue
			}
		}
		break
	}
	swAddr := b.SwitchIP()
	swIP := swAddr.As4()
	b.mu.Lock()
	b.activeDialIP = swIP
	b.mu.Unlock()
	fullAddr := tcpip.FullAddress{
		NIC:  nicID,
		Addr: tcpip.AddrFrom4(swIP),
		Port: port,
	}
	conn, err := gonet.DialContextTCP(ctx, b.stack, fullAddr, ipv4.ProtocolNumber)
	if err != nil {
		return nil, netip.Addr{}, err
	}
	return conn, swAddr, nil
}

// StartTCPProxy listens on hostAddr (e.g. "127.0.0.1:8080") and forwards TCP connections to port 80 on the switch.
func (b *Bridge) StartTCPProxy(ctx context.Context, hostAddr string, switchPort uint16) (net.Listener, error) {
	ln, err := net.Listen("tcp", hostAddr)
	if err != nil {
		return nil, err
	}
	// Stop on either the caller's ctx or Close, so Close never waits on a ctx it doesn't own.
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(b.ctx, cancel)
	context.AfterFunc(ctx, func() {
		stop()
		_ = ln.Close()
	})
	b.wg.Go(func() {
		for {
			clientConn, err := ln.Accept()
			if err != nil {
				return
			}
			b.wg.Go(func() {
				b.handleProxyConn(ctx, clientConn, switchPort)
			})
		}
	})
	return ln, nil
}

const (
	maxHTTPHeaderBytes       = 64 << 10
	maxHTTPRequestBytes      = 5 << 20
	maxLearnedCookieNames    = 16
	max413DrainBytes         = 256 << 10
	drain413Timeout          = 100 * time.Millisecond
	keepAliveIdleTimeout     = 15 * time.Second
	proxyBodyReadTimeout     = 30 * time.Second
	maxUploadTransferTimeout = 10 * time.Minute
	http400Response          = "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	http413Response          = "HTTP/1.1 413 Content Too Large\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	http501Response          = "HTTP/1.1 501 Not Implemented\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
)

var (
	errRequestTooLarge             = errors.New("HTTP request exceeds maximum size")
	errInvalidRequest              = errors.New("malformed HTTP request")
	errUnsupportedTransferEncoding = errors.New("unsupported request Transfer-Encoding")
)

func writeHTTP413AndDrain(conn net.Conn) {
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(http413Response)); err != nil {
		return
	}
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	// Drain in-flight request bytes briefly after half-closing the write side so
	// closing the socket does not trigger a TCP RST before the client reads 413.
	_ = conn.SetReadDeadline(time.Now().Add(drain413Timeout))
	_, _ = io.CopyN(io.Discard, conn, max413DrainBytes)
}

func (b *Bridge) handleProxyConn(ctx context.Context, clientConn net.Conn, switchPort uint16) {
	defer clientConn.Close()
	stopClient := context.AfterFunc(ctx, func() {
		_ = clientConn.Close()
	})
	defer stopClient()

	hbr := &headerBoundReader{r: clientConn, remaining: maxHTTPHeaderBytes}
	br := bufio.NewReaderSize(hbr, 4096)
	for first := true; ; first = false {
		idleTimeout := keepAliveIdleTimeout
		if first {
			idleTimeout = 10 * time.Second
		}
		_ = clientConn.SetReadDeadline(time.Now().Add(idleTimeout))
		hbr.beginHeader(maxHTTPHeaderBytes - br.Buffered())
		rawHdr, rawBody, hasHeaders, err := readHTTPRequestFromBuf(br, clientConn, proxyBodyReadTimeout, hbr.endHeader)
		if err != nil {
			if errors.Is(err, errRequestTooLarge) {
				writeHTTP413AndDrain(clientConn)
			} else if errors.Is(err, errInvalidRequest) {
				_ = clientConn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.WriteString(clientConn, http400Response)
			} else if errors.Is(err, errUnsupportedTransferEncoding) {
				_ = clientConn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.WriteString(clientConn, http501Response)
			}
			return
		}
		if len(rawHdr) == 0 {
			return
		}

		keepAlive := hasHeaders && requestWantsKeepAlive(rawHdr)
		clientIsHTTP11 := hasHeaders && requestIsHTTP11(rawHdr)
		canReuse := b.forwardProxyRequest(ctx, clientConn, switchPort, rawHdr, rawBody, hasHeaders, keepAlive, clientIsHTTP11)
		if !canReuse || !keepAlive || ctx.Err() != nil {
			return
		}
	}
}

func (b *Bridge) forwardProxyRequest(ctx context.Context, clientConn net.Conn, switchPort uint16, rawHdr, rawBody []byte, hasHeaders, keepAlive, clientIsHTTP11 bool) bool {
	// Serialize TCP connections to the single-threaded 8051 uIP httpd so concurrent <frameset>
	// requests (hidden.cgi, menu.cgi, top.cgi, info.cgi) never collide in the NIC RX ring.
	b.proxyMu.Lock()
	defer b.proxyMu.Unlock()

	if ctx.Err() != nil {
		return false
	}

	b.activeHTTP.Add(1)
	defer b.activeHTTP.Add(-1)

	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	swConn, swIP, err := b.dialSwitchTCP(dialCtx, switchPort)
	if err != nil {
		return false
	}
	defer func() {
		_ = swConn.Close()
		b.mu.Lock()
		b.activeDialIP = [4]byte{}
		b.mu.Unlock()
	}()
	stopSwitch := context.AfterFunc(ctx, func() {
		_ = swConn.Close()
	})
	defer stopSwitch()

	// Normalize headers after dialing so the synthesized default Referer reuses the exact
	// switch IP resolved by dialSwitchTCP (no redundant SwitchIP lookup or stale IP race).
	reqBytes := rawHdr
	if hasHeaders {
		reqBytes = normalizeHTTPHeadersForCookie(rawHdr, rawBody, swIP, b.sessionCookieNames())
	}

	// Enforce a single bounded absolute deadline across both legs while holding proxyMu so a stalled
	// or trickling client/switch connection cannot block subsequent HTTP requests indefinitely.
	// Note: POST /ip.cgi calls sal_sys_ip_set -> uip_init(), which zeroes uip_conns[] in 8051 RAM
	// before httpd can transmit a TCP response on the old IP. Use a short read timeout for POST /ip.cgi
	// and synthesize a 200 OK if uIP drops the active connection.
	// Similarly, POST /httpupg.cgi flashes the firmware and reboots after sending its close-delimited
	// confirmation HTML without sending TCP FIN; grant a one-shot 5s post-header read window
	// (bounded at transferTimeout+5s total) and close the client connection rather than reusing it.
	isIPPost := bytes.HasPrefix(reqBytes, []byte("POST /ip.cgi"))
	isFwUpgrade := bytes.HasPrefix(reqBytes, []byte("POST /httpupg.cgi"))
	isHEAD := bytes.HasPrefix(reqBytes, []byte("HEAD "))
	if isFwUpgrade {
		keepAlive = false
	}

	transferTimeout := proxyTransferTimeout(reqBytes)
	transferDeadline := time.Now().Add(transferTimeout)
	_ = swConn.SetDeadline(transferDeadline)
	_ = clientConn.SetWriteDeadline(time.Now().Add(max(transferTimeout, 30*time.Second)))

	if _, err := swConn.Write(reqBytes); err != nil {
		return false
	}

	var onHeadersWritten func()
	if isFwUpgrade {
		onHeadersWritten = func() {
			confirmDeadline := time.Now().Add(5 * time.Second)
			_ = swConn.SetReadDeadline(confirmDeadline)
			if transferDeadline.Before(confirmDeadline) {
				_ = clientConn.SetWriteDeadline(confirmDeadline)
			}
		}
	}

	return streamSwitchResponseWithCookie(swConn, clientConn, isIPPost, isHEAD, keepAlive, clientIsHTTP11, onHeadersWritten, b.learnSessionCookie)
}

func proxyTransferTimeout(reqBytes []byte) time.Duration {
	if bytes.HasPrefix(reqBytes, []byte("POST /ip.cgi")) {
		return 400 * time.Millisecond
	}
	if bytes.HasPrefix(reqBytes, []byte("POST /httpupg.cgi")) {
		return scaledTransferTimeout(len(reqBytes))
	}
	return 30 * time.Second
}

func scaledTransferTimeout(totalBytes int) time.Duration {
	if totalBytes <= maxHTTPHeaderBytes {
		return 30 * time.Second
	}
	return min(30*time.Second+time.Duration(totalBytes/(2<<10))*time.Second, maxUploadTransferTimeout)
}

func parseResponseStatusCode(statusLine []byte) (int, bool) {
	if !bytes.HasPrefix(statusLine, []byte("HTTP/1.")) {
		return 0, false
	}
	_, afterProto, ok := bytes.Cut(statusLine, []byte(" "))
	if !ok || len(afterProto) < 3 {
		return 0, false
	}
	code, err := strconv.Atoi(string(afterProto[:3]))
	if err != nil || code < 100 || code > 999 {
		return 0, false
	}
	return code, true
}

func readBoundedLine(br *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for len(line) < limit {
		b, err := br.ReadByte()
		if err != nil {
			return line, err
		}
		line = append(line, b)
		if b == '\n' {
			return line, nil
		}
	}
	return line, errRequestTooLarge
}

func streamChunkedBody(swBR *bufio.Reader, dst io.Writer, writeFraming bool) bool {
	for {
		line, err := readBoundedLine(swBR, maxHTTPHeaderBytes)
		if err != nil || !bytes.HasSuffix(line, []byte("\r\n")) {
			return false
		}
		sizeSpec := line[:len(line)-2]
		sizeHex, _, _ := bytes.Cut(sizeSpec, []byte(";"))
		sizeHex = bytes.TrimRight(sizeHex, " \t")
		if len(sizeHex) == 0 {
			return false
		}
		chunkSize, perr := strconv.ParseInt(string(sizeHex), 16, 64)
		if perr != nil || chunkSize < 0 {
			return false
		}
		if writeFraming {
			if _, werr := dst.Write(line); werr != nil {
				return false
			}
		}
		if chunkSize == 0 {
			trailerBytes := 0
			for {
				tline, terr := readBoundedLine(swBR, maxHTTPHeaderBytes-trailerBytes)
				if terr != nil || !bytes.HasSuffix(tline, []byte("\r\n")) {
					return false
				}
				trailerBytes += len(tline)
				if writeFraming {
					if _, werr := dst.Write(tline); werr != nil {
						return false
					}
				}
				if string(tline) == "\r\n" {
					return true
				}
			}
		}
		n, cerr := io.CopyN(dst, swBR, chunkSize)
		if cerr != nil || n != chunkSize {
			return false
		}
		var crlf [2]byte
		if _, cerr := io.ReadFull(swBR, crlf[:]); cerr != nil || crlf[0] != '\r' || crlf[1] != '\n' {
			return false
		}
		if writeFraming {
			if _, werr := dst.Write(crlf[:]); werr != nil {
				return false
			}
		}
	}
}

func readResponseHeaders(swBR *bufio.Reader) (hdr []byte, hasHeaders bool, err error) {
	var raw []byte
	for {
		if len(raw) >= maxHTTPHeaderBytes {
			return raw, false, nil
		}
		b, readErr := swBR.ReadByte()
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return raw, false, nil
			}
			return raw, false, readErr
		}
		raw = append(raw, b)
		if len(raw) >= 4 &&
			raw[len(raw)-4] == '\r' &&
			raw[len(raw)-3] == '\n' &&
			raw[len(raw)-2] == '\r' &&
			raw[len(raw)-1] == '\n' {
			return raw[:len(raw)-4], true, nil
		}
	}
}

func streamSwitchResponse(swConn io.Reader, clientConn io.Writer, isIPPost, isHEAD, keepAlive, clientIsHTTP11 bool, onHeadersWritten func()) bool {
	return streamSwitchResponseWithCookie(swConn, clientConn, isIPPost, isHEAD, keepAlive, clientIsHTTP11, onHeadersWritten, nil)
}

func streamSwitchResponseWithCookie(swConn io.Reader, clientConn io.Writer, isIPPost, isHEAD, keepAlive, clientIsHTTP11 bool, onHeadersWritten func(), onSetCookie func(string)) bool {
	swBR := bufio.NewReaderSize(swConn, 4096)
	rawHdr, hasHeaders, readErr := readResponseHeaders(swBR)
	if len(rawHdr) == 0 && !hasHeaders {
		if isIPPost {
			synth := []byte("<html><head><title>IP Address Setting</title></head><body></body></html>")
			connHdr := "Connection: close\r\n"
			if keepAlive {
				connHdr = "Connection: keep-alive\r\n"
			}
			msg := fmt.Appendf(nil, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: %d\r\n%s\r\n%s", len(synth), connHdr, synth)
			_, werr := clientConn.Write(msg)
			return werr == nil && keepAlive
		}
		_ = readErr
		return false
	}
	if readErr != nil {
		return false
	}
	if !hasHeaders {
		_, _ = clientConn.Write(rawHdr)
		if len(rawHdr) >= maxHTTPHeaderBytes {
			_, _ = io.Copy(clientConn, swBR)
		}
		return false
	}

	statusLine, hdrLines, _ := bytes.Cut(rawHdr, []byte("\r\n"))
	code, ok := parseResponseStatusCode(statusLine)
	if !ok {
		_, _ = clientConn.Write(rawHdr)
		_, _ = io.WriteString(clientConn, "\r\n\r\n")
		_, _ = io.Copy(clientConn, swBR)
		return false
	}

	// The 8051 httpd never emits interim 1xx responses (and Expect is stripped from forwarded requests),
	// so 1xx is safely folded into terminal noBody framing.
	noBody := isHEAD || (code >= 100 && code < 200) || code == 204 || code == 304

	var kept [][]byte
	var hasCL, badCL, isChunked bool
	var clVal int

	for line := range bytes.SplitSeq(hdrLines, []byte("\r\n")) {
		if len(line) == 0 {
			continue
		}
		name, val, hasColon := strings.Cut(string(line), ":")
		if !hasColon {
			kept = append(kept, line)
			continue
		}
		trimmedName := strings.TrimSpace(name)
		if strings.EqualFold(trimmedName, "connection") || strings.EqualFold(trimmedName, "keep-alive") {
			continue
		}
		if strings.EqualFold(trimmedName, "content-length") {
			v, perr := strconv.Atoi(strings.TrimSpace(val))
			if perr != nil || v < 0 {
				badCL = true
			} else if !hasCL {
				hasCL = true
				clVal = v
			} else if v != clVal {
				badCL = true
			}
			continue
		}
		if strings.EqualFold(trimmedName, "transfer-encoding") {
			if !noBody && strings.Contains(strings.ToLower(val), "chunked") {
				isChunked = true
			}
			if noBody || !clientIsHTTP11 {
				continue
			}
		}
		if !clientIsHTTP11 && strings.EqualFold(trimmedName, "trailer") {
			continue
		}
		if onSetCookie != nil && strings.EqualFold(trimmedName, "set-cookie") {
			if cookieName := parseSetCookieName(val); cookieName != "" {
				onSetCookie(cookieName)
			}
		}
		kept = append(kept, line)
	}

	writeHeaders := func(outStatus []byte, extra ...string) error {
		var hdrBuf bytes.Buffer
		hdrBuf.Grow(len(rawHdr) + 64)
		hdrBuf.Write(outStatus)
		hdrBuf.WriteString("\r\n")
		for _, line := range kept {
			hdrBuf.Write(line)
			hdrBuf.WriteString("\r\n")
		}
		for _, h := range extra {
			hdrBuf.WriteString(h)
			hdrBuf.WriteString("\r\n")
		}
		hdrBuf.WriteString("\r\n")
		_, werr := clientConn.Write(hdrBuf.Bytes())
		if werr == nil && onHeadersWritten != nil {
			onHeadersWritten()
		}
		return werr
	}

	connHeader := func(reuse bool) string {
		if reuse {
			return "Connection: keep-alive"
		}
		return "Connection: close"
	}

	if noBody {
		canReuse := keepAlive && !badCL
		var extra []string
		if hasCL && !badCL && code != 204 && !(code >= 100 && code < 200) {
			extra = append(extra, fmt.Sprintf("Content-Length: %d", clVal))
		}
		extra = append(extra, connHeader(canReuse))
		return writeHeaders(statusLine, extra...) == nil && canReuse
	}

	if isChunked {
		if !clientIsHTTP11 {
			if werr := writeHeaders(statusLine, "Connection: close"); werr != nil {
				return false
			}
			streamChunkedBody(swBR, clientConn, false)
			return false
		}
		canReuse := keepAlive
		if werr := writeHeaders(statusLine, connHeader(canReuse)); werr != nil {
			return false
		}
		return streamChunkedBody(swBR, clientConn, true) && canReuse
	}

	if hasCL && !badCL {
		canReuse := keepAlive
		if werr := writeHeaders(statusLine, fmt.Sprintf("Content-Length: %d", clVal), connHeader(canReuse)); werr != nil {
			return false
		}
		n, copyErr := io.CopyN(clientConn, swBR, int64(clVal))
		if copyErr != nil || n != int64(clVal) {
			return false
		}
		return canReuse
	}

	if badCL {
		keepAlive = false
	}

	// Close-delimited upstream response (no Content-Length or Transfer-Encoding).
	if keepAlive && clientIsHTTP11 {
		outStatus := statusLine
		if rest, ok := bytes.CutPrefix(statusLine, []byte("HTTP/1.0 ")); ok {
			outStatus = append([]byte("HTTP/1.1 "), rest...)
		}
		if werr := writeHeaders(outStatus, "Transfer-Encoding: chunked", "Connection: keep-alive"); werr != nil {
			return false
		}
		buf := make([]byte, 4096)
		var chunkBuf bytes.Buffer
		chunkBuf.Grow(4096 + 16)
		for {
			n, rerr := swBR.Read(buf)
			if n > 0 {
				chunkBuf.Reset()
				fmt.Fprintf(&chunkBuf, "%x\r\n", n)
				chunkBuf.Write(buf[:n])
				chunkBuf.WriteString("\r\n")
				if _, werr := clientConn.Write(chunkBuf.Bytes()); werr != nil {
					return false
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					_, werr := io.WriteString(clientConn, "0\r\n\r\n")
					return werr == nil
				}
				return false
			}
		}
	}

	if werr := writeHeaders(statusLine, "Connection: close"); werr != nil {
		return false
	}
	_, _ = io.Copy(clientConn, swBR)
	return false
}

type headerBoundReader struct {
	r          io.Reader
	remaining  int
	headerDone bool
}

func (h *headerBoundReader) beginHeader(limit int) {
	h.remaining = max(0, limit)
	h.headerDone = false
}

func (h *headerBoundReader) endHeader() {
	h.headerDone = true
}

func (h *headerBoundReader) Read(p []byte) (int, error) {
	if h.headerDone {
		return h.r.Read(p)
	}
	if h.remaining <= 0 {
		return 0, errRequestTooLarge
	}
	if len(p) > h.remaining {
		p = p[:h.remaining]
	}
	n, err := h.r.Read(p)
	h.remaining -= n
	return n, err
}

func readHTTPRequest(r io.Reader) (hdr, body []byte, hasHeaders bool, err error) {
	hbr := &headerBoundReader{r: r, remaining: maxHTTPHeaderBytes}
	return readHTTPRequestFromBuf(bufio.NewReaderSize(hbr, 4096), nil, 0, hbr.endHeader)
}

func readHTTPRequestFromBuf(br *bufio.Reader, conn net.Conn, bodyReadTimeout time.Duration, onHeadersDone func()) (hdr, body []byte, hasHeaders bool, err error) {
	var raw []byte
	headerEnd := -1

	for headerEnd < 0 {
		if len(raw) >= maxHTTPHeaderBytes {
			return nil, nil, false, errRequestTooLarge
		}
		b, readErr := br.ReadByte()
		if readErr != nil {
			if errors.Is(readErr, errRequestTooLarge) {
				return nil, nil, false, errRequestTooLarge
			}
			if len(raw) == 0 {
				return nil, nil, false, readErr
			}
			return raw, nil, false, nil
		}
		raw = append(raw, b)
		if len(raw) >= 4 &&
			raw[len(raw)-4] == '\r' &&
			raw[len(raw)-3] == '\n' &&
			raw[len(raw)-2] == '\r' &&
			raw[len(raw)-1] == '\n' {
			headerEnd = len(raw)
		}
	}
	if onHeadersDone != nil {
		onHeadersDone()
	}

	if headerHasTransferEncoding(raw) {
		return nil, nil, false, errUnsupportedTransferEncoding
	}

	contentLen, clErr := parseContentLength(raw)
	if clErr != nil {
		return nil, nil, false, clErr
	}
	if contentLen > maxHTTPRequestBytes-headerEnd {
		return nil, nil, false, errRequestTooLarge
	}

	if contentLen > 0 {
		if conn != nil && headerHasExpectContinue(raw) {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, werr := io.WriteString(conn, "HTTP/1.1 100 Continue\r\n\r\n"); werr != nil {
				return nil, nil, false, werr
			}
		}
		body = make([]byte, contentLen)
		if conn != nil {
			readTimeout := bodyReadTimeout
			if bytes.HasPrefix(raw, []byte("POST /httpupg.cgi")) {
				readTimeout = max(bodyReadTimeout, scaledTransferTimeout(headerEnd+contentLen))
			}
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		}
		if _, rerr := io.ReadFull(br, body); rerr != nil {
			return nil, nil, false, rerr
		}
	}

	return raw, body, true, nil
}

func readAndNormalizeHTTPRequest(r io.Reader, switchIP netip.Addr) ([]byte, error) {
	hdr, body, hasHeaders, err := readHTTPRequest(r)
	if err != nil {
		return nil, err
	}
	if !hasHeaders {
		return hdr, nil
	}
	return normalizeHTTPHeaders(hdr, body, switchIP), nil
}

func headerHasTransferEncoding(hdr []byte) bool {
	_, rest, _ := bytes.Cut(hdr, []byte("\r\n"))
	for line := range bytes.SplitSeq(rest, []byte("\r\n")) {
		name, _, ok := strings.Cut(string(line), ":")
		if ok && strings.EqualFold(strings.TrimSpace(name), "transfer-encoding") {
			return true
		}
	}
	return false
}

func headerHasExpectContinue(hdr []byte) bool {
	_, rest, _ := bytes.Cut(hdr, []byte("\r\n"))
	for line := range bytes.SplitSeq(rest, []byte("\r\n")) {
		name, val, ok := strings.Cut(string(line), ":")
		if ok && strings.EqualFold(strings.TrimSpace(name), "expect") && strings.Contains(strings.ToLower(val), "100-continue") {
			return true
		}
	}
	return false
}

func requestIsHTTP11(hdr []byte) bool {
	firstLine, _, _ := bytes.Cut(hdr, []byte("\r\n"))
	return bytes.HasSuffix(firstLine, []byte("HTTP/1.1"))
}

func requestWantsKeepAlive(hdr []byte) bool {
	firstLine, rest, _ := bytes.Cut(hdr, []byte("\r\n"))
	isHTTP11 := bytes.HasSuffix(firstLine, []byte("HTTP/1.1"))
	isHTTP10 := bytes.HasSuffix(firstLine, []byte("HTTP/1.0"))

	var hasClose, hasKeepAlive bool
	for line := range bytes.SplitSeq(rest, []byte("\r\n")) {
		name, val, ok := strings.Cut(string(line), ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "connection") {
			continue
		}
		for tok := range strings.SplitSeq(val, ",") {
			t := strings.TrimSpace(tok)
			if strings.EqualFold(t, "close") {
				hasClose = true
			} else if strings.EqualFold(t, "keep-alive") {
				hasKeepAlive = true
			}
		}
	}
	if isHTTP11 {
		return !hasClose
	}
	if isHTTP10 {
		return hasKeepAlive && !hasClose
	}
	return false
}

func parseContentLength(hdr []byte) (int, error) {
	_, rest, _ := bytes.Cut(hdr, []byte("\r\n"))
	var hasCL bool
	var clVal int
	for line := range bytes.SplitSeq(rest, []byte("\r\n")) {
		name, val, ok := strings.Cut(string(line), ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "content-length") {
			continue
		}
		v, err := strconv.Atoi(strings.TrimSpace(val))
		if errors.Is(err, strconv.ErrRange) && v > 0 {
			return math.MaxInt, nil
		}
		if err != nil || v < 0 {
			return 0, errInvalidRequest
		}
		if hasCL && v != clVal {
			return 0, errInvalidRequest
		}
		hasCL = true
		clVal = v
	}
	return clVal, nil
}

// keptHeaders maps lower-cased request header names forwarded to the 8051 httpd to their canonical form.
var keptHeaders = map[string]string{
	"host":           "Host",
	"authorization":  "Authorization",
	"referer":        "Referer",
	"cookie":         "Cookie",
	"content-type":   "Content-Type",
	"content-length": "Content-Length",
}

func parseSetCookieName(val string) string {
	pair, _, _ := strings.Cut(val, ";")
	name, _, ok := strings.Cut(pair, "=")
	if !ok {
		return ""
	}
	return strings.TrimSpace(name)
}

func extractCookie(headerVal, name string) (string, bool) {
	if name == "" {
		return "", false
	}
	for part := range strings.SplitSeq(headerVal, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.TrimSpace(k) == name {
			return name + "=" + strings.TrimSpace(v), true
		}
	}
	return "", false
}

func filterCookies(headerVal string, allowed []string) string {
	var kept []string
	for part := range strings.SplitSeq(headerVal, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if slices.Contains(allowed, k) {
			kept = append(kept, k+"="+strings.TrimSpace(v))
		}
	}
	return strings.Join(kept, "; ")
}

func normalizeCookieHeader(val string, allowedCookies []string) string {
	if len(allowedCookies) > 0 {
		return filterCookies(val, allowedCookies)
	}
	if c, ok := extractCookie(val, "admin"); ok {
		return c
	}
	if c, ok := extractCookie(val, "H_P_SSID"); ok {
		return c
	}
	return val
}

// normalizeHTTPHeaders ensures that:
//  1. Unrelated localhost cookies are stripped so exact-match 8051 httpd parsers see only cookies issued by this switch
//     (preferring cookie names learned from Set-Cookie such as H_P_SSID or session, and otherwise falling back to
//     exact-name extraction of admin= or H_P_SSID= for JS-set cookies).
//  2. Non-essential browser headers (Sec-Fetch-*, Sec-Ch-Ua*, User-Agent, Accept-*) are trimmed so the entire
//     HTTP request fits inside a single 8051 uIP packet buffer.
func normalizeHTTPHeaders(hdr, body []byte, switchIP netip.Addr) []byte {
	return normalizeHTTPHeadersForCookie(hdr, body, switchIP, nil)
}

func normalizeHTTPHeadersForCookie(hdr, body []byte, switchIP netip.Addr, allowedCookies []string) []byte {
	var out bytes.Buffer
	first := true
	hasReferer := false
	seenCL := false
	for line := range bytes.SplitSeq(hdr, []byte("\r\n")) {
		if len(line) == 0 {
			first = false
			continue
		}
		if first {
			first = false
			out.Write(line)
			out.WriteString("\r\n")
			continue
		}
		name, val, ok := strings.Cut(string(line), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		val = strings.TrimSpace(val)
		canon, keep := keptHeaders[strings.ToLower(name)]
		if !keep {
			continue
		}
		switch canon {
		case "Referer":
			hasReferer = true
		case "Content-Length":
			if seenCL {
				continue
			}
			seenCL = true
		case "Cookie":
			val = normalizeCookieHeader(val, allowedCookies)
			if val == "" {
				continue
			}
		}
		out.WriteString(canon + ": " + val + "\r\n")
	}
	// v2.0.1 firmware rejects GET requests (except "/" and "/login.cgi") with HTTP 404 unless
	// a "Referer: " header is present (setting *(req + 0xC8) = 1). Inject a default Referer when
	// absent so direct browser address-bar navigation (e.g. /menu_ft.cgi) and API clients work.
	if !hasReferer {
		refHost := "192.168.2.1"
		if ip := switchIP.Unmap(); ip.Is4() && !ip.IsUnspecified() {
			refHost = ip.String()
		}
		out.WriteString("Referer: http://" + refHost + "/\r\n")
	}
	out.WriteString("\r\n")
	out.Write(body)
	return out.Bytes()
}

// Close shuts down the gVisor stack and background routines.
func (b *Bridge) Close() {
	b.cancel()
	b.chanEP.Close()
	b.wg.Wait()
	b.stack.Close()
	b.soc.Detach(b.mgmtPort)
}
