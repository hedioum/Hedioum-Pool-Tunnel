package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPlace(t *testing.T) {
	body, status := "", 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	ask := func(i int) *Place {
		return askPlace(context.Background(), srv.Client(), srv.URL, placeSources[i].parse)
	}
	body = `{"ip":"203.0.113.1","city":"Frankfurt am Main","country":"DE","org":"AS64500 Example Hosting GmbH"}`
	if p := ask(0); p == nil || *p != (Place{"DE", "Frankfurt am Main", "Example Hosting GmbH"}) {
		t.Errorf("%+v", p)
	}
	body = `{"country":"DE","city":"` + strings.Repeat("x", 500) + `\n"}`
	if p := ask(0); p == nil || len([]rune(p.City)) != 40 {
		t.Errorf("%+v", p)
	}
	status = 429
	if p := ask(0); p != nil {
		t.Errorf("%+v", p)
	}
	status, body = 200, "fl=1\nloc=FI\ntls=x\n"
	if p := ask(1); p == nil || p.Country != "FI" {
		t.Errorf("%+v", p)
	}
	body = "<html>"
	if ask(0) != nil || ask(1) != nil {
		t.Error("nonsense was accepted")
	}
}
