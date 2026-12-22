package server

// mp4.go saves a channel to an MP4 file, the save/mp4 route of master
// (apiHTTPSaveMP4.go). The recording loop is taken from vdk
// example/rtsp-to-mp4 (github.com/deepch/vdk v0.0.35): keep the tracks
// format/mp4 writes, start at a key frame, rebase the time to it, stop
// after the duration and always write the MP4 index. The adaptation: the
// packets come from a relay.Viewer of the channel (internal/streams)
// instead of an RTSP connection, the viewer is closed when the channel
// stops (Done), and a change of codecs ends the file as in vdk
// example/relay-to-hls, because an MP4 has one header. From master: the
// recording also ends after 10 s without video.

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
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/mp4"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// errBadDuration is the answer to a duration time.ParseDuration does not
// read or that is not positive.
var errBadDuration = errors.New("bad duration")

// ErrTooManyRecordings is the 429 answer when save_max_per_channel or
// save_max_total recordings are running.
var ErrTooManyRecordings = errors.New("too many recordings")

// errShuttingDown is the 503 answer once the server is stopping.
var errShuttingDown = errors.New("server is shutting down")

// errNothingRecorded ends a recording that wrote no packet: the key frame
// never came before the end (no video, codecs changed, channel stopped).
var errNothingRecorded = errors.New("no key frame came, nothing recorded")

const (
	// saveNoVideo ends a recording that got no video packet for this long,
	// as in master: a silent camera must not hold a file, a viewer and an
	// on-demand connection for the whole duration.
	saveNoVideo = 10 * time.Second
	// File and directory modes of the recordings.
	saveFileMode = 0o640
	saveDirMode  = 0o750
)

// recordings counts the save/mp4 recordings of a Server, separately from
// the viewers of the channels.
type recordings struct {
	wg       sync.WaitGroup
	mu       sync.Mutex
	stopping bool
	total    int
	active   map[string]int // by stream + "/" + channel
}

// acquire reserves a recording of channel key before its goroutine starts.
func (r *recordings) acquire(key string, perChannel, total int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return errShuttingDown
	}
	if r.active[key] >= perChannel || r.total >= total {
		return ErrTooManyRecordings
	}
	if r.active == nil {
		r.active = map[string]int{}
	}
	r.active[key]++
	r.total++
	r.wg.Add(1) // under mu, so never after wait has started
	return nil
}

// release frees what acquire reserved.
func (r *recordings) release(key string) {
	r.mu.Lock()
	r.active[key]--
	if r.active[key] == 0 {
		delete(r.active, key)
	}
	r.total--
	r.mu.Unlock()
	r.wg.Done()
}

// wait refuses new recordings and waits for the running ones.
func (r *recordings) wait() {
	r.mu.Lock()
	r.stopping = true
	r.mu.Unlock()
	r.wg.Wait()
}

// saveMP4 is GET /stream/{uuid}/channel/{channel}/save/mp4/fragment/{duration}.
// As in master it answers "await save started" at once and records in the
// background to save/{uuid}/{channel}/{time}.mp4. Unlike master, an unknown
// channel is 404, a bad duration or one over save_max_duration 400, and
// over save_max_per_channel or save_max_total 429, in the envelope.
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
	cfg := s.opts.Config.Server
	if limit := cfg.SaveMax(); limit > 0 && dur > limit {
		fail(w, r, badRequest{fmt.Errorf("duration over save_max_duration (%v)", limit)})
		return
	}
	key := id + "/" + n
	if err := s.rec.acquire(key, cfg.SavePerChannel(), cfg.SaveTotal()); err != nil {
		code := http.StatusTooManyRequests
		if errors.Is(err, errShuttingDown) {
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, message{Status: 0, Payload: err.Error()})
		return
	}
	go func() {
		defer s.rec.release(key)
		name, err := s.recordMP4(c, dur, saveNoVideo, time.Now())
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
func (s *Server) recordMP4(c *streams.Channel, dur, noVideo time.Duration, start time.Time) (string, error) {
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
	codecs = limitChannelTracks(c, codecs)

	idx, keep := mp4Tracks(codecs)
	for i, cd := range codecs {
		if idx[i] < 0 && cd != nil {
			slog.Info("save mp4: track dropped", "stream", c.Stream(), "channel", c.ID(), "track", i, "codec", cd.Type())
		}
	}
	if len(keep) == 0 {
		return "", errors.New("no track MP4 can hold")
	}

	// The stream and channel ids come from the URL. os.Root keeps the
	// file inside the save directory whatever they hold.
	if err := os.MkdirAll(s.opts.SaveDir, saveDirMode); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(s.opts.SaveDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir := path.Join(c.Stream(), c.ID())
	if err := root.MkdirAll(dir, saveDirMode); err != nil {
		return "", err
	}
	name := path.Join(dir, mp4Name(start))
	// O_EXCL: two recordings never share a file.
	f, err := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, saveFileMode)
	if err != nil {
		return "", err
	}
	n, err := writeMP4(f, v, c.Done(), codecs, keep, gen, idx, dur, noVideo, s.opts.BeforeMP4Trailer)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n == 0 {
		// A file with a header only holds nothing to play: do not leave it.
		if rerr := root.Remove(name); rerr != nil {
			slog.Error("save mp4: remove empty file", "file", name, "err", rerr)
		} else {
			slog.Warn("save mp4: empty file removed", "file", name)
		}
		return "", errNothingRecorded
	}
	if err != nil {
		// A file without its index does not play: do not leave it.
		if rerr := root.Remove(name); rerr != nil {
			slog.Error("save mp4: remove broken file", "file", name, "err", rerr)
		} else {
			slog.Warn("save mp4: broken file removed", "file", name)
		}
		return "", err
	}
	return name, nil
}

// mp4Tracks keeps the tracks MP4 supports among the first maxTracks; idx
// maps source to output index, -1 for a track without output. A nil
// element of codecs is a track without output.
func mp4Tracks(codecs []av.CodecData) (idx []int8, keep []av.CodecData) {
	codecs = limitTracks(codecs) // before the int8 conversion below
	idx = make([]int8, len(codecs))
	for i, cd := range codecs {
		idx[i] = -1
		if cd != nil && mp4Track(cd.Type()) {
			idx[i] = int8(len(keep))
			keep = append(keep, cd)
		}
	}
	return idx, keep
}

// writeMP4 writes the header, the packets and the index to f and returns
// the number of packets written.
func writeMP4(f *os.File, v packetViewer, done <-chan struct{}, codecs, keep []av.CodecData, gen uint64, idx []int8, dur, noVideo time.Duration, beforeTrailer func()) (int, error) {
	dst := mp4.NewMuxer(f)
	if err := dst.WriteHeader(keep); err != nil {
		return 0, err
	}
	n, err := copyMP4(dst, v, done, codecs, gen, idx, dur, noVideo)
	if err != nil {
		return n, err
	}
	if beforeTrailer != nil {
		beforeTrailer()
	}
	return n, dst.WriteTrailer() // writes the moov index
}

// mp4Track reports whether format/mp4 writes a track of type t.
// mp4.CodecTypes lists H.264, AAC and G.711 only, so vdk
// example/rtsp-to-mp4 drops H.265; but the vdk mp4 Muxer writes H.265 as
// well (newStream accepts av.H265 and writes hvc1), and master saved H.265
// cameras through it, so H.265 is added here by hand.
func mp4Track(t av.CodecType) bool {
	return slices.Contains(mp4.CodecTypes, t) || t == av.H265
}

// packetViewer is what copyMP4 reads: a *relay.Viewer.
type packetViewer interface {
	Packets() <-chan av.Packet
	Codecs() ([]av.CodecData, uint64)
}

var _ packetViewer = (*relay.Viewer)(nil)

// copyMP4 is the packet loop of rtsp-to-mp4 over a relay viewer. codecs
// are the source tracks, idx maps them to the output tracks. It returns
// nil when the recording is complete: dur reached, the channel stopped,
// its codecs changed or no video came for noVideo. n is the number of
// packets written. A nil element of codecs is a track without output.
func copyMP4(dst *mp4.Muxer, v packetViewer, done <-chan struct{}, codecs []av.CodecData, gen uint64, idx []int8, dur, noVideo time.Duration) (n int, err error) {
	var started bool
	var t0 time.Duration
	// The duration also ends a recording whose source sends nothing.
	limit := time.NewTimer(dur)
	defer limit.Stop()
	silent := time.NewTimer(noVideo)
	defer silent.Stop()
	for {
		var pkt av.Packet
		select {
		case pkt = <-v.Packets():
		case <-limit.C:
			return n, nil
		case <-silent.C:
			slog.Info("save mp4: no video, recording ended", "after", noVideo)
			return n, nil
		case <-done:
			return n, nil
		}
		if now, g := v.Codecs(); g != gen {
			if !sameCodecs(limitTracks(now), codecs) {
				return n, nil // the camera reconnected with other codecs
			}
			gen = g // reconnected with the same SPS/PPS: go on
		}
		if !counted(pkt) || int(pkt.Idx) >= len(idx) || int(pkt.Idx) >= len(codecs) || codecs[pkt.Idx] == nil {
			continue
		}
		video := codecs[pkt.Idx].Type().IsVideo()
		if video {
			silent.Reset(noVideo)
		}
		if idx[pkt.Idx] < 0 {
			continue
		}
		if !started {
			// A recording must start with a decodable picture. Some
			// demuxers mark audio packets as key frames too.
			if !video || !pkt.IsKeyFrame {
				continue
			}
			started, t0 = true, pkt.Time
		}
		pkt.Idx = idx[pkt.Idx]
		pkt.Time -= t0
		if pkt.Time < 0 {
			continue // audio from before the first key frame
		}
		if pkt.Time >= dur {
			return n, nil
		}
		if err := dst.WritePacket(pkt); err != nil {
			return n, err
		}
		n++
	}
}
