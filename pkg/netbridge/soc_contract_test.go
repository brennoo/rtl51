package netbridge

import (
	"bytes"
	"sync"
	"testing"
	"time"

	"github.com/brennoo/rtl51/pkg/soc"
)

type fakePortIO struct {
	mu      sync.Mutex
	atts    map[uint8]*soc.Attachment
	ingress chan []byte
	speeds  map[uint8]soc.PortSpeed
}

func newFakePortIO() *fakePortIO {
	return &fakePortIO{
		atts:    make(map[uint8]*soc.Attachment),
		ingress: make(chan []byte, 16),
		speeds:  make(map[uint8]soc.PortSpeed),
	}
}

func (f *fakePortIO) Attach(port uint8) *soc.Attachment {
	f.mu.Lock()
	defer f.mu.Unlock()
	att := &soc.Attachment{Port: port, RX: make(chan []byte, soc.MaxPortQueueDepth)}
	f.atts[port] = att
	return att
}

func (f *fakePortIO) Detach(port uint8) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.atts, port)
}

func (f *fakePortIO) SetPortSpeed(port uint8, speed soc.PortSpeed) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.speeds[port] = speed
}

func (f *fakePortIO) IngressFrame(_ uint8, frame []byte) {
	f.ingress <- bytes.Clone(frame)
}

func TestConnectPortsAndPacketLinkWithMinimalPortIO(t *testing.T) {
	ctx := t.Context()

	t.Run("connect_ports_peer_and_self_loop", func(t *testing.T) {
		a := newFakePortIO()
		b := newFakePortIO()
		disconnect := ConnectPorts(ctx, a, 1, b, 2)
		t.Cleanup(disconnect)

		want := bytes.Repeat([]byte{0xAA}, 60)
		a.mu.Lock()
		attA := a.atts[1]
		a.mu.Unlock()
		attA.RX <- want

		select {
		case got := <-b.ingress:
			if !bytes.Equal(got, want) {
				t.Fatalf("peer ingress = %x, want %x", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for peer frame")
		}

		// Self-loop on a single PortIO instance.
		disconnectLoop := ConnectPorts(ctx, a, 3, a, 3)
		t.Cleanup(disconnectLoop)
		a.mu.Lock()
		attLoop := a.atts[3]
		a.mu.Unlock()
		attLoop.RX <- want

		select {
		case got := <-a.ingress:
			if !bytes.Equal(got, want) {
				t.Fatalf("self-loop ingress = %x, want %x", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for self-loop frame")
		}
	})

	t.Run("packet_link_forwards_datagrams", func(t *testing.T) {
		hub := newMemHub()
		c1 := hub.listen("127.0.0.1:1001")
		c2 := hub.listen("127.0.0.1:1002")
		defer c1.Close()
		defer c2.Close()

		fake := newFakePortIO()
		link := StartPacketLink(ctx, fake, 4, c1, c2.LocalAddr())
		defer link.Close()

		pkt := bytes.Repeat([]byte{0x55}, 60)
		if _, err := c2.WriteTo(pkt, c1.LocalAddr()); err != nil {
			t.Fatalf("WriteTo: %v", err)
		}
		select {
		case got := <-fake.ingress:
			if !bytes.Equal(got, pkt) {
				t.Fatalf("PacketLink ingress = %x, want %x", got, pkt)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for PacketLink ingress")
		}

		fake.mu.Lock()
		att := fake.atts[4]
		fake.mu.Unlock()
		att.RX <- pkt

		select {
		case got := <-c2.rx:
			if !bytes.Equal(got.data, pkt) {
				t.Fatalf("PacketLink egress = %x, want %x", got.data, pkt)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for PacketLink egress")
		}
	})
}
