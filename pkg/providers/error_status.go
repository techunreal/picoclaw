package providers

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/openai/openai-go/v3"

	"github.com/sipeed/picoclaw/pkg/providers/common"
)

// errorStatus returns the status that an error has as a number of its own, or 0. The numbers
// in its text can be anything.
func errorStatus(err error) int {
	var httpErr *common.HTTPError
	if errors.As(err, &httpErr) && httpErr != nil {
		return httpErr.Status()
	}
	var anthropicErr *anthropic.Error
	if errors.As(err, &anthropicErr) && anthropicErr != nil {
		return anthropicErr.StatusCode
	}
	var openaiErr *openai.Error
	if errors.As(err, &openaiErr) && openaiErr != nil {
		return openaiErr.StatusCode
	}
	var other interface{ HTTPStatusCode() int } // such as the errors of AWS
	if errors.As(err, &other) {
		return other.HTTPStatusCode()
	}
	return 0
}

// writtenStatuses find a number that is written as a status. Texts are in small letters.
var writtenStatuses = []*regexp.Regexp{
	regexp.MustCompile(`status(?:[ _]?code)?["']?[\s:=(]*["']?(\d{3})\b`),
	regexp.MustCompile(`https?(?:/\d(?:\.\d)?)?[\s:_-]*(?:error|response|code)?[\s:=(]*(\d{3})\b`),
	regexp.MustCompile(`\b(?:error|errno|err|code)(?:[ _]?code)?["']?[\s:=(#_-]*["']?([3-5]\d{2})\b`),
	regexp.MustCompile(`\b(?:returned|returns|responded with|answered with|failed with)(?: an?)?[\s:]+([3-5]\d{2})\b`),
	regexp.MustCompile(`[(\[]([3-5]\d{2})[)\]]`),
	// The libraries of OpenAI and Anthropic: POST "https://...": 529 {"type":"error"}
	regexp.MustCompile(`": ([3-5]\d{2})(?:\s|$)`),
	regexp.MustCompile(`^\s*([3-5]\d{2})\b`),
}

var (
	bareNumber = regexp.MustCompile(`\b[3-5]\d{2}\b`)
	// An amount has one of these before it or after it.
	beforeAmount = regexp.MustCompile(`(?:\b(?:limits?|used|max(?:imum)?|min(?:imum)?|requested|remaining|current|than|` +
		`least|most|exceeds?|exceeded|over|under|above|below|up to|of|or)|[<>]=?|\d[.,])["']?[\s:=]*$`)
	afterAmount = regexp.MustCompile(`^(?:[.,]\d|\s*(?:%|/|of \d|(?:[a-z]+ )?(?:tokens|requests|messages|images|characters|chars|` +
		`bytes|words|items|files|tools|pages|pixels|px|[kmg]b|ms|sec|seconds|minutes|hours|rpm|tpm|rpd|tpd)\b))`)
)

// isAmount reports whether the number at msg[start:end] counts something. It looks at the words
// around it only, because a message can have a million letters.
func isAmount(msg string, start, end int) bool {
	const around = 40
	return beforeAmount.MatchString(msg[max(start-around, 0):start]) ||
		afterAmount.MatchString(msg[end:min(end+around, len(msg))])
}

// bothEnds leaves out the middle of a very long text. A server that repeats the request has it
// there, and its numbers say nothing about the error.
func bothEnds(msg string) string {
	const end = 10_000
	if len(msg) <= 2*end {
		return msg
	}
	return msg[:end] + " ... " + msg[len(msg)-end:]
}

// extractHTTPStatus returns the status that is written in a text, or 0: "status: 429",
// "HTTP 503", "error 429", "code: 500", "(429)", "502 Bad Gateway".
func extractHTTPStatus(msg string) int {
	msg = bothEnds(msg)
	for _, pattern := range writtenStatuses {
		for _, at := range pattern.FindAllStringSubmatchIndex(msg, -1) {
			if !isAmount(msg, at[2], at[3]) {
				return parseDigits(msg[at[2]:at[3]])
			}
		}
	}
	for _, at := range bareNumber.FindAllStringIndex(msg, -1) {
		status, _ := strconv.Atoi(msg[at[0]:at[1]])
		if text := strings.ToLower(http.StatusText(status)); text != "" &&
			strings.HasPrefix(strings.TrimLeft(msg[at[1]:min(at[1]+60, len(msg))], " :-"), text) {
			return status
		}
	}
	return 0
}

// guessHTTPStatus is for a text that says nothing else about the error. A number that could be
// a status and counts nothing is more likely one than not.
func guessHTTPStatus(msg string) int {
	msg = bothEnds(msg)
	for _, at := range bareNumber.FindAllStringIndex(msg, -1) {
		status := parseDigits(msg[at[0]:at[1]])
		if classifyByStatus(status) != "" && !isAmount(msg, at[0], at[1]) {
			return status
		}
	}
	return 0
}
