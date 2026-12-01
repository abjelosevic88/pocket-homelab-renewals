package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-renewals/internal/config"
	"github.com/abjelosevic88/pocket-homelab-renewals/internal/store"
)

// newRecordsApp is newApp behind a Pocket Core that vouches for link tokens
// pcx_<alice|bob>_<records|out> (pocket:records / move:export) from Pocket Insights.
func newRecordsApp(t *testing.T) *app {
	t.Helper()
	coreSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/auth/introspect" {
			io.WriteString(w, `{}`)
			return
		}
		var in struct{ Token string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		parts := strings.Split(in.Token, "_")
		scope := map[string]string{"records": core.ScopeRecords, "out": core.ScopeMoveExport}
		if len(parts) != 3 || parts[0] != "pcx" || scope[parts[2]] == "" {
			io.WriteString(w, `{"active":false}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"active": true, "kind": "delegated", "audience": "renewals", "scope": scope[parts[2]],
			"user": map[string]any{"id": 1, "sub": parts[1] + "@example.com", "email": parts[1] + "@example.com", "name": parts[1], "role": "member"},
			"app":  map[string]any{"id": 12, "slug": "insights", "name": "Pocket Insights"}})
	}))
	t.Cleanup(coreSrv.Close)
	return newApp(t, func(c *config.Config) { c.CoreURL = coreSrv.URL })
}

// recordsAnswer reads the route as that token.
func (a *app) recordsAnswer(tok string) (core.RecordList, string) {
	a.t.Helper()
	code, raw := a.moveRaw(tok, "GET", core.RecordsPath, "", nil)
	if code != 200 {
		a.t.Fatalf("GET %s → %d %s", core.RecordsPath, code, raw)
	}
	var out core.RecordList
	if err := json.Unmarshal(raw, &out); err != nil {
		a.t.Fatal(err)
	}
	return out, string(raw)
}

const recordsPrivate = "PRIVATE-c0ffee"

// seedRecords gives a person a subscription renewed once (with a Money
// payment, a calendar event, a task, a document and a contact) and an
// undated, unpriced one. Private things sit in the number, the links and notes.
func (a *app) seedRecords(uid int64, title string) (renewal, history int64) {
	a.t.Helper()
	ctx := context.Background()
	doc, contact, cost := int64(41), int64(7), int64(9900)
	r := &store.Renewal{Title: title, Kind: "subscription", Holder: "Ana", Provider: "Microsoft", Number: recordsPrivate + "-number",
		IssuedOn: "2025-03-01", ExpiresOn: store.AddDays(store.Today(), 40), RenewN: 1, RenewUnit: "year", AutoRenews: true, LeadDays: 14,
		Cost: &cost, Currency: "", RenewURL: "https://example.com/renew?token=" + recordsPrivate, Notes: recordsPrivate + " notes",
		DocumentID: &doc, DocumentTitle: recordsPrivate + " scan", ContactID: &contact, ContactName: "Microsoft support", NeedsCheck: true,
		Source: "money", SourceRef: "money:subscription:12", SourceURL: "https://money.test/s/12?k=" + recordsPrivate, FoundBy: "a payment"}
	if err := a.st.CreateRenewal(ctx, uid, r); err != nil {
		a.t.Fatal(err)
	}
	ev, task, tx := int64(3), int64(9), int64(88)
	_ = a.st.SetCalendar(ctx, uid, r.ID, &ev, store.Today())
	_ = a.st.SetTask(ctx, uid, r.ID, &task)
	h := &store.History{RenewalID: r.ID, RenewedOn: "2026-03-01", OldExpires: "2026-03-01", NewExpires: "2027-03-01", Cost: 9900, Currency: "BAM",
		Note: recordsPrivate + " history note", Source: "web"}
	if err := a.st.InsertHistory(ctx, uid, h); err != nil {
		a.t.Fatal(err)
	}
	_ = a.st.SetHistoryMoney(ctx, uid, h.ID, &tx)
	if err := a.st.CreateRenewal(ctx, uid, &store.Renewal{Title: "Library card", Kind: "membership", Archived: true}); err != nil {
		a.t.Fatal(err)
	}
	return r.ID, h.ID
}

func TestRecordsContract(t *testing.T) {
	a := newRecordsApp(t)
	ar, ah := a.seedRecords(a.ids["Alice"], "Microsoft 365")
	br, bh := a.seedRecords(a.ids["Bob"], "Bob's gym")

	out, raw := a.recordsAnswer("pcx_alice_records")
	if out.Format != "pocket-records/1" || out.Meta["schema_version"] != "1" || !out.Filtered || !out.Full || out.Meta["app"] != "pocket-renewals" || out.Meta["currency"] != "EUR" {
		t.Fatalf("answer: %+v", out)
	}
	seen := map[string]map[string]bool{}
	ids := map[string]map[string]bool{}
	filled := map[string]map[string]bool{}
	for _, c := range out.Changes {
		if seen[c.Kind] == nil {
			seen[c.Kind], ids[c.Kind], filled[c.Kind] = map[string]bool{}, map[string]bool{}, map[string]bool{}
		}
		ids[c.Kind][c.ID] = true
		for _, p := range core.RecordPaths(c.Record) {
			seen[c.Kind][p] = true
		}
		for k, v := range c.Record.(map[string]any) {
			if v != nil && v != "" {
				filled[c.Kind][k] = true
			}
		}
		// a record without its own currency is in the person's
		if cur := c.Record.(map[string]any)["currency"]; cur == "" || cur == nil {
			t.Errorf("%s %s without a currency", c.Kind, c.ID)
		}
	}
	for kind, fields := range a.s.records().Contract() {
		for _, f := range fields {
			if !seen[kind][f] || !filled[kind][f] {
				t.Errorf("%s.%s is listed but not sent with a value", kind, f)
			}
		}
	}
	// only Alice's
	s := func(n int64) string { return strconv.FormatInt(n, 10) }
	if !ids["renewal"][s(ar)] || ids["renewal"][s(br)] || len(ids["renewal"]) != 2 || !ids["history"][s(ah)] || ids["history"][s(bh)] || len(ids["history"]) != 1 {
		t.Errorf("ids: %v", ids)
	}
	for _, bad := range []string{recordsPrivate, "Bob's gym", "number", "notes", "renew_url", "source_url", "document_title", "found_by", "note"} {
		if strings.Contains(raw, bad) {
			t.Errorf("%q went out: %s", bad, raw)
		}
	}

	// pocket:records reaches the route and nothing else; move:export does not reach it
	for _, c := range []struct {
		tok, method, path string
		want              int
	}{
		{"pcx_alice_records", "GET", core.RecordsPath, 200},
		{"pcx_alice_records", "POST", core.RecordsPath, 405},
		{"pcx_alice_records", "GET", "/api/v1/export.json", 403},
		{"pcx_alice_records", "GET", "/api/v1/export.csv", 403},
		{"pcx_alice_records", "GET", core.PortablePath, 403},
		{"pcx_alice_records", "GET", "/api/v1/renewals", 403},
		{"pcx_alice_records", "GET", "/api/v1/pocket/search?q=microsoft", 403},
		{"pcx_alice_out", "GET", core.RecordsPath, 403},
		{"pcx_alice_out", "GET", "/api/v1/export.json", 200},
		{"", "GET", core.RecordsPath, 401},
	} {
		if code, body := a.moveRaw(c.tok, c.method, c.path, "", nil); code != c.want {
			t.Errorf("%s %s %s → %d, want %d (%s)", c.tok, c.method, c.path, code, c.want, body)
		}
	}
	// a person signed in reads their own
	if got, _ := a.recordsAnswer(a.bob); got.Meta["count"].(float64) != 3 {
		t.Errorf("bob: %v", got.Meta)
	}
}

func TestRecordsOffer(t *testing.T) {
	a, fc := newCapApp(t)
	if err := a.s.registerWithCore(context.Background()); err != nil {
		t.Fatal(err)
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	offers, _ := fc.manifest["offers"].([]any)
	for _, o := range offers {
		if o.(map[string]any)["scope"] == core.ScopeRecords {
			return
		}
	}
	t.Fatalf("no pocket:records offer in %v", offers)
}
