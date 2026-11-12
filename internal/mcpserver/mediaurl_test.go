package mcpserver

import "testing"

func TestMediaURLEscapesSegmentsUnderStoreDir(t *testing.T) {
	s := &Server{storeDir: "/data", mediaBaseURL: "https://mcp.example.com/whatsapp/media"}
	got := s.mediaURL("/data/27623413410@s.whatsapp.net/ABC_audio 1.ogg")
	want := "https://mcp.example.com/whatsapp/media/27623413410@s.whatsapp.net/ABC_audio%201.ogg"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestMediaURLEmptyWhenUnconfiguredOrOutsideStore(t *testing.T) {
	if got := (&Server{}).mediaURL("/data/x/y"); got != "" {
		t.Fatalf("unconfigured: got %q", got)
	}
	s := &Server{storeDir: "/data", mediaBaseURL: "https://m"}
	if got := s.mediaURL("/etc/passwd"); got != "" {
		t.Fatalf("outside store: got %q", got)
	}
}
