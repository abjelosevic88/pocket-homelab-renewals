package server

import (
	"net/http"
	"strconv"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-renewals/internal/store"
)

// Listed fields only (docs/records.md in pocket-homelab-core): a reader that
// analyses, such as Pocket Insights, reads the person's renewals and the
// times they were renewed through GET /api/v1/pocket/records under its own
// scope pocket:records, cut down to the fields below. Never numbers (passport,
// policy, account), renewal or source links, notes, or the documents' titles.

// records is the route's contract (scope, offer); the lists come from
// (*Server).records, bound to the store.
var records = &core.Records{Schema: "1"}

var recordKinds = []struct {
	kind   string
	fields []string
}{
	{"renewal", []string{"id", "title", "kind", "group", "holder", "provider", "issued_on", "expires_on", "renew_n", "renew_unit", "auto_renews",
		"cost", "currency", "status", "days_left", "act_by", "renewals", "archived", "needs_check", "source", "source_ref", "document_id",
		"contact_id", "contact_name", "cal_event_id", "task_id", "created_at", "updated_at"}},
	{"history", []string{"id", "renewal_id", "title", "renewed_on", "old_expires", "new_expires", "cost", "currency", "money_tx_id", "source", "created_at"}},
}

func (s *Server) records() *core.Records {
	// a record without its own currency is in the person's (amounts are in cents)
	currency := func(r *http.Request) string {
		st, err := s.store.GetSettings(r.Context(), actorID(r.Context()))
		if err != nil || st.Currency == "" {
			return "EUR"
		}
		return st.Currency
	}
	lists := map[string]func(r *http.Request) (map[string]any, error){
		"renewal": func(r *http.Request) (map[string]any, error) {
			cur := currency(r)
			l, err := s.store.ListRenewals(r.Context(), actorID(r.Context()), store.RenewalFilter{Archived: true})
			out := make(map[string]any, len(l))
			for _, x := range l {
				if x.Currency == "" {
					x.Currency = cur
				}
				out[strconv.FormatInt(x.ID, 10)] = x
			}
			return out, err
		},
		"history": func(r *http.Request) (map[string]any, error) {
			cur := currency(r)
			l, err := s.store.ListHistory(r.Context(), actorID(r.Context()), 0, 0)
			out := make(map[string]any, len(l))
			for _, x := range l {
				if x.Currency == "" {
					x.Currency = cur
				}
				out[strconv.FormatInt(x.ID, 10)] = x
			}
			return out, err
		},
	}
	rs := &core.Records{Schema: records.Schema,
		Meta: func(r *http.Request) (map[string]any, error) {
			return map[string]any{"app": "pocket-renewals", "version": Version, "exported_at": store.Now(), "currency": currency(r),
				"money": "minor units (cents) of each record's currency"}, nil
		}}
	for _, k := range recordKinds {
		rs.Kinds = append(rs.Kinds, core.RecordKind{Kind: k.kind, Fields: k.fields, List: lists[k.kind]})
	}
	return rs
}
