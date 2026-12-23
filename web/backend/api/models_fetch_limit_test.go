package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchModelsLimitsAnswerAndHidesIt(t *testing.T) {
	const secret = "internal-secret-value"
	for provider, list := range map[string]string{
		"openai": `{"data":[{"id":"m"}]`, "nearai": `{"models":[{"modelId":"m"}]`, "ollama": `{"models":[{"name":"m"}]`,
	} {
		t.Run(provider, func(t *testing.T) {
			var answer func(io.Writer)
			sent := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answer(w) }))
			defer server.Close()
			fetch := func() ([]upstreamModel, error) {
				return fetchUpstreamModelsWithClient(context.Background(), provider, server.URL, "", server.Client())
			}

			for name, text := range map[string]string{
				"text": secret, "HTML": "<p>" + secret, "JSON": `{"key":"` + secret + `"}`, "wrong type": `{"models":"` + secret + `","data":"` + secret + `"}`,
				"list": `["` + secret + `"]`,
			} {
				answer = func(w io.Writer) { _, _ = io.WriteString(w, text) }
				if _, err := fetch(); err != nil && strings.Contains(err.Error(), secret[:8]) {
					t.Errorf("%s: the answer is in the error: %v", name, err)
				} else if err == nil && name != "JSON" {
					t.Errorf("%s: no error", name)
				}
			}

			padding := strings.Repeat(" ", 1<<20)
			big := func(megabytes int) func(io.Writer) {
				return func(w io.Writer) {
					_, _ = io.WriteString(w, list)
					for range megabytes {
						if _, err := io.WriteString(w, padding); err != nil {
							return
						}
						sent++
					}
					_, _ = io.WriteString(w, "}")
				}
			}
			answer = big(3)
			if models, err := fetch(); err != nil || len(models) != 1 {
				t.Errorf("3 MB: %v, %v", models, err)
			}
			sent = 0
			answer = big(64)
			if _, err := fetch(); err == nil {
				t.Error("64 MB: no error")
			}
			server.Close()
			if sent > 40 {
				t.Errorf("%d MB were read", sent)
			}
		})
	}
}
