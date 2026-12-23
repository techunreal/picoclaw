package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
)

const (
	// maxPDFStreamBytes limits one unpacked stream. A few KB can unpack to
	// gigabytes, and the parser keeps a whole token in memory.
	maxPDFStreamBytes = 32 << 20
	pdfTextTimeout    = 10 * time.Second
	// pdfTextPatience is the extra time for the parser to notice the timeout.
	pdfTextPatience = 2 * time.Second
	pdfTextWorkers  = 2
)

var (
	errPDFTimeout = errors.New("reading the PDF took too long")
	errPDFBusy    = errors.New("other PDF files are still being read")
)

// pdfExtractor limits what reading PDF files can cost.
//
// The library has no way to cancel. The timeout is checked between pages and at
// every drawing command, which stops normal files, also very large ones. A file that
// makes the library hang inside a single step cannot be stopped: Go cannot end a
// goroutine from outside. The request still ends in time, but the goroutine goes on
// and keeps its place and up to 10 MB of upload until it returns or the launcher is
// restarted. With both places taken, further PDF files are refused, so at most two
// such goroutines can exist. The other parts of the launcher are not affected.
type pdfExtractor struct {
	places            chan struct{}
	timeout, patience time.Duration
	work              func(data []byte, deadline time.Time) (string, bool, error)
}

func newPDFExtractor(workers int, timeout, patience time.Duration) *pdfExtractor {
	return &pdfExtractor{
		places: make(chan struct{}, workers), timeout: timeout, patience: patience, work: readPDFText,
	}
}

var pdfText = newPDFExtractor(pdfTextWorkers, pdfTextTimeout, pdfTextPatience)

// extractPDFText returns up to maxExtractedAttachmentText bytes of PDF text.
func extractPDFText(data []byte) (text string, truncated bool, err error) {
	return pdfText.extract(data)
}

func (e *pdfExtractor) extract(data []byte) (string, bool, error) {
	timer := time.NewTimer(e.timeout + e.patience)
	defer timer.Stop()
	select {
	case e.places <- struct{}{}:
	case <-timer.C:
		return "", false, errPDFBusy
	}

	type result struct {
		text      string
		truncated bool
		err       error
	}
	done := make(chan result, 1)
	work, deadline := e.work, time.Now().Add(e.timeout)
	go func() {
		defer func() { <-e.places }()
		var r result
		r.text, r.truncated, r.err = work(data, deadline)
		done <- r
	}()
	timer.Reset(e.timeout + e.patience)
	select {
	case r := <-done:
		return r.text, r.truncated, r.err
	case <-timer.C:
		return "", false, errPDFTimeout
	}
}

// errPDFStop ends the interpreter early; it is raised with panic, because the
// library offers no other way.
var errPDFStop = errors.New("stop reading the PDF")

// readPDFText reads page by page and stops at the text limit, at the deadline and at
// a page that is too large. What was read until then is returned as truncated.
func readPDFText(data []byte, deadline time.Time) (text string, truncated bool, err error) {
	var raw strings.Builder
	defer func() {
		// The parser is third-party code and panics on malformed input.
		if recovered := recover(); recovered != nil {
			text, truncated, err = "", false, fmt.Errorf("pdf parser panic: %v", recovered)
		}
	}()

	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", false, err
	}
	timedOut := false
	for number := 1; number <= reader.NumPage() && !truncated; number++ {
		if time.Now().After(deadline) {
			timedOut, truncated = true, true
			break
		}
		if truncated, err = readPDFPage(reader.Page(number), &raw, deadline); err != nil {
			return "", false, err
		}
		timedOut = truncated && time.Now().After(deadline)
	}

	text = normalizeChatAttachmentText(raw.String())
	if len(text) > maxExtractedAttachmentText {
		text = truncateChatAttachmentText(text, maxExtractedAttachmentText)
	}
	if strings.TrimSpace(text) == "" {
		if timedOut {
			return "", false, errPDFTimeout
		}
		return "", false, errNoExtractableText
	}
	return text, truncated, nil
}

// readPDFPage appends the text of a page. It follows Page.GetPlainText of the
// library, which cannot be stopped inside a page.
func readPDFPage(page pdf.Page, out *strings.Builder, deadline time.Time) (stopped bool, err error) {
	if page.V.IsNull() || page.V.Key("Contents").Kind() == pdf.Null {
		return false, nil
	}
	contents := page.V.Key("Contents")
	if !pdfStreamFits(contents, deadline) {
		return true, nil
	}
	defer func() {
		switch recovered := recover(); recovered {
		case nil:
		case errPDFStop:
			stopped = true
		default:
			err = fmt.Errorf("pdf page: %v", recovered)
		}
	}()

	fonts := map[string]*pdf.Font{}
	for _, name := range page.Fonts() {
		font := page.Font(name)
		fonts[name] = &font
	}
	var encoding pdf.TextEncoding
	show := func(text string) {
		if encoding != nil {
			text = encoding.Decode(text)
		}
		for _, char := range text { // turns invalid bytes into U+FFFD
			out.WriteRune(char)
		}
		if out.Len() > maxExtractedAttachmentText {
			panic(errPDFStop)
		}
	}
	steps := 0
	pdf.Interpret(contents, func(stack *pdf.Stack, op string) {
		if steps++; steps%256 == 0 && time.Now().After(deadline) {
			panic(errPDFStop)
		}
		args := make([]pdf.Value, stack.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stack.Pop()
		}
		last := func() pdf.Value {
			if len(args) == 0 {
				panic("bad " + op + " operator")
			}
			return args[len(args)-1]
		}
		switch op {
		case "BT":
			out.WriteString("\n")
		case "T*":
			show("\n")
		case "Tf":
			if len(args) != 2 {
				panic("bad Tf operator")
			}
			encoding = nil
			if font, ok := fonts[args[0].Name()]; ok {
				if !pdfStreamFits(font.V.Key("ToUnicode"), deadline) {
					panic(errPDFStop)
				}
				encoding = font.Encoder()
			}
		case "Tj", "'", "\"":
			show(last().RawString())
		case "TJ":
			list := last()
			for i := range list.Len() {
				if item := list.Index(i); item.Kind() == pdf.String {
					show(item.RawString())
				}
			}
		}
	})
	return false, nil
}

// pdfStreamFits unpacks a stream, or an array of streams, without keeping it and
// reports whether it is small enough to be read.
func pdfStreamFits(value pdf.Value, deadline time.Time) bool {
	streams := []pdf.Value{value}
	if value.Kind() == pdf.Array {
		streams = nil
		for i := range value.Len() {
			streams = append(streams, value.Index(i))
		}
	}
	remaining := int64(maxPDFStreamBytes)
	for _, stream := range streams {
		if stream.Kind() != pdf.Stream {
			continue
		}
		body := stream.Reader()
		for {
			n, err := io.CopyN(io.Discard, body, 1<<20)
			if remaining -= n; remaining < 0 || time.Now().After(deadline) {
				_ = body.Close()
				return false
			}
			if err != nil {
				break // the interpreter reports a damaged stream itself
			}
		}
		_ = body.Close()
	}
	return true
}
