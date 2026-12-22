package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// message is the envelope of every API answer, as in master: status 1 and
// the result, or status 0 and the error text.
type message struct {
	Status  int `json:"status"`
	Payload any `json:"payload"`
}

// success is the payload of a change that worked, as in master.
const success = "success"

// The error texts of master, kept for clients that compare them.
var (
	errStreamNotFound  = errors.New("stream not found")
	errStreamExists    = errors.New("stream already exists")
	errChannelExists   = errors.New("stream channel already exists")
	errCodecNotReady   = errors.New("stream channel codec not ready, possible stream offline")
	errStreamsLen0     = errors.New("streams len zero")
	errUnauthorized    = errors.New("stream request unauthorized")
	errNotFound        = errors.New("not found")
	errNotAuthenticate = errors.New("unauthorized")
	errNotJSON         = errors.New("content type must be application/json")
	errInternal        = errors.New("internal server error")
)

// badRequest marks an error in the request body.
type badRequest struct{ err error }

func (e badRequest) Error() string { return e.err.Error() }
func (e badRequest) Unwrap() error { return e.err }

// writeJSON writes v as gin's IndentedJSON did in master, but without
// escaping & < > (issues #367, #473): a camera URL reads as it was typed.
func writeJSON(w http.ResponseWriter, code int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "    ")
	if err := enc.Encode(v); err != nil {
		slog.Error("http: encode answer", "err", err)
		code = http.StatusInternalServerError
		buf.Reset()
		buf.WriteString(`{"status":0,"payload":"internal server error"}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	w.Write(bytes.TrimSuffix(buf.Bytes(), []byte("\n")))
}

// ok answers 200 with status 1.
func ok(w http.ResponseWriter, payload any) {
	writeJSON(w, http.StatusOK, message{Status: 1, Payload: payload})
}

// fail answers status 0 with the master text of err and its HTTP code.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	code, text := errorOf(err)
	if code >= http.StatusInternalServerError {
		slog.Error("http: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	} else {
		slog.Debug("http: request refused", "method", r.Method, "path", r.URL.Path, "code", code, "err", err)
	}
	writeJSON(w, code, message{Status: 0, Payload: text})
}

// errorOf maps an error to its HTTP code and payload text. Master answered
// 500 to all of them; the codes follow the refactor plan 1.4 and 1.4.1.
func errorOf(err error) (int, string) {
	var bad badRequest
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return http.StatusRequestEntityTooLarge, err.Error()
	case errors.As(err, &bad):
		return http.StatusBadRequest, bad.Error()
	case errors.Is(err, streams.ErrStreamNotFound), errors.Is(err, streams.ErrChannelNotFound), errors.Is(err, errStreamNotFound):
		// master said "stream not found" for a missing channel as well
		return http.StatusNotFound, errStreamNotFound.Error()
	case errors.Is(err, streams.ErrStreamExists):
		return http.StatusConflict, errStreamExists.Error()
	case errors.Is(err, streams.ErrChannelExists):
		return http.StatusConflict, errChannelExists.Error()
	case errors.Is(err, errCodecNotReady), errors.Is(err, streams.ErrStopped), errors.Is(err, context.DeadlineExceeded):
		return http.StatusServiceUnavailable, errCodecNotReady.Error()
	case errors.Is(err, errNotFound):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, errNotJSON):
		return http.StatusUnsupportedMediaType, err.Error()
	}
	// The details, such as a path of the config file, go to the log only.
	return http.StatusInternalServerError, errInternal.Error()
}
