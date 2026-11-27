/* SPDX-License-Identifier: MIT
 *
 * Mogo: tests for server-side on-demand slot peers (slottable.go).
 */

package device

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/conn/bindtest"
	"github.com/amnezia-vpn/amneziawg-go/v3/tun/tuntest"
)

type testSlot struct {
	sk  NoisePrivateKey
	pk  NoisePublicKey
	psk NoisePresharedKey
	ip  netip.Addr
}

func newTestSlots(t *testing.T, n int) []testSlot {
	t.Helper()
	slots := make([]testSlot, n)
	for i := range slots {
		sk, err := newPrivateKey()
		assertNil(t, err)
		slots[i].sk = sk
		slots[i].pk = sk.publicKey()
		for j := range slots[i].psk {
			slots[i].psk[j] = byte(i + j + 1)
		}
		slots[i].ip = netip.AddrFrom4([4]byte{10, 101, byte((i + 2) >> 8), byte(i + 2)})
	}
	return slots
}

func encodeSlotTable(slots []testSlot) []byte {
	buf := new(bytes.Buffer)
	buf.WriteString(SlotTableMagic)
	binary.Write(buf, binary.BigEndian, uint32(len(slots)))
	for _, s := range slots {
		buf.Write(s.pk[:])
		buf.Write(s.psk[:])
		ip := s.ip.As4()
		buf.Write(ip[:])
	}
	return buf.Bytes()
}

// newSlotServer returns an up device with a private key, no peers and the slot table enabled.
func newSlotServer(t *testing.T, slots []testSlot) (*Device, *slotManager) {
	t.Helper()
	sk, err := newPrivateKey()
	assertNil(t, err)
	binds := bindtest.NewChannelBinds()
	dev := NewDevice(tuntest.NewChannelTUN().TUN(), binds[0], NewLogger(LogLevelError, "server: "))
	t.Cleanup(dev.Close)
	assertNil(t, dev.SetPrivateKey(sk))
	table, err := ParseSlotTable(encodeSlotTable(slots))
	assertNil(t, err)
	assertNil(t, dev.EnableSlotTable(table, DefaultSlotIdle))
	assertNil(t, dev.Up())
	return dev, dev.slots.Load()
}

// newSlotClient returns a client device for slot s with a peer for the server.
func newSlotClient(t *testing.T, s testSlot, server *Device) (*Device, *Peer) {
	t.Helper()
	dev := NewDevice(tuntest.NewChannelTUN().TUN(), conn.NewDefaultBind(), NewLogger(LogLevelError, "client: "))
	t.Cleanup(dev.Close)
	assertNil(t, dev.SetPrivateKey(s.sk))
	peer, err := dev.NewPeer(server.staticIdentity.publicKey)
	assertNil(t, err)
	peer.handshake.presharedKey = s.psk
	return dev, peer
}

// newInitiation creates an initiation with a fresh timestamp (tai64n is whitened to ~16ms).
func newInitiation(t *testing.T, client *Device, peer *Peer) *MessageInitiation {
	t.Helper()
	time.Sleep(20 * time.Millisecond)
	msg, err := client.CreateMessageInitiation(peer)
	assertNil(t, err)
	return msg
}

// serverHandshake mirrors the initiation path of RoutineHandshake.
func serverHandshake(dev *Device, msg *MessageInitiation) *Peer {
	var pending NoisePublicKey
	peer := dev.consumeMessageInitiation(msg, &pending)
	if peer == nil && !pending.IsZero() {
		peer = dev.slotConsumeInitiation(pending, msg)
	}
	return peer
}

func peerCount(dev *Device) int {
	dev.peers.RLock()
	defer dev.peers.RUnlock()
	return len(dev.peers.keyMap)
}

func TestParseSlotTable(t *testing.T) {
	slots := newTestSlots(t, 3)
	good := encodeSlotTable(slots)
	table, err := ParseSlotTable(good)
	assertNil(t, err)
	if table.Len() != 3 {
		t.Fatalf("len = %d, want 3", table.Len())
	}
	if e := table.entries[slots[1].pk]; e.psk != slots[1].psk || e.ip != slots[1].ip {
		t.Fatal("entry mismatch")
	}

	dupKey := append([]testSlot(nil), slots...)
	dupKey[2].pk = dupKey[0].pk
	dupIP := append([]testSlot(nil), slots...)
	dupIP[2].ip = dupIP[0].ip
	zeroKey := append([]testSlot(nil), slots...)
	zeroKey[1].pk = NoisePublicKey{}
	zeroPSK := append([]testSlot(nil), slots...)
	zeroPSK[1].psk = NoisePresharedKey{}
	tooMany := append([]byte(nil), good[:8]...)
	tooMany = binary.BigEndian.AppendUint32(tooMany, MaxPeers+1)

	cases := map[string][]byte{
		"empty":          nil,
		"bad magic":      append([]byte("MAWGSLT0"), good[8:]...),
		"short header":   good[:10],
		"truncated":      good[:len(good)-1],
		"trailing bytes": append(append([]byte(nil), good...), 0),
		"too many":       tooMany,
		"dup key":        encodeSlotTable(dupKey),
		"dup ip":         encodeSlotTable(dupIP),
		"zero key":       encodeSlotTable(zeroKey),
		"zero psk":       encodeSlotTable(zeroPSK),
	}
	for name, data := range cases {
		if _, err := ParseSlotTable(data); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSlotDisabledKeepsUpstreamBehavior(t *testing.T) {
	slots := newTestSlots(t, 1)
	server := randDevice(t)
	defer server.Close()
	client, peer := newSlotClient(t, slots[0], server)

	var pending NoisePublicKey
	if p := server.consumeMessageInitiation(newInitiation(t, client, peer), &pending); p != nil || !pending.IsZero() {
		t.Fatal("without slot table an unknown key must be dropped without pending")
	}
	if peerCount(server) != 0 {
		t.Fatal("peer created without slot table")
	}
}

func TestSlotUnknownKeyDropped(t *testing.T) {
	slots := newTestSlots(t, 2)
	server, m := newSlotServer(t, slots[:1])
	client, peer := newSlotClient(t, slots[1], server) // not in table

	if serverHandshake(server, newInitiation(t, client, peer)) != nil {
		t.Fatal("unknown key accepted")
	}
	if peerCount(server) != 0 || m.created.Load() != 0 {
		t.Fatal("peer created for unknown key")
	}
}

func TestSlotWrongIdentityNoPeer(t *testing.T) {
	slots := newTestSlots(t, 1)
	server, m := newSlotServer(t, slots)

	// attacker knows the slot public key but not its private key
	attacker, err := newPrivateKey()
	assertNil(t, err)
	forged := testSlot{sk: attacker, psk: slots[0].psk}
	client, peer := newSlotClient(t, forged, server)
	client.staticIdentity.publicKey = slots[0].pk // claim the slot identity
	if serverHandshake(server, newInitiation(t, client, peer)) != nil {
		t.Fatal("forged identity accepted")
	}

	// tampered timestamp from the real slot key
	client2, peer2 := newSlotClient(t, slots[0], server)
	msg := newInitiation(t, client2, peer2)
	msg.Timestamp[0] ^= 1
	if serverHandshake(server, msg) != nil {
		t.Fatal("tampered timestamp accepted")
	}
	if peerCount(server) != 0 || m.created.Load() != 0 {
		t.Fatal("peer created for unauthenticated initiation")
	}
}

func TestSlotValidHandshake(t *testing.T) {
	slots := newTestSlots(t, 3)
	server, m := newSlotServer(t, slots)
	client, clientPeer := newSlotClient(t, slots[1], server)

	serverPeer := serverHandshake(server, newInitiation(t, client, clientPeer))
	if serverPeer == nil {
		t.Fatal("valid slot handshake rejected")
	}
	if !serverPeer.isRunning.Load() || m.created.Load() != 1 || peerCount(server) != 1 {
		t.Fatal("slot peer not created / running")
	}
	ip := slots[1].ip.As4()
	if server.allowedips.Lookup(ip[:]) != serverPeer {
		t.Fatal("allowed ip not set to slot ip")
	}

	// complete the handshake: PSK must match on both sides
	resp, err := server.CreateMessageResponse(serverPeer)
	assertNil(t, err)
	if client.ConsumeMessageResponse(resp) == nil {
		t.Fatal("client rejected response")
	}
	assertNil(t, clientPeer.BeginSymmetricSession())
	assertNil(t, serverPeer.BeginSymmetricSession())
	var nonce [12]byte
	out := clientPeer.keypairs.current.send.Seal(nil, nonce[:], []byte("slot"), nil)
	out, err = serverPeer.keypairs.next.Load().receive.Open(out[:0], nonce[:], out, nil)
	assertNil(t, err)
	assertEqual(t, out, []byte("slot"))

	// a second initiation reuses the loaded peer
	if serverHandshake(server, newInitiation(t, client, clientPeer)) != serverPeer || m.created.Load() != 1 {
		t.Fatal("loaded peer not reused")
	}
}

func TestSlotConcurrentFirstHandshake(t *testing.T) {
	slots := newTestSlots(t, 1)
	server, m := newSlotServer(t, slots)
	client, peer := newSlotClient(t, slots[0], server)

	const n = 16
	msgs := make([]*MessageInitiation, n)
	for i := range msgs {
		msgs[i] = newInitiation(t, client, peer)
	}
	var wg sync.WaitGroup
	for _, msg := range msgs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			serverHandshake(server, msg)
		}()
	}
	wg.Wait()
	if peerCount(server) != 1 || m.created.Load() != 1 {
		t.Fatalf("peers = %d, created = %d, want 1/1", peerCount(server), m.created.Load())
	}
}

// NewPeer takes staticIdentity.RLock; creating it while ConsumeMessageInitiation
// still holds the read lock would deadlock as soon as a writer is queued.
func TestSlotNoDeadlockWithQueuedWriter(t *testing.T) {
	slots := newTestSlots(t, 1)
	server, m := newSlotServer(t, slots)
	client, peer := newSlotClient(t, slots[0], server)
	msg := newInitiation(t, client, peer)
	sk := server.staticIdentity.privateKey

	stop := make(chan struct{})
	var writers sync.WaitGroup
	writers.Add(1)
	go func() {
		defer writers.Done()
		for {
			select {
			case <-stop:
				return
			default:
				server.SetPrivateKey(sk) // takes staticIdentity.Lock
			}
		}
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			if serverHandshake(server, msg) == nil {
				t.Error("handshake failed")
				return
			}
			server.RemovePeer(slots[0].pk) // force the creation path again (watermark untouched)
			m.mu.Lock()
			delete(m.loaded, slots[0].pk)
			m.mu.Unlock()
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("deadlock: slot peer creation with a queued staticIdentity writer")
	}
	close(stop)
	writers.Wait()
}

func TestSlotIdleReclaimAndReplay(t *testing.T) {
	slots := newTestSlots(t, 1)
	server, m := newSlotServer(t, slots)
	client, peer := newSlotClient(t, slots[0], server)
	old := newInitiation(t, client, peer)
	if serverHandshake(server, old) == nil {
		t.Fatal("handshake failed")
	}

	if server.slotReclaim(m, time.Now()) != 0 || peerCount(server) != 1 {
		t.Fatal("fresh peer reclaimed")
	}
	if server.slotReclaim(m, time.Now().Add(m.idle+time.Second)) != 1 {
		t.Fatal("idle peer not reclaimed")
	}
	if peerCount(server) != 0 || m.reclaimed.Load() != 1 {
		t.Fatal("peer still loaded after reclaim")
	}

	// replaying the old initiation must not recreate the peer
	if serverHandshake(server, old) != nil || peerCount(server) != 0 {
		t.Fatal("replayed initiation recreated the peer")
	}
	// a new initiation does
	if serverHandshake(server, newInitiation(t, client, peer)) == nil || m.created.Load() != 2 {
		t.Fatal("new initiation after reclaim rejected")
	}
}

func TestSlotIdleMustExceedRejectAfterTime(t *testing.T) {
	slots := newTestSlots(t, 1)
	table, err := ParseSlotTable(encodeSlotTable(slots))
	assertNil(t, err)
	dev := randDevice(t)
	defer dev.Close()
	if err := dev.EnableSlotTable(table, RejectAfterTime); err == nil {
		t.Fatal("idle == reject_after_time accepted")
	}

	server, m := newSlotServer(t, slots)
	client, peer := newSlotClient(t, slots[0], server)
	if serverHandshake(server, newInitiation(t, client, peer)) == nil {
		t.Fatal("handshake failed")
	}
	// configured reject_after_time (upper bound) not below idle: never reclaim
	secs := uint32(m.idle / time.Second)
	assertNil(t, server.IpcSet(fmt.Sprintf("reject_after_time=%d-%d\n", secs-10, secs)))
	if server.slotReclaim(m, time.Now().Add(time.Hour)) != 0 || peerCount(server) != 1 {
		t.Fatal("reclaimed although idle <= reject_after_time")
	}
}

// End to end over real sockets: the server has no configured peers.
func TestSlotDevicePing(t *testing.T) {
	slots := newTestSlots(t, 4)
	table, err := ParseSlotTable(encodeSlotTable(slots))
	assertNil(t, err)
	serverSK, err := newPrivateKey()
	assertNil(t, err)
	serverPK := serverSK.publicKey()

	serverTun := tuntest.NewChannelTUN()
	server := NewDevice(serverTun.TUN(), conn.NewDefaultBind(), NewLogger(LogLevelError, "server: "))
	t.Cleanup(server.Close)
	assertNil(t, server.EnableSlotTable(table, DefaultSlotIdle))
	assertNil(t, server.IpcSet(uapiCfg(
		"private_key", hex.EncodeToString(serverSK[:]),
		"listen_port", "0",
	)))
	assertNil(t, server.Up())

	s := slots[2]
	clientTun := tuntest.NewChannelTUN()
	client := NewDevice(clientTun.TUN(), conn.NewDefaultBind(), NewLogger(LogLevelError, "client: "))
	t.Cleanup(client.Close)
	assertNil(t, client.IpcSet(uapiCfg(
		"private_key", hex.EncodeToString(s.sk[:]),
		"listen_port", "0",
		"public_key", hex.EncodeToString(serverPK[:]),
		"preshared_key", hex.EncodeToString(s.psk[:]),
		"endpoint", fmt.Sprintf("127.0.0.1:%d", server.net.port),
		"allowed_ip", "10.101.0.1/32",
	)))
	assertNil(t, client.Up())

	serverIP := netip.MustParseAddr("10.101.0.1")
	pair := testPair{
		{tun: serverTun, dev: server, ip: serverIP},
		{tun: clientTun, dev: client, ip: s.ip},
	}
	// client -> server first (Ping goes pair[1] -> pair[0]): the server learns the client only by handshaking
	pair.Send(t, Ping, nil)
	pair.Send(t, Pong, nil)

	if peerCount(server) != 1 || server.slots.Load().created.Load() != 1 {
		t.Fatal("expected exactly one on-demand peer")
	}
	var dump strings.Builder
	assertNil(t, server.IpcGetOperation(&dump))
	if !strings.Contains(dump.String(), "allowed_ip="+s.ip.String()+"/32") {
		t.Fatal("uapi dump does not show the slot peer")
	}
}
