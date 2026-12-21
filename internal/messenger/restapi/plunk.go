package restapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"mime"
	"net/http"
	"strings"

	"github.com/knadh/listmonk/models"
)

const (
	// ProviderPlunk is the open source Plunk (useplunk.com).
	ProviderPlunk = "plunk"

	plunkRootURL = "https://next-api.useplunk.com"
)

func init() {
	Register(ProviderPlunk, func(Options) (Backend, error) { return &plunk{}, nil })
}

// plunk is the Backend for Plunk's transactional API (POST /v1/send),
// authenticated with a secret key (sk_...). It has no Cc/Bcc, no separate text
// part and no batch endpoint.
type plunk struct{}

type plunkAddr struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

type plunkSend struct {
	To          []plunkAddr       `json:"to"`
	From        plunkAddr         `json:"from"`
	Subject     string            `json:"subject"`
	Body        string            `json:"body"`
	Reply       string            `json:"reply,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Attachments []plunkAttachment `json:"attachments,omitempty"`
}

type plunkAttachment struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // Base64.
	ContentType string `json:"contentType"`
	ContentID   string `json:"contentId,omitempty"`
	Disposition string `json:"disposition,omitempty"`
}

func (*plunk) DefaultRootURL() string { return plunkRootURL }

func (*plunk) Auth(h http.Header, key string) { h.Set("Authorization", "Bearer "+key) }

func (*plunk) IdempotencyHeader() string { return "Idempotency-Key" }

func (*plunk) MaxBatch() int { return 0 }

func (*plunk) CanBatch(models.Message) bool { return false }

func (*plunk) Batch([]models.Message) (Request, error) {
	return Request{}, errors.New("plunk: batching is not supported")
}

func (*plunk) ErrMessage(b []byte) string { return errMessage(b) }

func (*plunk) Single(m models.Message) (Request, error) {
	cc, bcc, replyTo, custom := splitHeaders(m)
	if len(cc) > 0 || len(bcc) > 0 {
		return Request{}, errors.New("plunk: Cc and Bcc are not supported")
	}

	from, err := parseAddr(m.From)
	if err != nil {
		return Request{}, errors.New("plunk: invalid From address")
	}

	s := plunkSend{
		From:    plunkAddr{Name: from.Name, Email: from.Address},
		Subject: m.Subject,
		Headers: custom,
	}
	for _, t := range m.To {
		a, err := parseAddr(t)
		if err != nil {
			return Request{}, errors.New("plunk: invalid recipient address")
		}
		s.To = append(s.To, plunkAddr{Name: a.Name, Email: a.Address})
	}
	if len(replyTo) > 0 {
		if a, err := parseAddr(replyTo[0]); err == nil {
			s.Reply = a.Address
		}
	}

	// Plunk's body is HTML only. A plain text message is wrapped, escaped.
	if m.ContentType == "plain" {
		s.Body = `<div style="white-space:pre-wrap">` + html.EscapeString(string(m.Body)) + `</div>`
	} else {
		s.Body = string(m.Body)
	}

	for _, a := range m.Attachments {
		ct := "application/octet-stream"
		if v := a.Header.Get("Content-Type"); v != "" {
			if mt, _, err := mime.ParseMediaType(v); err == nil {
				ct = mt
			}
		}
		pa := plunkAttachment{
			Filename: a.Name, ContentType: ct, Disposition: "attachment",
			Content: base64.StdEncoding.EncodeToString(a.Content),
		}
		if id := strings.Trim(strings.TrimSpace(a.Header.Get("Content-Id")), "<>"); a.IsInline && id != "" {
			pa.ContentID, pa.Disposition = id, "inline"
		}
		s.Attachments = append(s.Attachments, pa)
	}

	b, err := json.Marshal(s)
	return Request{Path: "/v1/send", Body: b}, err
}
