package portal

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
)

//go:embed static
var staticFiles embed.FS

var staticRoot, _ = fs.Sub(staticFiles, "static")

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	base := s.cfg.BasePath
	requestPath := r.URL.Path

	if requestPath == base+"/login" {
		s.handleLoginPage(w, r)
		return
	}
	if strings.HasPrefix(requestPath, base+"/api/") ||
		strings.HasPrefix(requestPath, base+"/auth/") ||
		strings.HasPrefix(requestPath, base+"/c/") {
		http.NotFound(w, r)
		return
	}

	relative := strings.TrimPrefix(requestPath, base)
	relative = strings.TrimPrefix(relative, "/")
	relative = strings.TrimPrefix(path.Clean("/"+relative), "/")
	if relative != "" && relative != "." && !strings.HasPrefix(relative, "..") {
		if file, err := staticRoot.Open(relative); err == nil {
			defer file.Close()
			if stat, err := file.Stat(); err == nil && !stat.IsDir() {
				s.serveStaticFile(w, r, relative)
				return
			}
		}
	}

	if s.cfg.OIDCEnabled {
		if _, _, ok := s.authenticate(r); !ok {
			http.Redirect(w, r, base+"/auth/oidc/start", http.StatusFound)
			return
		}
	}
	s.serveIndex(w, r)
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authenticate(r); ok {
		http.Redirect(w, r, s.cfg.BasePath+"/", http.StatusSeeOther)
		return
	}
	if s.cfg.OIDCEnabled {
		http.Redirect(w, r, s.cfg.BasePath+"/auth/oidc/start", http.StatusFound)
		return
	}
	http.Redirect(w, r, s.cfg.BasePath+"/#login", http.StatusSeeOther)
}

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(staticRoot, "index.html")
	if err != nil {
		http.Error(w, "portal UI is unavailable", http.StatusServiceUnavailable)
		return
	}
	body := strings.ReplaceAll(string(data), "__K8S_ACCESS_BASE_PATH_VALUE__", s.cfg.BasePath)
	body = strings.ReplaceAll(body, "__K8S_ACCESS_OIDC_ENABLED_VALUE__", strconv.FormatBool(s.cfg.OIDCEnabled))
	body = strings.ReplaceAll(body, "__K8S_ACCESS_MANAGE_ENABLED_VALUE__", strconv.FormatBool(s.cfg.ManageEnabled))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(body))
}

func (s *Server) serveStaticFile(w http.ResponseWriter, r *http.Request, relative string) {
	data, err := fs.ReadFile(staticRoot, relative)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	contentType := mime.TypeByExtension(path.Ext(relative))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.HasPrefix(relative, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	_, _ = w.Write(data)
}
