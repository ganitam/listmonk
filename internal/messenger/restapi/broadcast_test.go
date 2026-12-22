package restapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type bcReq struct {
	Method, Path string
	Body         map[string]any
}

func newBC(t *testing.T, h func(w http.ResponseWriter, r *http.Request, n int)) (*BroadcastClient, *[]bcReq) {
	t.Helper()
	var (
		mu   sync.Mutex
		reqs []bcReq
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		reqs = append(reqs, bcReq{r.Method, r.URL.Path, body})
		n := len(reqs)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("missing auth")
		}
		h(w, r, n)
	}))
	t.Cleanup(srv.Close)

	m, err := New(Options{Name: "r", Provider: ProviderResend, APIKey: "k", RootURL: srv.URL, MaxMsgRetries: 2})
	if err != nil {
		t.Fatal(err)
	}
	m.sleep = func(time.Duration) {}
	bc, ok := m.Broadcast()
	if !ok {
		t.Fatal("no broadcast support")
	}
	return bc, &reqs
}

func TestBroadcastFlow(t *testing.T) {
	bc, reqs := newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		switch {
		case r.URL.Path == "/segments":
			w.Write([]byte(`{"object":"segment","id":"seg1"}`))
		case r.URL.Path == "/broadcasts" && r.Method == "POST":
			w.Write([]byte(`{"id":"b1"}`))
		case r.URL.Path == "/broadcasts/b1" && r.Method == "GET":
			w.Write([]byte(`{"id":"b1","status":"Draft"}`))
		default:
			w.Write([]byte(`{"id":"x"}`))
		}
	})

	if id, err := bc.CreateSegment("s"); err != nil || id != "seg1" {
		t.Fatalf("segment %q %v", id, err)
	}
	if err := bc.AddContact("a@b.com", "A", "", "seg1"); err != nil {
		t.Fatal(err)
	}
	id, err := bc.CreateBroadcast(BroadcastParams{SegmentID: "seg1", From: "f@x.com", Subject: "S", HTML: "<p>x</p>", Name: "n"}, "idem")
	if err != nil || id != "b1" {
		t.Fatalf("create %q %v", id, err)
	}
	if st, err := bc.BroadcastStatus("b1"); err != nil || st != "draft" {
		t.Fatalf("status %q %v", st, err)
	}
	if err := bc.SendBroadcast("b1"); err != nil {
		t.Fatal(err)
	}

	r := *reqs
	if c := r[1].Body; c["email"] != "a@b.com" || c["first_name"] != "A" || c["unsubscribed"] != nil || c["last_name"] != nil {
		t.Fatalf("contact body %v", c)
	}
	if b := r[2].Body; b["send"] != false || b["segment_id"] != "seg1" || b["text"] != nil {
		t.Fatalf("broadcast body %v", b)
	}
	if r[4].Path != "/broadcasts/b1/send" {
		t.Fatalf("send path %s", r[4].Path)
	}
}

func TestAddContactExistingFallsBack(t *testing.T) {
	bc2, reqs2 := newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		if r.URL.Path == "/contacts" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"message":"exists"}`))
			return
		}
		w.Write([]byte(`{"id":"x"}`))
	})
	if err := bc2.AddContact("a+b@x.com", "", "", "seg"); err != nil {
		t.Fatal(err)
	}
	r := *reqs2
	if len(r) != 2 || r[1].Path != "/contacts/a+b@x.com/segments/seg" && r[1].Path != "/contacts/a%2Bb@x.com/segments/seg" {
		t.Fatalf("unexpected requests %+v", r)
	}
}

func TestAddContactAuthErrorNoFallback(t *testing.T) {
	bc, reqs := newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"message":"no"}`))
	})
	err := bc.AddContact("a@b.com", "", "", "seg")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 403 || len(*reqs) != 1 {
		t.Fatalf("err=%v reqs=%d", err, len(*reqs))
	}
}

func TestSendNotRetriedOn5xx(t *testing.T) {
	bc, reqs := newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		w.WriteHeader(http.StatusBadGateway)
	})
	err := bc.SendBroadcast("b1")
	if !errors.Is(err, ErrUnknownOutcome) || len(*reqs) != 1 {
		t.Fatalf("err=%v reqs=%d", err, len(*reqs))
	}
}

func TestSendRetriedOn429AndRejection(t *testing.T) {
	bc, reqs := newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"id":"b1"}`))
	})
	if err := bc.SendBroadcast("b1"); err != nil || len(*reqs) != 2 {
		t.Fatalf("err=%v reqs=%d", err, len(*reqs))
	}

	bc, _ = newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		w.Write([]byte(`{"message":"bad"}`))
	})
	err := bc.SendBroadcast("b1")
	var he *HTTPError
	if !errors.As(err, &he) || errors.Is(err, ErrUnknownOutcome) || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("err=%v", err)
	}
}

func TestBroadcastOnlyResend(t *testing.T) {
	m, err := New(Options{Name: "p", Provider: "plunk", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Broadcast(); ok {
		t.Fatal("plunk must not support broadcasts")
	}
}

func TestListUnsubscribedPaginates(t *testing.T) {
	page := func(prefix string, n int, unsubEvery int) string {
		var items []string
		for i := 0; i < n; i++ {
			id := prefix + string(rune('a'+i%26)) + string(rune('a'+i/26))
			items = append(items, `{"id":"`+id+`","email":"`+id+`@x.com","unsubscribed":`+map[bool]string{true: "true", false: "false"}[i%unsubEvery == 0]+`}`)
		}
		return `{"object":"list","data":[` + strings.Join(items, ",") + `]}`
	}
	bc, reqs := newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		if n == 1 {
			if r.URL.Query().Get("after") != "" || r.URL.Query().Get("limit") != "100" {
				t.Errorf("first query %s", r.URL.RawQuery)
			}
			w.Write([]byte(page("p", 100, 50))) // 2 unsubscribed
			return
		}
		if r.URL.Query().Get("after") != "pvd" { // id of the 100th item
			t.Errorf("after=%q", r.URL.Query().Get("after"))
		}
		w.Write([]byte(page("q", 3, 1))) // 3 unsubscribed, short page
	})
	got, err := bc.ListUnsubscribed()
	if err != nil || len(got) != 5 || len(*reqs) != 2 {
		t.Fatalf("got=%v err=%v reqs=%d", got, err, len(*reqs))
	}
	if (*reqs)[0].Method != "GET" {
		t.Fatal("must only read")
	}
}

func TestListUnsubscribedStuckCursor(t *testing.T) {
	var items []string
	for i := 0; i < 100; i++ {
		items = append(items, `{"id":"same","email":"a@x.com","unsubscribed":false}`)
	}
	bc, _ := newBC(t, func(w http.ResponseWriter, r *http.Request, n int) {
		w.Write([]byte(`{"data":[` + strings.Join(items, ",") + `]}`))
	})
	if _, err := bc.ListUnsubscribed(); err == nil {
		t.Fatal("expected pagination error")
	}
}
