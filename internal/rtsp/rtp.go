package rtsp

import (
	"encoding/binary"
	"time"

	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

// maxRTPPayload is the largest RTP payload written for one packet.
// H264 and H265 NAL units larger than this are fragmented.
const maxRTPPayload = 1200

// rtpTimestamp converts a presentation time to an RTP timestamp.
// The split keeps long sessions inside uint64 before the 32-bit wrap.
func rtpTimestamp(t time.Duration, clock uint32) uint32 {
	if t <= 0 || clock == 0 {
		return 0
	}
	sec := t / time.Second
	rem := t % time.Second
	ticks := uint64(sec)*uint64(clock) + uint64(rem)*uint64(clock)/uint64(time.Second)
	return uint32(ticks)
}

func rtpPacket(pt byte, marker bool, seq uint16, ts, ssrc uint32, payload []byte) []byte {
	b := make([]byte, 12+len(payload))
	b[0] = 0x80
	b[1] = pt & 0x7f
	if marker {
		b[1] |= 0x80
	}
	binary.BigEndian.PutUint16(b[2:4], seq)
	binary.BigEndian.PutUint32(b[4:8], ts)
	binary.BigEndian.PutUint32(b[8:12], ssrc)
	copy(b[12:], payload)
	return b
}

func nextSeq(seq *uint16) uint16 {
	s := *seq
	*seq++
	return s
}

func packetizeH264(data []byte, pt byte, seq *uint16, ts, ssrc uint32) [][]byte {
	nalus, _ := h264parser.SplitNALUs(data)
	units := make([][]byte, 0, len(nalus))
	for _, nalu := range nalus {
		if len(nalu) == 0 || nalu[0]&0x1f == 9 {
			continue
		}
		units = append(units, nalu)
	}
	var out [][]byte
	for i, nalu := range units {
		out = append(out, fragmentH264(nalu, i == len(units)-1, pt, seq, ts, ssrc)...)
	}
	return out
}

// fragmentH264 writes one single-NAL packet or RFC 6184 FU-A fragments.
// The marker bit is set on the last fragment of the access unit.
func fragmentH264(nalu []byte, last bool, pt byte, seq *uint16, ts, ssrc uint32) [][]byte {
	if len(nalu) <= maxRTPPayload {
		return [][]byte{rtpPacket(pt, last, nextSeq(seq), ts, ssrc, nalu)}
	}
	indicator := (nalu[0] & 0xe0) | 28
	nalType := nalu[0] & 0x1f
	payload := nalu[1:]
	return fragment(payload, maxRTPPayload-2, func(start, end bool, chunk []byte) []byte {
		hdr := nalType
		if start {
			hdr |= 0x80
		}
		if end {
			hdr |= 0x40
		}
		body := make([]byte, 2+len(chunk))
		body[0] = indicator
		body[1] = hdr
		copy(body[2:], chunk)
		return rtpPacket(pt, end && last, nextSeq(seq), ts, ssrc, body)
	})
}

func packetizeH265(data []byte, pt byte, seq *uint16, ts, ssrc uint32) [][]byte {
	nalus, _ := h265parser.SplitNALUs(data)
	units := make([][]byte, 0, len(nalus))
	for _, nalu := range nalus {
		if len(nalu) < 2 {
			continue
		}
		nalType := (nalu[0] >> 1) & 0x3f
		if nalType == 35 {
			continue
		}
		units = append(units, nalu)
	}
	var out [][]byte
	for i, nalu := range units {
		out = append(out, fragmentH265(nalu, i == len(units)-1, pt, seq, ts, ssrc)...)
	}
	return out
}

// fragmentH265 writes one single-NAL packet or RFC 7798 FU fragments.
func fragmentH265(nalu []byte, last bool, pt byte, seq *uint16, ts, ssrc uint32) [][]byte {
	if len(nalu) < 2 {
		return nil
	}
	if len(nalu) <= maxRTPPayload {
		return [][]byte{rtpPacket(pt, last, nextSeq(seq), ts, ssrc, nalu)}
	}
	payloadHdr0 := (nalu[0] & 0x81) | (49 << 1)
	payloadHdr1 := nalu[1]
	fuType := (nalu[0] >> 1) & 0x3f
	payload := nalu[2:]
	return fragment(payload, maxRTPPayload-3, func(start, end bool, chunk []byte) []byte {
		hdr := fuType
		if start {
			hdr |= 0x80
		}
		if end {
			hdr |= 0x40
		}
		body := make([]byte, 3+len(chunk))
		body[0] = payloadHdr0
		body[1] = payloadHdr1
		body[2] = hdr
		copy(body[3:], chunk)
		return rtpPacket(pt, end && last, nextSeq(seq), ts, ssrc, body)
	})
}

func fragment(payload []byte, size int, build func(start, end bool, chunk []byte) []byte) [][]byte {
	if size < 1 {
		size = 1
	}
	if len(payload) == 0 {
		return nil
	}
	var out [][]byte
	for off := 0; off < len(payload); off += size {
		end := off + size
		if end > len(payload) {
			end = len(payload)
		}
		out = append(out, build(off == 0, end == len(payload), payload[off:end]))
	}
	return out
}

// packetizeAAC writes one AAC frame as RFC 3640 AAC-hbr.
func packetizeAAC(data []byte, pt byte, seq *uint16, ts, ssrc uint32) [][]byte {
	frame := stripADTS(data)
	if len(frame) == 0 || len(frame) > 0x1fff {
		return nil
	}
	hdr := uint16(len(frame)) << 3
	payload := make([]byte, 4+len(frame))
	payload[0] = 0x00
	payload[1] = 0x10
	payload[2] = byte(hdr >> 8)
	payload[3] = byte(hdr)
	copy(payload[4:], frame)
	return [][]byte{rtpPacket(pt, true, nextSeq(seq), ts, ssrc, payload)}
}

func stripADTS(b []byte) []byte {
	if len(b) < 7 || b[0] != 0xff || b[1]&0xf6 != 0xf0 {
		return b
	}
	n := 7
	if b[1]&1 == 0 {
		n = 9
	}
	if len(b) <= n {
		return b
	}
	return b[n:]
}

func packetizeRaw(data []byte, pt byte, seq *uint16, ts, ssrc uint32) [][]byte {
	if len(data) == 0 || len(data) > 65000 {
		return nil
	}
	return [][]byte{rtpPacket(pt, false, nextSeq(seq), ts, ssrc, data)}
}
