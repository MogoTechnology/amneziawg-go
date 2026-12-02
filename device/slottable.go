/* SPDX-License-Identifier: MIT
 *
 * Mogo: server-side on-demand peers loaded from a slot table.
 *
 * The slot table lists every pre-provisioned client slot (public key, PSK,
 * tunnel IPv4). Peers are NOT preloaded: when a handshake initiation arrives
 * for an unknown public key that is in the table, the initiation is first
 * pre-verified (static-static DH + encrypted timestamp + replay watermark),
 * then a peer is created outside of the staticIdentity lock and the
 * initiation is consumed again through the normal path. Idle slot peers are
 * removed periodically.
 *
 * Only enabled when Device.EnableSlotTable is called (main.go does it when
 * AWG_SLOT_TABLE is set). Without it the device behaves exactly as upstream.
 */

package device

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/blake2s"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/amnezia-vpn/amneziawg-go/v3/conn"
	"github.com/amnezia-vpn/amneziawg-go/v3/tai64n"
)

const (
	SlotTableMagic      = "MAWGSLT1"
	slotTableHeaderSize = len(SlotTableMagic) + 4
	slotTableEntrySize  = NoisePublicKeySize + NoisePresharedKeySize + 4

	// DefaultSlotIdle is how long a slot peer may go without a handshake
	// before it is removed. Must be larger than reject_after_time.
	DefaultSlotIdle = 10 * time.Minute

	slotReclaimInterval = 60 * time.Second
)

type slotEntry struct {
	psk NoisePresharedKey
	ip  netip.Addr
}

// SlotTable is the read-only list of provisioned slots, keyed by client public key.
type SlotTable struct {
	entries map[NoisePublicKey]slotEntry
}

// Len returns the number of slots in the table.
func (t *SlotTable) Len() int { return len(t.entries) }

// ParseSlotTable parses the binary slot table:
//
//	header: magic "MAWGSLT1" (8B) | count uint32 BE
//	entry : public_key [32]B | preshared_key [32]B | ipv4 [4]B   × count
func ParseSlotTable(data []byte) (*SlotTable, error) {
	if len(data) < slotTableHeaderSize || !bytes.Equal(data[:len(SlotTableMagic)], []byte(SlotTableMagic)) {
		return nil, errors.New("slot table: bad magic")
	}
	count := binary.BigEndian.Uint32(data[len(SlotTableMagic):slotTableHeaderSize])
	if count > MaxPeers {
		return nil, fmt.Errorf("slot table: %d slots exceeds max peers %d", count, MaxPeers)
	}
	if want := slotTableHeaderSize + int(count)*slotTableEntrySize; len(data) != want {
		return nil, fmt.Errorf("slot table: length %d, want %d for %d slots", len(data), want, count)
	}
	t := &SlotTable{entries: make(map[NoisePublicKey]slotEntry, count)}
	ips := make(map[netip.Addr]struct{}, count)
	off := slotTableHeaderSize
	for i := uint32(0); i < count; i++ {
		var pk NoisePublicKey
		var e slotEntry
		copy(pk[:], data[off:])
		copy(e.psk[:], data[off+NoisePublicKeySize:])
		e.ip = netip.AddrFrom4([4]byte(data[off+NoisePublicKeySize+NoisePresharedKeySize : off+slotTableEntrySize]))
		off += slotTableEntrySize

		if pk.IsZero() {
			return nil, fmt.Errorf("slot table: entry %d has zero public key", i)
		}
		if isZero(e.psk[:]) {
			return nil, fmt.Errorf("slot table: entry %d has zero preshared key", i)
		}
		if e.ip.IsUnspecified() {
			return nil, fmt.Errorf("slot table: entry %d has zero ip", i)
		}
		if _, dup := t.entries[pk]; dup {
			return nil, fmt.Errorf("slot table: entry %d duplicates a public key", i)
		}
		if _, dup := ips[e.ip]; dup {
			return nil, fmt.Errorf("slot table: entry %d duplicates ip %v", i, e.ip)
		}
		ips[e.ip] = struct{}{}
		t.entries[pk] = e
	}
	return t, nil
}

// LoadSlotTable reads and parses a slot table file.
func LoadSlotTable(path string) (*SlotTable, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseSlotTable(data)
}

type slotManager struct {
	table           *SlotTable
	idle            time.Duration
	reclaimInterval time.Duration

	// keyLocks serialize peer creation / reclaim per public key (striped).
	keyLocks [256]sync.Mutex

	mu sync.Mutex
	// loaded holds slot peers created on demand and their creation time.
	loaded map[NoisePublicKey]time.Time
	// watermark keeps the newest accepted initiation timestamp of reclaimed
	// slot peers, so replaying an old initiation cannot recreate a peer.
	// In memory only: lost on restart (accepted residual risk).
	watermark map[NoisePublicKey]tai64n.Timestamp

	created     atomic.Uint64
	reclaimed   atomic.Uint64
	rateLimited atomic.Uint64
	idleInvalid atomic.Bool
}

// EnableSlotTable turns on on-demand slot peers. It must be called once,
// right after NewDevice and before the device is brought up. idle must be
// larger than the default reject_after_time; a larger configured
// reject_after_time is checked again on every reclaim pass.
func (device *Device) EnableSlotTable(table *SlotTable, idle time.Duration) error {
	if table == nil {
		return errors.New("slot table is nil")
	}
	if idle <= RejectAfterTime {
		return fmt.Errorf("slot idle %v must be larger than reject_after_time %v", idle, RejectAfterTime)
	}
	m := &slotManager{
		table:           table,
		idle:            idle,
		reclaimInterval: slotReclaimInterval,
		loaded:          make(map[NoisePublicKey]time.Time),
		watermark:       make(map[NoisePublicKey]tai64n.Timestamp),
	}
	if !device.slots.CompareAndSwap(nil, m) {
		return errors.New("slot table already enabled")
	}
	go device.routineSlotReclaim(m)
	device.log.Verbosef("Slot table enabled: %d slots, idle %v", table.Len(), idle)
	return nil
}

// slotPreverify reports whether an initiation for an unknown peerPK comes
// from a slot in the table and passes identity / timestamp / replay checks.
// chainKey and hash are the handshake state right after the static key was
// decrypted. Caller must hold device.staticIdentity.RLock.
func (device *Device) slotPreverify(peerPK NoisePublicKey, msg *MessageInitiation, chainKey, hash [blake2s.Size]byte) bool {
	m := device.slots.Load()
	if m == nil {
		return false
	}
	if _, ok := m.table.entries[peerPK]; !ok {
		return false
	}
	ss, err := device.staticIdentity.privateKey.sharedSecret(peerPK)
	if err != nil || isZero(ss[:]) {
		return false
	}
	var key [chacha20poly1305.KeySize]byte
	KDF2(&chainKey, &key, chainKey[:], ss[:])
	aead, _ := chacha20poly1305.New(key[:])
	var timestamp tai64n.Timestamp
	if _, err := aead.Open(timestamp[:0], ZeroNonce[:], msg.Timestamp[:], hash[:]); err != nil {
		return false
	}
	m.mu.Lock()
	watermark := m.watermark[peerPK]
	m.mu.Unlock()
	return timestamp.After(watermark)
}

// slotConsumeInitiation creates the slot peer for a pre-verified initiation
// (if no other goroutine did it first) and consumes the initiation again
// through the normal path. Must be called without holding any device lock.
func (device *Device) slotConsumeInitiation(peerPK NoisePublicKey, msg *MessageInitiation) *Peer {
	m := device.slots.Load()
	if m == nil {
		return nil
	}
	if device.slotLoadPeer(m, peerPK) == nil {
		return nil
	}
	return device.ConsumeMessageInitiation(msg)
}

func (device *Device) slotLoadPeer(m *slotManager, pk NoisePublicKey) *Peer {
	entry, ok := m.table.entries[pk]
	if !ok {
		return nil
	}

	lock := &m.keyLocks[pk[0]]
	lock.Lock()
	defer lock.Unlock()

	if peer := device.LookupPeer(pk); peer != nil {
		return peer
	}

	peer, err := device.NewPeer(pk)
	if err != nil {
		device.log.Errorf("Slot table: failed to create peer: %v", err)
		return nil
	}

	m.mu.Lock()
	watermark := m.watermark[pk]
	m.mu.Unlock()

	peer.handshake.mutex.Lock()
	peer.handshake.presharedKey = entry.psk
	peer.handshake.lastTimestamp = watermark
	peer.handshake.mutex.Unlock()

	device.allowedips.Insert(netip.PrefixFrom(entry.ip, entry.ip.BitLen()), peer)

	if device.isUp() {
		peer.Start()
	}
	if !peer.isRunning.Load() {
		// device going down / closed: undo the half-created peer
		device.RemovePeer(pk)
		return nil
	}

	m.mu.Lock()
	m.loaded[pk] = time.Now()
	m.mu.Unlock()
	m.created.Add(1)
	return peer
}

// slotRateLimited applies the silent handshake rate limit used when cookies
// are disabled: under load, packets over the per-source-IP limit are dropped
// without a cookie reply. Only active with a slot table.
func (device *Device) slotRateLimited(endpoint conn.Endpoint) bool {
	m := device.slots.Load()
	if m == nil || !device.IsUnderLoad() {
		return false
	}
	if device.rate.limiter.Allow(endpoint.DstIP()) {
		return false
	}
	m.rateLimited.Add(1)
	return true
}

func (device *Device) routineSlotReclaim(m *slotManager) {
	ticker := time.NewTicker(m.reclaimInterval)
	defer ticker.Stop()
	for {
		select {
		case <-device.closed:
			return
		case now := <-ticker.C:
			device.slotReclaim(m, now)
			device.slotLogStats(m)
		}
	}
}

// slotReclaim removes slot peers without a handshake for longer than idle.
// It refuses to reclaim anything if idle is not larger than the configured
// reject_after_time, so a still-valid session is never removed.
func (device *Device) slotReclaim(m *slotManager, now time.Time) int {
	if reject := device.keychainExpireTime(); m.idle <= reject {
		if !m.idleInvalid.Swap(true) {
			device.log.Errorf("Slot table: idle %v is not larger than reject_after_time %v, idle reclaim disabled", m.idle, reject)
		}
		return 0
	}
	m.idleInvalid.Store(false)

	m.mu.Lock()
	candidates := make(map[NoisePublicKey]time.Time, len(m.loaded))
	for pk, createdAt := range m.loaded {
		candidates[pk] = createdAt
	}
	m.mu.Unlock()

	removed := 0
	for pk, createdAt := range candidates {
		lock := &m.keyLocks[pk[0]]
		lock.Lock()
		peer := device.LookupPeer(pk)
		if peer == nil {
			// removed elsewhere (UAPI / device close)
			m.mu.Lock()
			delete(m.loaded, pk)
			m.mu.Unlock()
			lock.Unlock()
			continue
		}
		last := createdAt
		if nano := peer.lastHandshakeNano.Load(); nano > last.UnixNano() {
			last = time.Unix(0, nano)
		}
		if now.Sub(last) <= m.idle {
			lock.Unlock()
			continue
		}

		peer.handshake.mutex.RLock()
		timestamp := peer.handshake.lastTimestamp
		peer.handshake.mutex.RUnlock()

		device.RemovePeer(pk)

		m.mu.Lock()
		if timestamp.After(m.watermark[pk]) {
			m.watermark[pk] = timestamp
		}
		delete(m.loaded, pk)
		m.mu.Unlock()
		lock.Unlock()

		m.reclaimed.Add(1)
		removed++
	}
	return removed
}

// slotLogStats logs cumulative counters only (no IPs, endpoints or keys).
// Uses the error level so it is visible with the default LOG_LEVEL.
func (device *Device) slotLogStats(m *slotManager) {
	m.mu.Lock()
	loaded := len(m.loaded)
	m.mu.Unlock()
	device.log.Errorf("Slot table stats: loaded=%d created=%d reclaimed=%d ratelimited=%d",
		loaded, m.created.Load(), m.reclaimed.Load(), m.rateLimited.Load())
}
