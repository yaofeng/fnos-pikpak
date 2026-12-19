package localserver

import (
	"encoding/json"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// serveStatic serves the embedded React build. Unknown extensionless paths
// fall back to the injected index.html; a missing file with an extension is a
// 404 so a broken asset never comes back as HTML.
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, rest string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "只支持 GET 和 HEAD")
		return
	}
	name := rest
	if name == "" {
		name = "index.html"
	}
	if strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	data, err := fs.ReadFile(s.assets, clean)
	if err != nil {
		if path.Ext(clean) != "" {
			http.NotFound(w, r)
			return
		}
		index, ierr := fs.ReadFile(s.assets, "index.html")
		if ierr != nil {
			http.NotFound(w, r)
			return
		}
		s.writeIndex(w, r, index)
		return
	}
	if clean == "index.html" {
		s.writeIndex(w, r, data)
		return
	}
	if ctype := mime.TypeByExtension(path.Ext(clean)); ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	if strings.HasPrefix(clean, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

func (s *Server) writeIndex(w http.ResponseWriter, r *http.Request, index []byte) {
	versionJSON, _ := json.Marshal(s.version)
	platformJSON, _ := json.Marshal(s.platform)
	script := "<script>window.__PIKPAK_DESKTOP__=true;window.__PIKPAK_CLIENT_VERSION__=" +
		string(versionJSON) + ";window.__PIKPAK_PLATFORM__=" + string(platformJSON) + ";</script>"
	html := string(index)
	if i := strings.Index(strings.ToLower(html), "<head>"); i >= 0 {
		html = html[:i+len("<head>")] + script + html[i+len("<head>"):]
	} else {
		html = script + html
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, html)
}
