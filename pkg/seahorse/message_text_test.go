package seahorse

import (
	"strings"
	"testing"
)

func TestMediaNoteHasNoData(t *testing.T) {
	for uri, want := range map[string]string{
		"data:image/png;base64," + strings.Repeat("QUJD", 1000): "[image: image/png, 2 KB]",
		"data:audio/wav;BASE64,QUI=":                            "[audio: audio/wav, 2 bytes]",
		"data:,hello":                                           "[media: 5 bytes]",
		"DATA:image/gif;base64":                                 "[media]",
		"media://abc":                                           "[media]",
		"":                                                      "[media]",
	} {
		if got := mediaNote(MessagePart{Type: "media", MediaURI: uri}); got != want {
			t.Errorf("%.40s: note = %q, want %q", uri, got, want)
		}
	}
	large := "data:image/jpeg;base64," + strings.Repeat("A", 4*1024*1024)
	if got := mediaNote(MessagePart{Type: "media", MediaURI: large}); got != "[image: image/jpeg, 3.0 MB]" {
		t.Errorf("note = %q", got)
	}
}
