package device

import (
	"bytes"
	"runtime"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/tun/tuntest"
)

// Received packets that wait for the TUN hold about their own size, not 64 KiB each, and arrive whole.
func TestH_WaitingPacketsHoldSmallBuffers(t *testing.T) {
	if MaxMessageSize <= len(smallBuffer{}) {
		t.Skip("buffers are small on this system")
	}
	pair := genTestPair(t, true, "s4", "24", "h4", "100000-200000")
	pair.Send(t, Ping, nil)
	pair.Send(t, Pong, nil)
	heap := func() uint64 {
		runtime.GC()
		runtime.GC() // the pools drop what they kept in the second round
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before := heap()
	message := tuntest.Ping(pair[0].ip, pair[1].ip)
	const count = 600
	for range count { // nobody reads pair[0]'s TUN: they wait in the peer's queue
		pair[1].tun.Outbound <- message
		time.Sleep(50 * time.Microsecond)
	}
	time.Sleep(300 * time.Millisecond)
	grown := int64(heap()) - int64(before)
	received := 0
	for waiting := true; waiting; {
		select {
		case packet := <-pair[0].tun.Inbound:
			if !bytes.Equal(packet, message) {
				t.Fatal("a packet did not arrive whole")
			}
			received++
		case <-time.After(time.Second):
			waiting = false
		}
	}
	t.Logf("%d packets waited, the heap grew by %d KiB", received, grown>>10)
	if received < count/2 {
		t.Fatalf("only %d of %d packets arrived", received, count)
	}
	if limit := int64(received) * MaxMessageSize / 4; grown > limit {
		t.Fatalf("the heap grew by %d KiB, more than %d KiB", grown>>10, limit>>10)
	}
}

// Packets that wait to be sent, here for a peer that does not answer, hold about their own size too, and
// arrive whole once it does.
func TestH_PacketsWaitingToBeSentHoldSmallBuffers(t *testing.T) {
	if MaxMessageSize <= len(smallBuffer{}) {
		t.Skip("buffers are small on this system")
	}
	pair := genTestPair(t, true, "s4", "24", "h4", "100000-200000")
	if err := pair[1].dev.Down(); err != nil {
		t.Fatal(err)
	}
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}
	before := heap()
	message := tuntest.Ping(pair[1].ip, pair[0].ip)
	const count = QueueStagedSize - 8
	for range count {
		pair[0].tun.Outbound <- message
	}
	time.Sleep(200 * time.Millisecond)
	grown := int64(heap()) - int64(before)
	t.Logf("%d packets wait, the heap grew by %d KiB", count, grown>>10)
	if limit := int64(count) * MaxMessageSize / 4; grown > limit {
		t.Fatalf("the heap grew by %d KiB, more than %d KiB", grown>>10, limit>>10)
	}
	if err := pair[1].dev.Up(); err != nil {
		t.Fatal(err)
	}
	select {
	case packet := <-pair[1].tun.Inbound:
		if !bytes.Equal(packet, message) {
			t.Fatal("a packet did not arrive whole")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no packet arrived")
	}
}
