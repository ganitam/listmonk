package restapi

import (
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"strings"

	"github.com/knadh/listmonk/models"
)

const (
	// ProviderResend is the name of the Resend provider.
	ProviderResend = "resend"

	resendRootURL    = "https://api.resend.com"
	resendEmailsPath = "/emails"
	resendBatchPath  = "/emails/batch"

	// Resend's batch endpoint accepts up to 100 emails per request.
	resendMaxBatch = 100

	hdrCc      = "Cc"
	hdrBcc     = "Bcc"
	hdrReplyTo = "Reply-To"

	// Tag names used to attribute Resend's webhook events back to the
	// campaign and subscriber. Resend tag values may only contain ASCII
	// letters, numbers, underscores and dashes, which holds for UUIDs.
	TagCampaign   = "listmonk_campaign"
	TagSubscriber = "listmonk_subscriber"
)

func init() {
	Register(ProviderResend, func(Options) (Backend, error) { return &resend{}, nil })
}

// skipHeaders are headers that are either set by the provider itself or are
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

// resend is the Backend for https://resend.com/docs/api-reference.
type resend struct{}

// resendEmail is the JSON payload for Resend's "send email" endpoint.
type resendEmail struct {
	From        string             `json:"from"`
	To          []string           `json:"to"`
	Cc          []string           `json:"cc,omitempty"`
	Bcc         []string           `json:"bcc,omitempty"`
	ReplyTo     []string           `json:"reply_to,omitempty"`
	Subject     string             `json:"subject"`
	HTML        string             `json:"html,omitempty"`
	Text        string             `json:"text,omitempty"`
	Headers     map[string]string  `json:"headers,omitempty"`
	Tags        []resendTag        `json:"tags,omitempty"`
	Attachments []resendAttachment `json:"attachments,omitempty"`
}

type resendTag struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type resendAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // Base64 encoded.
	ContentType string `json:"content_type,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
}

func (*resend) DefaultRootURL() string { return resendRootURL }

func (*resend) Auth(h http.Header, apiKey string) {
	h.Set("Authorization", "Bearer "+apiKey)
}

func (*resend) IdempotencyHeader() string { return "Idempotency-Key" }

func (*resend) MaxBatch() int { return resendMaxBatch }

// CanBatch: Resend's batch endpoint doesn't support attachments.
func (*resend) CanBatch(m models.Message) bool { return len(m.Attachments) == 0 }

func (*resend) ErrMessage(b []byte) string { return errMessage(b) }

func (r *resend) Single(m models.Message) (Request, error) {
	b, err := json.Marshal(r.email(m))
	return Request{Path: resendEmailsPath, Body: b}, err
}

func (r *resend) Batch(ms []models.Message) (Request, error) {
	list := make([]resendEmail, 0, len(ms))
	for _, m := range ms {
		list = append(list, r.email(m))
	}
	b, err := json.Marshal(list)
	return Request{Path: resendBatchPath, Body: b}, err
}

func (r *resend) email(m models.Message) resendEmail {
	e := resendEmail{
		From:    m.From,
		To:      m.To,
		Subject: m.Subject,
	}

	// Resend takes HTML and plain text as separate fields. Like the SMTP
	// messenger, the body is plain text for the "plain" content type, and
	// HTML (with the optional alt body as text) otherwise.
	if m.ContentType == "plain" {
		e.Text = string(m.Body)
	} else {
		e.HTML = string(m.Body)
		e.Text = string(m.AltBody)
	}

	r.applyHeaders(&e, m)

	if len(m.Attachments) > 0 {
		e.Attachments = make([]resendAttachment, 0, len(m.Attachments))
		for _, a := range m.Attachments {
			e.Attachments = append(e.Attachments, makeResendAttachment(a))
		}
	}

	return e
}

// applyHeaders maps the message's headers (List-Unsubscribe, X-Listmonk-*,
// custom campaign headers etc.) on to the request. Cc, Bcc and Reply-To have
// dedicated fields in the Resend API. Headers that Resend manages are dropped.
// The campaign and subscriber UUIDs are also sent as tags, which Resend echoes
// back in its webhook events.
func (*resend) applyHeaders(e *resendEmail, m models.Message) {
	for k, v := range m.Headers {
		if len(v) == 0 {
			continue
		}
		key := textprotoCanonical(k)

		switch key {
		case hdrCc:
			e.Cc = append(e.Cc, splitAddrs(v...)...)
			continue
		case hdrBcc:
			e.Bcc = append(e.Bcc, splitAddrs(v...)...)
			continue
		case hdrReplyTo:
			e.ReplyTo = append(e.ReplyTo, splitAddrs(v...)...)
			continue
		}

		if _, skip := skipHeaders[key]; skip {
			continue
		}
		if e.Headers == nil {
			e.Headers = make(map[string]string)
		}
		// Same as the SMTP messenger, only the first value is used.
		e.Headers[k] = v[0]

		switch key {
		case textprotoCanonical(models.EmailHeaderCampaignUUID):
			e.Tags = appendTag(e.Tags, TagCampaign, v[0])
		case textprotoCanonical(models.EmailHeaderSubscriberUUID):
			e.Tags = appendTag(e.Tags, TagSubscriber, v[0])
		}
	}
}

// appendTag adds a tag if the value is one Resend accepts (ASCII letters,
// numbers, underscores, dashes; max 256 chars), so that an odd custom value
// can't get the whole message rejected.
func appendTag(tags []resendTag, name, val string) []resendTag {
	val = strings.TrimSpace(val)
	if val == "" || len(val) > 256 {
		return tags
	}
	for _, c := range val {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return tags
		}
	}
	return append(tags, resendTag{Name: name, Value: val})
}

// makeResendAttachment converts an attachment to the Resend format. The
// content type and (for inline images) the content ID come from the MIME
// header that listmonk builds for each attachment.
func makeResendAttachment(a models.Attachment) resendAttachment {
	out := resendAttachment{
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
