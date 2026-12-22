package restapi

import (
	"encoding/json"
	"net/http"
	"net/textproto"
	"testing"

	"github.com/knadh/listmonk/models"
)

func TestUseSendSingle(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderUseSend}, nil)

	m := baseMsg()
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Cc", "cc@example.org")
	m.Headers.Set("Reply-To", "r@example.org")
	m.Headers.Set("List-Unsubscribe", "<https://x/u>")
	m.Attachments = []models.Attachment{{Name: "a.txt", Content: []byte("hi")}}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	req := cap.reqs[0]
	if req.URL.Path != "/v1/emails" || req.Header.Get("Authorization") != "Bearer re_test_key" || req.Header.Get("Idempotency-Key") == "" {
		t.Errorf("path=%s auth=%s idem=%s", req.URL.Path, req.Header.Get("Authorization"), req.Header.Get("Idempotency-Key"))
	}

	var e useSendEmail
	if err := json.Unmarshal(cap.raw[0], &e); err != nil {
		t.Fatal(err)
	}
	if e.From != "News <news@example.com>" && e.From != m.From {
		t.Errorf("from = %s", e.From)
	}
	if len(e.To) != 1 || len(e.Cc) != 1 || len(e.ReplyTo) != 1 || e.Subject != "Hello" || e.HTML != "<p>hi</p>" || e.Text != "hi" {
		t.Errorf("email = %+v", e)
	}
	if e.Headers["List-Unsubscribe"] != "<https://x/u>" || len(e.Headers) != 1 {
		t.Errorf("headers = %v", e.Headers)
	}
	if len(e.Attachments) != 1 || e.Attachments[0].Filename != "a.txt" || e.Attachments[0].Content != "aGk=" {
		t.Errorf("attachments = %+v", e.Attachments)
	}
}

func TestUseSendBatchWithAttachments(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderUseSend, BatchSize: 3}, nil)

	for i, err := range pushN(r, 3, func(i int, m *models.Message) {
		m.Attachments = []models.Attachment{{Name: "a.txt", Content: []byte("x")}}
	}) {
		if err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
	if cap.count() != 1 || cap.reqs[0].URL.Path != "/v1/emails/batch" {
		t.Fatalf("requests = %d", cap.count())
	}
	var arr []useSendEmail
	if err := json.Unmarshal(cap.raw[0], &arr); err != nil || len(arr) != 3 {
		t.Errorf("batch = %d err=%v", len(arr), err)
	}
}

func TestUseSendConflictRetried(t *testing.T) {
	n := 0
	r, cap, _ := newMessenger(t, Options{Provider: ProviderUseSend, MaxMsgRetries: 2}, func(w http.ResponseWriter, req *http.Request) {
		if n++; n == 1 {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_UNIQUE","message":"in progress"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	if err := r.Push(baseMsg()); err != nil {
		t.Fatal(err)
	}
	if cap.count() != 2 || cap.reqs[0].Header.Get("Idempotency-Key") != cap.reqs[1].Header.Get("Idempotency-Key") {
		t.Errorf("retry must reuse the idempotency key")
	}
}

func TestErrMessageShapes(t *testing.T) {
	for in, want := range map[string]string{
		`{"message":"a"}`:                      "a",
		`{"error":"b"}`:                        "b",
		`{"error":{"code":"X","message":"c"}}`: "c",
		`plain text`:                           "plain text",
	} {
		if got := errMessage([]byte(in)); got != want {
			t.Errorf("%s -> %q, want %q", in, got, want)
		}
	}
}
