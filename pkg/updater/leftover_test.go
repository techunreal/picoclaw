package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// Windows does not delete an open file, so the download stayed in the temporary folder.
func TestDownloadLeavesNoFileBehind(t *testing.T) {
	good := buildTestZip(t, map[string]string{"picoclaw.exe": "program"})
	for name, test := range map[string]struct {
		asset    []byte
		status   int
		checksum string // empty means the right one
		works    bool
	}{
		"success":        {asset: good, status: http.StatusOK, works: true},
		"not found":      {asset: good, status: http.StatusNotFound},
		"wrong checksum": {asset: good, status: http.StatusOK, checksum: hex.EncodeToString(make([]byte, 32))},
		"broken archive": {asset: []byte("not a ZIP"), status: http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			temp := t.TempDir()
			for _, variable := range []string{"TMP", "TEMP", "TMPDIR"} {
				t.Setenv(variable, temp)
			}
			if test.checksum == "" {
				sum := sha256.Sum256(test.asset)
				test.checksum = hex.EncodeToString(sum[:])
			}
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == testReleaseAPIPath {
					writeReleasePayload(w, testReleasePayload{TagName: "v1", Assets: []testReleaseAsset{{
						Name: "picoclaw_Windows_x86_64.zip", BrowserDownloadURL: server.URL + "/a.zip", Digest: "sha256:" + test.checksum,
					}}})
					return
				}
				w.WriteHeader(test.status)
				_, _ = w.Write(test.asset)
			}))
			defer server.Close()
			withTestHTTPClient(t, server)

			dir, err := DownloadAndExtractRelease(testReleaseAPIURL, "windows", "amd64")
			if (err == nil) != test.works {
				t.Fatalf("err = %v", err)
			}
			if dir != "" {
				_ = os.RemoveAll(dir)
			}
			entries, err := os.ReadDir(temp)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				t.Errorf("%s was left behind", entry.Name())
			}
		})
	}
}
