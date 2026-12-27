package relay

import (
	"encoding/binary"
	"math/bits"
)

// Ogg pages and FLAC headers/frames use non-reflected, zero-initialized
// checksums. Align the smaller polynomials to the high bits of the register.
type audioCRC [256]uint32

func makeAudioCRC(poly uint32) *audioCRC {
	var table audioCRC
	for i := range table {
		v := uint32(i) << 24
		for range 8 {
			if v&0x80000000 != 0 {
				v = v<<1 ^ poly
			} else {
				v <<= 1
			}
		}
		table[i] = v
	}
	return &table
}

func (t *audioCRC) update(sum uint32, p []byte) uint32 {
	for _, b := range p {
		sum = sum<<8 ^ t[byte(sum>>24)^b]
	}
	return sum
}

var (
	flacCRC8  = makeAudioCRC(0x07 << 24)
	flacCRC16 = makeAudioCRC(0x8005 << 16)
	oggCRC32  = makeAudioCRC(0x04c11db7)
)

func flacUint24(p []byte) int {
	return int(p[0])<<16 | int(p[1])<<8 | int(p[2])
}

// Validate framing without decoding PCM or trusting a declared sample count
// for allocation. STREAMINFO and comments alone have no deliverable audio.
func validFLAC(p []byte) bool {
	if len(p) < 42 || string(p[:4]) != "fLaC" || p[4]&0x7f != 0 || flacUint24(p[5:8]) != 34 {
		return false
	}
	info := p[8:42]
	minBlock, maxBlock := int(binary.BigEndian.Uint16(info)), int(binary.BigEndian.Uint16(info[2:]))
	minFrame, maxFrame := flacUint24(info[4:]), flacUint24(info[7:])
	desc := binary.BigEndian.Uint64(info[10:])
	channels := int(desc>>41&7) + 1
	bps := int(desc>>36&31) + 1
	total := desc & ((1 << 36) - 1)
	if minBlock < 16 || maxBlock < minBlock || desc>>44 == 0 || bps < 4 {
		return false
	}
	last := p[4]&0x80 != 0
	p = p[42:]
	for !last {
		if len(p) < 4 || p[0]&0x7f == 0 || p[0]&0x7f == 127 {
			return false
		}
		last = p[0]&0x80 != 0
		n := 4 + flacUint24(p[1:])
		if n > len(p) {
			return false
		}
		p = p[n:]
	}
	if len(p) < 2 {
		return false
	}
	var samples, frames uint64
	strategy := p[1]
	for len(p) > 0 {
		index := frames
		if strategy == 0xf9 {
			index = samples
		}
		header, count := flacHeader(p, strategy, index, channels, bps)
		if header == 0 || count > maxBlock {
			return false
		}
		// A sync word in compressed data is not a boundary unless the
		// preceding frame, including its stored CRC-16, has zero residue.
		n := flacFrameLength(p, header+channels+3, maxFrame)
		if n == 0 || n < minFrame || (n < len(p) && count < minBlock) {
			return false
		}
		samples += uint64(count)
		frames++
		p = p[n:]
	}
	return samples > 0 && (total == 0 || total == samples)
}

func flacFrameLength(p []byte, minBytes, maxBytes int) int {
	var sum uint32
	for i, b := range p {
		n := i + 1
		if maxBytes != 0 && n > maxBytes {
			return 0
		}
		sum = sum<<8 ^ flacCRC16[byte(sum>>24)^b]
		if sum == 0 && n >= minBytes && (n == len(p) || len(p)-n >= 2 && p[n] == 0xff && p[n+1]&0xfe == 0xf8) {
			return n
		}
	}
	return 0
}

func flacHeader(p []byte, strategy byte, index uint64, channels, bps int) (size, samples int) {
	if len(p) < 9 || p[0] != 0xff || p[1] != strategy || strategy&0xfe != 0xf8 || p[3]&1 != 0 {
		return 0, 0
	}
	assignment := int(p[3] >> 4)
	if assignment > 10 || assignment < 8 && assignment+1 != channels || assignment >= 8 && channels != 2 {
		return 0, 0
	}
	depth := [...]int{bps, 8, 12, -1, 16, 20, 24, 32}[(p[3]>>1)&7]
	if depth != bps {
		return 0, 0
	}
	// UTF-8-style coded frame number (fixed blocks) or sample offset.
	width := bits.LeadingZeros8(^p[4])
	if width == 1 || width > 7 || 4+width >= len(p) {
		return 0, 0
	}
	number := uint64(p[4] & (0x7f >> width))
	i := 5
	for ; i < 4+width; i++ {
		if p[i]&0xc0 != 0x80 {
			return 0, 0
		}
		number = number<<6 | uint64(p[i]&63)
	}
	if number != index || i+2 >= len(p) {
		return 0, 0
	}
	switch code := p[2] >> 4; code {
	case 0:
		return 0, 0
	case 1:
		samples = 192
	case 2, 3, 4, 5:
		samples = 576 << (code - 2)
	case 6:
		samples = int(p[i]) + 1
		i++
	case 7:
		samples = int(binary.BigEndian.Uint16(p[i:])) + 1
		i += 2
	default:
		samples = 256 << (code - 8)
	}
	switch p[2] & 15 {
	case 12:
		i++
	case 13, 14:
		i += 2
	case 15:
		return 0, 0
	}
	i++ // CRC-8
	if i >= len(p) || flacCRC8.update(0, p[:i]) != 0 || p[i]&0x80 != 0 {
		return 0, 0
	}
	return i, samples
}

// Validate each complete Ogg page, packet lacing and sequence. A stream
// requires both Opus headers, audio packets, and an explicit final page.
func validOggOpus(p []byte) bool {
	le := binary.LittleEndian
	var serial, sequence uint32
	var packet []byte
	var preSkip uint64
	packets := 0
	for len(p) > 0 {
		if len(p) < 27 || string(p[:4]) != "OggS" || p[4] != 0 || p[5]&^byte(7) != 0 {
			return false
		}
		flags := p[5]
		if (flags&1 != 0) != (len(packet) > 0) || (flags&2 != 0) != (sequence == 0) {
			return false
		}
		if sequence == 0 {
			serial = le.Uint32(p[14:])
		}
		if le.Uint32(p[14:]) != serial || le.Uint32(p[18:]) != sequence {
			return false
		}
		off := 27 + int(p[26])
		if off > len(p) {
			return false
		}
		for _, length := range p[27:off] {
			n := int(length)
			if n > len(p)-off {
				return false
			}
			packet = append(packet, p[off:off+n]...)
			off += n
			if n == 255 {
				continue
			}
			switch packets {
			case 0:
				if len(packet) < 19 || string(packet[:8]) != "OpusHead" || packet[8] > 15 || packet[9] == 0 {
					return false
				}
				if packet[18] == 0 && packet[9] > 2 || packet[18] != 0 && len(packet) < 21+int(packet[9]) {
					return false
				}
				preSkip = uint64(le.Uint16(packet[10:]))
			case 1:
				if !validOpusTags(packet) {
					return false
				}
			default:
				if len(packet) == 0 || packet[0]&3 == 3 && (len(packet) < 2 || packet[1]&63 == 0 || packet[1]&63 > 48) {
					return false
				}
			}
			packets++
			packet = packet[:0]
		}
		sum := oggCRC32.update(0, p[:22])
		sum = oggCRC32.update(sum, []byte{0, 0, 0, 0})
		if oggCRC32.update(sum, p[26:off]) != le.Uint32(p[22:]) {
			return false
		}
		if sequence == 0 && (packets != 1 || len(packet) != 0) {
			return false
		}
		if flags&4 != 0 {
			end := le.Uint64(p[6:])
			if packets < 3 || len(packet) != 0 || end <= preSkip || end>>63 != 0 {
				return false
			}
			if off == len(p) {
				return true
			}
			sequence, packets = 0, 0 // another chained logical stream
		} else {
			sequence++
		}
		p = p[off:]
	}
	return false
}

func validOpusTags(p []byte) bool {
	if len(p) < 16 || string(p[:8]) != "OpusTags" {
		return false
	}
	vendor := binary.LittleEndian.Uint32(p[8:])
	if uint64(vendor) > uint64(len(p)-16) {
		return false
	}
	p = p[12+int(vendor):]
	count := binary.LittleEndian.Uint32(p)
	p = p[4:]
	for range count {
		if len(p) < 4 {
			return false
		}
		n := binary.LittleEndian.Uint32(p)
		if uint64(n) > uint64(len(p)-4) {
			return false
		}
		p = p[4+int(n):]
	}
	return true
}
