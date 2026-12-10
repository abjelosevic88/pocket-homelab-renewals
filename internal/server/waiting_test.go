package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-renewals/internal/store"
)

// decide posts one decision about a waiting renewal and returns the answer.
func decide(a *app, tok, requestID, kind, id, action, value string) (int, map[string]any) {
	a.t.Helper()
	code, m, _ := a.call(tok, "POST", "/api/v1/pocket/waiting", map[string]any{"request_id": requestID, "kind": kind, "id": id, "action": action, "value": value})
	return code, m
}

// found adds what a scan of another app would: a renewal to check.
func (a *app) found(person string, f store.Found) string {
	a.t.Helper()
	res, r, err := a.st.UpsertFound(context.Background(), a.ids[person], f)
	if err != nil || res != store.UpsertAdded {
		a.t.Fatalf("found %q: %s %v", f.Title, res, err)
	}
	return itoa(r.ID)
}

// seedWaiting gives alice a list in every state. What waits: three that ran
// out (an ID card 400 days ago, a phone warranty 20 days ago, a gym pass
// yesterday) and three to check (a passport from Documents that has also run
// out, a lease she marked herself, a fridge warranty from Home). What does
// not: a subscription that ran out but renews by itself, insurance that is
// only coming up, an archived passport, a card with no date. Bob has one of
// each pile.
func (a *app) seedWaiting() map[string]string {
	a.t.Helper()
	today := store.Today()
	add := func(tok string, body map[string]any) string { return id(a.ok(tok, "POST", "/api/v1/renewals", body)) }
	ids := map[string]string{
		"warranty":  add(a.alice, map[string]any{"title": "Phone warranty", "kind": "warranty", "holder": "Ana", "expires_on": store.AddDays(today, -20)}),
		"idcard":    add(a.alice, map[string]any{"title": "ID card", "kind": "id_card", "holder": "Luka", "expires_on": store.AddDays(today, -400), "cost": 1500, "currency": "EUR"}),
		"gym":       add(a.alice, map[string]any{"title": "Gym", "kind": "membership", "expires_on": store.AddDays(today, -1)}),
		"netflix":   add(a.alice, map[string]any{"title": "Netflix", "kind": "subscription", "auto_renews": true, "expires_on": store.AddDays(today, -2)}),
		"insurance": add(a.alice, map[string]any{"title": "Car insurance", "kind": "insurance", "expires_on": store.AddDays(today, 10)}),
		"old":       add(a.alice, map[string]any{"title": "Old passport", "kind": "passport", "expires_on": store.AddDays(today, -900), "archived": true}),
		"library":   add(a.alice, map[string]any{"title": "Library card", "kind": "membership"}),
		"lease":     add(a.alice, map[string]any{"title": "Lease", "kind": "contract", "expires_on": store.AddDays(today, 50), "needs_check": true}),
		"bobvisa":   add(a.bob, map[string]any{"title": "Visa", "kind": "visa", "expires_on": store.AddDays(today, -5)}),
	}
	ids["fridge"] = a.found("Alice", store.Found{Ref: "home:thing:1", Source: "home", Title: "Warranty: Fridge", Kind: "warranty", ExpiresOn: store.AddDays(today, 200),
		FoundBy: "the appliance's warranty in Pocket Home"})
	ids["passport"] = a.found("Alice", store.Found{Ref: "documents:10", Source: "documents", Title: "Passport", Kind: "passport", Holder: "Alice", ExpiresOn: store.AddDays(today, -30),
		FoundBy: "the “Valid until” field in Pocket Documents"})
	ids["bobfound"] = a.found("Bob", store.Found{Ref: "home:thing:1", Source: "home", Title: "Warranty: Kettle", Kind: "warranty", ExpiresOn: store.AddDays(today, 90)})
	return ids
}

// waitingIDs are the ids of a waiting answer, in its order.
func waitingIDs(t *testing.T, m map[string]any) []string {
	t.Helper()
	var out []string
	for _, it := range items(t, m) {
		out = append(out, it["kind"].(string)+":"+it["id"].(string))
	}
	return out
}

func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPocketWaitingList(t *testing.T) {
	a := newApp(t, nil)
	// nothing kept yet: nothing waits, and the answer still says what could
	empty := a.ok(a.alice, "GET", "/api/v1/pocket/waiting", nil)
	if num(empty, "total") != 0 || len(items(t, empty)) != 0 || len(empty["kinds"].([]any)) != 2 {
		t.Fatalf("an empty list: %v", empty)
	}
	ids := a.seedWaiting()
	today := store.Today()
	w := a.ok(a.alice, "GET", "/api/v1/pocket/waiting", nil)
	// what ran out, longest ago first; then what was found, soonest date first
	want := []string{"renewal:" + ids["idcard"], "renewal:" + ids["warranty"], "renewal:" + ids["gym"],
		"found:" + ids["passport"], "found:" + ids["lease"], "found:" + ids["fridge"]}
	if got := waitingIDs(t, w); !same(got, want) || num(w, "total") != 6 || w["url"] != "/all?status=expired" {
		t.Fatalf("alice's list: %v total %v url %v, want %v", got, w["total"], w["url"], want)
	}
	// the app's own piles: every one to check, and every expired one that is
	// neither to check (the passport) nor renewing by itself (Netflix)
	counts := a.ok(a.alice, "GET", "/api/v1/overview", nil)["counts"].(map[string]any)
	if num(counts, "check") != 3 || num(counts, "expired") != 5 || len(a.list(a.alice, "/api/v1/renewals?status=expired")) != 5 ||
		len(a.list(a.alice, "/api/v1/renewals?status=check")) != 3 {
		t.Fatalf("the app's own counts: %v", counts)
	}

	card := item(t, w, "ID card (Luka)")
	if card["id"] != ids["idcard"] || card["kind"] != "renewal" || card["detail"] != "Expired on "+store.AddDays(today, -400)+" · Identity and travel" ||
		card["since"] != store.AddDays(today, -400)+"T00:00:00Z" || card["url"] != "/r/"+ids["idcard"] || card["actions"] != nil {
		t.Fatalf("the ID card: %v", card)
	}
	if it := item(t, w, "Phone warranty (Ana)"); it["detail"] != "Expired 20 days ago · Warranties" {
		t.Fatalf("the warranty: %v", it)
	}
	if it := item(t, w, "Gym"); it["detail"] != "Expired yesterday · Subscriptions" || it["since"] != store.AddDays(today, -1)+"T00:00:00Z" {
		t.Fatalf("the gym: %v", it)
	}
	fridge := item(t, w, "Warranty: Fridge")
	if fridge["kind"] != "found" || fridge["detail"] != "Expires on "+store.AddDays(today, 200)+" · found in Pocket Home" ||
		fridge["text"] != "Added by itself from Pocket Home: the appliance's warranty in Pocket Home. Check the date and the details." ||
		fridge["url"] != "/r/"+ids["fridge"] || fridge["actions"] != nil || len(fridge["since"].(string)) != len("2026-01-02T15:04:05Z") {
		t.Fatalf("the fridge: %v", fridge)
	}
	// found and run out: once, to check first
	if it := item(t, w, "Passport (Alice)"); it["kind"] != "found" || it["detail"] != "Expired 30 days ago · found in Pocket Documents" {
		t.Fatalf("the passport: %v", it)
	}
	// marked by hand: nothing would remember it, so it can only be kept
	lease := item(t, w, "Lease")
	if acts, _ := lease["actions"].([]any); len(acts) != 1 || acts[0] != "keep" || lease["detail"] != "Expires on "+store.AddDays(today, 50)+" · to check" || lease["text"] != nil {
		t.Fatalf("the lease: %v", lease)
	}
	// the kinds and what can be done come with every answer
	kinds := w["kinds"].([]any)
	rk, fk := kinds[0].(map[string]any), kinds[1].(map[string]any)
	ra, fa := rk["actions"].([]any), fk["actions"].([]any)
	if rk["kind"] != "renewal" || rk["one"] != "expired renewal" || len(ra) != 2 || fk["kind"] != "found" || len(fa) != 2 {
		t.Fatalf("kinds: %v", kinds)
	}
	if r0, r1 := ra[0].(map[string]any), ra[1].(map[string]any); r0["action"] != "renewed" || r0["label"] != "Renewed" || r0["input"] != "date" || r0["style"] != "primary" ||
		r1["action"] != "archive" || r1["label"] != "No longer needed" || r1["input"] != nil || r1["style"] != nil {
		t.Fatalf("what can be done about an expired one: %v", ra)
	}
	if f0, f1 := fa[0].(map[string]any), fa[1].(map[string]any); f0["action"] != "keep" || f0["label"] != "Keep" || f0["style"] != "primary" ||
		f1["action"] != "dismiss" || f1["label"] != "Not mine" || f1["style"] != "danger" {
		t.Fatalf("what can be done about a found one: %v", fa)
	}

	// the limit cuts the items, never the total
	if got := a.ok(a.alice, "GET", "/api/v1/pocket/waiting?limit=2", nil); !same(waitingIDs(t, got), want[:2]) || num(got, "total") != 6 {
		t.Fatalf("limit 2: %v", got)
	}
	if got := a.ok(a.alice, "GET", "/api/v1/pocket/waiting?limit=4", nil); !same(waitingIDs(t, got), want[:4]) || num(got, "total") != 6 {
		t.Fatalf("limit 4: %v", got)
	}
	// bob sees his own two and nothing of alice's
	b := a.ok(a.bob, "GET", "/api/v1/pocket/waiting", nil)
	if got := waitingIDs(t, b); !same(got, []string{"renewal:" + ids["bobvisa"], "found:" + ids["bobfound"]}) || num(b, "total") != 2 {
		t.Fatalf("bob's list: %v", b)
	}
	// only found ones wait: the page is the one that lists them
	a.expect(204, a.bob, "DELETE", "/api/v1/renewals/"+ids["bobvisa"], nil)
	if b := a.ok(a.bob, "GET", "/api/v1/pocket/waiting", nil); b["url"] != "/all?status=check" || num(b, "total") != 1 {
		t.Fatalf("bob with nothing expired: %v", b)
	}
}

// renewalOf reads one renewal with its history.
func (a *app) renewalOf(tok, id string) (map[string]any, []any) {
	a.t.Helper()
	m := a.ok(tok, "GET", "/api/v1/renewals/"+id, nil)
	h, _ := m["history"].([]any)
	return m["renewal"].(map[string]any), h
}

func TestPocketDecideExpired(t *testing.T) {
	a := newApp(t, nil)
	ids := a.seedWaiting()
	today := store.Today()
	until := store.AddDays(today, 3650)

	// a date that is not in the future is refused with a sentence; nothing moves
	for i, bad := range []string{store.AddDays(today, -1), today, "2001-01-01"} {
		code, m := decide(a, a.alice, "req-past-00000000"+itoa(int64(i)), "renewal", ids["idcard"], "renewed", bad)
		if code != 400 || m["error"] != "the new end date must be after today" {
			t.Fatalf("renewed until %s: %d %v", bad, code, m)
		}
	}
	if code, m := decide(a, a.alice, "req-nodate-0000001", "renewal", ids["idcard"], "renewed", ""); code != 400 {
		t.Fatalf("renewed with no date: %d %v", code, m)
	}
	if rn, h := a.renewalOf(a.alice, ids["idcard"]); rn["status"] != "expired" || len(h) != 0 {
		t.Fatalf("a refused date moved it: %v %v", rn, h)
	}

	// renewed: the date moves on with a history entry at the usual cost, and it leaves the list
	code, m := decide(a, a.alice, "req-renewed-000001", "renewal", ids["idcard"], "renewed", until)
	if code != 200 || m["line"] != "Renewed until "+until || m["waiting"] != nil || m["url"] != "/r/"+ids["idcard"] {
		t.Fatalf("renewed: %d %v", code, m)
	}
	rn, h := a.renewalOf(a.alice, ids["idcard"])
	if rn["expires_on"] != until || rn["status"] != "ok" || len(h) != 1 {
		t.Fatalf("after renewed: %v %v", rn, h)
	}
	if e := h[0].(map[string]any); e["old_expires"] != store.AddDays(today, -400) || e["new_expires"] != until || e["renewed_on"] != today || num(e, "cost") != 1500 || e["source"] != "web" {
		t.Fatalf("the history entry: %v", e)
	}
	w := a.ok(a.alice, "GET", "/api/v1/pocket/waiting", nil)
	if got := waitingIDs(t, w); num(w, "total") != 5 || got[0] != "renewal:"+ids["warranty"] {
		t.Fatalf("the list after renewed: %v", got)
	}
	// the same request again: the same answer, not a second renewal
	if code, again := decide(a, a.alice, "req-renewed-000001", "renewal", ids["idcard"], "renewed", until); code != 200 || again["line"] != m["line"] || again["url"] != m["url"] {
		t.Fatalf("a retry: %d %v", code, again)
	}
	if _, h := a.renewalOf(a.alice, ids["idcard"]); len(h) != 1 {
		t.Fatalf("a retry renewed it again: %v", h)
	}
	// the same request id for something else
	if code, m := decide(a, a.alice, "req-renewed-000001", "renewal", ids["idcard"], "renewed", store.AddDays(today, 10)); code != 400 || m["error"] != "this request was already used for another decision" {
		t.Fatalf("the request id with another date: %d %v", code, m)
	}
	// a new request for what no longer waits
	for _, action := range []string{"renewed", "archive"} {
		if code, m := decide(a, a.alice, "req-gone-00000000"+action, "renewal", ids["idcard"], action, until); code != 404 || m["error"] != "this no longer waits" {
			t.Fatalf("%s on a renewed one: %d %v", action, code, m)
		}
	}
	if _, h := a.renewalOf(a.alice, ids["idcard"]); len(h) != 1 {
		t.Fatalf("a decision on what no longer waits was made: %v", h)
	}

	// no longer needed: archived, kept with what it was, off the list
	code, m = decide(a, a.alice, "req-archive-000001", "renewal", ids["warranty"], "archive", "")
	if code != 200 || m["line"] != "Archived" || m["waiting"] != nil || m["url"] != "/r/"+ids["warranty"] {
		t.Fatalf("archive: %d %v", code, m)
	}
	if rn, _ := a.renewalOf(a.alice, ids["warranty"]); rn["archived"] != true || rn["status"] != "archived" || rn["expires_on"] != store.AddDays(today, -20) || rn["holder"] != "Ana" {
		t.Fatalf("after archive: %v", rn)
	}
	if code, again := decide(a, a.alice, "req-archive-000001", "renewal", ids["warranty"], "archive", ""); code != 200 || again["line"] != "Archived" {
		t.Fatalf("archive again: %d %v", code, again)
	}
	if code, m := decide(a, a.alice, "req-archive-000002", "renewal", ids["warranty"], "archive", ""); code != 404 {
		t.Fatalf("a new archive of an archived one: %d %v", code, m)
	}
	// a value sent with an action that takes none is dropped
	if code, m := decide(a, a.alice, "req-archive-000003", "renewal", ids["gym"], "archive", "2030-01-01"); code != 200 || m["line"] != "Archived" {
		t.Fatalf("archive with a stray value: %d %v", code, m)
	}
	if w := a.ok(a.alice, "GET", "/api/v1/pocket/waiting", nil); num(w, "total") != 3 || w["url"] != "/all?status=check" {
		t.Fatalf("the list after all three: %v", waitingIDs(t, w))
	}
}

func TestPocketDecideFound(t *testing.T) {
	a := newApp(t, nil)
	ids := a.seedWaiting()
	ctx := context.Background()

	// keep: looked at, on the list as it is, off the pile
	code, m := decide(a, a.alice, "req-keep-000000001", "found", ids["fridge"], "keep", "")
	if code != 200 || m["line"] != "Kept" || m["waiting"] != nil || m["url"] != "/r/"+ids["fridge"] {
		t.Fatalf("keep: %d %v", code, m)
	}
	if rn, _ := a.renewalOf(a.alice, ids["fridge"]); rn["needs_check"] != false || rn["archived"] != false || rn["source"] != "home" {
		t.Fatalf("after keep: %v", rn)
	}
	if code, again := decide(a, a.alice, "req-keep-000000001", "found", ids["fridge"], "keep", ""); code != 200 || again["line"] != "Kept" {
		t.Fatalf("keep again: %d %v", code, again)
	}
	if code, m := decide(a, a.alice, "req-keep-000000002", "found", ids["fridge"], "dismiss", ""); code != 404 {
		t.Fatalf("dismissing a kept one: %d %v", code, m)
	}

	// found and run out: kept, it goes on waiting as an expired renewal
	if code, m := decide(a, a.alice, "req-notyet-0000001", "renewal", ids["passport"], "renewed", store.AddDays(store.Today(), 3650)); code != 404 {
		t.Fatalf("renewing what is still to check: %d %v", code, m)
	}
	code, m = decide(a, a.alice, "req-keep-000000003", "found", ids["passport"], "keep", "")
	if code != 200 || m["line"] != "Kept" || m["waiting"] != true {
		t.Fatalf("keep an expired one: %d %v", code, m)
	}
	w := a.ok(a.alice, "GET", "/api/v1/pocket/waiting", nil)
	if it := item(t, w, "Passport (Alice)"); it["kind"] != "renewal" || it["id"] != ids["passport"] || num(w, "total") != 5 {
		t.Fatalf("the kept passport: %v total %v", it, w["total"])
	}
	if code, m := decide(a, a.alice, "req-keep-000000004", "renewal", ids["passport"], "archive", ""); code != 200 {
		t.Fatalf("archiving the kept passport: %d %v", code, m)
	}

	// not mine: off the list, remembered, and a scan does not bring it back
	oven := a.found("Alice", store.Found{Ref: "home:thing:2", Source: "home", Title: "Warranty: Oven", Kind: "warranty", ExpiresOn: store.AddDays(store.Today(), 300)})
	code, m = decide(a, a.alice, "req-dismiss-000001", "found", oven, "dismiss", "")
	if code != 200 || m["line"] != "Taken off your list" || m["waiting"] != nil || m["url"] != "/find" {
		t.Fatalf("dismiss: %d %v", code, m)
	}
	a.expect(404, a.alice, "GET", "/api/v1/renewals/"+oven, nil)
	if gone := a.list(a.alice, "/api/v1/dismissed"); len(gone) != 1 || gone[0].(map[string]any)["source_ref"] != "home:thing:2" {
		t.Fatalf("remembered: %v", gone)
	}
	if res, _, _ := a.st.UpsertFound(ctx, a.ids["Alice"], store.Found{Ref: "home:thing:2", Source: "home", Title: "Warranty: Oven", Kind: "warranty", ExpiresOn: store.AddDays(store.Today(), 300)}); res != store.UpsertDismissed {
		t.Fatalf("a scan after dismiss: %s", res)
	}
	if code, again := decide(a, a.alice, "req-dismiss-000001", "found", oven, "dismiss", ""); code != 200 || again["line"] != "Taken off your list" {
		t.Fatalf("dismiss again: %d %v", code, again)
	}
	if code, m := decide(a, a.alice, "req-dismiss-000002", "found", oven, "keep", ""); code != 404 {
		t.Fatalf("keeping a dismissed one: %d %v", code, m)
	}

	// one marked by hand would be gone for good: it can be kept, not dismissed
	if code, m := decide(a, a.alice, "req-dismiss-000003", "found", ids["lease"], "dismiss", ""); code != 400 || m["error"] != "this one was not found in another app; keep it, or delete it in Pocket Renewals" {
		t.Fatalf("dismissing the lease: %d %v", code, m)
	}
	if rn, _ := a.renewalOf(a.alice, ids["lease"]); rn["needs_check"] != true {
		t.Fatalf("the lease after a refused dismiss: %v", rn)
	}
	if code, m := decide(a, a.alice, "req-keep-000000005", "found", ids["lease"], "keep", ""); code != 200 || m["line"] != "Kept" {
		t.Fatalf("keeping the lease: %d %v", code, m)
	}
	if w := a.ok(a.alice, "GET", "/api/v1/pocket/waiting", nil); num(w, "total") != 3 {
		t.Fatalf("what is left: %v", waitingIDs(t, w))
	}
}

// Only what waits can be decided, only by its person, only with its kind's actions.
func TestPocketDecideOnlyWhatWaits(t *testing.T) {
	a := newApp(t, nil)
	ids := a.seedWaiting()
	until := store.AddDays(store.Today(), 365)
	n := 0
	try := func(tok, kind, id, action, value string) (int, map[string]any) {
		n++
		return decide(a, tok, "req-only-000000"+itoa(int64(1000+n)), kind, id, action, value)
	}
	before := func(tok string) string {
		b, _ := json.Marshal(a.list(tok, "/api/v1/renewals?archived=1"))
		return string(b)
	}
	alice, bob := before(a.alice), before(a.bob)
	for _, c := range []struct{ tok, kind, id, action, value, why string }{
		// a second person, with the first person's ids
		{a.bob, "renewal", ids["idcard"], "renewed", until, "bob renews alice's ID card"},
		{a.bob, "renewal", ids["idcard"], "archive", "", "bob archives alice's ID card"},
		{a.bob, "found", ids["fridge"], "keep", "", "bob keeps alice's fridge"},
		{a.bob, "found", ids["fridge"], "dismiss", "", "bob dismisses alice's fridge"},
		{a.alice, "renewal", ids["bobvisa"], "archive", "", "alice archives bob's visa"},
		// hers, but not waiting
		{a.alice, "renewal", ids["insurance"], "renewed", until, "only coming up"},
		{a.alice, "renewal", ids["insurance"], "archive", "", "only coming up"},
		{a.alice, "renewal", ids["netflix"], "renewed", until, "renews by itself"},
		{a.alice, "renewal", ids["old"], "renewed", until, "archived"},
		{a.alice, "renewal", ids["library"], "archive", "", "no date"},
		{a.alice, "found", ids["insurance"], "keep", "", "never found"},
		{a.alice, "found", ids["insurance"], "dismiss", "", "never found"},
		// waiting, in the other pile
		{a.alice, "found", ids["idcard"], "keep", "", "an expired one as found"},
		{a.alice, "found", ids["idcard"], "dismiss", "", "an expired one as found"},
		{a.alice, "renewal", ids["fridge"], "archive", "", "a found one as expired"},
		// no such renewal
		{a.alice, "renewal", "999999", "archive", "", "an unknown id"},
		{a.alice, "renewal", "0" + ids["idcard"], "archive", "", "an id the list never gave"},
		{a.alice, "renewal", "abc", "archive", "", "not an id"},
		{a.alice, "found", "-1", "keep", "", "not an id"},
	} {
		if code, m := try(c.tok, c.kind, c.id, c.action, c.value); code != 404 || m["error"] != "this no longer waits" {
			t.Errorf("%s: %d %v, want 404", c.why, code, m)
		}
	}
	// what the route checks itself: the kind's own actions, a kind, a request id
	for _, c := range []struct{ kind, id, action, value string }{
		{"renewal", ids["idcard"], "keep", ""},
		{"renewal", ids["idcard"], "dismiss", ""},
		{"renewal", ids["idcard"], "delete", ""},
		{"found", ids["fridge"], "renewed", until},
		{"found", ids["fridge"], "archive", ""},
		{"memo", ids["idcard"], "archive", ""},
		{"", ids["idcard"], "archive", ""},
		{"renewal", "", "archive", ""},
		{"renewal", ids["idcard"], "renewed", "next year"},
	} {
		if code, m := try(a.alice, c.kind, c.id, c.action, c.value); code != 400 {
			t.Errorf("%v: %d %v, want 400", c, code, m)
		}
	}
	if code, m := decide(a, a.alice, "short", "renewal", ids["idcard"], "archive", ""); code != 400 {
		t.Errorf("a short request id: %d %v", code, m)
	}
	if got := before(a.alice); got != alice {
		t.Errorf("alice's renewals changed:\n%s\n%s", alice, got)
	}
	if got := before(a.bob); got != bob {
		t.Errorf("bob's renewals changed:\n%s\n%s", bob, got)
	}
	// a request id is each person's own: bob's use of one alice used acts on his visa only
	if code, m := decide(a, a.alice, "req-shared-0000001", "renewal", ids["idcard"], "archive", ""); code != 200 {
		t.Fatalf("alice: %d %v", code, m)
	}
	if code, m := decide(a, a.bob, "req-shared-0000001", "renewal", ids["bobvisa"], "archive", ""); code != 200 || m["url"] != "/r/"+ids["bobvisa"] {
		t.Fatalf("bob with the same request id: %d %v", code, m)
	}
	if code, m := decide(a, a.bob, "req-shared-0000001", "renewal", ids["idcard"], "archive", ""); code != 400 {
		t.Fatalf("bob with his request id for alice's card: %d %v", code, m)
	}
}

// Two taps at once on the same renewal: one is made, the other no longer waits.
func TestPocketDecideTwiceAtOnce(t *testing.T) {
	a := newApp(t, nil)
	ids := a.seedWaiting()
	until := store.AddDays(store.Today(), 365)
	codes := make([]int, 8)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// two share each request id, as a retry that crosses the first try does
			codes[i], _ = decide(a, a.alice, "req-atonce-00000"+itoa(int64(i/2)), "renewal", ids["idcard"], "renewed", until)
		}()
	}
	wg.Wait()
	done := 0
	for _, c := range codes {
		switch c {
		case 200:
			done++
		case 404:
		default:
			t.Fatalf("answers: %v", codes)
		}
	}
	if _, h := a.renewalOf(a.alice, ids["idcard"]); len(h) != 1 || done < 1 || done > 2 {
		t.Fatalf("renewed %d times, %d said done (%v)", len(h), done, codes)
	}
}

// A decision tells the bus what the app's own button tells it, once.
func TestPocketDecideEvent(t *testing.T) {
	cfg := testConfig(t.TempDir())
	cfg.CoreURL = "http://core.invalid"
	st := openTestStore(t, cfg)
	s := New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	ctx := context.Background()
	if err := s.core.Init(ctx); err != nil {
		t.Fatal(err)
	}
	u := &store.User{Email: "ana@example.com", Name: "Ana", Role: "admin"}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	tok, _, _ := st.CreateAPIToken(ctx, u.ID, "t")
	ts := httptest.NewServer(s.Router())
	t.Cleanup(ts.Close)
	a := &app{t: t, url: ts.URL, s: s, st: st}
	today := store.Today()
	rid := id(a.ok(tok, "POST", "/api/v1/renewals", map[string]any{"title": "Passport", "kind": "passport", "expires_on": store.AddDays(today, -3)}))
	for range 2 {
		if code, m := decide(a, tok, "req-event-00000001", "renewal", rid, "renewed", store.AddDays(today, 3650)); code != 200 {
			t.Fatalf("renewed → %d %v", code, m)
		}
	}
	rows, err := st.DB.QueryContext(ctx, `SELECT body FROM pocket_outbox ORDER BY created_at, rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	renewed := 0
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			t.Fatal(err)
		}
		var ev struct {
			Topic   string
			Payload map[string]any
		}
		if err := json.Unmarshal(b, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Topic != "renewals.renewed" {
			continue
		}
		renewed++
		if ev.Payload["title"] != "Passport" || ev.Payload["expires_on"] != store.AddDays(today, 3650) || ev.Payload["old_expires"] != store.AddDays(today, -3) || ev.Payload["user_email"] != "ana@example.com" {
			t.Errorf("payload = %v", ev.Payload)
		}
	}
	if renewed != 1 {
		t.Fatalf("renewals.renewed events = %d, want 1", renewed)
	}
}

// A link token with pocket:waiting may read the list and nothing else; one
// with pocket:decide may decide and nothing else, not even read the list.
func TestPocketWaitingLinkTokens(t *testing.T) {
	a, _ := newCapApp(t)
	ids := a.seedWaiting()
	today := store.Today()
	until := store.AddDays(today, 365)
	n := 0
	choice := func(kind, id, action, value string) map[string]any {
		n++
		return map[string]any{"request_id": "req-link-0000000" + itoa(int64(1000+n)), "kind": kind, "id": id, "action": action, "value": value}
	}
	for _, c := range []struct {
		tok, method, path string
		body              any
		want              int
	}{
		{"pcx_alice_waiting", "GET", "/api/v1/pocket/waiting", nil, 200},
		{"pcx_alice_waiting", "GET", "/api/v1/pocket/waiting?limit=1", nil, 200},
		{"pcx_alice_waiting", "POST", "/api/v1/pocket/waiting", choice("renewal", ids["gym"], "archive", ""), 403},
		{"pcx_alice_decide", "GET", "/api/v1/pocket/waiting", nil, 403},
		{"pcx_alice_decide", "POST", "/api/v1/pocket/waiting", choice("renewal", ids["gym"], "archive", ""), 200},
		// the route takes nothing but GET and POST
		{"pcx_alice_decide", "PUT", "/api/v1/pocket/waiting", choice("renewal", ids["warranty"], "archive", ""), 405},
		{"pcx_alice_decide", "DELETE", "/api/v1/pocket/waiting", nil, 405},
		{"pcx_alice_waiting", "GET", "/api/v1/auth/me", nil, 200},
		// the other capabilities' routes
		{"pcx_alice_waiting", "GET", "/api/v1/pocket/widget", nil, 403},
		{"pcx_alice_waiting", "GET", "/api/v1/pocket/search?q=warranty", nil, 403},
		{"pcx_alice_waiting", "GET", "/api/v1/pocket/day/" + today, nil, 403},
		{"pcx_alice_decide", "GET", "/api/v1/pocket/widget", nil, 403},
		{"pcx_alice_decide", "GET", "/api/v1/pocket/search?q=warranty", nil, 403},
		{"pcx_alice_decide", "POST", "/api/v1/pocket/capture", map[string]any{"request_id": "req-0000000000000001", "kind": "renewal", "text": "Domain example.org"}, 403},
		// the rest of the app, the routes the decisions run through included
		{"pcx_alice_waiting", "GET", "/api/v1/overview", nil, 403},
		{"pcx_alice_waiting", "GET", "/api/v1/renewals", nil, 403},
		{"pcx_alice_waiting", "GET", "/api/v1/renewals/" + ids["warranty"], nil, 403},
		{"pcx_alice_waiting", "GET", "/api/v1/dismissed", nil, 403},
		{"pcx_alice_decide", "GET", "/api/v1/renewals", nil, 403},
		{"pcx_alice_decide", "GET", "/api/v1/renewals/" + ids["warranty"], nil, 403},
		{"pcx_alice_decide", "POST", "/api/v1/renewals", map[string]any{"title": "x"}, 403},
		{"pcx_alice_decide", "PUT", "/api/v1/renewals/" + ids["warranty"], map[string]any{"archived": true}, 403},
		{"pcx_alice_decide", "DELETE", "/api/v1/renewals/" + ids["warranty"], nil, 403},
		{"pcx_alice_decide", "POST", "/api/v1/renewals/" + ids["warranty"] + "/renew", map[string]any{"expires_on": until}, 403},
		{"pcx_alice_decide", "POST", "/api/v1/renewals/checked", map[string]any{"all": true}, 403},
		{"pcx_alice_decide", "POST", "/api/v1/dismissed/restore", map[string]any{"all": true}, 403},
		{"pcx_alice_decide", "GET", "/api/v1/settings", nil, 403},
		{"pcx_alice_decide", "GET", "/api/v1/export.json", nil, 403},
		// no other scope opens the list or a decision
		{"pcx_alice_search", "GET", "/api/v1/pocket/waiting", nil, 403},
		{"pcx_alice_widget", "GET", "/api/v1/pocket/waiting", nil, 403},
		{"pcx_alice_read", "GET", "/api/v1/pocket/waiting", nil, 403},
		{"pcx_alice_capture", "POST", "/api/v1/pocket/waiting", choice("renewal", ids["warranty"], "archive", ""), 403},
		{"pcx_alice_write", "POST", "/api/v1/pocket/waiting", choice("renewal", ids["warranty"], "archive", ""), 403},
		{"pcx_nobody", "GET", "/api/v1/pocket/waiting", nil, 401},
	} {
		if code, m, _ := a.call(c.tok, c.method, c.path, c.body); code != c.want {
			t.Errorf("%s %s %s → %d, want %d (%v)", c.tok, c.method, c.path, code, c.want, m)
		}
	}
	// only the one allowed decision was made
	if rn, _ := a.renewalOf(a.alice, ids["gym"]); rn["archived"] != true {
		t.Fatalf("the allowed decision: %v", rn)
	}
	if rn, _ := a.renewalOf(a.alice, ids["warranty"]); rn["archived"] != false || rn["status"] != "expired" {
		t.Fatalf("a refused request changed the warranty: %v", rn)
	}
	if n := len(a.list(a.alice, "/api/v1/renewals?status=check")); n != 3 {
		t.Fatalf("a refused request checked them: %d", n)
	}
	// the tokens act for their person only
	if w := a.ok("pcx_alice_waiting", "GET", "/api/v1/pocket/waiting", nil); num(w, "total") != 5 {
		t.Fatalf("alice through the link: %v", waitingIDs(t, w))
	}
	if w := a.ok("pcx_bob_waiting", "GET", "/api/v1/pocket/waiting", nil); !same(waitingIDs(t, w), []string{"renewal:" + ids["bobvisa"], "found:" + ids["bobfound"]}) {
		t.Fatalf("bob through the link: %v", waitingIDs(t, w))
	}
	if code, m, _ := a.call("pcx_bob_decide", "POST", "/api/v1/pocket/waiting", choice("renewal", ids["warranty"], "archive", "")); code != 404 || m["error"] != "this no longer waits" {
		t.Fatalf("bob's link on alice's warranty: %d %v", code, m)
	}
	if code, m, _ := a.call("pcx_bob_decide", "POST", "/api/v1/pocket/waiting", choice("found", ids["fridge"], "dismiss", "")); code != 404 {
		t.Fatalf("bob's link on alice's fridge: %d %v", code, m)
	}
	// the person decides, so it reaches what Hub never added: her own and what a scan found
	if code, m, _ := a.call("pcx_alice_decide", "POST", "/api/v1/pocket/waiting", choice("renewal", ids["warranty"], "renewed", until)); code != 200 || m["line"] != "Renewed until "+until {
		t.Fatalf("renewed through the link: %d %v", code, m)
	}
	if rn, h := a.renewalOf(a.alice, ids["warranty"]); rn["expires_on"] != until || len(h) != 1 || h[0].(map[string]any)["source"] != "hub" {
		t.Fatalf("after renewed through the link: %v %v", rn, h)
	}
	if code, m, _ := a.call("pcx_alice_decide", "POST", "/api/v1/pocket/waiting", choice("found", ids["fridge"], "keep", "")); code != 200 || m["line"] != "Kept" {
		t.Fatalf("keep through the link: %d %v", code, m)
	}
	if rn, _ := a.renewalOf(a.alice, ids["fridge"]); rn["needs_check"] != false || rn["source"] != "home" {
		t.Fatalf("after keep through the link: %v", rn)
	}
}

func TestPocketWaitingLinkScopes(t *testing.T) {
	req := func(m, p string) *http.Request { return httptest.NewRequest(m, p, nil) }
	for _, c := range []struct {
		scope string
		r     *http.Request
		want  bool
	}{
		{core.ScopeWaiting, req("GET", "/api/v1/pocket/waiting"), true},
		{core.ScopeWaiting, req("GET", "/api/v1/pocket/waiting?limit=5"), true},
		{core.ScopeWaiting, req("HEAD", "/api/v1/pocket/waiting"), true},
		{core.ScopeDecide, req("POST", "/api/v1/pocket/waiting"), true},
		{core.ScopeWaiting, req("POST", "/api/v1/pocket/waiting"), false},
		{core.ScopeDecide, req("GET", "/api/v1/pocket/waiting"), false},
		{core.ScopeDecide, req("PUT", "/api/v1/pocket/waiting"), false},
		{core.ScopeDecide, req("DELETE", "/api/v1/pocket/waiting"), false},
		{core.ScopeWaiting, req("GET", "/api/v1/pocket/waiting/1"), false},
		{core.ScopeDecide, req("POST", "/api/v1/pocket/waiting/1"), false},
		{core.ScopeWaiting, req("GET", "/api/v1/renewals"), false},
		{core.ScopeWaiting, req("GET", "/api/v1/overview"), false},
		{core.ScopeWaiting, req("GET", "/api/v1/pocket/widget"), false},
		{core.ScopeDecide, req("POST", "/api/v1/renewals"), false},
		{core.ScopeDecide, req("PUT", "/api/v1/renewals/1"), false},
		{core.ScopeDecide, req("DELETE", "/api/v1/renewals/1"), false},
		{core.ScopeDecide, req("POST", "/api/v1/renewals/1/renew"), false},
		{core.ScopeDecide, req("POST", "/api/v1/renewals/checked"), false},
		{core.ScopeDecide, req("POST", "/api/v1/pocket/capture"), false},
		{core.ScopeCapture, req("POST", "/api/v1/pocket/waiting"), false},
		{core.ScopeWidget, req("GET", "/api/v1/pocket/waiting"), false},
		{"renewals:read", req("GET", "/api/v1/pocket/waiting"), false},
		{"renewals:write", req("POST", "/api/v1/pocket/waiting"), false},
	} {
		if got := linkAllows([]string{c.scope}, c.r); got != c.want {
			t.Errorf("%s %s %s = %v, want %v", c.scope, c.r.Method, c.r.URL.Path, got, c.want)
		}
	}
}
