package restapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/knadh/listmonk/models"
)

const (
	// ProviderUseSend is the open source useSend (https://usesend.com).
	ProviderUseSend = "usesend"

	useSendRootURL   = "https://app.usesend.com/api"
	useSendEmailPath = "/v1/emails"
	useSendBatchPath = "/v1/emails/batch"
	useSendMaxBatch  = 100
)

func init() {
	Register(ProviderUseSend, func(Options) (Backend, error) { return &useSend{}, nil })
}

// useSend is the Backend for https://docs.usesend.com/api-reference. For a
// self-hosted instance, set the URL to https://<your-host>/api.
type useSend struct{}

type useSendEmail struct {
	From        string              `json:"from"`
	To          []string            `json:"to"`
	Cc          []string            `json:"cc,omitempty"`
	Bcc         []string            `json:"bcc,omitempty"`
	ReplyTo     []string            `json:"replyTo,omitempty"`
	Subject     string              `json:"subject"`
	HTML        string              `json:"html,omitempty"`
	Text        string              `json:"text,omitempty"`
	Headers     map[string]string   `json:"headers,omitempty"`
	Attachments []useSendAttachment `json:"attachments,omitempty"`
}

type useSendAttachment struct {
	Filename string `json:"filename"`
	Content  string `json:"content"` // Base64.
}

func (*useSend) DefaultRootURL() string { return useSendRootURL }

func (*useSend) Auth(h http.Header, key string) { h.Set("Authorization", "Bearer "+key) }

// Optional Idempotency-Key header: same key and body returns the original
// result, so retries don't send twice.
func (*useSend) IdempotencyHeader() string { return "Idempotency-Key" }

func (*useSend) MaxBatch() int { return useSendMaxBatch }

func (*useSend) CanBatch(models.Message) bool { return true }

func (*useSend) ErrMessage(b []byte) string { return errMessage(b) }

func (u *useSend) Single(m models.Message) (Request, error) {
	b, err := json.Marshal(u.email(m))
	return Request{Path: useSendEmailPath, Body: b}, err
}

func (u *useSend) Batch(ms []models.Message) (Request, error) {
	list := make([]useSendEmail, 0, len(ms))
	for _, m := range ms {
		list = append(list, u.email(m))
	}
	b, err := json.Marshal(list)
	return Request{Path: useSendBatchPath, Body: b}, err
}

func (*useSend) email(m models.Message) useSendEmail {
	cc, bcc, replyTo, custom := splitHeaders(m)
	e := useSendEmail{
		From: m.From, To: m.To, Cc: cc, Bcc: bcc, ReplyTo: replyTo,
		Subject: m.Subject, Headers: custom,
	}

	if m.ContentType == "plain" {
		e.Text = string(m.Body)
	} else {
		e.HTML = string(m.Body)
		e.Text = string(m.AltBody)
	}

	for _, a := range m.Attachments {
		e.Attachments = append(e.Attachments, useSendAttachment{
			Filename: a.Name,
			Content:  base64.StdEncoding.EncodeToString(a.Content),
		})
	}
	return e
}
