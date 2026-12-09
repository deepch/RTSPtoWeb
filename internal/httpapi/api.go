package httpapi

import (
	"errors"
	"net/http"

	"github.com/deepch/RTSPtoWeb/internal/catalog"
	"github.com/deepch/RTSPtoWeb/internal/config"
)

const success = "success"

func (s *Server) streams(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, 1, streamsJSON(s.cat.Config()))
}

func (s *Server) streamAdd(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uuid")
	var body streamBody
	if err := readJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, 0, err.Error())
		return
	}
	if err := s.addStream(id, body); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	writeJSON(w, http.StatusOK, 1, success)
}

func (s *Server) streamEdit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uuid")
	var body streamBody
	if err := readJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, 0, err.Error())
		return
	}
	if err := s.editStream(id, body); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	writeJSON(w, http.StatusOK, 1, success)
}

func (s *Server) streamDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.cat.DeleteStream(r.PathValue("uuid")); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	writeJSON(w, http.StatusOK, 1, success)
}

func (s *Server) streamReload(w http.ResponseWriter, r *http.Request) {
	if err := s.reloadStream(r.PathValue("uuid")); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	writeJSON(w, http.StatusOK, 1, success)
}

func (s *Server) streamInfo(w http.ResponseWriter, r *http.Request) {
	cfg := s.cat.Config()
	st, ok := cfg.Streams[r.PathValue("uuid")]
	if !ok {
		writeJSON(w, http.StatusInternalServerError, 0, "stream not found")
		return
	}
	writeJSON(w, http.StatusOK, 1, asStream(st))
}

func (s *Server) multiAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Streams map[string]streamBody `json:"streams"`
	}
	if err := readJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, 0, err.Error())
		return
	}
	if len(body.Streams) == 0 {
		writeJSON(w, http.StatusBadRequest, 0, "streams len zero")
		return
	}
	resp := map[string]message{}
	status := 1
	for id, st := range body.Streams {
		if err := s.addStream(id, st); err != nil {
			resp[id] = message{Status: 0, Payload: publicErr(err)}
			status = 0
			continue
		}
		resp[id] = message{Status: 1, Payload: success}
	}
	writeJSON(w, http.StatusOK, status, resp)
}

func (s *Server) multiDelete(w http.ResponseWriter, r *http.Request) {
	var ids []string
	if err := readJSON(w, r, &ids); err != nil {
		writeJSON(w, http.StatusBadRequest, 0, err.Error())
		return
	}
	if len(ids) == 0 {
		writeJSON(w, http.StatusBadRequest, 0, "streams len zero")
		return
	}
	resp := map[string]message{}
	status := 1
	for _, id := range ids {
		if err := s.cat.DeleteStream(id); err != nil {
			resp[id] = message{Status: 0, Payload: publicErr(err)}
			status = 0
			continue
		}
		resp[id] = message{Status: 1, Payload: success}
	}
	writeJSON(w, http.StatusOK, status, resp)
}

func (s *Server) channelAdd(w http.ResponseWriter, r *http.Request) {
	s.channelWrite(w, r, false)
}

func (s *Server) channelEdit(w http.ResponseWriter, r *http.Request) {
	s.channelWrite(w, r, true)
}

func (s *Server) channelWrite(w http.ResponseWriter, r *http.Request, edit bool) {
	streamID := r.PathValue("uuid")
	channelID := r.PathValue("channel")
	var body channelBody
	if err := readJSON(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, 0, err.Error())
		return
	}
	cfg := s.cat.Config()
	st, ok := cfg.Streams[streamID]
	if !ok {
		writeJSON(w, http.StatusInternalServerError, 0, "stream not found")
		return
	}
	_, exists := st.Channels[channelID]
	if edit && !exists {
		writeJSON(w, http.StatusInternalServerError, 0, "stream not found")
		return
	}
	if !edit && exists {
		writeJSON(w, http.StatusInternalServerError, 0, "stream channel already exists")
		return
	}
	ch := applyChannel(cfg.ChannelDefaults, body)
	if err := s.cat.PutChannel(streamID, channelID, ch); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	writeJSON(w, http.StatusOK, 1, success)
}

func (s *Server) channelDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.cat.DeleteChannel(r.PathValue("uuid"), r.PathValue("channel")); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	writeJSON(w, http.StatusOK, 1, success)
}

func (s *Server) channelReload(w http.ResponseWriter, r *http.Request) {
	streamID := r.PathValue("uuid")
	channelID := r.PathValue("channel")
	cfg := s.cat.Config()
	st, ok := cfg.Streams[streamID]
	if !ok {
		writeJSON(w, http.StatusInternalServerError, 0, "stream not found")
		return
	}
	ch, ok := st.Channels[channelID]
	if !ok {
		writeJSON(w, http.StatusInternalServerError, 0, "stream channel not found")
		return
	}
	if err := s.cat.PutChannel(streamID, channelID, ch); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	writeJSON(w, http.StatusOK, 1, success)
}

func (s *Server) channelInfo(w http.ResponseWriter, r *http.Request) {
	cfg := s.cat.Config()
	st, ok := cfg.Streams[r.PathValue("uuid")]
	if !ok {
		writeJSON(w, http.StatusInternalServerError, 0, "stream not found")
		return
	}
	ch, ok := st.Channels[r.PathValue("channel")]
	if !ok {
		writeJSON(w, http.StatusInternalServerError, 0, "stream channel not found")
		return
	}
	writeJSON(w, http.StatusOK, 1, asChannel(ch))
}

func (s *Server) channelCodec(w http.ResponseWriter, r *http.Request) {
	streamID := r.PathValue("uuid")
	channelID := r.PathValue("channel")
	if _, ok := s.cat.Config().Streams[streamID].Channels[channelID]; !ok && s.openFn == nil {
		writeJSON(w, http.StatusInternalServerError, 0, "stream not found")
		return
	}
	src, done, err := s.open(r.Context(), streamID, channelID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, publicErr(err))
		return
	}
	defer done()
	codecs, err := codecsPassed(src)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	out := make([]codecJSON, 0, len(codecs))
	for _, c := range codecs {
		if c == nil {
			continue
		}
		out = append(out, codecJSON{Type: c.Type().String()})
	}
	writeJSON(w, http.StatusOK, 1, out)
}

func (s *Server) addStream(id string, body streamBody) error {
	if id == "" {
		return catalog.ErrEmptyID
	}
	cfg := s.cat.Config()
	if _, ok := cfg.Streams[id]; ok {
		return errExists
	}
	if err := s.cat.PutStream(id, body.Name); err != nil {
		return err
	}
	for channelID, in := range body.Channels {
		if err := s.cat.PutChannel(id, channelID, applyChannel(cfg.ChannelDefaults, in)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) editStream(id string, body streamBody) error {
	cfg := s.cat.Config()
	st, ok := cfg.Streams[id]
	if !ok {
		return catalog.ErrNotFound
	}
	if err := s.cat.PutStream(id, body.Name); err != nil {
		return err
	}
	for channelID := range st.Channels {
		if _, keep := body.Channels[channelID]; keep {
			continue
		}
		if err := s.cat.DeleteChannel(id, channelID); err != nil {
			return err
		}
	}
	for channelID, in := range body.Channels {
		if err := s.cat.PutChannel(id, channelID, applyChannel(cfg.ChannelDefaults, in)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) reloadStream(id string) error {
	cfg := s.cat.Config()
	st, ok := cfg.Streams[id]
	if !ok {
		return catalog.ErrNotFound
	}
	for channelID, ch := range st.Channels {
		if err := s.cat.PutChannel(id, channelID, ch); err != nil {
			return err
		}
	}
	return nil
}

var errExists = errors.New("stream already exists")

func publicErr(err error) string {
	switch {
	case errors.Is(err, errExists):
		return "stream already exists"
	case errors.Is(err, catalog.ErrChannelNotFound):
		return "stream channel not found"
	case errors.Is(err, catalog.ErrNotFound):
		return "stream not found"
	case errors.Is(err, catalog.ErrEmptyID):
		return "empty stream or channel id"
	case err == nil:
		return ""
	default:
		return err.Error()
	}
}

type streamBody struct {
	Name     string                 `json:"name"`
	Channels map[string]channelBody `json:"channels"`
}

type channelBody struct {
	Name               *string `json:"name"`
	URL                *string `json:"url"`
	OnDemand           *bool   `json:"on_demand"`
	Debug              *bool   `json:"debug"`
	Audio              *bool   `json:"audio"`
	InsecureSkipVerify *bool   `json:"insecure_skip_verify"`
	UDP                *bool   `json:"udp"`
	Status             *int    `json:"status"`
}

type codecJSON struct {
	Type string `json:"type"`
}

type channelJSON struct {
	Name               string `json:"name,omitempty"`
	URL                string `json:"url,omitempty"`
	OnDemand           bool   `json:"on_demand"`
	Debug              bool   `json:"debug"`
	Status             int    `json:"status"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify"`
	Audio              bool   `json:"audio"`
	UDP                bool   `json:"udp"`
}

type streamJSON struct {
	Name     string                 `json:"name,omitempty"`
	Channels map[string]channelJSON `json:"channels,omitempty"`
}

func applyChannel(base config.Channel, in channelBody) config.Channel {
	ch := base
	if in.Name != nil {
		ch.Name = *in.Name
	}
	if in.URL != nil {
		ch.URL = *in.URL
	}
	if in.OnDemand != nil {
		ch.OnDemand = *in.OnDemand
	}
	if in.Debug != nil {
		ch.Debug = *in.Debug
	}
	if in.Audio != nil {
		ch.Audio = *in.Audio
	}
	if in.InsecureSkipVerify != nil {
		ch.InsecureSkipVerify = *in.InsecureSkipVerify
	}
	if in.UDP != nil {
		ch.UDP = *in.UDP
	}
	if in.Status != nil {
		ch.Status = *in.Status
	}
	return ch
}

func streamsJSON(cfg config.Config) map[string]streamJSON {
	out := make(map[string]streamJSON, len(cfg.Streams))
	for id, st := range cfg.Streams {
		out[id] = asStream(st)
	}
	return out
}

func asStream(st config.Stream) streamJSON {
	channels := make(map[string]channelJSON, len(st.Channels))
	for id, ch := range st.Channels {
		channels[id] = asChannel(ch)
	}
	return streamJSON{Name: st.Name, Channels: channels}
}

func asChannel(ch config.Channel) channelJSON {
	return channelJSON{
		Name:               ch.Name,
		URL:                ch.URL,
		OnDemand:           ch.OnDemand,
		Debug:              ch.Debug,
		Status:             ch.Status,
		InsecureSkipVerify: ch.InsecureSkipVerify,
		Audio:              ch.Audio,
		UDP:                ch.UDP,
	}
}
