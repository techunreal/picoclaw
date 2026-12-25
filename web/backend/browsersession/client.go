package browsersession

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxNameLength is how many characters the name of a browser can have.
const MaxNameLength = 40

// ErrNameTooLong is returned by CleanName.
var ErrNameTooLong = fmt.Errorf("a name can have up to %d characters", MaxNameLength)

var errBadName = errors.New("this name has characters that cannot be shown")

// Client describes the browser that sent a request.
type Client struct {
	Browser string
	System  string
	// Device is "computer", "phone" or "tablet".
	Device string
	IP     string
	// ThisComputer is true when the request came directly from the computer that runs
	// PicoClaw.
	ThisComputer bool
	languages    string
}

// NewClient reads the kind of browser from its request.
func NewClient(r *http.Request, ip string, thisComputer bool) Client {
	client := describe(r.UserAgent())
	client.IP = ip
	client.ThisComputer = thisComputer
	client.languages = r.Header.Get("Accept-Language")
	return client
}

func (c Client) fingerprint() string {
	return strings.Join([]string{c.Browser, c.System, c.Device, c.IP, c.languages}, "\n")
}

// describe only returns words from these lists, never text that the browser sent.
func describe(agent string) Client {
	client := Client{Browser: "Unknown browser", System: "Unknown system", Device: "computer"}
	for _, known := range []struct{ sign, name string }{
		// Most browsers also claim to be Chrome and Safari, so these come last.
		{"Edg/", "Edge"},
		{"EdgA/", "Edge"},
		{"EdgiOS/", "Edge"},
		{"OPR/", "Opera"},
		{"SamsungBrowser/", "Samsung Internet"},
		{"Firefox/", "Firefox"},
		{"FxiOS/", "Firefox"},
		{"CriOS/", "Chrome"},
		{"Chrome/", "Chrome"},
		{"Safari/", "Safari"},
	} {
		if strings.Contains(agent, known.sign) {
			client.Browser = known.name
			break
		}
	}
	for _, known := range []struct{ sign, name, device string }{
		{"iPhone", "iPhone", "phone"},
		{"iPad", "iPad", "tablet"},
		{"Android", "Android", "tablet"},
		{"Windows", "Windows", "computer"},
		{"Macintosh", "macOS", "computer"},
		{"CrOS", "ChromeOS", "computer"},
		{"Linux", "Linux", "computer"},
	} {
		if strings.Contains(agent, known.sign) {
			client.System, client.Device = known.name, known.device
			break
		}
	}
	if client.System == "Android" && strings.Contains(agent, "Mobile") {
		client.Device = "phone"
	}
	return client
}

// CleanName makes one line of plain text of what the user typed.
func CleanName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", errBadName
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, name)
	name = strings.Join(strings.Fields(name), " ")
	if utf8.RuneCountInString(name) > MaxNameLength {
		return "", ErrNameTooLong
	}
	return name, nil
}
