package wabridge

import "testing"

func TestExtractDirectPathKeepsSignedQuery(t *testing.T) {
	url := "https://mmg.whatsapp.net/v/t62.7117-24/abc.enc?ccb=11-4&oh=01_sig&oe=68F0&_nc_sid=5e03e0"
	want := "/v/t62.7117-24/abc.enc?ccb=11-4&oh=01_sig&oe=68F0&_nc_sid=5e03e0"
	if got := extractDirectPathFromURL(url); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestExtractDirectPathWithoutQueryEndsWithQuestionMark(t *testing.T) {
	if got := extractDirectPathFromURL("https://mmg.whatsapp.net/v/abc.enc"); got != "/v/abc.enc?" {
		t.Fatalf("got %q", got)
	}
}
