package restapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"
	"github.com/knadh/listmonk/models"
)

// capture records what a test server received.
type capture struct {
	mu     sync.Mutex
	reqs   []*http.Request
	bodies []map[string]any
	raw    [][]byte
}

func (c *capture) add(r *http.Request, body []byte) {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	c.mu.Lock()
	c.reqs = append(c.reqs, r)
	c.bodies = append(c.bodies, m)
	c.raw = append(c.raw, body)
	c.mu.Unlock()
}

func (c *capture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.reqs)
}

func newMessenger(t *testing.T, o Options, h http.HandlerFunc) (*Messenger, *capture, *[]time.Duration) {
	t.Helper()

	cap := &capture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		cap.add(r, b)
		r.Body = io.NopCloser(bytes.NewReader(b))
		if h != nil {
			h(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"abc"}`))
	}))
	t.Cleanup(srv.Close)

	if o.Name == "" {
		o.Name = "resend"
	}
	if o.APIKey == "" {
		o.APIKey = "re_test_key"
	}
	o.RootURL = srv.URL

	r, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Don't actually sleep in tests, record the waits instead.
	var (
		mu    sync.Mutex
		waits []time.Duration
	)
	r.sleep = func(d time.Duration) {
		mu.Lock()
		waits = append(waits, d)
		mu.Unlock()
	}

	return r, cap, &waits
}

func baseMsg() models.Message {
	return models.Message{
		From:        "News <news@example.com>",
		To:          []string{"sub@example.org"},
		Subject:     "Hello",
		ContentType: "html",
		Body:        []byte("<p>hi</p>"),
		AltBody:     []byte("hi"),
	}
}

func TestNewValidation(t *testing.T) {
	cases := map[string]Options{
		"no name":     {APIKey: "k"},
		"no key":      {Name: "r"},
		"blank key":   {Name: "r", APIKey: "   "},
		"bad scheme":  {Name: "r", APIKey: "k", RootURL: "ftp://x"},
		"no host":     {Name: "r", APIKey: "k", RootURL: "https://"},
		"garbage url": {Name: "r", APIKey: "k", RootURL: "::not a url"},
	}
	for name, o := range cases {
		if _, err := New(o); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}

	r, err := New(Options{Name: "r", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if r.o.RootURL != resendRootURL {
		t.Errorf("default root url = %q", r.o.RootURL)
	}
	if r.Name() != "r" {
		t.Errorf("name = %q", r.Name())
	}
}

func TestPushHTMLPayloadAndRequestHeaders(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{}, nil)

	if err := r.Push(baseMsg()); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if cap.count() != 1 {
		t.Fatalf("requests = %d", cap.count())
	}

	req, body := cap.reqs[0], cap.bodies[0]
	if req.Method != http.MethodPost || req.URL.Path != "/emails" {
		t.Errorf("request = %s %s", req.Method, req.URL.Path)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer re_test_key" {
		t.Errorf("auth = %q", got)
	}
	if got := req.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("content-type = %q", got)
	}
	if !strings.HasPrefix(req.Header.Get("Idempotency-Key"), "listmonk-") {
		t.Errorf("idempotency key = %q", req.Header.Get("Idempotency-Key"))
	}

	if body["from"] != "News <news@example.com>" || body["subject"] != "Hello" {
		t.Errorf("from/subject: %v", body)
	}
	if to, _ := body["to"].([]any); len(to) != 1 || to[0] != "sub@example.org" {
		t.Errorf("to = %v", body["to"])
	}
	if body["html"] != "<p>hi</p>" || body["text"] != "hi" {
		t.Errorf("html/text: %v", body)
	}
}

func TestPushPlainText(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{}, nil)

	m := baseMsg()
	m.ContentType = "plain"
	m.Body = []byte("just text")
	m.AltBody = []byte("ignored")
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	b := cap.bodies[0]
	if b["text"] != "just text" {
		t.Errorf("text = %v", b["text"])
	}
	if _, ok := b["html"]; ok {
		t.Errorf("html must be omitted for plain messages: %v", b)
	}
}

func TestPushNoRecipients(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{}, nil)

	m := baseMsg()
	m.To = nil
	if err := r.Push(m); err == nil {
		t.Fatal("expected error for no recipients")
	}
	if cap.count() != 0 {
		t.Error("no request should be made without recipients")
	}
}

// The manager puts List-Unsubscribe etc. on Message.Headers. These must reach Resend.
func TestHeadersMapping(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{}, nil)

	m := baseMsg()
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("List-Unsubscribe", "<https://x/unsub>")
	m.Headers.Set("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
	m.Headers.Set("X-Listmonk-Campaign", "camp-uuid")
	m.Headers.Set("X-Listmonk-Subscriber", "sub-uuid")
	m.Headers.Set("Cc", "a@example.com, Bee <b@example.com>")
	m.Headers.Set("Bcc", "c@example.com")
	m.Headers.Set("Reply-To", "reply@example.com")
	// Managed by Resend or reserved: must not be passed through.
	m.Headers.Set("Message-Id", "<x@y>")
	m.Headers.Set("Return-Path", "bounce@example.com")
	m.Headers.Set("Content-Type", "text/html")
	m.Headers.Set("Subject", "override")
	m.Headers.Set("From", "evil@example.com")

	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	b := cap.bodies[0]
	h, _ := b["headers"].(map[string]any)

	for k, want := range map[string]string{
		"List-Unsubscribe":      "<https://x/unsub>",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		"X-Listmonk-Campaign":   "camp-uuid",
		"X-Listmonk-Subscriber": "sub-uuid",
	} {
		if h[k] != want {
			t.Errorf("header %s = %v, want %q (headers=%v)", k, h[k], want, h)
		}
	}
	for _, k := range []string{"Cc", "Bcc", "Reply-To", "Message-Id", "Return-Path", "Content-Type", "Subject", "From"} {
		if _, ok := h[k]; ok {
			t.Errorf("header %s must not be in custom headers: %v", k, h)
		}
	}

	if got := strs(b["cc"]); len(got) != 2 || !strings.Contains(got[0], "a@example.com") || !strings.Contains(got[1], "b@example.com") {
		t.Errorf("cc = %v", got)
	}
	if got := strs(b["bcc"]); len(got) != 1 || got[0] != "<c@example.com>" && got[0] != "c@example.com" {
		t.Errorf("bcc = %v", got)
	}
	if got := strs(b["reply_to"]); len(got) != 1 || !strings.Contains(got[0], "reply@example.com") {
		t.Errorf("reply_to = %v", got)
	}
	if b["subject"] != "Hello" || b["from"] != "News <news@example.com>" {
		t.Errorf("subject/from were overridden by headers: %v", b)
	}
}

func TestAttachments(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{}, nil)

	raw := []byte("file-bytes")
	m := baseMsg()
	m.Attachments = []models.Attachment{
		{
			Name:    "report.pdf",
			Content: raw,
			Header:  textproto.MIMEHeader{"Content-Type": {`application/pdf; name="report.pdf"`}},
		},
		{
			Name:     "logo.png",
			Content:  []byte("png"),
			IsInline: true,
			Header: textproto.MIMEHeader{
				"Content-Type": {`image/png; name="logo.png"`},
				"Content-Id":   {"<logo123>"},
			},
		},
		{Name: "nohdr.bin", Content: []byte("x")},
	}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	atts, _ := cap.bodies[0]["attachments"].([]any)
	if len(atts) != 3 {
		t.Fatalf("attachments = %d", len(atts))
	}

	a0 := atts[0].(map[string]any)
	dec, _ := base64.StdEncoding.DecodeString(a0["content"].(string))
	if a0["filename"] != "report.pdf" || string(dec) != string(raw) || a0["content_type"] != "application/pdf" {
		t.Errorf("attachment 0: %v", a0)
	}
	if _, ok := a0["content_id"]; ok {
		t.Errorf("a regular attachment must not have a content_id: %v", a0)
	}

	a1 := atts[1].(map[string]any)
	if a1["content_id"] != "logo123" || a1["content_type"] != "image/png" {
		t.Errorf("inline attachment: %v", a1)
	}

	a2 := atts[2].(map[string]any)
	if a2["filename"] != "nohdr.bin" {
		t.Errorf("attachment 2: %v", a2)
	}
	if _, ok := a2["content_type"]; ok {
		t.Errorf("content_type should be omitted when unknown: %v", a2)
	}
}

func TestRetriesOnRateLimitHonoursRetryAfter(t *testing.T) {
	var n atomic.Int32
	r, cap, waits := newMessenger(t, Options{MaxMsgRetries: 3}, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) <= 2 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"slow down"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	if err := r.Push(baseMsg()); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if cap.count() != 3 {
		t.Fatalf("attempts = %d, want 3", cap.count())
	}
	if len(*waits) != 2 || (*waits)[0] != 2*time.Second || (*waits)[1] != 2*time.Second {
		t.Errorf("waits = %v, want [2s 2s]", *waits)
	}

	// The same idempotency key must be used on every attempt.
	k0 := cap.reqs[0].Header.Get("Idempotency-Key")
	for i, req := range cap.reqs {
		if req.Header.Get("Idempotency-Key") != k0 || k0 == "" {
			t.Errorf("attempt %d idempotency key differs: %q vs %q", i, req.Header.Get("Idempotency-Key"), k0)
		}
	}
}

func TestRetryAfterIsCapped(t *testing.T) {
	var n atomic.Int32
	r, _, waits := newMessenger(t, Options{MaxMsgRetries: 1}, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	})
	if err := r.Push(baseMsg()); err != nil {
		t.Fatal(err)
	}
	if len(*waits) != 1 || (*waits)[0] != maxBackoff {
		t.Errorf("waits = %v, want [%v]", *waits, maxBackoff)
	}
}

func TestRetriesOnServerError(t *testing.T) {
	var n atomic.Int32
	r, cap, waits := newMessenger(t, Options{MaxMsgRetries: 2}, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
	})
	if err := r.Push(baseMsg()); err != nil {
		t.Fatal(err)
	}
	if cap.count() != 2 || len(*waits) != 1 {
		t.Errorf("attempts=%d waits=%v", cap.count(), *waits)
	}
	if w := (*waits)[0]; w < minBackoff || w > minBackoff+minBackoff/4+time.Millisecond {
		t.Errorf("first backoff = %v out of range", w)
	}
}

func TestRetriesExhausted(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{MaxMsgRetries: 2}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"message":"down"}`))
	})

	err := r.Push(baseMsg())
	if err == nil {
		t.Fatal("expected an error")
	}
	if cap.count() != 3 {
		t.Errorf("attempts = %d, want 3 (1 + 2 retries)", cap.count())
	}
	if !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "down") {
		t.Errorf("error = %v", err)
	}
}

func TestNoRetryOnPermanentErrors(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 422} {
		r, cap, waits := newMessenger(t, Options{MaxMsgRetries: 5}, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`{"name":"validation_error","message":"invalid from address"}`))
		})

		err := r.Push(baseMsg())
		if err == nil {
			t.Fatalf("%d: expected error", code)
		}
		if cap.count() != 1 || len(*waits) != 0 {
			t.Errorf("%d: attempts=%d waits=%v, want a single attempt", code, cap.count(), *waits)
		}
		if !strings.Contains(err.Error(), "invalid from address") {
			t.Errorf("%d: error should carry Resend's message: %v", code, err)
		}
	}
}

func TestNoRetriesByDefault(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	if err := r.Push(baseMsg()); err == nil {
		t.Fatal("expected error")
	}
	if cap.count() != 1 {
		t.Errorf("attempts = %d, want 1 when max_msg_retries is 0", cap.count())
	}
}

func TestRetriesOnConnectionDrop(t *testing.T) {
	var n atomic.Int32
	r, cap, _ := newMessenger(t, Options{MaxMsgRetries: 2}, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			// Abort the connection without a response.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
	})
	if err := r.Push(baseMsg()); err != nil {
		t.Fatalf("Push: %v", err)
	}
	if cap.count() != 2 {
		t.Errorf("attempts = %d, want 2", cap.count())
	}
}

func TestLimiterSpacesRequests(t *testing.T) {
	l := newLimiter(20) // 50ms apart.

	start := time.Now()
	for i := 0; i < 5; i++ {
		l.wait()
	}
	// The 1st call is immediate, so 5 calls span at least 4 intervals (200ms).
	if d := time.Since(start); d < 180*time.Millisecond {
		t.Errorf("5 calls took %v, want >= ~200ms", d)
	}
}

func TestLimiterConcurrent(t *testing.T) {
	l := newLimiter(100) // 10ms apart.

	var (
		wg    sync.WaitGroup
		start = time.Now()
	)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.wait()
		}()
	}
	wg.Wait()

	if d := time.Since(start); d < 80*time.Millisecond {
		t.Errorf("10 concurrent calls took %v, want >= ~90ms", d)
	}
}

func TestParseRetryAfter(t *testing.T) {
	if d := parseRetryAfter("3"); d != 3*time.Second {
		t.Errorf("seconds: %v", d)
	}
	if d := parseRetryAfter("1.5"); d != 1500*time.Millisecond {
		t.Errorf("fractional: %v", d)
	}
	if d := parseRetryAfter(""); d != 0 {
		t.Errorf("empty: %v", d)
	}
	if d := parseRetryAfter("garbage"); d != 0 {
		t.Errorf("garbage: %v", d)
	}
	if d := parseRetryAfter("-4"); d != 0 {
		t.Errorf("negative: %v", d)
	}
	future := time.Now().Add(5 * time.Second).UTC().Format(http.TimeFormat)
	if d := parseRetryAfter(future); d <= 3*time.Second || d > 5*time.Second {
		t.Errorf("http date: %v", d)
	}
	past := time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)
	if d := parseRetryAfter(past); d != 0 {
		t.Errorf("past http date: %v", d)
	}
}

func TestBackoffGrowsAndIsBounded(t *testing.T) {
	prev := time.Duration(0)
	for a := 0; a < 4; a++ {
		d := backoff(a)
		base := minBackoff << uint(a)
		if d < base || d > base+base/4+time.Millisecond {
			t.Errorf("attempt %d: %v not within [%v, +25%%]", a, d, base)
		}
		if d <= prev/2 {
			t.Errorf("attempt %d: backoff did not grow: %v after %v", a, d, prev)
		}
		prev = d
	}
	for _, a := range []int{10, 40, 100} {
		if d := backoff(a); d > maxBackoff+maxBackoff/4 || d <= 0 {
			t.Errorf("attempt %d: backoff %v out of bounds", a, d)
		}
	}
}

func TestErrMessage(t *testing.T) {
	if got := errMessage([]byte(`{"message":"bad"}`)); got != "bad" {
		t.Errorf("json: %q", got)
	}
	if got := errMessage([]byte("  plain failure \n")); got != "plain failure" {
		t.Errorf("raw: %q", got)
	}
}

func TestSplitAddrs(t *testing.T) {
	got := splitAddrs(`A <a@x.com>, b@x.com`, "", "c@x.com")
	if len(got) != 3 {
		t.Fatalf("got %v", got)
	}
	if got := splitAddrs("not-an-email, other"); len(got) != 2 {
		t.Errorf("fallback split: %v", got)
	}
}

// strs converts a decoded JSON array to []string.
func strs(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, a := range arr {
		s, _ := a.(string)
		out = append(out, s)
	}
	return out
}

// decodeOptions reads Resend options the way the app does at startup: the
// settings JSON stored in the DB is loaded into koanf and each [resend] item
// is unmarshalled using the `json` tags.
func decodeOptions(t *testing.T, settingsJSON string) []Options {
	t.Helper()

	var m map[string]any
	if err := json.Unmarshal([]byte(settingsJSON), &m); err != nil {
		t.Fatal(err)
	}
	ko := koanf.New(".")
	if err := ko.Load(confmap.Provider(m, "."), nil); err != nil {
		t.Fatal(err)
	}

	var out []Options
	for _, item := range ko.Slices("rest_api") {
		var o Options
		if err := item.UnmarshalWithConf("", &o, koanf.UnmarshalConf{Tag: "json"}); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		out = append(out, o)
	}
	return out
}

func TestOptionsFromSettingsJSON(t *testing.T) {
	opts := decodeOptions(t, `{"rest_api":[{
		"uuid":"abc","enabled":true,"name":"r1","api_key":"re_k",
		"root_url":"https://proxy.example.com/","max_conns":5,"timeout":"7s",
		"max_msg_retries":4,"rate_limit":3}]}`)
	if len(opts) != 1 {
		t.Fatalf("items = %d", len(opts))
	}

	r, err := New(opts[0])
	if err != nil {
		t.Fatal(err)
	}
	if r.Name() != "r1" || r.o.APIKey != "re_k" || r.o.MaxConns != 5 ||
		r.o.Timeout != 7*time.Second || r.o.MaxMsgRetries != 4 || r.o.RateLimit != 3 {
		t.Errorf("decoded options: %+v", r.o)
	}
	if r.o.RootURL != "https://proxy.example.com" {
		t.Errorf("root url = %q", r.o.RootURL)
	}
	if r.lim == nil {
		t.Error("rate limiter should be enabled for rate_limit > 0")
	}
}

// Settings saved before max_msg_retries / rate_limit existed must still load.
func TestOptionsFromOlderSettingsUseDefaults(t *testing.T) {
	opts := decodeOptions(t, `{"rest_api":[{"enabled":true,"name":"old","api_key":"re_k"}]}`)
	r, err := New(opts[0])
	if err != nil {
		t.Fatal(err)
	}
	if r.o.RootURL != resendRootURL || r.o.Timeout != 10*time.Second || r.o.MaxConns != 10 {
		t.Errorf("defaults: %+v", r.o)
	}
	if r.o.MaxMsgRetries != 0 || r.o.RateLimit != 0 || r.lim != nil {
		t.Errorf("retries and limiter should be off by default: %+v", r.o)
	}
}

func TestUnknownProvider(t *testing.T) {
	if _, err := New(Options{Name: "x", APIKey: "k", Provider: "nope"}); err == nil {
		t.Fatal("expected error for unknown provider")
	}
	if got := strings.Join(Providers(), ","); got != "freeresend,freesend,oci,plunk,postal,reloop,resend,ses,usesend" {
		t.Errorf("providers = %v", got)
	}
}

func TestTagsFromListmonkHeaders(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{}, nil)

	m := baseMsg()
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("X-Listmonk-Campaign", "11111111-2222-3333-4444-555555555555")
	m.Headers.Set("X-Listmonk-Subscriber", "bad value!")
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	tags, _ := cap.bodies[0]["tags"].([]any)
	if len(tags) != 1 {
		t.Fatalf("tags = %v (invalid values must be dropped)", tags)
	}
	tg := tags[0].(map[string]any)
	if tg["name"] != TagCampaign || tg["value"] != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("tag = %v", tg)
	}
}

// batchServer answers /emails/batch with an id per email and records calls.
func batchHandler(status func(n int) int) http.HandlerFunc {
	var n atomic.Int32
	return func(w http.ResponseWriter, r *http.Request) {
		c := int(n.Add(1))
		if st := status(c); st != 0 && r.URL.Path == "/emails/batch" {
			w.WriteHeader(st)
			_, _ = w.Write([]byte(`{"message":"bad batch"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}
}

func pushN(r *Messenger, n int, mod func(i int, m *models.Message)) []error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := baseMsg()
			m.To = []string{"s" + strings.Repeat("x", i) + "@example.org"}
			if mod != nil {
				mod(i, &m)
			}
			errs[i] = r.Push(m)
		}(i)
	}
	wg.Wait()
	return errs
}

func TestBatchingSendsOneRequest(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{BatchSize: 5}, batchHandler(func(int) int { return 0 }))

	for i, err := range pushN(r, 5, nil) {
		if err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	if cap.count() != 1 {
		t.Fatalf("requests = %d, want 1", cap.count())
	}
	if cap.reqs[0].URL.Path != "/emails/batch" {
		t.Errorf("path = %s", cap.reqs[0].URL.Path)
	}
	if cap.raw[0][0] != '[' {
		t.Errorf("batch body must be a JSON array: %s", cap.raw[0])
	}
	var arr []map[string]any
	if err := json.Unmarshal(cap.raw[0], &arr); err != nil || len(arr) != 5 {
		t.Errorf("decoded %d emails, err=%v", len(arr), err)
	}
}

func TestBatchLingerFlushesPartialBatch(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{BatchSize: 50}, batchHandler(func(int) int { return 0 }))
	r.batch.linger = 20 * time.Millisecond

	for i, err := range pushN(r, 3, nil) {
		if err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	if cap.count() != 1 || cap.reqs[0].URL.Path != "/emails/batch" {
		t.Errorf("requests = %d", cap.count())
	}
}

func TestSingleMessageInPartialBatchUsesPlainEndpoint(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{BatchSize: 50}, nil)
	r.batch.linger = 10 * time.Millisecond

	if err := r.Push(baseMsg()); err != nil {
		t.Fatal(err)
	}
	if cap.count() != 1 || cap.reqs[0].URL.Path != "/emails" {
		t.Errorf("a lone message should use /emails, got %d reqs", cap.count())
	}
}

func TestAttachmentsBypassBatching(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{BatchSize: 3}, nil)

	m := baseMsg()
	m.Attachments = []models.Attachment{{Name: "a.txt", Content: []byte("x")}}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}
	if cap.count() != 1 || cap.reqs[0].URL.Path != "/emails" {
		t.Errorf("attachment message must go to /emails immediately: %d", cap.count())
	}
}

// An invalid batch isn't delivered at all. Messages are re-sent one by one
// and only the bad message reports an error.
func TestBatchFallbackIsolatesBadMessage(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{BatchSize: 3}, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/emails/batch" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"invalid to"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	errs := pushN(r, 3, nil)
	for i, err := range errs {
		if err != nil {
			t.Errorf("push %d: %v", i, err)
		}
	}
	// 1 batch request + 3 individual ones.
	if cap.count() != 4 {
		t.Errorf("requests = %d, want 4", cap.count())
	}
}

func TestBatchFallbackReportsPerMessageErrors(t *testing.T) {
	r, _, _ := newMessenger(t, Options{BatchSize: 3}, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		if req.URL.Path == "/emails/batch" || strings.Contains(string(b), `"Bad"`) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"rejected"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	errs := pushN(r, 3, func(i int, m *models.Message) {
		if i == 1 {
			m.Subject = "Bad"
		}
	})
	bad := 0
	for _, err := range errs {
		if err != nil {
			bad++
			if !strings.Contains(err.Error(), "rejected") {
				t.Errorf("error = %v", err)
			}
		}
	}
	if bad != 1 || errs[1] == nil {
		t.Errorf("errors = %v, want only message 1 to fail", errs)
	}
}

func TestBatchTransientFailureRetriedNotFannedOut(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{BatchSize: 3, MaxMsgRetries: 1}, func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	for i, err := range pushN(r, 3, nil) {
		if err == nil {
			t.Errorf("push %d: expected error", i)
		}
	}
	// 1 attempt + 1 retry of the batch; no individual fallbacks.
	if cap.count() != 2 {
		t.Errorf("requests = %d, want 2", cap.count())
	}
}

func TestBatchSizeCappedAtProviderMax(t *testing.T) {
	r, _, _ := newMessenger(t, Options{BatchSize: 5000}, nil)
	if r.batch.size != 100 {
		t.Errorf("size = %d, want 100", r.batch.size)
	}
}

func TestFlushAndCloseSendPending(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{BatchSize: 50}, batchHandler(func(int) int { return 0 }))
	r.batch.linger = time.Hour

	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { done <- r.Push(baseMsg()) }()
	}
	for r.batch.pendingLen() < 2 {
		time.Sleep(time.Millisecond)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Errorf("push: %v", err)
		}
	}
	if cap.count() != 1 {
		t.Errorf("requests = %d, want 1", cap.count())
	}
}
