package api

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// uploadBody is a multipart body with one file of the given size. It is streamed, so
// the test shows how much the server reads.
type uploadBody struct {
	io.Reader
	read int64
}

func (b *uploadBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += int64(n)
	return n, err
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func bigUpload(t *testing.T, field string, size int64) (*uploadBody, string) {
	t.Helper()
	var head bytes.Buffer
	writer := multipart.NewWriter(&head)
	if _, err := writer.CreateFormFile(field, "big.zip"); err != nil {
		t.Fatal(err)
	}
	tail := "\r\n--" + writer.Boundary() + "--\r\n"
	return &uploadBody{Reader: io.MultiReader(&head, io.LimitReader(zeros{}, size), bytes.NewBufferString(tail))},
		writer.FormDataContentType()
}

func TestUploadsAreLimited(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)
	for name, test := range map[string]struct {
		path, field string
		size, most  int64
	}{
		"profile preview": {"/api/agents/import/inspect", "zip", 60 << 20, 26 << 20},
		"profile import":  {"/api/agents/import", "zip", 60 << 20, 26 << 20},
		"profile, a bit":  {"/api/agents/import", "zip", 21 << 20, 26 << 20},
		"profile file":    {"/api/agents/import", "files", 6 << 20, 26 << 20},
		"skill":           {"/api/skills/import", "file", 60 << 20, 3 << 20},
		"skill, a bit":    {"/api/skills/import", "file", 1<<20 + 1, 3 << 20},
		"agent bundle":    {"/api/agents/import-bundle/inspect", "file", 150 << 20, 111 << 20},
	} {
		t.Run(name, func(t *testing.T) {
			body, contentType := bigUpload(t, test.field, test.size)
			req := httptest.NewRequest(http.MethodPost, test.path, body)
			req.Header.Set("Content-Type", contentType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Errorf("status %d, body %.200s", rec.Code, rec.Body.String())
			}
			if body.read > test.most {
				t.Errorf("%d MB were read, at most %d MB expected", body.read>>20, test.most>>20)
			}
		})
	}
}

// A slow upload must not stop every other change of the settings.
func TestProfileUploadDoesNotHoldConfigLock(t *testing.T) {
	configPath, _ := bundleTestEnv(t)
	h := NewHandler(configPath)
	reading := make(chan struct{})
	release := make(chan struct{})
	body, contentType := bigUpload(t, "zip", 10)
	first := true
	req := httptest.NewRequest(http.MethodPost, "/api/agents/import", readerFunc(func(p []byte) (int, error) {
		if first {
			first = false
			close(reading)
			<-release
		}
		return body.Read(p)
	}))
	req.Header.Set("Content-Type", contentType)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.handleImportAgentProfile(httptest.NewRecorder(), req)
	}()
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("the upload was not read")
	}
	if h.configMu.TryLock() {
		h.configMu.Unlock()
	} else {
		t.Error("the config is locked while the upload is read")
	}
	close(release)
	<-done
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
