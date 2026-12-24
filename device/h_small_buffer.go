package device

// A datagram is read into a buffer of MaxMessageSize, 64 KiB on Android, Linux and macOS, and that
// buffer then waited with the packet for its decryption and its turn in the peer's queue: under a fast
// download a thousand waiting packets of 1.4 KiB held 64 MiB. A packet that fits is copied into a small
// buffer instead, and the slot is read into again. From Leadaxe/wireguard-go-awg2-lx@f1e73df.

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
