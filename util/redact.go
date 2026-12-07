package util

import (
	"errors"
	"net/url"
)

// RedactedURL is returned by RedactURL when the input cannot be parsed.
const RedactedURL = "[redacted-url]"

// RedactURL reduces a URL to scheme://host so it can be logged without leaking
// credentials carried in the userinfo, path, query or fragment.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return RedactedURL
	}
	return u.Scheme + "://" + u.Host
}

// RedactURLError unwraps a *url.Error so that only the operation and the
// underlying error remain, dropping the request URL that net/http embeds.
func RedactURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return errors.New(urlErr.Op + ": " + urlErr.Err.Error())
	}
	return err
}
