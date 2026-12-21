package restapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"

	"github.com/knadh/listmonk/models"
)

const (
	// ProviderFreesend is the self-hosted Freesend (github.com/mokshablr/Freesend),
	// an API in front of your own SMTP server.
	ProviderFreesend = "freesend"

	// ProviderFreeResend is the self-hosted FreeResend
	// (github.com/eibrahim/freeresend), a Resend-like API in front of AWS SES.
	ProviderFreeResend = "freeresend"
)

func init() {
	Register(ProviderFreesend, newSelfHosted(ProviderFreesend, &freesend{}))
	Register(ProviderFreeResend, newSelfHosted(ProviderFreeResend, &freeResend{}))
}

// newSelfHosted returns a factory for a backend that has no public default
// URL: the URL of the user's own instance is required.
func newSelfHosted(name string, b Backend) Factory {
	return func(o Options) (Backend, error) {
		if o.RootURL == "" {
			return nil, errors.New(name + ": root_url is required (the URL of your own instance)")
		}
		return b, nil
	}
}

func errNoBatch(p string) error { return errors.New(p + ": batching is not supported") }

// attachmentType returns the media type of an attachment.
func attachmentType(a models.Attachment) string {
	if v := a.Header.Get("Content-Type"); v != "" {
		if mt, _, err := mime.ParseMediaType(v); err == nil {
			return mt
		}
	}
	return "application/octet-stream"
}

// ---------------------------------------------------------------- Freesend

// freesend: POST /api/send-email with a Bearer key. It takes the addresses as
// strings (comma separated for several), and has no custom headers, so
// List-Unsubscribe and other custom headers can't be passed on.
type freesend struct{}

type freesendMail struct {
	FromName    string             `json:"fromName,omitempty"`
	FromEmail   string             `json:"fromEmail"`
	To          string             `json:"to"`
	Cc          string             `json:"cc,omitempty"`
	Bcc         string             `json:"bcc,omitempty"`
	ReplyTo     string             `json:"replyTo,omitempty"`
	Subject     string             `json:"subject"`
	HTML        string             `json:"html,omitempty"`
	Text        string             `json:"text,omitempty"`
	Attachments []freesendAttached `json:"attachments,omitempty"`
}

type freesendAttached struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // Base64.
	ContentType string `json:"contentType,omitempty"`
	ContentID   string `json:"contentId,omitempty"`
}

func (*freesend) DefaultRootURL() string { return "" }

func (*freesend) Auth(h http.Header, key string) { h.Set("Authorization", "Bearer "+key) }

func (*freesend) IdempotencyHeader() string { return "" }

func (*freesend) MaxBatch() int { return 0 }

func (*freesend) CanBatch(models.Message) bool { return false }

func (*freesend) Batch([]models.Message) (Request, error) { return Request{}, errNoBatch("freesend") }

func (*freesend) ErrMessage(b []byte) string { return errMessage(b) }

func (*freesend) Single(m models.Message) (Request, error) {
	from, err := parseAddr(m.From)
	if err != nil {
		return Request{}, errors.New("freesend: invalid From address")
	}
	cc, bcc, replyTo, _ := splitHeaders(m)

	e := freesendMail{
		FromName: from.Name, FromEmail: from.Address,
		To: strings.Join(m.To, ", "), Cc: strings.Join(cc, ", "), Bcc: strings.Join(bcc, ", "),
		ReplyTo: strings.Join(replyTo, ", "), Subject: m.Subject,
	}
	if m.ContentType == "plain" {
		e.Text = string(m.Body)
	} else {
		e.HTML = string(m.Body)
		e.Text = string(m.AltBody)
	}

	for _, a := range m.Attachments {
		fa := freesendAttached{
			Filename: a.Name, Content: base64.StdEncoding.EncodeToString(a.Content),
			ContentType: attachmentType(a),
		}
		if a.IsInline {
			fa.ContentID = strings.Trim(strings.TrimSpace(a.Header.Get("Content-Id")), "<>")
		}
		e.Attachments = append(e.Attachments, fa)
	}

	b, err := json.Marshal(e)
	return Request{Path: "/api/send-email", Body: b}, err
}

// -------------------------------------------------------------- FreeResend

// freeResend: POST /api/emails with a Bearer key. The addresses must be bare
// e-mail addresses (no display names, so the From name is dropped) and there
// are no custom headers.
type freeResend struct{}

type freeResendMail struct {
	From        string               `json:"from"`
	To          []string             `json:"to"`
	Cc          []string             `json:"cc,omitempty"`
	Bcc         []string             `json:"bcc,omitempty"`
	ReplyTo     []string             `json:"reply_to,omitempty"`
	Subject     string               `json:"subject"`
	HTML        string               `json:"html,omitempty"`
	Text        string               `json:"text,omitempty"`
	Attachments []freeResendAttached `json:"attachments,omitempty"`
}

type freeResendAttached struct {
	Filename    string `json:"filename"`
	Content     string `json:"content"` // Base64.
	ContentType string `json:"contentType,omitempty"`
}

func (*freeResend) DefaultRootURL() string { return "" }

func (*freeResend) Auth(h http.Header, key string) { h.Set("Authorization", "Bearer "+key) }

func (*freeResend) IdempotencyHeader() string { return "" }

func (*freeResend) MaxBatch() int { return 0 }

func (*freeResend) CanBatch(models.Message) bool { return false }

func (*freeResend) Batch([]models.Message) (Request, error) {
	return Request{}, errNoBatch("freeresend")
}

func (*freeResend) ErrMessage(b []byte) string { return errMessage(b) }

func bareAddrs(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, s := range list {
		a, err := parseAddr(s)
		if err != nil {
			return nil, errors.New("invalid address '" + s + "'")
		}
		out = append(out, a.Address)
	}
	return out, nil
}

func (*freeResend) Single(m models.Message) (Request, error) {
	from, err := parseAddr(m.From)
	if err != nil {
		return Request{}, errors.New("freeresend: invalid From address")
	}
	cc, bcc, replyTo, _ := splitHeaders(m)

	e := freeResendMail{From: from.Address, Subject: m.Subject}
	for _, p := range []struct {
		in  []string
		out *[]string
	}{{m.To, &e.To}, {cc, &e.Cc}, {bcc, &e.Bcc}, {replyTo, &e.ReplyTo}} {
		if *p.out, err = bareAddrs(p.in); err != nil {
			return Request{}, errors.New("freeresend: " + err.Error())
		}
	}

	if m.ContentType == "plain" {
		e.Text = string(m.Body)
	} else {
		e.HTML = string(m.Body)
		e.Text = string(m.AltBody)
	}
	for _, a := range m.Attachments {
		e.Attachments = append(e.Attachments, freeResendAttached{
			Filename: a.Name, Content: base64.StdEncoding.EncodeToString(a.Content),
			ContentType: attachmentType(a),
		})
	}

	b, err := json.Marshal(e)
	return Request{Path: "/api/emails", Body: b}, err
}
