package api

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ledongthuc/pdf"
)

// contentPDF builds a PDF with one page per content stream. packed streams are
// compressed, so a small file can hold a lot.
func contentPDF(packed bool, contents ...string) []byte {
	var objects []string
	kids := make([]string, 0, len(contents))
	for i := range contents {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+2*i))
	}
	objects = append(objects, "<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(contents)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	for i, content := range contents {
		filter := ""
		if packed {
			var buf bytes.Buffer
			writer := zlib.NewWriter(&buf)
			_, _ = io.WriteString(writer, content)
			_ = writer.Close()
			content, filter = buf.String(), " /Filter /FlateDecode"
		}
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /Contents %d 0 R /Resources << /Font << /F1 3 0 R >> >> >>", 5+2*i),
			fmt.Sprintf("<< /Length %d%s >>\nstream\n%s\nendstream", len(content), filter, content))
	}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, object := range objects {
		offsets[i] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	start := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)
	return buf.Bytes()
}

func textPage(text string) string { return "BT /F1 12 Tf (" + text + ") Tj ET" }

func allocatedMB(work func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	work()
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) >> 20
}

func TestExtractPDFTextStopsAtLimit(t *testing.T) {
	page := textPage(strings.Repeat("word ", 2000)) // 10 KB
	pages := make([]string, 3000)
	for i := range pages {
		pages[i] = page
	}
	for name, data := range map[string][]byte{
		"many pages":    contentPDF(true, pages...),
		"one long page": contentPDF(true, strings.Repeat(page+"\n", 2000)),
	} {
		t.Run(name, func(t *testing.T) {
			var text string
			var truncated bool
			var err error
			used := allocatedMB(func() { text, truncated, err = extractPDFText(data) })
			if err != nil || !truncated || len(text) == 0 || len(text) > maxExtractedAttachmentText {
				t.Fatalf("%d bytes, truncated %v, error %v", len(text), truncated, err)
			}
			if used > 200 {
				t.Errorf("%d MB were allocated for 64 KB of text", used)
			}
		})
	}
}

// One token of a small file can unpack to a size that does not fit into memory.
func TestExtractPDFTextLimitsUnpackedPage(t *testing.T) {
	data := contentPDF(true, textPage("first page"), "BT /F1 12 Tf ("+strings.Repeat("a", 200<<20)+") Tj ET")
	var text string
	var truncated bool
	var err error
	used := allocatedMB(func() { text, truncated, err = extractPDFText(data) })
	if used > 100 {
		t.Errorf("%d MB were allocated for a file of %d KB", used, len(data)>>10)
	}
	if err != nil || !truncated || strings.TrimSpace(text) != "first page" {
		t.Errorf("text %.40q, truncated %v, error %v", text, truncated, err)
	}
}

func TestPDFExtractionTimeout(t *testing.T) {
	// The parser reacts: what was read so far is used.
	slow := contentPDF(true, textPage("first page"), strings.Repeat("0 0 m\n", 5_000_000))
	const patience = 30 * time.Second
	for timeout := 300 * time.Millisecond; ; timeout *= 2 {
		started := time.Now()
		text, truncated, err := newPDFExtractor(1, timeout, patience).extract(slow)
		if errors.Is(err, errPDFTimeout) && timeout < patience {
			continue // this computer is too busy to read even the first page in that time
		}
		if err != nil || !truncated || strings.TrimSpace(text) != "first page" {
			t.Errorf("text %.40q, truncated %v, error %v", text, truncated, err)
		}
		if took := time.Since(started); took > timeout+patience {
			t.Errorf("it took %s", took)
		}
		break
	}

	// The parser does not react: the request ends, and the place stays taken until
	// the parser returns, so stuck files cannot pile up.
	extractor := newPDFExtractor(1, 20*time.Millisecond, 20*time.Millisecond)
	release := make(chan struct{})
	extractor.work = func([]byte, time.Time) (string, bool, error) {
		<-release
		return "late", false, nil
	}
	if _, _, err := extractor.extract(nil); !errors.Is(err, errPDFTimeout) {
		t.Errorf("stuck parser: %v", err)
	}
	if _, _, err := extractor.extract(nil); !errors.Is(err, errPDFBusy) {
		t.Errorf("a second file while the first is stuck: %v", err)
	}
	close(release)
	extractor.patience = time.Minute
	if text, _, err := extractor.extract(nil); err != nil || text != "late" {
		t.Errorf("after the parser returned: %q, %v", text, err)
	}
}

func TestPDFErrorsReachTheUser(t *testing.T) {
	mux := newChatAttachmentMux(t, setupChatAttachmentTestEnv(t))
	original := pdfText
	defer func() { pdfText = original }()
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		errPDFTimeout: {http.StatusUnprocessableEntity, "pdf_timeout"},
		errPDFBusy:    {http.StatusServiceUnavailable, "pdf_busy"},
	} {
		pdfText = newPDFExtractor(1, time.Minute, time.Minute)
		pdfText.work = func([]byte, time.Time) (string, bool, error) { return "", false, err }
		assertChatAttachmentError(t, doChatAttachmentUpload(t, mux, "a.pdf", buildTestPDF("x")), want.status, want.code)
	}
}

// The text is the same as with the library function that was used before.
func TestExtractPDFTextMatchesLibrary(t *testing.T) {
	files := map[string][]byte{
		"built": contentPDF(true, textPage("Hello"), "BT /F1 9 Tf [(A) -20 (B)] TJ T* (C) ' ET", ""),
		"plain": buildTestPDF("Hello PDF"),
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", "go")
	if dir, err := exec.Command(goTool, "list", "-m", "-f", "{{.Dir}}", "github.com/ledongthuc/pdf").Output(); err == nil {
		found, _ := filepath.Glob(filepath.Join(strings.TrimSpace(string(dir)), "testdata", "*.pdf"))
		for _, path := range found {
			if data, err := os.ReadFile(path); err == nil {
				files[filepath.Base(path)] = data
			}
		}
	}
	for name, data := range files {
		reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			continue
		}
		plain, err := reader.GetPlainText()
		if err != nil {
			continue
		}
		raw, _ := io.ReadAll(plain)
		want := normalizeChatAttachmentText(string(raw))
		got, _, err := extractPDFText(data)
		if strings.TrimSpace(want) == "" {
			if !errors.Is(err, errNoExtractableText) {
				t.Errorf("%s: error = %v", name, err)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("%s: got %.80q (%v), want %.80q", name, got, err, want)
		}
	}
}
