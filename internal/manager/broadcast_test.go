package manager

import (
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/knadh/listmonk/internal/messenger/restapi"
	"github.com/knadh/listmonk/internal/urlsign"
	"github.com/knadh/listmonk/models"
)

// fakeStore is an in-memory Store.
type fakeStore struct {
	mu     sync.Mutex
	subs   []models.Subscriber
	status string
	bc     *models.CampaignBroadcast
	counts [2]int
	saves  int
	finals []string
}

func (s *fakeStore) NextCampaigns([]int64, []int64, []int64) ([]*models.Campaign, error) {
	return nil, nil
}
func (s *fakeStore) NextSubscribers(_, last, limit int) ([]models.Subscriber, error) {
	var out []models.Subscriber
	for _, x := range s.subs {
		if x.ID > last && len(out) < limit {
			out = append(out, x)
		}
	}
	return out, nil
}
func (s *fakeStore) GetCampaign(id int) (*models.Campaign, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &models.Campaign{Status: s.status}, nil
}
func (s *fakeStore) GetAttachment(int) (models.Attachment, error) { return models.Attachment{}, nil }
func (s *fakeStore) GetInlineAttachmentByFilename(string) (models.Attachment, string, error) {
	return models.Attachment{}, "", nil
}
func (s *fakeStore) GetMediaURLByFilename(string) (string, error) { return "", nil }
func (s *fakeStore) UpdateCampaignStatus(_ int, st string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = st
	s.finals = append(s.finals, st)
	return nil
}
func (s *fakeStore) UpdateCampaignCounts(_ int, toSend, sent, _ int) error {
	s.counts = [2]int{toSend, sent}
	return nil
}
func (s *fakeStore) CreateLink(u string) (string, error) { return u, nil }
func (s *fakeStore) BlocklistSubscriber(int64) error     { return nil }
func (s *fakeStore) DeleteSubscriber(int64) error        { return nil }
func (s *fakeStore) GetBroadcast(id int, msgr string) (*models.CampaignBroadcast, error) {
	if s.bc == nil {
		s.bc = &models.CampaignBroadcast{CampaignID: id, Messenger: msgr, State: models.BroadcastStateNew}
	}
	c := *s.bc
	return &c, nil
}
func (s *fakeStore) SaveBroadcast(b *models.CampaignBroadcast) error {
	c := *b
	s.bc = &c
	s.saves++
	return nil
}

// fakeBC records calls to the provider.
type fakeBC struct {
	segments, created, sends int
	contacts                 []string
	params                   restapi.BroadcastParams
	addErr                   func(email string) error
	sendErr                  error
	status                   string
}

func (f *fakeBC) CreateSegment(string) (string, error) { f.segments++; return "seg", nil }
func (f *fakeBC) AddContact(email, _, _, _ string) error {
	if f.addErr != nil {
		if err := f.addErr(email); err != nil {
			return err
		}
	}
	f.contacts = append(f.contacts, email)
	return nil
}
func (f *fakeBC) CreateBroadcast(p restapi.BroadcastParams, _ string) (string, error) {
	f.created++
	f.params = p
	return "bc1", nil
}
func (f *fakeBC) SendBroadcast(string) error { f.sends++; return f.sendErr }
func (f *fakeBC) BroadcastStatus(string) (string, error) {
	return f.status, nil
}

func newBroadcastEnv(t *testing.T, n int) (*Manager, *fakeStore, *models.Campaign) {
	t.Helper()
	st := &fakeStore{status: models.CampaignStatusRunning}
	for i := 1; i <= n; i++ {
		st.subs = append(st.subs, models.Subscriber{
			Base:  models.Base{ID: i},
			Email: string(rune('a'+i-1)) + "@x.com",
			Name:  "Sub",
		})
	}
	signer := urlsign.New([]byte(strings.Repeat("k", 32)), false, time.Hour, "")
	m := New(Config{BatchSize: 2, UnsubURL: "https://x.com/unsub/%s/%s"}, st, nil, signer,
		log.New(io.Discard, "", 0))
	m.fnNotify = func(string, any) error { return nil }

	c := &models.Campaign{
		Base:        models.Base{ID: 1},
		UUID:        "aaaaaaaa-0000-0000-0000-000000000000",
		Name:        "camp",
		Subject:     "Hi {{ .Subscriber.FirstName }}",
		FromEmail:   "f@x.com",
		ContentType: models.CampaignContentTypeHTML,
		Messenger:   "resend" + models.BroadcastSuffix,
		Body:        `<p>Hello {{ .Subscriber.FirstName }}</p><a href="{{ UnsubscribeURL }}">u</a>`,
	}
	return m, st, c
}

func TestBroadcastHappyPath(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 5)
	bc := &fakeBC{}
	m.runBroadcast(c, bc, &bcast{})

	if bc.segments != 1 || bc.created != 1 || bc.sends != 1 || len(bc.contacts) != 5 {
		t.Fatalf("calls: %+v", bc)
	}
	if st.bc.State != models.BroadcastStateSent || st.status != models.CampaignStatusFinished {
		t.Fatalf("state=%s status=%s", st.bc.State, st.status)
	}
	if st.counts != [2]int{5, 5} {
		t.Fatalf("counts %v", st.counts)
	}
	if !strings.Contains(bc.params.HTML, bcastUnsubPlaceholder) || strings.Contains(bc.params.HTML, "x.com/unsub") {
		t.Fatalf("unsubscribe not replaced: %s", bc.params.HTML)
	}
	if !strings.Contains(bc.params.HTML, bcastFirstName) || !strings.Contains(bc.params.Subject, bcastFirstName) {
		t.Fatalf("merge tags missing: %q / %q", bc.params.HTML, bc.params.Subject)
	}
	if bc.params.SegmentID != "seg" {
		t.Fatalf("segment %q", bc.params.SegmentID)
	}
}

func TestBroadcastResumesAfterContactFailure(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 5)
	fail := true
	bc := &fakeBC{addErr: func(e string) error {
		if e == "c@x.com" && fail {
			return &restapi.HTTPError{Status: 403, Msg: "forbidden"}
		}
		return nil
	}}
	m.runBroadcast(c, bc, &bcast{})
	if st.status != models.CampaignStatusPaused || bc.sends != 0 || bc.created != 0 {
		t.Fatalf("status=%s sends=%d created=%d", st.status, bc.sends, bc.created)
	}
	if st.bc.LastError == "" || st.bc.SyncedThrough != 2 || st.bc.Contacts != 2 {
		t.Fatalf("state %+v", st.bc)
	}

	// Resume: only the remaining contacts are added, the segment is reused.
	fail = false
	st.status = models.CampaignStatusRunning
	bc.contacts = nil
	m.runBroadcast(c, bc, &bcast{})
	if bc.segments != 1 || len(bc.contacts) != 3 || bc.sends != 1 || st.status != models.CampaignStatusFinished {
		t.Fatalf("resume: segments=%d contacts=%v sends=%d status=%s", bc.segments, bc.contacts, bc.sends, st.status)
	}
	if st.counts[1] != 5 {
		t.Fatalf("counts %v", st.counts)
	}
}

func TestBroadcastSkipsRejectedContacts(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 3)
	bc := &fakeBC{addErr: func(e string) error {
		if e == "b@x.com" {
			return &restapi.HTTPError{Status: 422, Msg: "invalid"}
		}
		return nil
	}}
	m.runBroadcast(c, bc, &bcast{})
	if len(bc.contacts) != 2 || bc.sends != 1 || st.status != models.CampaignStatusFinished {
		t.Fatalf("contacts=%v sends=%d status=%s", bc.contacts, bc.sends, st.status)
	}
}

func TestBroadcastUnknownSendOutcome(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 2)
	bc := &fakeBC{sendErr: errors.Join(restapi.ErrUnknownOutcome, errors.New("timeout"))}
	m.runBroadcast(c, bc, &bcast{})
	if st.status != models.CampaignStatusPaused || st.bc.State != models.BroadcastStateSending || bc.sends != 1 {
		t.Fatalf("status=%s state=%s sends=%d", st.status, st.bc.State, bc.sends)
	}

	// The provider says it went out: finish without sending again.
	st.status = models.CampaignStatusRunning
	bc.sendErr, bc.status = nil, "queued"
	m.runBroadcast(c, bc, &bcast{})
	if bc.sends != 1 || st.status != models.CampaignStatusFinished || st.bc.State != models.BroadcastStateSent {
		t.Fatalf("sends=%d status=%s state=%s", bc.sends, st.status, st.bc.State)
	}
}

func TestBroadcastUnknownOutcomeStillDraft(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 2)
	bc := &fakeBC{sendErr: restapi.ErrUnknownOutcome}
	m.runBroadcast(c, bc, &bcast{})

	st.status = models.CampaignStatusRunning
	bc.sendErr, bc.status = nil, "draft"
	m.runBroadcast(c, bc, &bcast{})
	if bc.sends != 2 || bc.created != 1 || st.status != models.CampaignStatusFinished {
		t.Fatalf("sends=%d created=%d status=%s", bc.sends, bc.created, st.status)
	}
}

func TestBroadcastNeverSendsTwice(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 2)
	st.bc = &models.CampaignBroadcast{CampaignID: 1, State: models.BroadcastStateSent, BroadcastID: "bc1", Contacts: 2}
	bc := &fakeBC{}
	m.runBroadcast(c, bc, &bcast{})
	if bc.sends != 0 || bc.created != 0 || len(bc.contacts) != 0 || st.status != models.CampaignStatusFinished {
		t.Fatalf("%+v status=%s", bc, st.status)
	}
}

func TestBroadcastRejectedSendCanBeRetried(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 2)
	bc := &fakeBC{sendErr: &restapi.HTTPError{Status: 422, Msg: "bad"}}
	m.runBroadcast(c, bc, &bcast{})
	if st.status != models.CampaignStatusPaused || st.bc.State != models.BroadcastStateReady {
		t.Fatalf("status=%s state=%s", st.status, st.bc.State)
	}
	st.status = models.CampaignStatusRunning
	bc.sendErr = nil
	m.runBroadcast(c, bc, &bcast{})
	if bc.created != 1 || bc.sends != 2 || st.status != models.CampaignStatusFinished {
		t.Fatalf("created=%d sends=%d status=%s", bc.created, bc.sends, st.status)
	}
}

func TestBroadcastStopsWhenPaused(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 5)
	st.status = models.CampaignStatusPaused
	bc := &fakeBC{}
	m.runBroadcast(c, bc, &bcast{})
	if bc.created != 0 || bc.sends != 0 || st.status != models.CampaignStatusPaused {
		t.Fatalf("%+v status=%s", bc, st.status)
	}
}

func TestBroadcastAttachmentsRejected(t *testing.T) {
	m, st, c := newBroadcastEnv(t, 2)
	c.Attachments = []models.Attachment{{Name: "a.pdf"}}
	bc := &fakeBC{}
	m.runBroadcast(c, bc, &bcast{})
	if bc.segments != 0 || st.status != models.CampaignStatusPaused {
		t.Fatalf("%+v status=%s", bc, st.status)
	}
}
