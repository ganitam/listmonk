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
	// ProviderReloop is Reloop (reloop.sh).
	ProviderReloop = "reloop"

	reloopRootURL = "https://reloop.sh"
)

func init() {
	Register(ProviderReloop, func(Options) (Backend, error) { return &reloop{}, nil })
}

// reloop is the Backend for Reloop's mail API (POST /api/mail/v1/send),
// authenticated with the x-api-key header (keys start with rl_).
type reloop struct{}

type reloopMail struct {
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
	Attachments []reloopAttachment `json:"attachments,omitempty"`
}

type reloopAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // Base64.
	ContentType string `json:"content_type,omitempty"`
	ContentID   string `json:"content_id,omitempty"`
}

func (*reloop) DefaultRootURL() string { return reloopRootURL }

func (*reloop) Auth(h http.Header, key string) { h.Set("x-api-key", key) }

func (*reloop) IdempotencyHeader() string { return "Idempotency-Key" }

func (*reloop) MaxBatch() int { return 0 }

func (*reloop) CanBatch(models.Message) bool { return false }

func (*reloop) Batch([]models.Message) (Request, error) {
	return Request{}, errNoBatch("reloop")
}

func (*reloop) ErrMessage(b []byte) string { return errMessage(b) }

func (*reloop) Single(m models.Message) (Request, error) {
	cc, bcc, replyTo, custom := splitHeaders(m)
	e := reloopMail{
		From: m.From, To: m.To, Cc: cc, Bcc: bcc, ReplyTo: replyTo,
		Subject: m.Subject, Headers: custom,
	}

	if m.ContentType == "plain" {
		e.Text = string(m.Body)
	} else {
		e.HTML = string(m.Body)
		e.Text = string(m.AltBody)
	}

	e.Tags = appendTag(e.Tags, TagCampaign, m.Headers.Get(models.EmailHeaderCampaignUUID))
	e.Tags = appendTag(e.Tags, TagSubscriber, m.Headers.Get(models.EmailHeaderSubscriberUUID))

	for _, a := range m.Attachments {
		ra := reloopAttachment{Filename: a.Name, Content: base64.StdEncoding.EncodeToString(a.Content)}
		if ct := a.Header.Get("Content-Type"); ct != "" {
			if mt, _, err := mime.ParseMediaType(ct); err == nil {
				ra.ContentType = mt
			}
		}
		if a.IsInline {
			ra.ContentID = strings.Trim(strings.TrimSpace(a.Header.Get("Content-Id")), "<>")
		}
		e.Attachments = append(e.Attachments, ra)
	}

	b, err := json.Marshal(e)
	return Request{Path: "/api/mail/v1/send", Body: b}, err
}
