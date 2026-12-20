package main

import (
	"encoding/json"
	"testing"

	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/v2"
)

// Resend senders stored in the DB settings are registered as messengers,
// and disabled ones are skipped.
func TestInitResendMessengers(t *testing.T) {
	var m map[string]any
	js := `{"resend":[
		{"enabled":true,"name":"sendone","api_key":"re_1","timeout":"5s"},
		{"enabled":false,"name":"off","api_key":"re_2"},
		{"enabled":true,"name":"sendtwo","api_key":"re_3","root_url":"https://proxy.example.com"}
	]}`
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	ko := koanf.New(".")
	if err := ko.Load(confmap.Provider(m, "."), nil); err != nil {
		t.Fatal(err)
	}

	msgrs := initResendMessengers(ko)
	if len(msgrs) != 2 {
		t.Fatalf("messengers = %d, want 2", len(msgrs))
	}
	if msgrs[0].Name() != "sendone" || msgrs[1].Name() != "sendtwo" {
		t.Errorf("names = %q, %q", msgrs[0].Name(), msgrs[1].Name())
	}

	// No resend settings at all.
	if got := initResendMessengers(koanf.New(".")); len(got) != 0 {
		t.Errorf("expected no messengers, got %d", len(got))
	}
}
