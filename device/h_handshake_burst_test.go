package device

import (
	"sync"
	"testing"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
)

// hBatchBind notes how many datagrams the largest send had.
type hBatchBind struct {
	conn.Bind
	access         sync.Mutex
	sends, largest int
}

func (b *hBatchBind) Send(buffers [][]byte, endpoint conn.Endpoint) error {
	b.access.Lock()
	b.sends++
	b.largest = max(b.largest, len(buffers))
	b.access.Unlock()
	return b.Bind.Send(buffers, endpoint)
}

// The junk and the handshake go out one datagram a send, so junk of a byte never sets the segment
// size of a segmentation request.
func TestH_HandshakeBurstIsNotOneSend(t *testing.T) {
	pair := genTestPair(t, true, "jc", "3", "jmin", "1", "jmax", "3")
	device := pair[0].dev
	bind := &hBatchBind{Bind: device.net.bind}
	device.net.Lock()
	device.net.bind = bind
	device.net.Unlock()
	device.peers.RLock()
	for _, peer := range device.peers.keyMap {
		if err := peer.SendHandshakeInitiation(false); err != nil {
			t.Fatal(err)
		}
	}
	device.peers.RUnlock()
	bind.access.Lock()
	defer bind.access.Unlock()
	if bind.sends != 4 || bind.largest != 1 {
		t.Fatalf("%d sends, of up to %d datagrams; want 4 of one", bind.sends, bind.largest)
	}
}
