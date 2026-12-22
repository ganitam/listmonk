package manager

import (
	"errors"
	"fmt"
	"html"
	"net/textproto"
	"strings"
	"sync/atomic"

	"github.com/knadh/listmonk/internal/messenger/restapi"
	"github.com/knadh/listmonk/models"
)

// Broadcaster delivers a campaign as one provider-side broadcast: the
// subscribers are copied to a segment ("audience") at the provider, a single
// broadcast is created for it and then sent. It is the alternative to
// sending one e-mail per subscriber through a Messenger.
type Broadcaster interface {
	CreateSegment(name string) (string, error)
	AddContact(email, first, last, segmentID string) error
	CreateBroadcast(p restapi.BroadcastParams, idem string) (string, error)
	SendBroadcast(id string) error
	BroadcastStatus(id string) (string, error)
}

const (
	// Subscribers are added to the provider's segment one by one; the
	// progress is saved every so many contacts.
	broadcastCheckpoint = 25

	// Placeholders the provider replaces per recipient.
	bcastUnsubPlaceholder = "{{{RESEND_UNSUBSCRIBE_URL}}}"
	bcastFirstName        = "{{{contact.first_name|there}}}"
	bcastLastName         = "{{{contact.last_name|}}}"
	bcastEmail            = "{{{contact.email}}}"
)

// bcast tracks a campaign being delivered as a broadcast.
type bcast struct {
	stopped atomic.Bool
}

// AddBroadcaster registers a broadcast delivery backend under a name that
// campaigns reference as their messenger, eg: "resend#broadcast".
func (m *Manager) AddBroadcaster(name string, b Broadcaster) {
	m.pipesMut.Lock()
	defer m.pipesMut.Unlock()
	if m.broadcasters == nil {
		m.broadcasters = map[string]Broadcaster{}
	}
	m.broadcasters[name] = b
}

// HasCampaignMessenger is HasMessenger that also accepts broadcast backends.
func (m *Manager) HasCampaignMessenger(id string) bool {
	if m.HasMessenger(id) {
		return true
	}
	m.pipesMut.RLock()
	defer m.pipesMut.RUnlock()
	_, ok := m.broadcasters[id]
	return ok
}

func (m *Manager) getBroadcaster(id string) (Broadcaster, bool) {
	m.pipesMut.RLock()
	defer m.pipesMut.RUnlock()
	b, ok := m.broadcasters[id]
	return b, ok
}

// startBroadcast begins delivering a campaign as a broadcast in the
// background, unless it already is.
func (m *Manager) startBroadcast(c *models.Campaign, b Broadcaster) {
	st := &bcast{}

	m.pipesMut.Lock()
	if m.bcasts == nil {
		m.bcasts = map[int]*bcast{}
	}
	if _, ok := m.bcasts[c.ID]; ok {
		m.pipesMut.Unlock()
		return
	}
	m.bcasts[c.ID] = st
	m.pipesMut.Unlock()

	m.log.Printf("start processing campaign (%s) as a broadcast", c.Name)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				m.log.Printf("panic in broadcast campaign (%s): %v", c.Name, r)
				m.bcastPause(c, nil, fmt.Errorf("internal error: %v", r))
			}
			m.pipesMut.Lock()
			delete(m.bcasts, c.ID)
			m.pipesMut.Unlock()
		}()
		m.runBroadcast(c, b, st)
	}()
}

// bcastPause records an error on the campaign and pauses it so that an admin
// can look into it. Resuming the campaign continues where it stopped.
func (m *Manager) bcastPause(c *models.Campaign, s *models.CampaignBroadcast, err error) {
	m.log.Printf("error in broadcast campaign (%s): %v", c.Name, err)
	if s != nil {
		s.LastError = err.Error()
		if e := m.store.SaveBroadcast(s); e != nil {
			m.log.Printf("error saving broadcast state (%s): %v", c.Name, e)
		}
	}
	if e := m.store.UpdateCampaignStatus(c.ID, models.CampaignStatusPaused); e != nil {
		m.log.Printf("error pausing campaign (%s): %v", c.Name, e)
	}
	_ = m.sendNotif(c, models.CampaignStatusPaused, err.Error())
}

func (m *Manager) bcastStillRunning(c *models.Campaign, st *bcast) bool {
	if st.stopped.Load() {
		return false
	}
	cur, err := m.store.GetCampaign(c.ID)
	if err != nil {
		m.log.Printf("error fetching campaign (%s): %v", c.Name, err)
		return false
	}
	return cur.Status == models.CampaignStatusRunning || cur.Status == models.CampaignStatusScheduled
}

// runBroadcast is the resumable state machine behind a broadcast campaign:
//
//	new -> syncing (segment created, contacts added) -> ready (draft
//	broadcast created) -> sending (send requested) -> sent.
//
// Every transition is saved before the next step starts. The one step that
// must never be repeated blindly is the send: it is recorded as "sending"
// before the request, and if the outcome is unknown the campaign is paused
// and, when resumed, the broadcast's status at the provider decides.
func (m *Manager) runBroadcast(c *models.Campaign, b Broadcaster, st *bcast) {
	s, err := m.store.GetBroadcast(c.ID, c.Messenger)
	if err != nil {
		m.bcastPause(c, nil, fmt.Errorf("error reading broadcast state: %w", err))
		return
	}

	// Verify what happened to a send whose result wasn't recorded.
	if s.State == models.BroadcastStateSending {
		status, err := b.BroadcastStatus(s.BroadcastID)
		if err != nil {
			m.bcastPause(c, s, fmt.Errorf("can't verify whether broadcast %s was sent: %w", s.BroadcastID, err))
			return
		}
		if status == "draft" {
			s.State = models.BroadcastStateReady
		} else {
			s.State = models.BroadcastStateSent
		}
		s.LastError = ""
		if err := m.store.SaveBroadcast(s); err != nil {
			m.bcastPause(c, nil, err)
			return
		}
	}

	if s.State == models.BroadcastStateSent {
		m.bcastFinish(c, s)
		return
	}

	// Attachments aren't supported by broadcasts.
	if err := m.LoadInlineImages(c); err != nil {
		m.bcastPause(c, s, err)
		return
	}
	if err := c.CompileTemplate(m.TemplateFuncs(c)); err != nil {
		m.bcastPause(c, s, err)
		return
	}
	if err := m.attachMedia(c); err != nil {
		m.bcastPause(c, s, err)
		return
	}
	if len(c.Attachments) > 0 {
		m.bcastPause(c, s, errors.New("attachments and inline images are not supported when sending as a broadcast; remove them or choose the normal sending option"))
		return
	}

	// Render first, so template errors surface before anything is created at the provider.
	params, err := m.renderBroadcast(c)
	if err != nil {
		m.bcastPause(c, s, fmt.Errorf("error rendering campaign: %w", err))
		return
	}

	if s.State == models.BroadcastStateNew || s.State == models.BroadcastStateSyncing {
		if !m.bcastSync(c, s, b, st) {
			return
		}

		params.SegmentID = s.SegmentID
		id, err := b.CreateBroadcast(params, "listmonk-broadcast-"+c.UUID)
		if err != nil {
			m.bcastPause(c, s, fmt.Errorf("error creating broadcast: %w", err))
			return
		}
		s.BroadcastID, s.State, s.LastError = id, models.BroadcastStateReady, ""
		if err := m.store.SaveBroadcast(s); err != nil {
			m.bcastPause(c, nil, err)
			return
		}
	}

	// Last chance to stop: the campaign may have been paused or cancelled.
	if !m.bcastStillRunning(c, st) {
		m.log.Printf("stop processing campaign (%s)", c.Name)
		return
	}
	if s.Contacts == 0 {
		m.bcastPause(c, s, errors.New("no subscribers could be added to the broadcast audience"))
		return
	}

	s.State, s.LastError = models.BroadcastStateSending, ""
	if err := m.store.SaveBroadcast(s); err != nil {
		m.bcastPause(c, nil, err)
		return
	}
	if err := b.SendBroadcast(s.BroadcastID); err != nil {
		if errors.Is(err, restapi.ErrUnknownOutcome) {
			// Stays "sending"; resuming verifies before doing anything.
			m.bcastPause(c, s, fmt.Errorf("broadcast %s: result of the send request is unknown (check the provider dashboard, then resume): %w", s.BroadcastID, err))
			return
		}
		// Rejected, so definitely not sent.
		s.State = models.BroadcastStateReady
		m.bcastPause(c, s, fmt.Errorf("error sending broadcast %s: %w", s.BroadcastID, err))
		return
	}

	s.State, s.LastError = models.BroadcastStateSent, ""
	if err := m.store.SaveBroadcast(s); err != nil {
		// The broadcast IS sent. Don't leave it in "sending", which would pause
		// the campaign; finishing is attempted regardless.
		m.log.Printf("error saving broadcast state (%s): %v", c.Name, err)
	}
	m.bcastFinish(c, s)
}

// bcastSync creates the segment if needed and adds the campaign's
// subscribers to it, resuming from the saved checkpoint. It returns false if
// it stopped (paused, cancelled or failed).
func (m *Manager) bcastSync(c *models.Campaign, s *models.CampaignBroadcast, b Broadcaster, st *bcast) bool {
	if s.SegmentID == "" {
		name := fmt.Sprintf("listmonk %s (%s)", c.Name, strings.SplitN(c.UUID, "-", 2)[0])
		id, err := b.CreateSegment(name)
		if err != nil {
			m.bcastPause(c, s, fmt.Errorf("error creating segment: %w", err))
			return false
		}
		s.SegmentID, s.State = id, models.BroadcastStateSyncing
		if err := m.store.SaveBroadcast(s); err != nil {
			m.bcastPause(c, nil, err)
			return false
		}
	}

	var (
		skipped int
		sinceCP int
	)
	for {
		if !m.bcastStillRunning(c, st) {
			// Save progress; the API already changed the campaign's status.
			_ = m.store.SaveBroadcast(s)
			m.log.Printf("stop processing campaign (%s)", c.Name)
			return false
		}

		subs, err := m.store.NextSubscribers(c.ID, s.SyncedThrough, m.cfg.BatchSize)
		if err != nil {
			m.bcastPause(c, s, fmt.Errorf("error fetching subscribers: %w", err))
			return false
		}
		if len(subs) == 0 {
			break
		}

		for _, sub := range subs {
			if st.stopped.Load() {
				_ = m.store.SaveBroadcast(s)
				return false
			}

			first, last := splitName(sub.Name)
			if err := b.AddContact(sub.Email, first, last, s.SegmentID); err != nil {
				var he *restapi.HTTPError
				// A rejected contact (eg: invalid address) shouldn't stop the
				// campaign. Auth and rate limit failures and network errors do.
				if errors.As(err, &he) && he.Status >= 400 && he.Status < 500 &&
					he.Status != 401 && he.Status != 403 && he.Status != 429 {
					skipped++
					m.log.Printf("broadcast campaign (%s): skipping %s: %v", c.Name, sub.Email, err)
				} else {
					m.bcastPause(c, s, fmt.Errorf("error adding %s to the audience: %w", sub.Email, err))
					return false
				}
			} else {
				s.Contacts++
			}

			s.SyncedThrough = sub.ID
			if sinceCP++; sinceCP >= broadcastCheckpoint {
				sinceCP = 0
				if err := m.store.SaveBroadcast(s); err != nil {
					m.bcastPause(c, nil, err)
					return false
				}
			}
		}

		if err := m.store.SaveBroadcast(s); err != nil {
			m.bcastPause(c, nil, err)
			return false
		}
	}

	if skipped > 0 {
		s.LastError = fmt.Sprintf("%d subscribers were rejected by the provider and skipped", skipped)
	}
	return true
}

// bcastFinish records the result on the campaign and marks it finished.
func (m *Manager) bcastFinish(c *models.Campaign, s *models.CampaignBroadcast) {
	if err := m.store.UpdateCampaignCounts(c.ID, s.Contacts, s.Contacts, s.SyncedThrough); err != nil {
		m.log.Printf("error updating campaign counts (%s): %v", c.Name, err)
	}
	if err := m.store.UpdateCampaignStatus(c.ID, models.CampaignStatusFinished); err != nil {
		m.log.Printf("error finishing campaign (%s): %v", c.Name, err)
		return
	}
	m.log.Printf("campaign (%s) finished as broadcast %s to %d subscribers", c.Name, s.BroadcastID, s.Contacts)

	c.Status, c.Sent = models.CampaignStatusFinished, s.Contacts
	_ = m.sendNotif(c, models.CampaignStatusFinished, "")
}

// renderBroadcast renders the campaign once, for a placeholder subscriber, so
// that the provider fills in the per-recipient values.
func (m *Manager) renderBroadcast(c *models.Campaign) (restapi.BroadcastParams, error) {
	sub := models.Subscriber{
		UUID:  dummyUUID, // Tracking links are anonymous, as with individual tracking off.
		Email: bcastEmail,
		Name:  bcastFirstName + " " + bcastLastName,
	}
	msg, err := m.NewCampaignMessage(c, sub)
	if err != nil {
		return restapi.BroadcastParams{}, err
	}

	body := string(msg.body)
	if msg.unsubURL != "" {
		// The URL is HTML-escaped when a template puts it in an attribute.
		for _, u := range []string{msg.unsubURL, html.EscapeString(msg.unsubURL)} {
			body = strings.ReplaceAll(body, u, bcastUnsubPlaceholder)
		}
	}

	p := restapi.BroadcastParams{
		Name:    c.Name,
		From:    msg.from,
		Subject: msg.subject,
	}
	if c.ContentType == models.CampaignContentTypePlain {
		p.Text = body
	} else {
		p.HTML, p.Text = body, string(msg.altBody)
	}

	for _, set := range msg.headers {
		for k, v := range set {
			if textproto.CanonicalMIMEHeaderKey(k) == "Reply-To" && v != "" {
				p.ReplyTo = append(p.ReplyTo, v)
			}
		}
	}
	return p, nil
}

func splitName(name string) (string, string) {
	name = strings.TrimSpace(name)
	if i := strings.IndexAny(name, " \t"); i > 0 {
		return name[:i], strings.TrimSpace(name[i+1:])
	}
	return name, ""
}
