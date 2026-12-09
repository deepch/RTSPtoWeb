package rtsp

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

// streamTrack is one media line built from av.CodecData.
// channel is the RTP interleaved channel. RTCP is channel+1.
type streamTrack struct {
	codec     av.CodecData
	payload   byte
	clock     uint32
	channels  int
	control   string
	channel   int
	ssrc      uint32
	ready     bool
	supported bool
}

// buildSDP builds tracks aligned with codecs and the DESCRIBE body.
// Packet.Idx indexes both slices. Unsupported codecs stay in the slice
// so indexes do not move, and they are left out of the SDP.
func buildSDP(codecs []av.CodecData) ([]streamTrack, []byte) {
	tracks := make([]streamTrack, len(codecs))
	nextPayload := byte(96)
	var lines []string
	lines = append(lines,
		"v=0",
		"o=- 0 0 IN IP4 0.0.0.0",
		"s=RTSPtoWeb",
		"c=IN IP4 0.0.0.0",
		"t=0 0",
		"a=control:*",
		"a=sendonly",
	)
	for i, codec := range codecs {
		tr := streamTrack{
			codec:   codec,
			control: fmt.Sprintf("trackID=%d", i),
			channel: i * 2,
			ssrc:    randomUint32(),
		}
		var media []string
		switch codec.Type() {
		case av.H264:
			tr.payload = nextPayload
			nextPayload++
			tr.clock = 90000
			tr.supported = true
			media = h264Media(&tr, codec)
		case av.H265:
			tr.payload = nextPayload
			nextPayload++
			tr.clock = 90000
			tr.supported = true
			media = h265Media(&tr, codec)
		case av.AAC:
			tr.payload = nextPayload
			nextPayload++
			tr.supported = true
			media = aacMedia(&tr, codec)
		case av.PCM_MULAW:
			tr.payload = 0
			tr.clock = 8000
			tr.channels = 1
			tr.supported = true
			media = g711Media(&tr, "PCMU")
		case av.PCM_ALAW:
			tr.payload = 8
			tr.clock = 8000
			tr.channels = 1
			tr.supported = true
			media = g711Media(&tr, "PCMA")
		case av.OPUS:
			tr.payload = nextPayload
			nextPayload++
			tr.clock = 48000
			tr.supported = true
			media = opusMedia(&tr, codec)
		}
		tracks[i] = tr
		lines = append(lines, media...)
	}
	return tracks, []byte(strings.Join(lines, "\r\n") + "\r\n")
}

func anySupported(tracks []streamTrack) bool {
	for _, tr := range tracks {
		if tr.supported {
			return true
		}
	}
	return false
}

func h264Media(tr *streamTrack, codec av.CodecData) []string {
	h264, ok := codec.(h264parser.CodecData)
	if !ok {
		tr.supported = false
		return nil
	}
	lines := videoPreamble(tr, "H264")
	sps, pps := h264.SPS(), h264.PPS()
	fmtp := fmt.Sprintf("a=fmtp:%d packetization-mode=1", tr.payload)
	if len(sps) >= 4 {
		fmtp += fmt.Sprintf(";profile-level-id=%02X%02X%02X", sps[1], sps[2], sps[3])
	}
	if len(sps) >= 4 && len(pps) > 0 {
		fmtp += ";sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(sps) + "," + base64.StdEncoding.EncodeToString(pps)
	}
	lines = append(lines, fmtp, "a=control:"+tr.control)
	return lines
}

func h265Media(tr *streamTrack, codec av.CodecData) []string {
	h265, ok := codec.(h265parser.CodecData)
	if !ok {
		tr.supported = false
		return nil
	}
	lines := videoPreamble(tr, "H265")
	var params []string
	if vps := firstNAL(h265.RecordInfo.VPS); len(vps) > 0 {
		params = append(params, "sprop-vps="+base64.StdEncoding.EncodeToString(vps))
	}
	if sps := firstNAL(h265.RecordInfo.SPS); len(sps) > 0 {
		params = append(params, "sprop-sps="+base64.StdEncoding.EncodeToString(sps))
	}
	if pps := firstNAL(h265.RecordInfo.PPS); len(pps) > 0 {
		params = append(params, "sprop-pps="+base64.StdEncoding.EncodeToString(pps))
	}
	if len(params) > 0 {
		lines = append(lines, fmt.Sprintf("a=fmtp:%d %s", tr.payload, strings.Join(params, ";")))
	}
	lines = append(lines, "a=control:"+tr.control)
	return lines
}

func aacMedia(tr *streamTrack, codec av.CodecData) []string {
	aac, ok := codec.(aacparser.CodecData)
	if !ok {
		tr.supported = false
		return nil
	}
	tr.clock = uint32(aac.SampleRate())
	if tr.clock == 0 {
		tr.clock = 48000
	}
	tr.channels = aac.ChannelLayout().Count()
	if tr.channels <= 0 {
		tr.channels = 1
	}
	lines := []string{
		fmt.Sprintf("m=audio 0 RTP/AVP %d", tr.payload),
		rtpmap(tr.payload, "MPEG4-GENERIC", int(tr.clock), tr.channels),
	}
	fmtp := fmt.Sprintf("a=fmtp:%d streamtype=5;profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3", tr.payload)
	if cfg := aac.MPEG4AudioConfigBytes(); len(cfg) > 0 {
		fmtp += ";config=" + hex.EncodeToString(cfg)
	}
	lines = append(lines, fmtp, "a=control:"+tr.control)
	return lines
}

func g711Media(tr *streamTrack, name string) []string {
	return []string{
		fmt.Sprintf("m=audio 0 RTP/AVP %d", tr.payload),
		rtpmap(tr.payload, name, int(tr.clock), tr.channels),
		"a=control:" + tr.control,
	}
}

func opusMedia(tr *streamTrack, codec av.CodecData) []string {
	stereo := "0"
	if audio, ok := codec.(av.AudioCodecData); ok && audio.ChannelLayout().Count() > 1 {
		stereo = "1"
	}
	return []string{
		fmt.Sprintf("m=audio 0 RTP/AVP %d", tr.payload),
		fmt.Sprintf("a=rtpmap:%d opus/48000/2", tr.payload),
		fmt.Sprintf("a=fmtp:%d sprop-stereo=%s", tr.payload, stereo),
		"a=control:" + tr.control,
	}
}

func firstNAL(sets [][]byte) []byte {
	if len(sets) == 0 || len(sets[0]) == 0 {
		return nil
	}
	return sets[0]
}

func videoPreamble(tr *streamTrack, name string) []string {
	return []string{
		fmt.Sprintf("m=video 0 RTP/AVP %d", tr.payload),
		fmt.Sprintf("a=rtpmap:%d %s/90000", tr.payload, name),
	}
}

func rtpmap(payload byte, name string, clock, channels int) string {
	if channels > 1 {
		return fmt.Sprintf("a=rtpmap:%d %s/%d/%d", payload, name, clock, channels)
	}
	return fmt.Sprintf("a=rtpmap:%d %s/%d", payload, name, clock)
}
