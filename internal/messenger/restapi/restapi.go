// Package restapi implements a Messenger that sends e-mails through HTTP REST
// APIs of transactional e-mail services (Resend and others), as an alternative
// to SMTP. The provider specific parts (payload format, authentication, batch
// support) live in a Backend; everything else (HTTP client, retries,
// idempotency, rate limiting, batching) is shared.
package restapi

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/knadh/listmonk/models"
)

const (
	userAgent = "listmonk"

	// Upper bound on any single wait between retries, including a
	// server supplied Retry-After.
	maxBackoff = 30 * time.Second
	minBackoff = 500 * time.Millisecond

	// How long a partially filled batch waits for more messages.
	defaultLinger = 250 * time.Millisecond
)

// Options represents the configuration of a REST API messenger.
type Options struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	APIKey   string `json:"api_key"`
	RootURL  string `json:"root_url"`
	MaxConns int    `json:"max_conns"`

	// Timeout is the timeout of a single HTTP request.
	Timeout time.Duration `json:"timeout"`

	// MaxMsgRetries is the number of times a failed send is retried (on network
	// errors, rate limiting and 5xx responses) after the first attempt.
	MaxMsgRetries int `json:"max_msg_retries"`

	// RateLimit is the max number of API requests per second. 0 disables the
	// client side limiter.
	RateLimit int `json:"rate_limit"`

	// BatchSize is the max number of messages sent in one API request, for
	// providers that support batches. 0 or 1 disables batching.
	BatchSize int `json:"batch_size"`

	// Extra holds provider specific settings (eg: region, account IDs).
	Extra map[string]string `json:"extra"`
}

// Request is a single POST to the provider's API. ContentType defaults to
// application/json.
type Request struct {
	Path        string
	Body        []byte
	ContentType string
	Header      map[string]string
}

// ResponseChecker is implemented by backends whose APIs report failures in a
// 2xx response body (eg: Postal). A non-nil error fails the request
// permanently.
type ResponseChecker interface {
	CheckResponse(body []byte) error
}

// Signer is implemented by backends that sign the whole request (method,
// URL, headers and body), eg: Oracle Cloud. It is called after all headers
// are set, once per attempt.
type Signer interface {
	Sign(req *http.Request, body []byte) error
}

// Backend is implemented by every supported provider.
type Backend interface {
	// DefaultRootURL is the API base URL used when none is configured.
	DefaultRootURL() string

	// Auth sets the authentication (and any other static) headers.
	Auth(h http.Header, apiKey string)

	// IdempotencyHeader returns the name of the request header that makes
	// retries safe, or "" if the provider has none.
	IdempotencyHeader() string

	// Single builds the request that sends one message.
	Single(m models.Message) (Request, error)

	// MaxBatch is the largest number of messages Batch accepts. 0 if the
	// provider has no batch endpoint.
	MaxBatch() int

	// CanBatch reports whether the message can be part of a batch.
	CanBatch(m models.Message) bool

	// Batch builds the request that sends several messages at once.
	Batch(ms []models.Message) (Request, error)

	// ErrMessage extracts a human readable message from an error response body.
	ErrMessage(body []byte) string
}

// Factory creates a Backend from the options.
type Factory func(o Options) (Backend, error)

var (
	regMu    sync.RWMutex
	registry = map[string]Factory{}
	extras   = map[string][]string{}
)

// Register makes a provider available under the given name. requiredExtra
// lists the Options.Extra keys the provider needs.
func Register(name string, f Factory, requiredExtra ...string) {
	regMu.Lock()
	registry[name] = f
	extras[name] = requiredExtra
	regMu.Unlock()
}

// RequiredExtra returns the Extra settings the provider requires.
func RequiredExtra(provider string) []string {
	regMu.RLock()
	defer regMu.RUnlock()
	return extras[provider]
}

// Providers returns the names of all registered providers, sorted.
func Providers() []string {
	regMu.RLock()
	defer regMu.RUnlock()

	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Check reports whether the options can create a working messenger (the
// provider is known, required settings and the key are valid). It makes no
// network calls.
func Check(o Options) error {
	_, err := New(o)
	return err
}

// Messenger is a manager.Messenger that delivers e-mails via a REST API.
type Messenger struct {
	o   Options
	b   Backend
	c   *http.Client
	lim *limiter

	batch *batcher

	// sleep is time.Sleep, overridable in tests.
	sleep func(time.Duration)
}

// apiError is a failed API call. permanent errors will not succeed on retry.
type apiError struct {
	msg       string
	permanent bool
}

func (e *apiError) Error() string { return e.msg }

// New returns a new REST API messenger.
func New(o Options) (*Messenger, error) {
	if strings.TrimSpace(o.Name) == "" {
		return nil, fmt.Errorf("restapi: name is required")
	}
	if o.Provider == "" {
		o.Provider = "resend"
	}

	regMu.RLock()
	f, ok := registry[o.Provider]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("restapi: unknown provider '%s'", o.Provider)
	}

	if strings.TrimSpace(o.APIKey) == "" {
		return nil, fmt.Errorf("%s: api_key is required", o.Provider)
	}

	b, err := f(o)
	if err != nil {
		return nil, err
	}

	if o.RootURL == "" {
		o.RootURL = b.DefaultRootURL()
	}
	o.RootURL = strings.TrimRight(o.RootURL, "/")
	if u, err := url.Parse(o.RootURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%s: root_url must be a valid http(s) URL", o.Provider)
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
	if o.BatchSize < 0 {
		o.BatchSize = 0
	}

	m := &Messenger{
		o:     o,
		b:     b,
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
		m.lim = newLimiter(o.RateLimit)
	}

	// Batching is on only if the provider supports it and a size is set.
	size := o.BatchSize
	if mb := b.MaxBatch(); mb == 0 {
		size = 0
	} else if size > mb {
		size = mb
	}
	if size > 1 {
		m.batch = &batcher{m: m, size: size, linger: defaultLinger}
	}

	return m, nil
}

// Name returns the messenger's name.
func (m *Messenger) Name() string {
	return m.o.Name
}

// Push sends a message. With batching enabled, the call blocks until the
// batch holding the message has been sent and returns the result for this
// message, so that the manager's error accounting stays accurate. For this to
// pay off, the app's concurrency should be at least the batch size.
func (m *Messenger) Push(msg models.Message) error {
	if len(msg.To) == 0 {
		return fmt.Errorf("%s: message has no recipients", m.o.Provider)
	}

	if m.batch != nil && m.b.CanBatch(msg) {
		return m.batch.add(msg)
	}

	return m.sendOne(msg)
}

// Flush sends any partially filled batch right away.
func (m *Messenger) Flush() error {
	if m.batch != nil {
		m.batch.flushPending()
	}
	return nil
}

// Close flushes pending messages and closes idle HTTP connections.
func (m *Messenger) Close() error {
	_ = m.Flush()
	m.c.CloseIdleConnections()
	return nil
}

func (m *Messenger) sendOne(msg models.Message) error {
	req, err := m.b.Single(msg)
	if err != nil {
		return err
	}
	return m.send(req)
}

// send POSTs the request, retrying transient failures. A single idempotency
// key is reused across attempts so that a retry after a lost response can't
// deliver the message twice.
func (m *Messenger) send(req Request) error {
	var key string
	if m.b.IdempotencyHeader() != "" {
		var err error
		if key, err = newIdempotencyKey(); err != nil {
			return err
		}
	}

	var lastErr error
	for attempt := 0; attempt <= m.o.MaxMsgRetries; attempt++ {
		if m.lim != nil {
			m.lim.wait()
		}

		retryAfter, err := m.doRequest(req, key)
		if err == nil {
			return nil
		}
		lastErr = err

		if ae, ok := err.(*apiError); ok && ae.permanent {
			break
		}
		if attempt == m.o.MaxMsgRetries {
			break
		}

		wait := retryAfter
		if wait <= 0 {
			wait = backoff(attempt)
		}
		if wait > maxBackoff {
			wait = maxBackoff
		}
		m.sleep(wait)
	}

	return lastErr
}

// doRequest makes a single API call. It returns the server suggested wait
// (if any) and the error, which is an *apiError.
func (m *Messenger) doRequest(r Request, idemKey string) (time.Duration, error) {
	name := m.o.Provider

	req, err := http.NewRequest(http.MethodPost, m.o.RootURL+r.Path, bytes.NewReader(r.Body))
	if err != nil {
		return 0, &apiError{msg: fmt.Sprintf("%s: %v", name, err), permanent: true}
	}
	ct := r.ContentType
	if ct == "" {
		ct = "application/json"
	}
	req.Header.Set("Content-Type", ct)
	req.Header.Set("User-Agent", userAgent)
	for k, v := range r.Header {
		req.Header.Set(k, v)
	}
	m.b.Auth(req.Header, m.o.APIKey)
	if h := m.b.IdempotencyHeader(); h != "" && idemKey != "" {
		req.Header.Set(h, idemKey)
	}
	if s, ok := m.b.(Signer); ok {
		if err := s.Sign(req, r.Body); err != nil {
			return 0, &apiError{msg: fmt.Sprintf("%s: signing request: %v", name, err), permanent: true}
		}
	}

	resp, err := m.c.Do(req)
	if err != nil {
		// Network level failure. Safe to retry thanks to the idempotency key.
		return 0, &apiError{msg: fmt.Sprintf("%s: %v", name, err)}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Read the (bounded) body, which also lets the connection be reused.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if c, ok := m.b.(ResponseChecker); ok {
			if err := c.CheckResponse(body); err != nil {
				return 0, &apiError{msg: fmt.Sprintf("%s: %v", name, err), permanent: true}
			}
		}
		return 0, nil
	}

	// Read a bounded amount of the error body.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	e := &apiError{msg: fmt.Sprintf("%s: API returned %d: %s", name, resp.StatusCode, m.b.ErrMessage(body))}

	// 429: rate limited. 409: a request with the same idempotency key is still
	// being processed. 5xx: transient server errors. Everything else (400,
	// 401, 403, 422 ...) is permanent for this message.
	switch {
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusConflict,
		resp.StatusCode >= 500:
		return parseRetryAfter(resp.Header.Get("Retry-After")), e
	}

	e.permanent = true
	return 0, e
}

// batcher collects messages and sends them in batches. Push callers block on
// their message's result.
type batcher struct {
	m      *Messenger
	size   int
	linger time.Duration

	mu      sync.Mutex
	pending []*batchItem
	timer   *time.Timer
}

type batchItem struct {
	msg  models.Message
	done chan error
}

func (b *batcher) add(msg models.Message) error {
	it := &batchItem{msg: msg, done: make(chan error, 1)}

	b.mu.Lock()
	b.pending = append(b.pending, it)

	switch {
	case len(b.pending) >= b.size:
		items := b.takeLocked()
		b.mu.Unlock()
		go b.flush(items)
	case len(b.pending) == 1:
		b.timer = time.AfterFunc(b.linger, b.flushPending)
		b.mu.Unlock()
	default:
		b.mu.Unlock()
	}

	return <-it.done
}

// takeLocked removes and returns the pending messages. b.mu must be held.
func (b *batcher) takeLocked() []*batchItem {
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	items := b.pending
	b.pending = nil
	return items
}

// flushPending sends whatever is waiting, synchronously.
func (b *batcher) flushPending() {
	b.mu.Lock()
	items := b.takeLocked()
	b.mu.Unlock()

	if len(items) > 0 {
		b.flush(items)
	}
}

func (b *batcher) flush(items []*batchItem) {
	finish := func(err error) {
		for _, it := range items {
			it.done <- err
		}
	}

	if len(items) == 1 {
		items[0].done <- b.m.sendOne(items[0].msg)
		return
	}

	msgs := make([]models.Message, len(items))
	for i, it := range items {
		msgs[i] = it.msg
	}

	req, err := b.m.b.Batch(msgs)
	if err == nil {
		err = b.m.send(req)
	}
	if err == nil {
		finish(nil)
		return
	}

	// A batch rejected as invalid is not delivered at all. Send the messages
	// one by one so that a single bad message doesn't fail the others and
	// each message gets its own result. Transient failures that survived all
	// retries are not amplified into N more requests.
	if ae, ok := err.(*apiError); ok && !ae.permanent {
		finish(err)
		return
	}
	for _, it := range items {
		it.done <- b.m.sendOne(it.msg)
	}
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

// errMessage extracts the message from a JSON error body ({"message":".."},
// {"error":".."} or {"error":{"message":".."}}), falling back to the raw
// (trimmed) body.
func errMessage(body []byte) string {
	var e struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err == nil {
		if e.Message != "" {
			return e.Message
		}
		var str string
		if json.Unmarshal(e.Error, &str) == nil && str != "" {
			return str
		}
		var obj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &obj) == nil && obj.Message != "" {
			return obj.Message
		}
	}
	return strings.TrimSpace(string(body))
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
				// A bare address, without the <> that a nameless
				// mail.Address renders.
				if a.Name == "" {
					out = append(out, a.Address)
				} else {
					out = append(out, a.String())
				}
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

func (b *batcher) pendingLen() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}
