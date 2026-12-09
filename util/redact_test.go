package util

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestRedactURL(t *testing.T) {
	tests := map[string]string{
		"https://hooks.example.com/services/T0/B0/SECRET?token=abc#frag": "https://hooks.example.com",
		"https://user:pass@host.io:8443/hook":                             "https://host.io:8443",
		"http://127.0.0.1:1/hook?token=supersecret":                       "http://127.0.0.1:1",
		"not a url": RedactedURL,
		"":          RedactedURL,
		"://bad":    RedactedURL,
	}
	for in, want := range tests {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactURLError(t *testing.T) {
	_, err := http.Get("http://127.0.0.1:1/hook?token=supersecret")
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "supersecret") {
		t.Fatal("precondition: original error should contain the secret")
	}
	if got := RedactURLError(err).Error(); strings.Contains(got, "supersecret") || strings.Contains(got, "/hook") {
		t.Errorf("redacted error still leaks URL: %q", got)
	}

	plain := errors.New("boom")
	if RedactURLError(plain) != plain {
		t.Error("non-url errors must pass through")
	}
}
