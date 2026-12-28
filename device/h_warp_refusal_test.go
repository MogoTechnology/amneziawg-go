package device

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn/bindtest"
)

// WARP refuses a session it does not know, after the client's port changed, with 16 bytes: a new
// session is made at once instead of after 15 seconds of silence.
func TestH_WARPRefusalRenewsSession(t *testing.T) {
	pair := genTestPair(t, true)
	pair.Send(t, Ping, nil)
	pair.Send(t, Pong, nil)
	peerOf := func(device *Device) *Peer {
		device.peers.RLock()
		defer device.peers.RUnlock()
		for _, peer := range device.peers.keyMap {
			return peer
		}
		return nil
	}
	client, server := peerOf(pair[0].dev), peerOf(pair[1].dev)
	session := client.keypairs.Current()
	client.handshake.mutex.Lock()
	client.handshake.lastSentHandshake = time.Now().Add(-time.Minute)
	client.handshake.mutex.Unlock()
	time.Sleep(2 * HandshakeInitationRate) // the server's flood limit

	refuse := func(index uint32) {
		var ours [4]byte
		binary.LittleEndian.PutUint32(ours[:], index)
		refusal := make([]byte, warpRefusalSize)
		refusal[0], refusal[5], refusal[6], refusal[7] = warpRefusalType, ours[1], ours[2], ours[0]
		if err := server.SendBuffers([][]byte{refusal}); err != nil {
			t.Fatal(err)
		}
	}
	refuse(session.remoteIndex ^ 0x00ff0000)
	time.Sleep(200 * time.Millisecond)
	if client.keypairs.Current() != session {
		t.Fatal("the refusal of another session renewed this one")
	}
	refuse(session.remoteIndex)
	for deadline := time.Now().Add(3 * time.Second); client.keypairs.Current() == session; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no new session after the refusal")
		}
	}
	pair.Send(t, Ping, nil)
}

// mogo: with the slot table enabled the device is a server, which never talks to WARP. A 16-byte
// refusal must not start a handshake nor scan the peer map.
func TestMogo_WARPRefusalIgnoredWithSlotTable(t *testing.T) {
	slots := newTestSlots(t, 1)
	server, _ := newSlotServer(t, slots)
	client, clientPeer := newSlotClient(t, slots[0], server)

	serverPeer := serverHandshake(server, newInitiation(t, client, clientPeer))
	if serverPeer == nil {
		t.Fatal("valid slot handshake rejected")
	}
	resp, err := server.CreateMessageResponse(serverPeer)
	assertNil(t, err)
	if client.ConsumeMessageResponse(resp) == nil {
		t.Fatal("client rejected response")
	}
	assertNil(t, clientPeer.BeginSymmetricSession())
	assertNil(t, serverPeer.BeginSymmetricSession())

	// The server keeps the new session in next until it receives a transport packet; promote it
	// so Current() is set, as it would be after the first packet from the client.
	serverPeer.keypairs.Lock()
	serverPeer.keypairs.current = serverPeer.keypairs.next.Load()
	serverPeer.keypairs.Unlock()
	session := serverPeer.keypairs.Current()
	serverPeer.handshake.mutex.Lock()
	sent := time.Now().Add(-time.Minute)
	serverPeer.handshake.lastSentHandshake = sent
	serverPeer.handshake.mutex.Unlock()

	serverPeer.SetEndpointFromPacket(bindtest.ChannelEndpoint(2))
	serverPeer.endpoint.Lock()
	endpoint := serverPeer.endpoint.val
	serverPeer.endpoint.Unlock()
	if endpoint == nil {
		t.Fatal("slot peer has no endpoint")
	}

	var ours [4]byte
	binary.LittleEndian.PutUint32(ours[:], session.remoteIndex)
	refusal := make([]byte, warpRefusalSize)
	refusal[0], refusal[5], refusal[6], refusal[7] = warpRefusalType, ours[1], ours[2], ours[0]

	server.receiveWarpRefusal(refusal, endpoint)
	time.Sleep(200 * time.Millisecond)

	if serverPeer.keypairs.Current() != session {
		t.Fatal("the refusal renewed a session on a slot-table server")
	}
	serverPeer.handshake.mutex.Lock()
	after := serverPeer.handshake.lastSentHandshake
	serverPeer.handshake.mutex.Unlock()
	if !after.Equal(sent) {
		t.Fatal("the refusal started a handshake on a slot-table server")
	}
}
