package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrNotRunning is returned when no app answers on the socket.
var ErrNotRunning = errors.New("Hayate is not running")

// Error is the API's refusal.
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

// NotFound tells whether err is about a download that isn't there, or an
// ID prefix that names several.
func NotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == http.StatusNotFound || e.Code == http.StatusConflict)
}

// Client talks to the app.
type Client struct {
	hc *http.Client
}

// NewClient talks to the app listening on socket.
func NewClient(socket string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &Client{hc: &http.Client{Transport: tr}}
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://hayate"+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return ErrNotRunning
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = resp.Status
		}
		return &Error{Code: resp.StatusCode, Message: e.Error}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Status is the app at a glance. It fails if the app speaks another
// version of the API.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	if err := c.do(ctx, http.MethodGet, "/v1/status", nil, &s); err != nil {
		return s, err
	}
	if s.API != API {
		return s, fmt.Errorf("Hayate %s speaks API %d, this speaks %d: update one of them", s.Version, s.API, API)
	}
	return s, nil
}

// Wait waits up to d for the app to answer.
func (c *Client) Wait(ctx context.Context, d time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	for {
		_, err := c.Status(ctx)
		if !errors.Is(err, ErrNotRunning) {
			return err
		}
		select {
		case <-ctx.Done():
			return ErrNotRunning
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Tasks lists the downloads, or those of ids (full IDs).
func (c *Client) Tasks(ctx context.Context, ids ...string) ([]Task, error) {
	q := url.Values{"id": ids}
	var out []Task
	err := c.do(ctx, http.MethodGet, "/v1/tasks?"+q.Encode(), nil, &out)
	return out, err
}

// Task describes a download, by ID or unique prefix.
func (c *Client) Task(ctx context.Context, id string) (Detail, error) {
	var d Detail
	err := c.do(ctx, http.MethodGet, "/v1/tasks/"+url.PathEscape(id), nil, &d)
	return d, err
}

// Add adds downloads.
func (c *Client) Add(ctx context.Context, req AddRequest) ([]Added, error) {
	var out []Added
	err := c.do(ctx, http.MethodPost, "/v1/tasks", req, &out)
	return out, err
}

// Pause pauses downloads, by ID, prefix or "all".
func (c *Client) Pause(ctx context.Context, ids ...string) ([]string, error) {
	return c.ids(ctx, "/v1/tasks/pause", IDsRequest{IDs: ids})
}

// Resume resumes downloads, failed ones too.
func (c *Client) Resume(ctx context.Context, ids ...string) ([]string, error) {
	return c.ids(ctx, "/v1/tasks/resume", IDsRequest{IDs: ids})
}

// Remove removes downloads, and their files when deleteFiles.
func (c *Client) Remove(ctx context.Context, deleteFiles bool, ids ...string) ([]string, error) {
	return c.ids(ctx, "/v1/tasks/remove", IDsRequest{IDs: ids, DeleteFiles: deleteFiles})
}

func (c *Client) ids(ctx context.Context, path string, req IDsRequest) ([]string, error) {
	var out IDsResult
	err := c.do(ctx, http.MethodPost, path, req, &out)
	return out.IDs, err
}

// SetOptions changes a download's choices.
func (c *Client) SetOptions(ctx context.Context, id string, p OptionsPatch) (Detail, error) {
	var d Detail
	err := c.do(ctx, http.MethodPatch, "/v1/tasks/"+url.PathEscape(id), p, &d)
	return d, err
}

// SetFiles chooses a torrent's files.
func (c *Client) SetFiles(ctx context.Context, id string, req FilesRequest) (Detail, error) {
	var d Detail
	err := c.do(ctx, http.MethodPut, "/v1/tasks/"+url.PathEscape(id)+"/files", req, &d)
	return d, err
}

// Settings reads the settings.
func (c *Client) Settings(ctx context.Context) (Settings, error) {
	var s Settings
	err := c.do(ctx, http.MethodGet, "/v1/settings", nil, &s)
	return s, err
}

// UpdateSettings changes settings and returns them all.
func (c *Client) UpdateSettings(ctx context.Context, p SettingsPatch) (Settings, error) {
	var s Settings
	err := c.do(ctx, http.MethodPatch, "/v1/settings", p, &s)
	return s, err
}

// Reprobe has the engine probe the network again.
func (c *Client) Reprobe(ctx context.Context) error {
	return c.do(ctx, http.MethodPost, "/v1/reprobe", nil, nil)
}

// Search searches the app's torrent sources.
func (c *Client) Search(ctx context.Context, query string, limit int) (SearchResults, error) {
	q := url.Values{"q": {strings.TrimSpace(query)}}
	if limit > 0 {
		q.Set("limit", fmt.Sprint(limit))
	}
	var out SearchResults
	err := c.do(ctx, http.MethodGet, "/v1/search?"+q.Encode(), nil, &out)
	return out, err
}
