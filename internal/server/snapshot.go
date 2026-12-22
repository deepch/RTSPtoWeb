package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

var errSnapshot = errors.New("snapshot unavailable")

// Decode one keyframe from the existing subscription. Never pass camera
// addresses, inherited secrets or user-supplied arguments to the decoder.
func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	path := os.Getenv("RTSPTOWEB_SNAPSHOT_FFMPEG")
	if !filepath.IsAbs(path) {
		fail(w, r, errNotFound)
		return
	}
	ch, err := s.reg.Channel(r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		fail(w, r, err)
		return
	}
	select {
	case s.onvif.posters <- struct{}{}:
		defer func() { <-s.onvif.posters }()
	default:
		failWith(w, r, 429, errPostersBusy)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	v, err := ch.Subscribe()
	if err != nil {
		failWith(w, r, 503, errSnapshot)
		return
	}
	defer v.Close()
	for {
		select {
		case <-ctx.Done():
			failWith(w, r, 504, errSnapshot)
			return
		case <-ch.Done():
			failWith(w, r, 503, errSnapshot)
			return
		case pkt, open := <-v.Packets():
			if !open {
				failWith(w, r, 503, errSnapshot)
				return
			}
			if !pkt.IsKeyFrame {
				continue
			}
			codecs, _ := v.Codecs()
			if pkt.Idx < 0 || int(pkt.Idx) >= len(codecs) {
				continue
			}
			format, data := snapshotFrame(codecs[pkt.Idx], pkt.Data)
			if data == nil {
				failWith(w, r, 422, errSnapshot)
				return
			}
			cmd := exec.CommandContext(ctx, path, "-nostdin", "-loglevel", "error", "-protocol_whitelist", "pipe", "-threads", "1", "-max_pixels", "16777216", "-f", format, "-i", "pipe:0", "-frames:v", "1", "-threads", "1", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1")
			cmd.Env = []string{}
			cmd.Stdin = bytes.NewReader(data)
			var out snapshotBuffer
			cmd.Stdout = &out
			if err := cmd.Run(); err != nil {
				failWith(w, r, 502, errSnapshot)
				return
			}
			if _, err := jpeg.DecodeConfig(bytes.NewReader(out.data)); err != nil {
				failWith(w, r, 502, errSnapshot)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(out.data)
			return
		}
	}
}

type snapshotBuffer struct{ data []byte }

func (b *snapshotBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > 8<<20 {
		return 0, errSnapshot
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

// Convert length-prefixed samples to Annex B without modifying relay buffers.
func snapshotFrame(codec av.CodecData, data []byte) (string, []byte) {
	if len(data) < 5 || len(data) > 16<<20 {
		return "", nil
	}
	var format string
	var headers [][]byte
	switch c := codec.(type) {
	case h264parser.CodecData:
		format = "h264"
		headers = [][]byte{c.SPS(), c.PPS()}
	case h265parser.CodecData:
		format = "hevc"
		headers = [][]byte{c.VPS(), c.SPS(), c.PPS()}
	default:
		return "", nil
	}
	var b bytes.Buffer
	write := func(nal []byte) { b.Write([]byte{0, 0, 0, 1}); b.Write(nal) }
	for _, h := range headers {
		write(h)
	}
	for len(data) > 0 {
		if len(data) < 4 {
			return "", nil
		}
		n := int(binary.BigEndian.Uint32(data))
		data = data[4:]
		if n <= 0 || n > len(data) {
			return "", nil
		}
		write(data[:n])
		data = data[n:]
	}
	return format, b.Bytes()
}
