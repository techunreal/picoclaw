package agent

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/sipeed/picoclaw/pkg/providers"
)

// What providers say when a prompt is too long, and what only sounds like it. A mistake costs
// the user the older messages of a chat, so words that can mean both are not enough.
var (
	// Limits per minute or day also talk about tokens. A shorter chat is no answer to them.
	rateLimitWords = regexp.MustCompile(`tokens?[ _]per[ _](min|hour|day)|\btpm\b|\btpd\b|rate[ _]limit`)

	// The prompt is too long, whatever else is in the text.
	promptTooLongWords = regexp.MustCompile(`context[ _]?(length|window|size)[ _]?exceeded|exceed_context_size` +
		`|maximum context length|exceeds? (the )?(available |model'?s? )?context (length|size|limit)` +
		`|(prompt|input) (is )?too long|maximum prompt length|prompt exceeds (the )?max(imum)? length` +
		`|input length|input[ _]token count|inputs?\W* tokens|message token length|(max|total) message tokens` +
		`|tokens in the (prompt|messages|input)|reduce the length of the (prompt|messages|input)`)

	// Something is wrong with how long the answer may be.
	answerLimitWords = regexp.MustCompile(`max[ _]?(completion|output|new)?[ _]?tokens|(completion|output)[ _]tokens?` +
		`|budget[ _]tokens|thinking[ _]budget`)

	contextWords = regexp.MustCompile(`context[ _](length|window|size|limit|overflow)`)

	// The length of an image is not that of the prompt.
	imageSizeWords = regexp.MustCompile(`(image|picture|photo)s?( length| width| height| size| dimension|'s )|length and width|width and (length|height)`)

	// These can mean the prompt, the answer or something else.
	vagueWords = regexp.MustCompile(`token limit|too many tokens|request too large|invalidparameter.*(length|token|too long|too large)`)

	statedLimit = regexp.MustCompile(`(?:limit|maximum|max|most|than|allowed|only)\D{0,20}(\d{4,9})\b`)
)

// isAnswerLimitError tells whether a provider refused how long the answer may be.
func isAnswerLimitError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(providers.ErrorText(err))
	_, transient := transientLLMRetryReason(err)
	return !transient && !rateLimitWords.MatchString(text) && !promptTooLongWords.MatchString(text) &&
		answerLimitWords.MatchString(text)
}

// isContextLengthError tells whether a provider refused a prompt of about this many tokens
// because it is too long. usable is the room that the settings give to a prompt.
func isContextLengthError(err error, tokens, usable int) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(providers.ErrorText(err))
	if _, transient := transientLLMRetryReason(err); transient || rateLimitWords.MatchString(text) {
		return false
	}
	switch {
	case promptTooLongWords.MatchString(text):
		return true
	case answerLimitWords.MatchString(text):
		return false
	case contextWords.MatchString(text):
		return true
	case imageSizeWords.MatchString(text):
		return false
	case vagueWords.MatchString(text):
		// The estimate can be wrong by half, and so can the size in the settings.
		if tokens*2 >= usable {
			return true
		}
		for _, match := range statedLimit.FindAllStringSubmatch(strings.ReplaceAll(text, ",", ""), -1) {
			if limit, _ := strconv.Atoi(match[1]); limit > 0 && tokens*2 >= limit {
				return true
			}
		}
	}
	return false
}
