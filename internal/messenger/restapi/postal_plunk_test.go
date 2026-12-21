package restapi

import (
	"encoding/json"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"github.com/knadh/listmonk/models"
)

func TestPostalSend(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderPostal}, func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"message_id":"x","messages":{}}}`))
	})

	m := baseMsg()
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Cc", "cc@example.org")
	m.Headers.Set("Reply-To", "r1@example.org, r2@example.org")
	m.Headers.Set("X-Listmonk-Campaign", "camp-uuid")
	m.Attachments = []models.Attachment{{Name: "a.txt", Content: []byte("hi")}}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	req := cap.reqs[0]
	if req.URL.Path != "/api/v1/send/message" || req.Header.Get("X-Server-API-Key") != "re_test_key" || req.Header.Get("Authorization") != "" {
		t.Errorf("path=%s headers=%v", req.URL.Path, req.Header)
	}
	var pm postalMessage
	if err := json.Unmarshal(cap.raw[0], &pm); err != nil {
		t.Fatal(err)
	}
	if pm.HTMLBody != "<p>hi</p>" || pm.PlainBody != "hi" || pm.ReplyTo != "r1@example.org" || pm.Tag != "camp-uuid" || len(pm.Cc) != 1 {
		t.Errorf("message = %+v", pm)
	}
	if len(pm.Attachments) != 1 || pm.Attachments[0].Data != "aGk=" || pm.Attachments[0].ContentType != "application/octet-stream" {
		t.Errorf("attachments = %+v", pm.Attachments)
	}
}

// Postal reports failures in a 200 response. They must fail the send, and not
// be retried.
func TestPostalErrorInOKResponse(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderPostal, MaxMsgRetries: 3}, func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","time":0.01,"data":{"code":"UnauthenticatedFromAddress","message":"The From address is not authorised to send mail from this server"}}`))
	})

	err := r.Push(baseMsg())
	if err == nil || !strings.Contains(err.Error(), "UnauthenticatedFromAddress") || !strings.Contains(err.Error(), "not authorised") {
		t.Fatalf("err = %v", err)
	}
	if cap.count() != 1 {
		t.Errorf("requests = %d, a permanent error must not be retried", cap.count())
	}
}

func TestPostalRequiresURL(t *testing.T) {
	if _, err := New(Options{Name: "p", APIKey: "k", Provider: ProviderPostal}); err == nil {
		t.Fatal("root_url must be required")
	}
}

func TestPlunkSend(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderPlunk}, nil)

	m := baseMsg()
	m.To = []string{"Bob <bob@example.org>"}
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Reply-To", "Help <help@example.com>")
	m.Headers.Set("List-Unsubscribe", "<https://x/u>")
	imgHdr := textproto.MIMEHeader{}
	imgHdr.Set("Content-Type", "image/png")
	imgHdr.Set("Content-Id", "<logo1>")
	m.Attachments = []models.Attachment{{Name: "logo.png", Header: imgHdr, Content: []byte{1}, IsInline: true}}
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}

	req := cap.reqs[0]
	if req.URL.Path != "/v1/send" || req.Header.Get("Authorization") != "Bearer re_test_key" || req.Header.Get("Idempotency-Key") == "" {
		t.Errorf("path=%s", req.URL.Path)
	}
	var s plunkSend
	if err := json.Unmarshal(cap.raw[0], &s); err != nil {
		t.Fatal(err)
	}
	if s.From.Email != "news@example.com" || s.From.Name != "News" || len(s.To) != 1 || s.To[0].Name != "Bob" ||
		s.Reply != "help@example.com" || s.Body != "<p>hi</p>" || s.Subject != "Hello" {
		t.Errorf("send = %+v", s)
	}
	if s.Headers["List-Unsubscribe"] != "<https://x/u>" {
		t.Errorf("headers = %v", s.Headers)
	}
	if len(s.Attachments) != 1 || s.Attachments[0].Disposition != "inline" || s.Attachments[0].ContentID != "logo1" || s.Attachments[0].ContentType != "image/png" {
		t.Errorf("attachments = %+v", s.Attachments)
	}
}

func TestPlunkPlainTextAndCc(t *testing.T) {
	r, cap, _ := newMessenger(t, Options{Provider: ProviderPlunk}, nil)

	m := baseMsg()
	m.ContentType = "plain"
	m.Body = []byte("a < b\nline2")
	if err := r.Push(m); err != nil {
		t.Fatal(err)
	}
	var s plunkSend
	_ = json.Unmarshal(cap.raw[0], &s)
	if !strings.Contains(s.Body, "a &lt; b\nline2") || !strings.Contains(s.Body, "pre-wrap") {
		t.Errorf("body = %q", s.Body)
	}

	m = baseMsg()
	m.Headers = textproto.MIMEHeader{}
	m.Headers.Set("Bcc", "x@example.org")
	if err := r.Push(m); err == nil || cap.count() != 1 {
		t.Errorf("Bcc must be refused without sending: err=%v reqs=%d", err, cap.count())
	}
}
