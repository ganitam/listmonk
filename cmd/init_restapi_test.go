package main

import (
	"encoding/json"
	"testing"

	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"
)

func loadKo(t *testing.T, js string) *koanf.Koanf {
	t.Helper()

	var m map[string]any
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	ko := koanf.New(".")
	if err := ko.Load(confmap.Provider(m, "."), nil); err != nil {
		t.Fatal(err)
	}
	return ko
}

// REST API senders stored in the DB settings are registered as messengers,
// and disabled ones are skipped.
func TestInitRESTMessengers(t *testing.T) {
	ko := loadKo(t, `{"rest_api":[
		{"enabled":true,"name":"sendone","provider":"resend","api_key":"re_1","timeout":"5s","batch_size":50},
		{"enabled":false,"name":"off","provider":"resend","api_key":"re_2"},
		{"enabled":true,"name":"sendtwo","api_key":"re_3","root_url":"https://proxy.example.com"}
	]}`)

	msgrs := initRESTMessengers(ko)
	if len(msgrs) != 2 {
		t.Fatalf("messengers = %d, want 2", len(msgrs))
	}
	if msgrs[0].Name() != "sendone" || msgrs[1].Name() != "sendtwo" {
		t.Errorf("names = %q, %q", msgrs[0].Name(), msgrs[1].Name())
	}

	if got := initRESTMessengers(koanf.New(".")); len(got) != 0 {
		t.Errorf("expected no messengers, got %d", len(got))
	}
}

// Senders saved by the earlier "resend" settings tab keep working, with the
// same names (campaigns refer to messengers by name).
func TestInitRESTMessengersLegacyResendKey(t *testing.T) {
	ko := loadKo(t, `{"resend":[{"enabled":true,"name":"oldname","api_key":"re_1"}],"rest_api":[]}`)

	msgrs := initRESTMessengers(ko)
	if len(msgrs) != 1 || msgrs[0].Name() != "oldname" {
		t.Fatalf("legacy senders not loaded: %v", msgrs)
	}

	// Once rest_api has items, the legacy key is ignored.
	ko = loadKo(t, `{"resend":[{"enabled":true,"name":"oldname","api_key":"re_1"}],
		"rest_api":[{"enabled":true,"name":"newname","provider":"resend","api_key":"re_2"}]}`)
	msgrs = initRESTMessengers(ko)
	if len(msgrs) != 1 || msgrs[0].Name() != "newname" {
		t.Fatalf("rest_api should win over the legacy key: %v", msgrs)
	}
}
