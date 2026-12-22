package restapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"

	"github.com/knadh/listmonk/models"
)

// ProviderPostal is the self-hosted Postal mail server (postalserver.io).
const ProviderPostal = "postal"

func init() {
	Register(ProviderPostal, newPostal)
}

// postal is the Backend for Postal's legacy HTTP API (POST
// /api/v1/send/message), authenticated with a server API key
// (X-Server-API-Key). Postal is self-hosted, so the URL is required. Postal
// reports errors in an HTTP 200 response as {"status":"error","data":{...}}.
type postal struct{}

func newPostal(o Options) (Backend, error) {
	if o.RootURL == "" {
		return nil, errors.New("postal: root_url is required (eg: https://postal.example.com)")
	}
	return &postal{}, nil
}

type postalMessage struct {
	To          []string           `json:"to"`
	Cc          []string           `json:"cc,omitempty"`
	Bcc         []string           `json:"bcc,omitempty"`
	From        string             `json:"from"`
	ReplyTo     string             `json:"reply_to,omitempty"`
	Subject     string             `json:"subject"`
	PlainBody   string             `json:"plain_body,omitempty"`
	HTMLBody    string             `json:"html_body,omitempty"`
	Tag         string             `json:"tag,omitempty"`
	Headers     map[string]string  `json:"headers,omitempty"`
	Attachments []postalAttachment `json:"attachments,omitempty"`
}

type postalAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Data        string `json:"data"` // Base64.
}

func (*postal) DefaultRootURL() string { return "" }

func (*postal) Auth(h http.Header, key string) { h.Set("X-Server-API-Key", key) }

func (*postal) IdempotencyHeader() string { return "" }

func (*postal) MaxBatch() int { return 0 }

func (*postal) CanBatch(models.Message) bool { return false }

func (*postal) Batch([]models.Message) (Request, error) {
	return Request{}, errors.New("postal: batching is not supported")
}

func (*postal) ErrMessage(b []byte) string {
	var e struct {
		Data struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &e) == nil && (e.Data.Code != "" || e.Data.Message != "") {
		return e.Data.Code + ": " + e.Data.Message
	}
	return errMessage(b)
}

// CheckResponse turns {"status":"error"|"parameter-error", "data":{"code","message"}}
// into an error.
func (p *postal) CheckResponse(b []byte) error {
	var r struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("unexpected response: %s", errMessage(b))
	}
	if r.Status != "success" {
		return fmt.Errorf("API error: %s", p.ErrMessage(b))
	}
	return nil
}

func (*postal) Single(m models.Message) (Request, error) {
	cc, bcc, replyTo, custom := splitHeaders(m)

	pm := postalMessage{
		To: m.To, Cc: cc, Bcc: bcc, From: m.From, Subject: m.Subject, Headers: custom,
	}
	if len(replyTo) > 0 {
		pm.ReplyTo = replyTo[0] // Postal takes a single Reply-To.
	}
	if m.ContentType == "plain" {
		pm.PlainBody = string(m.Body)
	} else {
		pm.HTMLBody = string(m.Body)
		pm.PlainBody = string(m.AltBody)
	}
	// The campaign UUID is Postal's message "tag" for filtering.
	if v := m.Headers.Get("X-Listmonk-Campaign"); v != "" && len(v) <= 100 {
		pm.Tag = v
	}

	for _, a := range m.Attachments {
		ct := "application/octet-stream"
		if v := a.Header.Get("Content-Type"); v != "" {
			if mt, _, err := mime.ParseMediaType(v); err == nil {
				ct = mt
			}
		}
		pm.Attachments = append(pm.Attachments, postalAttachment{
			Name: a.Name, ContentType: ct, Data: base64.StdEncoding.EncodeToString(a.Content),
		})
	}

	b, err := json.Marshal(pm)
	return Request{Path: "/api/v1/send/message", Body: b}, err
}
