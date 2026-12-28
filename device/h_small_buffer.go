package device

import "golang.org/x/crypto/chacha20poly1305"

// A datagram is read into a buffer of MaxMessageSize, 64 KiB on Android, Linux and macOS, and that
// buffer then waited with the packet for its decryption and its turn in the peer's queue: under a fast
// download a thousand waiting packets of 1.4 KiB held 64 MiB. A packet that fits is copied into a small
// buffer instead, and the slot is read into again. From Leadaxe/wireguard-go-awg2-lx@f1e73df.
//
// A packet read from the TUN waits as well, for its encryption and for the network, and did so in a
// buffer of the same size: an upload held 64 KiB for each 1.4 KiB. It moves to a small buffer too.

// smallBuffer has room for a packet of any usual MTU and its paddings.
type smallBuffer [2048]byte

// moveToSmallBuffer copies the datagram of elem, whose message starts at padding, into a small buffer.
// A TUN that takes packets in batches keeps the full one: it joins segments in place.
func (device *Device) moveToSmallBuffer(elem *QueueInboundElement, datagram []byte, padding int) bool {
	if MaxMessageSize <= len(smallBuffer{}) || len(datagram) > len(smallBuffer{}) || device.tun.device.BatchSize() != 1 {
		return false
	}
	elem.small = device.pool.smallBuffers.Get().(*smallBuffer)
	copy(elem.small[:], datagram)
	elem.packet = elem.small[padding : padding+len(elem.packet)]
	return true
}

// bytes is the buffer elem's packet is in.
func (elem *QueueInboundElement) bytes() []byte {
	if elem.small != nil {
		return elem.small[:]
	}
	return elem.buffer[:]
}

func (device *Device) putInboundBuffer(elem *QueueInboundElement) {
	if elem.small != nil {
		device.pool.smallBuffers.Put(elem.small)
		elem.small = nil
		return
	}
	device.PutMessageBuffer(elem.buffer)
}

// newSmallOutboundElement is elem, a packet read from the TUN at offset, in a small buffer, or nil when it
// stays where it is: with a large MTU, or a TUN that takes packets in batches.
func (device *Device) newSmallOutboundElement(elem *QueueOutboundElement, offset int) *QueueOutboundElement {
	const room = PaddingMultiple + chacha20poly1305.Overhead
	largest := max(int(device.tun.mtu.Load()), len(elem.packet))
	if MaxMessageSize <= len(smallBuffer{}) || offset+largest+room > len(smallBuffer{}) || device.tun.device.BatchSize() != 1 {
		return nil
	}
	moved := device.GetOutboundElement()
	moved.small = device.pool.smallBuffers.Get().(*smallBuffer)
	moved.packet = moved.small[offset : offset+copy(moved.small[offset:], elem.packet)]
	moved.nonce = 0
	moved.padding = elem.padding
	moved.isKeepalive = false
	return moved
}

// bytes is the buffer elem's packet is in.
func (elem *QueueOutboundElement) bytes() []byte {
	if elem.small != nil {
		return elem.small[:]
	}
	return elem.buffer[:]
}

func (device *Device) putOutboundBuffer(elem *QueueOutboundElement) {
	if elem.small != nil {
		device.pool.smallBuffers.Put(elem.small)
		elem.small = nil
		return
	}
	device.PutMessageBuffer(elem.buffer)
}
