package httpdl

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// Meta is what the first response said about the file.
type Meta struct {
	Size   int64 // -1 when unknown
	Ranges bool  // the server answers Range requests
	// ETag is a strong entity tag, LastModified the date; either validates
	// a resume (If-Range).
	ETag         string
	LastModified string
	Name         string
	Type         string
}

// Validator is what If-Range sends: a strong ETag, else the date.
func (m Meta) Validator() string {
	if m.ETag != "" {
		return m.ETag
	}
	return m.LastModified
}

// Same tells whether two responses are of the same file, as seen from two
// paths: same size, and the same validator where both have one.
func (m Meta) Same(o Meta) bool {
	if m.Size != o.Size || m.Size < 0 {
		return false
	}
	if m.ETag != "" && o.ETag != "" {
		return m.ETag == o.ETag
	}
	if m.LastModified != "" && o.LastModified != "" {
		return m.LastModified == o.LastModified
	}
	return false
}

// ErrNotRange is a server answering a range request with the whole file.
var ErrNotRange = errors.New("server ignored the range")

// classify reads the answer to the first request (Range: bytes=0-).
func classify(resp *http.Response) (Meta, error) {
	m := Meta{Size: -1, Type: resp.Header.Get("Content-Type")}
	switch resp.StatusCode {
	case http.StatusPartialContent:
		start, _, total, err := parseContentRange(resp.Header.Get("Content-Range"))
		if err != nil || start != 0 {
			return m, fmt.Errorf("bad Content-Range %q", resp.Header.Get("Content-Range"))
		}
		m.Size, m.Ranges = total, total > 0
	case http.StatusOK:
		m.Size = resp.ContentLength
	default:
		return m, statusError(resp)
	}
	if et := resp.Header.Get("ETag"); et != "" && !strings.HasPrefix(et, "W/") {
		m.ETag = et
	}
	m.LastModified = resp.Header.Get("Last-Modified")
	m.Name = filename(resp)
	return m, nil
}

// StatusError is an HTTP status that ended a request.
type StatusError struct {
	Code   int
	Status string
	// RetryAfter is how long the server asked us to wait, if it did.
	RetryAfter time.Duration
}

func statusError(resp *http.Response) *StatusError {
	e := &StatusError{Code: resp.StatusCode, Status: resp.Status}
	if v := resp.Header.Get("Retry-After"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			e.RetryAfter = time.Duration(n) * time.Second
		} else if at, err := http.ParseTime(v); err == nil {
			e.RetryAfter = time.Until(at)
		}
		e.RetryAfter = min(max(e.RetryAfter, 0), 5*time.Minute)
	}
	return e
}

func (e *StatusError) Error() string { return "HTTP " + e.Status }

// Fatal tells whether retrying won't help.
func (e *StatusError) Fatal() bool {
	switch e.Code {
	case 400, 401, 404, 405, 410, 416, 451:
		return true
	}
	return false
}

// parseContentRange reads "bytes a-b/total" (total -1 for "*").
func parseContentRange(v string) (start, end, total int64, err error) {
	v, ok := strings.CutPrefix(strings.TrimSpace(v), "bytes ")
	if !ok {
		return 0, 0, 0, errors.New("not bytes")
	}
	rng, tot, ok := strings.Cut(v, "/")
	if !ok {
		return 0, 0, 0, errors.New("no total")
	}
	a, b, ok := strings.Cut(rng, "-")
	if !ok {
		return 0, 0, 0, errors.New("no range")
	}
	if start, err = strconv.ParseInt(a, 10, 64); err != nil {
		return
	}
	if end, err = strconv.ParseInt(b, 10, 64); err != nil {
		return
	}
	total = -1
	if tot != "*" {
		total, err = strconv.ParseInt(tot, 10, 64)
	}
	return
}

// filename takes the name from Content-Disposition, else the URL's path.
func filename(resp *http.Response) string {
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil && params["filename"] != "" {
			return Sanitize(params["filename"])
		}
	}
	u := resp.Request.URL
	return NameFromURL(u)
}

// NameFromURL is the last element of the URL's path, or "download".
func NameFromURL(u *url.URL) string {
	base := path.Base(u.Path)
	if s, err := url.PathUnescape(base); err == nil {
		base = s
	}
	if base == "/" || base == "." || base == "" {
		return "download"
	}
	return Sanitize(base)
}

// Sanitize makes a name safe for a file in a folder.
func Sanitize(n string) string {
	n = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == ':' || r == '\\' || r < 32:
			return '_'
		}
		return r
	}, strings.TrimSpace(n))
	n = strings.TrimLeft(n, ".")
	if len(n) > 240 {
		n = n[:240]
	}
	if n == "" {
		return "download"
	}
	return n
}
