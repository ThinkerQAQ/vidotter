package vidotter

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRewritePreviewPlaylistRewritesResourceReferences(t *testing.T) {
	session := &previewSession{
		id:        "session-token",
		resources: make(map[string]string),
	}
	input := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"audio\",URI=\"audio/index.m3u8?sig=a%2Fb\"",
		"#EXT-X-KEY:METHOD=AES-128,URI=\"../keys/key.bin?token=secret\"",
		"#EXT-X-MAP:URI=\"init.mp4\",BYTERANGE=\"720@0\"",
		"#EXTINF:6.0,",
		"segments/0001.ts?signature=abc",
	}, "\n")
	rewritten, err := rewritePreviewPlaylist(session, "https://cdn.example.test/path/master.m3u8?master=1", []byte(input))
	if err != nil {
		t.Fatal(err)
	}
	text := string(rewritten)
	for _, expected := range []string{
		"#EXTM3U",
		"#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"audio\",URI=\"http://127.0.0.1:17891/v1/preview/session-token/",
		"#EXT-X-KEY:METHOD=AES-128,URI=\"http://127.0.0.1:17891/v1/preview/session-token/",
		"#EXT-X-MAP:URI=\"http://127.0.0.1:17891/v1/preview/session-token/",
		"http://127.0.0.1:17891/v1/preview/session-token/",
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("rewritten playlist missing %q:\n%s", expected, text)
		}
	}
	if strings.Contains(text, "cdn.example.test") || strings.Contains(text, "token=secret") || strings.Contains(text, "signature=abc") {
		t.Fatalf("upstream URLs or signatures leaked into rewritten playlist:\n%s", text)
	}
	if len(session.resources) != 4 {
		t.Fatalf("expected 4 registered resources, got %d", len(session.resources))
	}
}

func TestValidatePreviewURLRejectsUnsafeSchemesAndCredentials(t *testing.T) {
	for _, raw := range []string{
		"file:///etc/passwd",
		"ftp://media.example.test/video.mp4",
		"http://user:pass@media.example.test/video.mp4",
		"http:///missing-host",
	} {
		if _, err := validatePreviewURL(raw); err == nil {
			t.Errorf("validatePreviewURL(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestIsPreviewPlaylist(t *testing.T) {
	if !isPreviewPlaylist("https://cdn.example.test/path/index.m3u8?token=1", "application/octet-stream") {
		t.Fatal("expected .m3u8 URL to be recognized")
	}
	if !isPreviewPlaylist("https://cdn.example.test/path/master", "application/vnd.apple.mpegurl") {
		t.Fatal("expected HLS content type to be recognized")
	}
	if isPreviewPlaylist("https://cdn.example.test/video.mp4", "video/mp4") {
		t.Fatal("MP4 must not be treated as a playlist")
	}
}

func TestCopyPreviewResponseHeadersPreservesEncodingAndRange(t *testing.T) {
	response := &http.Response{Header: http.Header{
		"Content-Type":     []string{"video/mp4"},
		"Content-Encoding": []string{"gzip"},
		"Content-Length":   []string{"128"},
		"Content-Range":    []string{"bytes 0-127/1024"},
		"Accept-Ranges":    []string{"bytes"},
	}}
	recorder := httptest.NewRecorder()
	copyPreviewResponseHeaders(recorder, response, "mp4")
	for name, want := range map[string]string{
		"Content-Type": "video/mp4", "Content-Encoding": "gzip",
		"Content-Length": "128", "Content-Range": "bytes 0-127/1024",
		"Accept-Ranges": "bytes",
	} {
		if got := recorder.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestCopyPreviewResponseHeadersInfersGenericMP4ContentType(t *testing.T) {
	for _, upstreamType := range []string{"", "application/octet-stream", "binary/octet-stream", "application/download"} {
		t.Run(upstreamType, func(t *testing.T) {
			response := &http.Response{Header: make(http.Header)}
			if upstreamType != "" {
				response.Header.Set("Content-Type", upstreamType)
			}
			recorder := httptest.NewRecorder()
			copyPreviewResponseHeaders(recorder, response, "mp4")
			if got := recorder.Header().Get("Content-Type"); got != "video/mp4" {
				t.Fatalf("Content-Type = %q, want video/mp4", got)
			}
		})
	}
}
