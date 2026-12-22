package main

import (
	"regexp"
	"strings"
)

const hidden = "[hidden]"

const secretWords = `(?:api[_-]?key|access[_-]?key|private[_-]?key|token|secret|password|passwd|passphrase|` +
	`authorization|cookie|credentials?)`

var (
	secretName = regexp.MustCompile(`(?i)(KEY|TOKEN|SECRET|PASS|CREDENTIAL|COOKIE|AUTH)`)
	// PEM bodies span lines, so everything after the header goes.
	pemBlock   = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*`)
	authScheme = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[^\s"',]+`)
	assignment = regexp.MustCompile(`(?i)([\w-]*` + secretWords + `[\w-]*\\?["']?\s*[:=]+\s*)(\\?"[^"]*"|'[^']*'|[^\s,;&]+)`)
	urlLogin   = regexp.MustCompile(`://[^/\s@]+@`)
	knownKey   = regexp.MustCompile(`\b(?:sk|pk|rk|gsk|xai|ghp|gho|ghu|ghs|ghr|github_pat|glpat|xox[a-z]|hf|AIza|AKIA|ya29|eyJ)[-_.A-Za-z0-9]{8,}`)
	email      = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)
	longWord   = regexp.MustCompile(`[A-Za-z0-9_+=-]{32,}`)
	digit      = regexp.MustCompile(`[0-9]`)
)

// newRedactor returns a function that hides credentials and shortens lines. It
// also hides the values of environment variables whose name suggests a secret.
func newRedactor(environ []string) func(string) string {
	var values []string
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		if len(value) >= 6 && secretName.MatchString(name) {
			values = append(values, value)
		}
	}
	return func(text string) string {
		for _, value := range values {
			text = strings.ReplaceAll(text, value, hidden)
		}
		text = pemBlock.ReplaceAllString(text, hidden)
		text = authScheme.ReplaceAllString(text, "$1 "+hidden)
		text = assignment.ReplaceAllString(text, "${1}"+hidden)
		text = urlLogin.ReplaceAllString(text, "://"+hidden+"@")
		text = knownKey.ReplaceAllString(text, hidden)
		text = email.ReplaceAllString(text, hidden)
		text = longWord.ReplaceAllStringFunc(text, func(word string) string {
			// Test names are long too, and temporary folders are named after them.
			if strings.HasPrefix(word, "Test") || !digit.MatchString(word) {
				return word
			}
			return hidden
		})
		// Shorten last, so that half a key cannot slip past the rules above.
		lines := strings.Split(text, "\n")
		for i := range lines {
			lines[i] = cut(lines[i], maxLineLength)
		}
		return strings.Join(lines, "\n")
	}
}
