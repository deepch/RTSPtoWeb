package server

import (
	"bytes"
	"html/template"
	"net/http"
	"strings"

	"github.com/deepch/RTSPtoWeb/web"
)

var pages = template.Must(template.ParseFS(web.Files, "templates/*.tmpl"))

type layout struct {
	Grid   int
	Player map[string]struct {
		UUID       string
		Channel    int
		PlayerType string
	}
}

func (s *Server) uiRoutes() {
	static := http.FileServerFS(web.Files)
	s.static("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, err := web.Files.Open(r.URL.Path[1:])
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		if info, err := f.Stat(); err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		static.ServeHTTP(w, r)
	}))
	for route, page := range map[string]string{
		"GET /{$}":                                  "index",
		"GET /pages/stream/list":                    "stream_list",
		"GET /pages/stream/add":                     "add_stream",
		"GET /pages/stream/edit/{uuid}":             "edit_stream",
		"GET /pages/multiview":                      "multiview",
		"GET /pages/multiview/full":                 "fullscreenmulti",
		"POST /pages/multiview/full":                "fullscreenmulti",
		"GET /pages/player/hls/{uuid}/{channel}":    "play_hls",
		"GET /pages/player/hlsll/{uuid}/{channel}":  "play_hlsll",
		"GET /pages/player/mse/{uuid}/{channel}":    "play_mse",
		"GET /pages/player/webrtc/{uuid}/{channel}": "play_webrtc",
		"GET /pages/player/all/{uuid}/{channel}":    "play_all",
	} {
		if strings.HasPrefix(route, "GET /pages/") {
			s.page(route, func(w http.ResponseWriter, r *http.Request) {
				target := "/ui/" + strings.TrimPrefix(r.URL.EscapedPath(), "/pages/")
				if r.URL.RawQuery != "" {
					target += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, target, http.StatusMovedPermanently)
			})
		}
		route = strings.Replace(route, "GET /pages/", "GET /ui/", 1)
		s.page(route, func(w http.ResponseWriter, r *http.Request) {
			var opts layout
			if r.Method == http.MethodPost {
				if err := decode(w, r, &opts); err != nil {
					fail(w, r, err)
					return
				}
			}
			// Public pages need only names and IDs. Load settings through the authenticated API.
			catalog := map[string]streamJSON{}
			for id, st := range s.reg.Streams() {
				item := streamJSON{Name: st.Name, Channels: map[string]channelJSON{}}
				if item.Name == "" {
					item.Name = id
				}
				for ch := range st.Channels {
					item.Channels[ch] = channelJSON{}
				}
				catalog[id] = item
			}
			id, ch := r.PathValue("uuid"), r.PathValue("channel")
			if id != "" {
				st, found := catalog[id]
				if !found {
					fail(w, r, errStreamNotFound)
					return
				}
				if _, found := st.Channels[ch]; ch != "" && !found {
					http.NotFound(w, r)
					return
				}
			}
			name := page
			if page == "play_hlsll" {
				name = "play_hls"
			}
			if page == "edit_stream" {
				name = "add_stream"
			}
			var buf bytes.Buffer
			if err := pages.ExecuteTemplate(&buf, name+".tmpl", map[string]any{
				"page": page, "streams": catalog, "uuid": id, "channel": ch, "query": r.URL.Query(), "options": opts,
			}); err != nil {
				http.Error(w, "Cannot render page", 500)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(buf.Bytes())
		})
	}
}
