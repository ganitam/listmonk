// Package resend implements a Messenger that sends e-mails through the
// Resend HTTP API (https://resend.com/docs/api-reference/emails/send-email),
// as an alternative to SMTP.
package resend

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/knadh/listmonk/models"
)

const (
	// DefaultRootURL is the Resend API base URL.
	DefaultRootURL = "https://api.resend.com"

	emailsPath = "/emails"
	userAgent  = "listmonk"

	hdrCc      = "Cc"
	hdrBcc     = "Bcc"
	hdrReplyTo = "Reply-To"

	// Upper bound on any single wait between retries, including a
	// server supplied Retry-After.
	maxBackoff = 30 * time.Second
	minBackoff = 500 * time.Millisecond
)

// skipHeaders are headers that are either set by Resend itself or are
// represented by dedicated fields in the API. Passing them in the custom
// headers map would be rejected or ignored.
var skipHeaders = map[string]struct{}{
	"From":                      {},
	"To":                        {},
	"Subject":                   {},
	"Date":                      {},
	"Message-Id":                {},
	"Return-Path":               {},
	"Mime-Version":              {},
	"Content-Type":              {},
	"Content-Transfer-Encoding": {},
}

// Options represents the Resend messenger's configuration.
type Options struct {
	Name     string `json:"name"`
	APIKey   string `json:"api_key"`
	RootURL  string `json:"root_url"`
	MaxConns int    `json:"max_conns"`

	// Timeout is the timeout of a single HTTP request.
	Timeout time.Duration `json:"timeout"`

	// MaxMsgRetries is the number of times a failed send is retried (on network
	// errors, rate limiting and 5xx responses) after the first attempt.
	MaxMsgRetries int `json:"max_msg_retries"`

	// RateLimit is the max number of API requests per second. 0 disables the
	// client side limiter. Resend's default account limit is 2 requests/sec.
	RateLimit int `json:"rate_limit"`
}

// Resend is a Messenger that delivers e-mails via the Resend API.
type Resend struct {
	o   Options
	c   *http.Client
	lim *limiter

	// sleep is time.Sleep, overridable in tests.
	sleep func(time.Duration)
}

// emailRequest is the JSON payload for Resend's "send email" endpoint.
type emailRequest struct {
	From        string            `json:"from"`
	To          []string          `json:"to"`
	Cc          []string          `json:"cc,omitempty"`
	Bcc         []string          `json:"bcc,omitempty"`
	ReplyTo     []string          `json:"reply_to,omitempty"`
	Subject     string            `json:"subject"`
	HTML        string            `json:"html,omitempty"`
	Text        string            `json:"text,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Attachments []emailAttachment `json:"attachments,omitempty"`
}

type emailAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // Base64 encoded.
	ContentType string `json:"content_type,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
}

// New returns a new Resend messenger.
func New(o Options) (*Resend, error) {
	if strings.TrimSpace(o.Name) == "" {
		return nil, fmt.Errorf("resend: name is required")
	}
	if strings.TrimSpace(o.APIKey) == "" {
		return nil, fmt.Errorf("resend: api_key is required")
	}

	if o.RootURL == "" {
		o.RootURL = DefaultRootURL
	}
	o.RootURL = strings.TrimRight(o.RootURL, "/")
	if u, err := url.Parse(o.RootURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("resend: root_url must be a valid http(s) URL")
	}

	if o.MaxConns <= 0 {
		o.MaxConns = 10
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if o.MaxMsgRetries < 0 {
		o.MaxMsgRetries = 0
	}

	r := &Resend{
		o:     o,
		sleep: time.Sleep,
		c: &http.Client{
			Timeout: o.Timeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConnsPerHost:   o.MaxConns,
				MaxConnsPerHost:       o.MaxConns,
				ResponseHeaderTimeout: o.Timeout,
				IdleConnTimeout:       90 * time.Second,
			},
		},
	}
	if o.RateLimit > 0 {
		r.lim = newLimiter(o.RateLimit)
	}

	return r, nil
}

// Name returns the messenger's name.
func (r *Resend) Name() string {
	return r.o.Name
}

// Push sends a single message through the Resend API.
func (r *Resend) Push(m models.Message) error {
	if len(m.To) == 0 {
		return fmt.Errorf("resend: message has no recipients")
	}

	req := emailRequest{
		From:    m.From,
		To:      m.To,
		Subject: m.Subject,
	}

	// Resend takes HTML and plain text as separate fields. Like the SMTP
	// messenger, the body is plain text for the "plain" content type, and
	// HTML (with the optional alt body as text) otherwise.
	if m.ContentType == "plain" {
		req.Text = string(m.Body)
	} else {
		req.HTML = string(m.Body)
		req.Text = string(m.AltBody)
	}

	r.applyHeaders(&req, m)

	if len(m.Attachments) > 0 {
		req.Attachments = make([]emailAttachment, 0, len(m.Attachments))
		for _, a := range m.Attachments {
			req.Attachments = append(req.Attachments, makeAttachment(a))
		}
	}

	b, err := json.Marshal(req)
	if err != nil {
		return err
	}

	return r.send(b)
}

// Flush is a no-op, since messages are sent synchronously.
func (r *Resend) Flush() error {
	return nil
}

// Close closes idle HTTP connections.
func (r *Resend) Close() error {
	r.c.CloseIdleConnections()
	return nil
}

// applyHeaders maps the message's headers (List-Unsubscribe, X-Listmonk-*,
// custom campaign headers etc.) on to the request. Cc, Bcc and Reply-To have
// dedicated fields in the Resend API. Headers that Resend manages are dropped.
func (r *Resend) applyHeaders(req *emailRequest, m models.Message) {
	for k, v := range m.Headers {
		if len(v) == 0 {
			continue
		}
		key := textprotoCanonical(k)

		switch key {
		case hdrCc:
			req.Cc = append(req.Cc, splitAddrs(v...)...)
			continue
		case hdrBcc:
			req.Bcc = append(req.Bcc, splitAddrs(v...)...)
			continue
		case hdrReplyTo:
			req.ReplyTo = append(req.ReplyTo, splitAddrs(v...)...)
			continue
		}

		if _, skip := skipHeaders[key]; skip {
			continue
		}
		if req.Headers == nil {
			req.Headers = make(map[string]string)
		}
		// Same as the SMTP messenger, only the first value is used.
		req.Headers[k] = v[0]
	}
}

// makeAttachment converts an attachment to the Resend format. The content
// type and (for inline images) the content ID come from the MIME header
// that listmonk builds for each attachment.
func makeAttachment(a models.Attachment) emailAttachment {
	out := emailAttachment{
		Filename: a.Name,
		Content:  base64.StdEncoding.EncodeToString(a.Content),
	}

	if ct := a.Header.Get("Content-Type"); ct != "" {
		if mt, _, err := mime.ParseMediaType(ct); err == nil {
			out.ContentType = mt
		}
	}
	if a.IsInline {
		out.ContentID = strings.Trim(strings.TrimSpace(a.Header.Get("Content-Id")), "<>")
	}

	return out
}

// send POSTs the JSON payload to the Resend emails endpoint, retrying
// transient failures. A single idempotency key is reused across attempts so
// that a retry after a lost response can't deliver the message twice.
func (r *Resend) send(payload []byte) error {
	key, err := newIdempotencyKey()
	if err != nil {
		return err
	}

	var lastErr error
	for attempt := 0; attempt <= r.o.MaxMsgRetries; attempt++ {
		if r.lim != nil {
			r.lim.wait()
		}

		retryAfter, retry, err := r.doRequest(payload, key)
		if err == nil {
			return nil
		}
		lastErr = err

		if !retry || attempt == r.o.MaxMsgRetries {
			break
		}

		wait := retryAfter
		if wait <= 0 {
			wait = backoff(attempt)
		}
		if wait > maxBackoff {
			wait = maxBackoff
		}
		r.sleep(wait)
	}

	return lastErr
}

// doRequest makes a single API call. It returns the server suggested wait
// (if any), whether the failure is worth retrying, and the error.
func (r *Resend) doRequest(payload []byte, idemKey string) (time.Duration, bool, error) {
	req, err := http.NewRequest(http.MethodPost, r.o.RootURL+emailsPath, bytes.NewReader(payload))
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Authorization", "Bearer "+r.o.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Idempotency-Key", idemKey)

	resp, err := r.c.Do(req)
	if err != nil {
		// Network level failure. Safe to retry thanks to the idempotency key.
		return 0, true, fmt.Errorf("resend: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Drain the body so that the connection can be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return 0, false, nil
	}

	// Read a bounded amount of the error body.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	err = fmt.Errorf("resend: API returned %d: %s", resp.StatusCode, errMessage(body))

	// 429: rate limited. 409: a request with the same idempotency key is still
	// being processed. 5xx: transient server errors. Everything else (400,
	// 401, 403, 422 ...) is permanent for this message.
	switch {
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusConflict,
		resp.StatusCode >= 500:
		return parseRetryAfter(resp.Header.Get("Retry-After")), true, err
	}

	return 0, false, err
}

// errMessage extracts the "message" from a Resend error body, falling back
// to the raw (trimmed) body.
func errMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &e); err == nil && e.Message != "" {
		return e.Message
	}
	return strings.TrimSpace(string(body))
}

// parseRetryAfter parses a Retry-After header given as seconds or an HTTP date.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil && secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// backoff returns an exponential delay with jitter for the given attempt.
func backoff(attempt int) time.Duration {
	d := minBackoff << uint(attempt)
	if d <= 0 || d > maxBackoff {
		d = maxBackoff
	}

	// Add up to 25% jitter so that parallel workers don't retry in lockstep.
	if n, err := rand.Int(rand.Reader, big.NewInt(int64(d/4)+1)); err == nil {
		d += time.Duration(n.Int64())
	}
	return d
}

func newIdempotencyKey() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "listmonk-" + hex.EncodeToString(b), nil
}

// splitAddrs flattens header values holding one or more comma separated
// addresses into a list of addresses, keeping display names intact.
func splitAddrs(vals ...string) []string {
	var out []string
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}

		if list, err := mail.ParseAddressList(v); err == nil {
			for _, a := range list {
				out = append(out, a.String())
			}
			continue
		}

		// Not RFC 5322 parseable. Fall back to a plain comma split.
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// textprotoCanonical canonicalizes a header key (eg: "reply-to" -> "Reply-To").
func textprotoCanonical(k string) string {
	return http.CanonicalHeaderKey(strings.TrimSpace(k))
}

// limiter spaces calls at least `interval` apart, safely across goroutines.
type limiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

func newLimiter(perSecond int) *limiter {
	return &limiter{interval: time.Second / time.Duration(perSecond)}
}

// wait blocks until the caller's slot comes up.
func (l *limiter) wait() {
	l.mu.Lock()
	now := time.Now()
	if l.next.Before(now) {
		l.next = now
	}
	at := l.next
	l.next = l.next.Add(l.interval)
	l.mu.Unlock()

	if d := time.Until(at); d > 0 {
		time.Sleep(d)
	}
}
