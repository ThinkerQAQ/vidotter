package vidotter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	previewSessionTTL    = 10 * time.Minute
	previewPlaylistLimit = 8 << 20
)

type previewCreateRequest struct {
	URL          string          `json:"url"`
	Kind         string          `json:"kind"`
	Referer      string          `json:"referer,omitempty"`
	UserAgent    string          `json:"userAgent,omitempty"`
	MediaCookies []browserCookie `json:"mediaCookies,omitempty"`
}

type previewSession struct {
	mu              sync.RWMutex
	id              string
	kind            string
	expiresAt       time.Time
	client          *http.Client
	jar             *mediaHTTPSession
	referer         string
	origin          string
	userAgent       string
	extensionOrigin string
	resources       map[string]string
}

type previewSessionStore struct {
	mu    sync.Mutex
	items map[string]*previewSession
}

func newPreviewSessionStore() *previewSessionStore {
	return &previewSessionStore{items: make(map[string]*previewSession)}
}

func (s *previewSessionStore) put(session *previewSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(time.Now())
	s.items[session.id] = session
}

func (s *previewSessionStore) get(id string) (*previewSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.pruneLocked(now)
	session, ok := s.items[id]
	if ok {
		session.expiresAt = now.Add(previewSessionTTL)
	}
	return session, ok
}

func (s *previewSessionStore) delete(id string) {
	s.mu.Lock()
	session := s.items[id]
	delete(s.items, id)
	s.mu.Unlock()
	if session != nil {
		if transport, ok := session.client.Transport.(*http.Transport); ok {
			transport.CloseIdleConnections()
		}
	}
}

func (s *previewSessionStore) pruneLocked(now time.Time) {
	for id, session := range s.items {
		if !session.expiresAt.After(now) {
			delete(s.items, id)
			if transport, ok := session.client.Transport.(*http.Transport); ok {
				transport.CloseIdleConnections()
			}
		}
	}
}

func validatePreviewURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Hostname() == "" || parsed.User != nil {
		return nil, errors.New("invalid preview media URL")
	}
	return parsed, nil
}

func validatePreviewTarget(ctx context.Context, raw string) error {
	parsed, err := validatePreviewURL(raw)
	if err != nil {
		return err
	}
	host := parsed.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicPreviewIP(ip) {
			return errors.New("preview target is not publicly routable")
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return errors.New("preview target DNS lookup failed")
	}
	for _, entry := range ips {
		if !isPublicPreviewIP(entry.IP) {
			return errors.New("preview target resolves to a non-public address")
		}
	}
	return nil
}

func isPublicPreviewIP(ip net.IP) bool {
	return ip != nil && !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() &&
		!ip.IsLinkLocalMulticast() && !ip.IsUnspecified() && !ip.IsMulticast()
}

func (s *bridgeServer) previewSessions() *previewSessionStore {
	s.componentMu.Lock()
	defer s.componentMu.Unlock()
	if s.preview == nil {
		s.preview = newPreviewSessionStore()
	}
	return s.preview
}

func (s *bridgeServer) handlePreviewSessions(w http.ResponseWriter, r *http.Request) {
	s.allowExtension(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !s.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in previewCreateRequest
	if decodeBridgeJSON(w, r, &in) != nil {
		return
	}
	source, err := validatePreviewURL(in.URL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid media URL"})
		return
	}
	if in.Kind != "hls" && in.Kind != "mp4" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "unsupported preview media type"})
		return
	}
	extensionOrigin := r.Header.Get("Origin")
	if !strings.HasPrefix(extensionOrigin, "chrome-extension://") {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "preview must be opened by the VidOtter extension"})
		return
	}
	if err := validatePreviewTarget(r.Context(), source.String()); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.mu.Lock()
	proxy := s.config.Proxy
	s.mu.Unlock()
	transport, err := proxyHTTPTransport(proxy)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "network proxy configuration is invalid"})
		return
	}
	id, err := randomToken()
	if err != nil {
		transport.CloseIdleConnections()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "could not create preview session"})
		return
	}
	jar := newMediaHTTPSession(options{mediaCookies: in.MediaCookies})
	session := &previewSession{
		id: id, kind: in.Kind, expiresAt: time.Now().Add(previewSessionTTL),
		jar: jar, referer: in.Referer, origin: originForPreview(in.Referer),
		userAgent: in.UserAgent, extensionOrigin: extensionOrigin, resources: make(map[string]string),
	}
	session.client = &http.Client{
		Transport: transport,
		Jar:       jar.jar,
		Timeout:   0,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many media redirects")
			}
			if err := validatePreviewTarget(req.Context(), req.URL.String()); err != nil {
				return err
			}
			applyPreviewHeaders(req, session)
			return nil
		},
	}
	rootID, err := session.addResource(source.String())
	if err != nil {
		transport.CloseIdleConnections()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "could not create preview resource"})
		return
	}
	s.previewSessions().put(session)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"sessionId": id,
		"url":       fmt.Sprintf("%s/v1/preview/%s/%s", bridgeBaseURL, id, rootID),
		"expiresAt": session.expiresAt,
	})
}

func originForPreview(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func (s *previewSession) addResource(raw string) (string, error) {
	if _, err := validatePreviewURL(raw); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, existing := range s.resources {
		if existing == raw {
			return id, nil
		}
	}
	id, err := randomToken()
	if err != nil {
		return "", err
	}
	s.resources[id] = raw
	return id, nil
}

func applyPreviewHeaders(req *http.Request, session *previewSession) {
	if session.userAgent != "" {
		req.Header.Set("User-Agent", session.userAgent)
	} else {
		req.Header.Set("User-Agent", "VidOtter/"+bridgeVersion)
	}
	if session.referer != "" {
		req.Header.Set("Referer", session.referer)
	}
	if session.origin != "" {
		req.Header.Set("Origin", session.origin)
	}
	req.Header.Set("Accept", "*/*")
}

func (s *bridgeServer) handlePreviewResource(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/preview/"), "/"), "/")
	if len(parts) != 2 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	store := s.previewSessions()
	session, ok := store.get(parts[0])
	if !ok {
		http.Error(w, "preview session expired", http.StatusGone)
		return
	}
	origin := r.Header.Get("Origin")
	if origin != "" && origin != session.extensionOrigin {
		http.Error(w, "preview origin rejected", http.StatusForbidden)
		return
	}
	if origin == session.extensionOrigin {
		w.Header().Set("Access-Control-Allow-Origin", session.extensionOrigin)
		w.Header().Set("Vary", "Origin")
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS, DELETE")
	w.Header().Set("Access-Control-Allow-Headers", "Range")
	w.Header().Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodDelete {
		store.delete(parts[0])
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	session.mu.RLock()
	sourceURL := session.resources[parts[1]]
	session.mu.RUnlock()
	if sourceURL == "" {
		http.NotFound(w, r)
		return
	}
	if err := validatePreviewTarget(r.Context(), sourceURL); err != nil {
		http.Error(w, "media target rejected", http.StatusForbidden)
		return
	}
	upstream, err := http.NewRequestWithContext(r.Context(), r.Method, sourceURL, nil)
	if err != nil {
		http.Error(w, "invalid media request", http.StatusBadRequest)
		return
	}
	applyPreviewHeaders(upstream, session)
	// Byte ranges must refer to the original MP4 representation. Do not let
	// an upstream CDN transparently compress the ranged response.
	if session.kind == "mp4" {
		upstream.Header.Set("Accept-Encoding", "identity")
	}
	if value := r.Header.Get("Range"); value != "" {
		upstream.Header.Set("Range", value)
	}
	response, err := session.client.Do(upstream)
	if err != nil {
		http.Error(w, "upstream media request failed", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	copyPreviewResponseHeaders(w, response, session.kind)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		w.WriteHeader(response.StatusCode)
		return
	}
	if isPreviewPlaylist(sourceURL, response.Header.Get("Content-Type")) && r.Method == http.MethodGet {
		body, err := io.ReadAll(io.LimitReader(response.Body, previewPlaylistLimit+1))
		if err != nil || len(body) > previewPlaylistLimit {
			http.Error(w, "playlist response too large", http.StatusBadGateway)
			return
		}
		rewritten, err := rewritePreviewPlaylist(session, sourceURL, body)
		if err != nil {
			http.Error(w, "invalid HLS playlist", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Del("Content-Encoding")
		w.Header().Del("Content-Length")
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(rewritten)
		return
	}
	w.WriteHeader(response.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, response.Body)
}

func copyPreviewResponseHeaders(w http.ResponseWriter, response *http.Response, kind string) {
	for _, name := range []string{"Content-Type", "Content-Encoding", "Content-Length", "Content-Range", "Accept-Ranges", "Cache-Control", "Last-Modified", "ETag"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	if kind == "mp4" {
		contentType := strings.ToLower(strings.TrimSpace(strings.Split(w.Header().Get("Content-Type"), ";")[0]))
		switch contentType {
		case "", "application/octet-stream", "binary/octet-stream", "application/download", "application/force-download":
			w.Header().Set("Content-Type", "video/mp4")
		}
	}
}

func isPreviewPlaylist(rawURL, contentType string) bool {
	lower := strings.ToLower(contentType + " " + rawURL)
	return strings.Contains(lower, "mpegurl") || strings.Contains(lower, ".m3u8")
}

func rewritePreviewPlaylist(session *previewSession, baseURL string, body []byte) ([]byte, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			lines[i] = rewritePlaylistURIAttributes(session, base, line)
			continue
		}
		resolved, err := base.Parse(trimmed)
		if err != nil {
			return nil, err
		}
		id, err := session.addResource(resolved.String())
		if err != nil {
			return nil, err
		}
		lines[i] = fmt.Sprintf("%s/v1/preview/%s/%s", bridgeBaseURL, session.id, id)
	}
	return []byte(strings.Join(lines, "\n")), nil
}

func rewritePlaylistURIAttributes(session *previewSession, base *url.URL, line string) string {
	upper := strings.ToUpper(line)
	if !strings.HasPrefix(upper, "#EXT-X-") {
		return line
	}
	const marker = "URI="
	searchFrom := 0
	for {
		index := strings.Index(strings.ToUpper(line[searchFrom:]), marker)
		if index < 0 {
			return line
		}
		start := searchFrom + index + len(marker)
		if start >= len(line) || line[start] != '"' {
			searchFrom = start
			if searchFrom >= len(line) {
				return line
			}
			continue
		}
		valueStart := start + 1
		valueEnd := strings.IndexByte(line[valueStart:], '"')
		if valueEnd < 0 {
			return line
		}
		valueEnd += valueStart
		resolved, err := base.Parse(line[valueStart:valueEnd])
		if err != nil {
			return line
		}
		id, err := session.addResource(resolved.String())
		if err != nil {
			return line
		}
		replacement := fmt.Sprintf("%s/v1/preview/%s/%s", bridgeBaseURL, session.id, id)
		line = line[:valueStart] + replacement + line[valueEnd:]
		searchFrom = valueStart + len(replacement) + 1
		if searchFrom >= len(line) {
			return line
		}
	}
}
