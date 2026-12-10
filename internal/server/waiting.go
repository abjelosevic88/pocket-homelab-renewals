package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-renewals/internal/store"
)

// What waits for the person here, for one list across the apps (Pocket Hub's
// "Needs you"; docs/capabilities.md in pocket-homelab-core, "Waiting and
// Decide"). Two piles, both the app's own:
//
//   - found: what a scan added from another app and the person has not
//     looked at yet (needs_check, the Overview's "Found, to check" and
//     /all?status=check).
//   - renewal: what has run out and nobody said what happened to it (status
//     expired, the Overview's "Expired" and /all?status=expired). What renews
//     by itself is left out: the daily check moves it on, nobody has to.
//
// A renewal is listed once: one that was found and has also run out waits as
// found first (is it mine, is the date right?) and, once kept, as expired.
// So the total is every renewal in "Found, to check" plus every one in
// "Expired" that is in neither that pile nor on auto-renew.
//
// A decision is one of the app's own actions, made by the person: Renewed
// (the "Renewed" form with only the new date), archiving (the "Archived"
// tick under Edit), "It is right" and Delete for something found. They may
// be made on what another app's scan added too, as in the app itself: the
// rule that a linked app changes only what it added (linkMayChange) is for
// renewals:write, where the app acts on its own; here the person chose.

const (
	waitRenewal = "renewal"
	waitFound   = "found"

	actRenewed = "renewed"
	actArchive = "archive"
	actKeep    = "keep"
	actDismiss = "dismiss"
)

// waitingList is the Waiting part of `capabilities` (links.go).
var waitingList = &core.WaitingList{
	What: "What has run out without a word on what happened to it, and dates found in your other apps that you have not checked yet",
	Kinds: []core.WaitingKind{
		{Kind: waitRenewal, One: "expired renewal", Many: "expired renewals", Actions: []core.WaitingAction{
			{Action: actRenewed, Label: "Renewed", What: "Moves it on to the new end date; the old date and what a renewal usually costs go into its history", Style: "primary", Input: "date"},
			{Action: actArchive, Label: "No longer needed", What: "Archives it: kept with its history, out of your list, with no more reminders"},
		}},
		{Kind: waitFound, One: "found renewal", Many: "found renewals", Actions: []core.WaitingAction{
			{Action: actKeep, Label: "Keep", What: "It is right: it stays on your list and reminds you before its date", Style: "primary"},
			{Action: actDismiss, Label: "Not mine", What: "Takes it off your list and does not add it again; Find in my apps can allow it again", Style: "danger"},
		}},
	},
}

// waitingKind is the pile a renewal waits in, "" when it does not wait.
func waitingKind(r store.Renewal) string {
	switch {
	case r.Archived:
		return ""
	case r.NeedsCheck:
		return waitFound
	case r.Status == store.StatusExpired && !renewsItself(r):
		return waitRenewal
	}
	return ""
}

// actionFits: every action of its kind fits a waiting renewal but one. "Not
// mine" is Delete, and only what came from another app is remembered when it
// is deleted (and can be allowed again); a renewal marked "to check" by hand
// or through the API would be gone for good, so it can only be kept.
func actionFits(r store.Renewal, action string) bool {
	return action != actDismiss || r.SourceRef != ""
}

// expiredText is the list's own "Expired yesterday", "Expired 12 days ago",
// "Expired on 2026-03-01" (the date once it is two months back).
func expiredText(r store.Renewal) string {
	switch d := -r.DaysLeft; {
	case d == 1:
		return "Expired yesterday"
	case d < 60:
		return "Expired " + strconv.Itoa(d) + " days ago"
	}
	return "Expired on " + r.ExpiresOn
}

// groupLabel is a group as the sidebar names it: "Identity and travel".
func groupLabel(group string) string {
	for _, g := range store.Groups {
		if g.Value == group {
			return g.Label
		}
	}
	return ""
}

// waitingItem is a waiting renewal as the list shows it.
func waitingItem(r store.Renewal, kind, today string) core.WaitingItem {
	it := core.WaitingItem{ID: itoa(r.ID), Kind: kind, Title: displayName(r), URL: renewalURL(r.ID)}
	if kind == waitRenewal {
		it.Detail = expiredText(r)
		if g := groupLabel(r.Group); g != "" {
			it.Detail += " · " + g
		}
		// it started to wait the day it ran out
		it.Since = r.ExpiresOn + "T00:00:00Z"
		return it
	}
	it.Detail = searchWhen(r, today)
	if r.Status == store.StatusExpired {
		it.Detail = expiredText(r)
	}
	if app, ok := store.SourceNames[r.Source]; ok {
		it.Detail += " · found in " + app
		// the renewal's own page says the same above "It is right"
		it.Text = "Added by itself from " + app
		if r.FoundBy != "" {
			it.Text += ": " + r.FoundBy
		}
		it.Text += ". Check the date and the details."
	} else {
		it.Detail += " · to check"
	}
	if t, err := time.Parse(time.RFC3339Nano, r.CreatedAt); err == nil {
		it.Since = t.UTC().Format(time.RFC3339)
	}
	if !actionFits(r, actDismiss) {
		it.Actions = []string{actKeep}
	}
	return it
}

// pocketWaiting lists what waits for the person: what has run out, longest
// ago first, then what was found, in the list's own order (soonest date
// first). One read of their list, as the Overview does.
func (s *Server) pocketWaiting(r *http.Request, limit int) (*core.WaitingData, error) {
	ctx, uid := r.Context(), actorID(r.Context())
	all, err := s.store.ListRenewals(ctx, uid, store.RenewalFilter{})
	if err != nil {
		return nil, err
	}
	today := store.Today()
	var expired, found []core.WaitingItem
	for _, rn := range all {
		switch kind := waitingKind(rn); kind {
		case waitRenewal:
			expired = append(expired, waitingItem(rn, kind, today))
		case waitFound:
			found = append(found, waitingItem(rn, kind, today))
		}
	}
	if len(expired)+len(found) == 0 {
		return nil, nil
	}
	out := &core.WaitingData{Total: len(expired) + len(found), URL: "/all?status=expired", Items: append(expired, found...)}
	if len(expired) == 0 {
		out.URL = "/all?status=check"
	}
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
	}
	return out, nil
}

// pocketDecide does one of the declared actions to one renewal that waits
// for the person, through what the app's own buttons use. Anything else
// (another person's id, one that was renewed, archived, checked or deleted in
// the meantime, one in the other pile) is "this no longer waits".
//
// The same request_id again answers the same and does nothing: the receipt
// is written in the transaction that makes the change, right after a second
// look at the renewal inside it, so two taps at once cannot both act either.
func (s *Server) pocketDecide(r *http.Request, in core.DecideInput) (*core.DecideResult, error) {
	ctx, uid := r.Context(), actorID(r.Context())
	op, err := core.NewOperation(fmt.Sprintf("renewals:user:%d:%s", uid, core.WaitingPath), in.RequestID, in)
	if err != nil {
		return nil, err
	}
	var res core.DecideResult
	replay := func() (*core.DecideResult, error) {
		done, err := op.Replay(ctx, s.store.DB, &res)
		switch {
		case errors.Is(err, core.ErrOperationConflict):
			return nil, fmt.Errorf("%w: this request was already used for another decision", core.ErrDecide)
		case err != nil || !done:
			return nil, err
		}
		return &res, nil
	}
	if done, err := replay(); done != nil || err != nil {
		return done, err
	}

	id, err := strconv.ParseInt(in.ID, 10, 64)
	if err != nil || itoa(id) != in.ID {
		return nil, core.ErrNotWaiting
	}
	rn, err := s.store.GetRenewal(ctx, uid, id) // the person's own only
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, core.ErrNotWaiting
	case err != nil:
		return nil, err
	case waitingKind(*rn) != in.Kind:
		return nil, core.ErrNotWaiting
	case !actionFits(*rn, in.Action):
		return nil, fmt.Errorf("%w: this one was not found in another app; keep it, or delete it in Pocket Renewals", core.ErrDecide)
	}
	today := store.Today()
	if in.Action == actRenewed && in.Value <= today {
		return nil, fmt.Errorf("%w: the new end date must be after today", core.ErrDecide)
	}

	// still looks at the renewal once more inside the write's transaction
	// (rn is then what the write works on), lets the action finish its
	// answer, and keeps the answer as the request's receipt.
	still := func(then func()) store.First {
		return func(tx *sql.Tx) error {
			now, err := s.store.GetRenewalTx(ctx, tx, uid, id)
			switch {
			case errors.Is(err, store.ErrNotFound):
				return core.ErrNotWaiting
			case err != nil:
				return err
			case waitingKind(*now) != in.Kind || !actionFits(*now, in.Action):
				return core.ErrNotWaiting
			}
			*rn = *now
			if then != nil {
				then()
			}
			return op.Save(ctx, tx, res)
		}
	}
	switch in.Action {
	case actRenewed:
		// the "Renewed" form with only the new date: renewed today, at the
		// usual cost, booked in Pocket Money when that is the person's setting
		res = core.DecideResult{Line: "Renewed until " + in.Value, URL: renewalURL(id)}
		_, _, err = s.renew(ctx, uid, rn, renewInput{RenewedOn: today, ExpiresOn: in.Value}, still(nil))
	case actArchive:
		// the "Archived" tick under Edit
		res = core.DecideResult{Line: "Archived", URL: renewalURL(id)}
		if err = s.store.UpdateRenewalWith(ctx, uid, rn, still(func() { rn.Archived = true })); err == nil {
			s.syncCalendarSoon(uid)
		}
	case actKeep:
		// "It is right"; one that has also run out goes on waiting, as expired
		_, err = s.store.SetCheckedWith(ctx, uid, []int64{id}, still(func() {
			kept := *rn
			kept.NeedsCheck = false
			res = core.DecideResult{Line: "Kept", Waiting: waitingKind(kept) != "", URL: renewalURL(id)}
		}))
	case actDismiss:
		// Delete: remembered under Find in my apps, where it can be allowed again
		res = core.DecideResult{Line: "Taken off your list", URL: "/find"}
		err = s.deleteRenewal(ctx, uid, rn, still(nil))
	default:
		return nil, fmt.Errorf("%w: this cannot be done to it here", core.ErrDecide)
	}
	if err != nil {
		// the same decision sent twice at once: the other one made it
		if done, rerr := replay(); done != nil || rerr != nil {
			return done, rerr
		}
		return nil, err
	}
	return &res, nil
}
