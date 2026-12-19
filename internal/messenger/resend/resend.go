// Package resend implements a Messenger that sends e-mails through the
// Resend HTTP API (https://resend.com/docs/api-reference/emails/send-email),
// as an alternative to SMTP.
package resend

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/knadh/listmonk/models"
)

const (
	// DefaultRootURL is the Resend API base URL.
	DefaultRootURL = "https://api.resend.com"

	emailsPath = "/emails"
	userAgent  = "listmonk"
)

// Options represents the Resend messenger's configuration.
type Options struct {
	Name     string        `json:"name"`
	APIKey   string        `json:"api_key"`
	RootURL  string        `json:"root_url"`
	MaxConns int           `json:"max_conns"`
	Timeout  time.Duration `json:"timeout"`
}

// Resend is a Messenger that delivers e-mails via the Resend API.
type Resend struct {
	o Options
	c *http.Client
}

// emailRequest is the JSON payload for Resend's "send email" endpoint.
type emailRequest struct {
	From        string            `json:"from"`
	To          []string          `json:"to"`
	Subject     string            `json:"subject"`
	HTML        string            `json:"html,omitempty"`
	Text        string            `json:"text,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Attachments []emailAttachment `json:"attachments,omitempty"`
}

type emailAttachment struct {
	Filename string `json:"filename"`
	Content  string `json:"content"` // Base64 encoded.
}

// New returns a new Resend messenger.
func New(o Options) (*Resend, error) {
	if strings.TrimSpace(o.APIKey) == "" {
		return nil, fmt.Errorf("resend: api_key is required")
	}
	if o.RootURL == "" {
		o.RootURL = DefaultRootURL
	}
	o.RootURL = strings.TrimRight(o.RootURL, "/")
	if o.MaxConns <= 0 {
		o.MaxConns = 10
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}

	return &Resend{
		o: o,
		c: &http.Client{
			Timeout: o.Timeout,
			Transport: &http.Transport{
				MaxIdleConnsPerHost:   o.MaxConns,
				MaxConnsPerHost:       o.MaxConns,
				ResponseHeaderTimeout: o.Timeout,
				IdleConnTimeout:       o.Timeout,
			},
		},
	}, nil
}

// Name returns the messenger's name.
func (r *Resend) Name() string {
	return r.o.Name
}

// Push sends a single message through the Resend API.
func (r *Resend) Push(m models.Message) error {
	req := emailRequest{
		From:    m.From,
		To:      m.To,
		Subject: m.Subject,
		Headers: campaignHeaders(m),
	}

	// Resend takes HTML and plain text as separate fields. Listmonk's
	// ContentType tells which one the body is; the alt body is the other.
	body := string(m.Body)
	alt := string(m.AltBody)
	if strings.EqualFold(m.ContentType, "plain") {
		req.Text = body
	} else {
		req.HTML = body
		req.Text = alt
	}

	if len(m.Attachments) > 0 {
		req.Attachments = make([]emailAttachment, 0, len(m.Attachments))
		for _, a := range m.Attachments {
			req.Attachments = append(req.Attachments, emailAttachment{
				Filename: a.Name,
				Content:  base64.StdEncoding.EncodeToString(a.Content),
			})
		}
	}

	b, err := json.Marshal(req)
	if err != nil {
		return err
	}

	return r.send(b)
}

// Flush is a no-op, since messages are sent synchronously.
func (r *Resend) Flush() error {
	return nil
}

// Close closes idle HTTP connections.
func (r *Resend) Close() error {
	r.c.CloseIdleConnections()
	return nil
}

// send POSTs the JSON payload to the Resend emails endpoint.
func (r *Resend) send(payload []byte) error {
	httpReq, err := http.NewRequest(http.MethodPost, r.o.RootURL+emailsPath, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+r.o.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", userAgent)

	resp, err := r.c.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Drain the body so the connection can be reused.
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	// Read a bounded amount of the error body for the log.
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	return fmt.Errorf("resend: API returned %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
}

// campaignHeaders flattens the campaign's configured headers into the
// single map that Resend accepts.
func campaignHeaders(m models.Message) map[string]string {
	if m.Campaign == nil || len(m.Campaign.Headers) == 0 {
		return nil
	}

	out := make(map[string]string)
	for _, h := range m.Campaign.Headers {
		for k, v := range h {
			out[k] = v
		}
	}
	return out
}
