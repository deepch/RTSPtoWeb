package server

// mp4.go saves a channel to an MP4 file, the save/mp4 route of master
// (apiHTTPSaveMP4.go). The recording loop is taken from vdk
// example/rtsp-to-mp4 (github.com/deepch/vdk v0.0.35): keep the tracks
// format/mp4 writes, start at a key frame, rebase the time to it, stop
// after the duration and always write the MP4 index. The adaptation: the
// packets come from a relay.Viewer of the channel (internal/streams)
// instead of an RTSP connection, the viewer is closed when the channel
// stops (Done), and a change of codecs ends the file as in vdk
// example/relay-to-hls, because an MP4 has one header.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/mp4"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// errBadDuration is the answer to a duration time.ParseDuration does not
// read or that is not positive.
var errBadDuration = errors.New("bad duration")

// saveMP4 is GET /stream/{uuid}/channel/{channel}/save/mp4/fragment/{duration}.
// As in master it answers "await save started" at once and records in the
// background to save/{uuid}/{channel}/{time}.mp4. Unlike master, an unknown
// channel is 404 and a bad duration 400, in the envelope.
func (s *Server) saveMP4(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	c, err := s.reg.Channel(id, n)
	if err != nil {
		fail(w, r, err)
		return
	}
	dur, err := time.ParseDuration(r.PathValue("duration"))
	if err != nil || dur <= 0 {
		fail(w, r, badRequest{errBadDuration})
		return
	}
	s.saves.Add(1)
	go func() {
		defer s.saves.Done()
		name, err := s.recordMP4(c, dur, time.Now())
		if err != nil {
			slog.Error("save mp4", "stream", id, "channel", n, "err", err)
			return
		}
		slog.Info("save mp4: written", "stream", id, "channel", n, "file", name)
	}()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("await save started"))
}

// mp4Name is the file name of a recording started at t: RFC 3339 with
// nanoseconds, ':' replaced by '-' (master used time.Now().String(), whose
// colons and spaces break Windows and shell scripts).
func mp4Name(t time.Time) string {
	return strings.ReplaceAll(t.Format(time.RFC3339Nano), ":", "-") + ".mp4"
}

// recordMP4 writes dur of channel c to a new file under the save
// directory and returns its path relative to that directory.
func (s *Server) recordMP4(c *streams.Channel, dur time.Duration, start time.Time) (string, error) {
	v, err := c.Subscribe()
	if err != nil {
		return "", err
	}
	defer v.Close() // the last viewer gone stops an on-demand camera

	ctx, cancel := context.WithTimeout(context.Background(), s.opts.CodecTimeout)
	defer cancel()
	if _, err := c.Codecs(ctx); err != nil {
		return "", fmt.Errorf("codecs: %w", err)
	}
	codecs, gen := v.Codecs()

	// Keep the tracks MP4 supports; idx maps source to output index.
	idx := make([]int8, len(codecs))
	var keep []av.CodecData
	for i, cd := range codecs {
		idx[i] = -1
		if mp4Track(cd.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, cd)
		} else {
			slog.Info("save mp4: track dropped", "stream", c.Stream(), "channel", c.ID(), "track", i, "codec", cd.Type())
		}
	}
	if len(keep) == 0 {
		return "", errors.New("no track MP4 can hold")
	}

	// The stream and channel ids come from the URL. os.Root keeps the
	// file inside the save directory whatever they hold.
	if err := os.MkdirAll(s.opts.SaveDir, 0o755); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(s.opts.SaveDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir := path.Join(c.Stream(), c.ID())
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := path.Join(dir, mp4Name(start))
	// O_EXCL: two recordings never share a file.
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	dst := mp4.NewMuxer(f)
	if err := dst.WriteHeader(keep); err != nil {
		return "", err
	}

	if err := copyMP4(dst, v, c.Done(), gen, idx, dur); err != nil {
		return "", err
	}
	if err := dst.WriteTrailer(); err != nil { // writes the moov index
		return "", err
	}
	return name, f.Close()
}

// mp4Track reports whether format/mp4 writes a track of type t: the types
// of mp4.CodecTypes and H.265, which its Muxer writes as well.
func mp4Track(t av.CodecType) bool {
	return slices.Contains(mp4.CodecTypes, t) || t == av.H265
}

// copyMP4 is the packet loop of rtsp-to-mp4 over a relay viewer. It returns
// nil when the recording is complete: dur reached, the channel stopped or
// its codecs changed.
func copyMP4(dst *mp4.Muxer, v *relay.Viewer, done <-chan struct{}, gen uint64, idx []int8, dur time.Duration) error {
	var started bool
	var t0 time.Duration
	// The duration also ends a recording whose source sends nothing.
	limit := time.NewTimer(dur)
	defer limit.Stop()
	for {
		var pkt av.Packet
		select {
		case pkt = <-v.Packets():
		case <-limit.C:
			return nil
		case <-done:
			return nil
		}
		if _, g := v.Codecs(); g != gen {
			return nil // the camera reconnected with other codecs
		}
		if int(pkt.Idx) >= len(idx) || idx[pkt.Idx] < 0 {
			continue
		}
		if !started {
			if !pkt.IsKeyFrame {
				continue // a recording must start with a decodable picture
			}
			started, t0 = true, pkt.Time
		}
		pkt.Idx = idx[pkt.Idx]
		pkt.Time -= t0
		if pkt.Time < 0 {
			continue // audio from before the first key frame
		}
		if pkt.Time >= dur {
			return nil
		}
		if err := dst.WritePacket(pkt); err != nil {
			return err
		}
	}
}
