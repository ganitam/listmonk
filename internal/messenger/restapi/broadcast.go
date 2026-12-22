package restapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrUnknownOutcome is returned (wrapped) when a request that must not be
// blindly repeated may or may not have been processed by the provider, eg: a
// timeout while sending a broadcast. Callers must verify before retrying.
var ErrUnknownOutcome = errors.New("outcome unknown")

// HTTPError is a non-2xx API response.
type HTTPError struct {
	Status int
	Msg    string
}

func (e *HTTPError) Error() string { return e.Msg }

// BroadcastClient drives Resend's Segments, Contacts and Broadcasts APIs so
// that a whole campaign can be delivered as one Resend broadcast.
type BroadcastClient struct {
	m *Messenger
}

// BroadcastParams describes a broadcast to be created.
type BroadcastParams struct {
	SegmentID string
	Name      string
	From      string
	Subject   string
	HTML      string
	Text      string
	ReplyTo   []string
}

// Broadcast returns a broadcast client if this messenger's provider
// supports broadcasts (currently only Resend).
func (m *Messenger) Broadcast() (*BroadcastClient, bool) {
	if m.o.Provider != ProviderResend {
		return nil, false
	}
	return &BroadcastClient{m: m}, true
}

// call performs a JSON API request with rate limiting and retries. 429 is
// always retried (the request was not processed). Network errors and 5xx are
// retried only if retryUnsafe is true (idempotent calls); otherwise they
// return ErrUnknownOutcome.
func (c *BroadcastClient) call(method, path string, in any, idem string, retryUnsafe bool) ([]byte, error) {
	m := c.m
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = b
	}

	var lastErr error
	for attempt := 0; attempt <= m.o.MaxMsgRetries; attempt++ {
		if attempt > 0 {
			d := backoff(attempt)
			if ra, ok := lastErr.(*retryAfterErr); ok && ra.d > 0 {
				d = ra.d
			}
			m.sleep(d)
		}
		if m.lim != nil {
			m.lim.wait()
		}

		req, err := http.NewRequest(method, m.o.RootURL+path, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", userAgent)
		m.b.Auth(req.Header, m.o.APIKey)
		if idem != "" {
			req.Header.Set("Idempotency-Key", idem)
		}

		resp, err := m.c.Do(req)
		if err != nil {
			if !retryUnsafe {
				return nil, fmt.Errorf("%w: %v", ErrUnknownOutcome, err)
			}
			lastErr = &retryAfterErr{err: fmt.Errorf("resend: %v", err)}
			continue
		}
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return rb, nil
		}

		he := &HTTPError{Status: resp.StatusCode, Msg: fmt.Sprintf("resend: API returned %d: %s", resp.StatusCode, m.b.ErrMessage(rb))}
		ra := parseRetryAfter(resp.Header.Get("Retry-After"))
		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			lastErr = &retryAfterErr{err: he, d: ra}
			continue
		case resp.StatusCode >= 500:
			if !retryUnsafe {
				return nil, fmt.Errorf("%w: %v", ErrUnknownOutcome, he)
			}
			lastErr = &retryAfterErr{err: he, d: ra}
			continue
		}
		return nil, he
	}

	if ra, ok := lastErr.(*retryAfterErr); ok {
		if he, ok := ra.err.(*HTTPError); ok && he.Status == http.StatusTooManyRequests {
			return nil, he
		}
		if !retryUnsafe {
			return nil, fmt.Errorf("%w: %v", ErrUnknownOutcome, ra.err)
		}
		return nil, ra.err
	}
	return nil, lastErr
}

type retryAfterErr struct {
	err error
	d   time.Duration
}

func (e *retryAfterErr) Error() string { return e.err.Error() }

func parseID(b []byte) (string, error) {
	var r struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(b, &r); err != nil || r.ID == "" {
		return "", fmt.Errorf("resend: unexpected response: %.200s", string(b))
	}
	return r.ID, nil
}

// CreateSegment creates an empty segment and returns its ID.
func (c *BroadcastClient) CreateSegment(name string) (string, error) {
	b, err := c.call(http.MethodPost, "/segments", map[string]string{"name": name}, "", true)
	if err != nil {
		return "", err
	}
	return parseID(b)
}

// AddContact makes sure the contact exists and belongs to the segment. It is
// idempotent: existing contacts are just added to the segment.
func (c *BroadcastClient) AddContact(email, first, last, segmentID string) error {
	// "unsubscribed" is deliberately not sent: a contact that opted out at the
	// provider must stay opted out.
	in := map[string]any{
		"email":    email,
		"segments": []map[string]string{{"id": segmentID}},
	}
	if first != "" {
		in["first_name"] = first
	}
	if last != "" {
		in["last_name"] = last
	}

	_, err := c.call(http.MethodPost, "/contacts", in, "", true)
	if err == nil {
		return nil
	}

	// The contact probably exists already. Add it to the segment instead.
	var he *HTTPError
	if !errors.As(err, &he) || he.Status == 401 || he.Status == 403 || he.Status == 429 {
		return err
	}
	_, err2 := c.call(http.MethodPost, "/contacts/"+url.PathEscape(email)+"/segments/"+url.PathEscape(segmentID), nil, "", true)
	if err2 != nil {
		return fmt.Errorf("%v (and adding existing contact to segment failed: %v)", err, err2)
	}
	return nil
}

// CreateBroadcast creates a draft broadcast (never sends it) and returns its ID.
func (c *BroadcastClient) CreateBroadcast(p BroadcastParams, idem string) (string, error) {
	in := map[string]any{
		"segment_id": p.SegmentID,
		"from":       p.From,
		"subject":    p.Subject,
		"send":       false,
	}
	if p.HTML != "" {
		in["html"] = p.HTML
	}
	if p.Name != "" {
		in["name"] = p.Name
	}
	if p.Text != "" {
		in["text"] = p.Text
	}
	if len(p.ReplyTo) > 0 {
		in["reply_to"] = p.ReplyTo
	}
	b, err := c.call(http.MethodPost, "/broadcasts", in, idem, true)
	if err != nil {
		return "", err
	}
	return parseID(b)
}

// SendBroadcast sends a draft broadcast. A transient failure is reported as
// ErrUnknownOutcome and is never retried here; check BroadcastStatus.
func (c *BroadcastClient) SendBroadcast(id string) error {
	_, err := c.call(http.MethodPost, "/broadcasts/"+url.PathEscape(id)+"/send", map[string]any{}, "", false)
	return err
}

// BroadcastStatus returns the broadcast's status string, eg: draft, queued, sent.
func (c *BroadcastClient) BroadcastStatus(id string) (string, error) {
	b, err := c.call(http.MethodGet, "/broadcasts/"+url.PathEscape(id), nil, "", true)
	if err != nil {
		return "", err
	}
	var r struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", err
	}
	return strings.ToLower(r.Status), nil
}

// ExtraSyncUnsubscribes is the sender setting (Extra) that turns on the
// daily import of the provider's unsubscribed contacts.
const ExtraSyncUnsubscribes = "sync_unsubscribes"

// Extra returns a provider specific setting of the sender.
func (m *Messenger) Extra(key string) string {
	return m.o.Extra[key]
}

// ListUnsubscribed returns the e-mail addresses of all contacts that are
// unsubscribed at the provider. It only reads.
func (c *BroadcastClient) ListUnsubscribed() ([]string, error) {
	const limit = 100

	var (
		out    []string
		after  string
		cursor = map[string]bool{}
	)
	for {
		path := fmt.Sprintf("/contacts?limit=%d", limit)
		if after != "" {
			path += "&after=" + url.QueryEscape(after)
		}
		b, err := c.call(http.MethodGet, path, nil, "", true)
		if err != nil {
			return nil, err
		}

		var r struct {
			Data []struct {
				ID           string `json:"id"`
				Email        string `json:"email"`
				Unsubscribed bool   `json:"unsubscribed"`
			} `json:"data"`
		}
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("resend: unexpected response: %w", err)
		}
		for _, d := range r.Data {
			if d.Unsubscribed && d.Email != "" {
				out = append(out, d.Email)
			}
		}

		// A short page is the last one. The cursor check stops a provider
		// that ignores "after" from looping forever.
		if len(r.Data) < limit {
			return out, nil
		}
		after = r.Data[len(r.Data)-1].ID
		if after == "" || cursor[after] {
			return nil, fmt.Errorf("resend: contact list pagination did not advance")
		}
		cursor[after] = true
	}
}
