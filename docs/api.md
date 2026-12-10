# API

JSON over HTTP at `/api/v1`. Authenticate with the session cookie, a personal token (`Authorization: Bearer prn_…`, Settings → API & shortcuts), a Pocket Core device or user token, or a Pocket Core app-link token. Everything is per person: another person's ids answer 404. Money is in **minor units** (cents); dates are `YYYY-MM-DD`. PUT bodies are partial: only the keys you send change.

## Overview

| Call | What |
|---|---|
| `GET /overview` | `counts` (total, expired, soon, check, undated, auto), `groups`, `expired`, `soon` (within the “coming up” window or already reminding), `check` (found automatically), `later`, `recent` (renewals done), `travel` (trip warnings), `year_cost` per currency |
| `GET /due?days=30` | `{days, renewals}` — what runs out within the days, and what has run out (the Pocket AI briefing, a Homepage widget) |
| `GET /day/{date}` | `{expires, renewed}` on that date (Pocket Day) |
| `GET /search?q` | Renewals matching `q` (title, whose, provider, number, notes) |
| `GET /travel` | Coming trips from Pocket Travel and the warnings for them |
| `GET /kinds`, `GET /holders` | The kinds with their default reminders and terms; the names renewals belong to |

## Renewals

| Call | What |
|---|---|
| `GET /renewals?q&kind&group&holder&status&source&before&after&archived=1&sort=urgency` | Soonest first (no date last). `status`: expired, soon, ok, undated, archived, check. Each has `status`, `days_left`, `act_by`, `group`, `renewals` (times renewed) |
| `POST /renewals` | `title`, `kind` (passport, id_card, driving_licence, visa, insurance, vehicle, warranty, domain, certificate, subscription, membership, contract, health, licence, other), `expires_on`, `holder`, `provider`, `number`, `issued_on`, `renew_n` + `renew_unit` (the usual term; default from the kind), `auto_renews`, `remind_days` (`"90,30,7"`; empty = the kind's), `lead_days` (notice period / how long renewing takes), `cost`, `currency`, `renew_url`, `notes`, `document_id` + `document_title` (Pocket Documents), `contact_id` + `contact_name` (Pocket Contacts), `external_id` (a repeat returns the first) |
| `GET /renewals/{id}` | `{renewal, history, reminders, next_expires, travel}` |
| `PUT /renewals/{id}` | Any of the fields above, plus `archived`, `needs_check`. A new `expires_on` resets the reminders |
| `DELETE /renewals/{id}` | One found in another app is remembered, so scans do not add it again |
| `POST /renewals/{id}/renew` | `{renewed_on, expires_on (default: one term on), cost, currency, note, number, issued_on, money}` → `{renewal, history, money}`; `money: true` books the cost in Pocket Money |
| `POST /renewals/{id}/task` | “Renew …” in Pocket Tasks, due by the last day to act |
| `POST /renewals/checked` | `{ids: […]}` or `{all: true}`: found ones looked at |
| `GET /history?renewal_id&limit`, `DELETE /history/{id}`, `POST /history/{id}/money` | Renewals done, newest first; book an earlier one's cost in Pocket Money |

## Finding renewals in the other apps

| Call | What |
|---|---|
| `GET /sources` | Each source (documents, home, garage, inventory, monitoring, money, wealth, pets, wallet, rentals, tasks, email) with its connection, `included`, `running`, `last` scan and how many renewals came from it; plus `live`, `scan_nightly`, `documents_ai` and the event `stream` status |
| `POST /scan` | `{source: "home"}` or `{source: "all"}` (every included, connected source) — runs in the background (202); poll `/sources` |
| `GET /scans` | The last 50 scans |
| `GET /dismissed`, `POST /dismissed/restore` | Found and deleted (never added again); `{source_ref}` or `{all: true}` allows them again |

What each source reads:

- **Pocket Documents** (`documents:read`): date custom fields whose name says when something runs out (“Valid until”, “Expiry date”, “Važi do”…; not “Due date” or “Issued”), else — for documents that look like a passport, policy, contract or warranty — the text read by AI. With `events:read` on, every `documents.processed` / `documents.updated` event is read within seconds.
- **Pocket Home** (`home:read`): `GET /things` → `warranty_until`.
- **Pocket Garage** (`vehicles:read`): `GET /vehicles/{id}/reminders` (registration, inspection, insurance, vignette, tax…) and `GET /vehicles/{id}/documents` → `expires_on`.
- **Pocket Inventory** (`items:read`): `GET /items?expiring=3650` → `expiry_date`, food left out.
- **Pocket Monitoring** (`monitoring:read`): `GET /servers/{id}/checks` → `cert_expires` of https checks.
- **Pocket Money** (`transactions:read`): `GET /subscriptions` → yearly (or every 3+ months) ones, and any with an `end_date`.
- **Pocket Wealth** (`wealth:read`): `GET /maturing` → `matures_on`.
- **Pocket Pets** (`pets:read`): `GET /pets` → `insured_until` (source_ref `pets:pet:<id>:insurance`), and `GET /records?kind=vaccine&limit=500` → the latest record per pet and vaccine name, its `valid_until` (source_ref `pets:vaccine:<pet_id>:<name>`; a newer one moves the date and the link on). Pets with `passed_on` set or archived are left out.
- **Pocket Wallet** (`wallet:read`): `GET /cards` → `expires_on` of passports, ID cards, driving licences and insurance cards (kinds `passport`, `id_card`, `driving_licence`, `insurance`), memberships (`membership`) and gift cards (`other`; one with a `balance` of 0 is left out, one with money left says how much in `found_by`); source_ref `wallet:card:<id>`. Loyalty cards, tickets, boarding passes and archived cards are left out.
- **Pocket Rentals** (`rentals:read`): `GET /leases?status=active` → `end_date` of each lease (kind `contract`, title “Lease ends — <unit, place> (<tenants>)”, the tenants as holder, `notice_days` as `lead_days`, the term from `start_date`); source_ref `rentals:lease:<id>`, link `/leases/<id>`. Leases until notice (no `end_date`), drafts and ended ones are left out; a renewed lease moves the date on.
- **Pocket Tasks** (`tasks:read`): `GET /tasks?status=open&due_from=<180 days ago>` → open tasks with a due date whose title says renew/expire/valid until (English, BCS, German) or names something that runs out (passport, ID card, licence, registration, insurance, domain, visa, membership, subscription…), or that carry a tag `renewal`/`renewals`/`renew`/`expiry`/`obnova`/`istek`. The due day is `expires_on`, the kind is guessed from the words, a leading “Renew”/“Obnovi” is dropped from the title; source_ref `tasks:task:<id>`, link `/tasks/<id>`. The “renew it” tasks Renewals adds itself are left out.
- **Pocket Email** (`mail:read`): subjects like “expires”, “renewal”, “ističe” in the last year, read by AI.

Live: with each app's `events:read` link on, these events are followed over Core's stream — `documents.processed`, `documents.updated` (that one document is read), `home.thing_saved`, `garage.reminder_saved`, `garage.document_saved`, `inventory.item_created`, `inventory.item_updated`, `money.subscription_saved`, `money.subscription_paid`, `monitoring.cert_changed`, `wealth.asset_saved`, `pets.pet_saved`, `pets.record_added`, `pets.record_saved`, `wallet.card_saved`, `wallet.card_removed`, `rentals.lease_started`, `tasks.created`, `tasks.updated` (a quick scan of that app for that person, a few seconds later). A nightly scan at 04:00 catches the rest.

Everything found is added with `needs_check: true`, `source`, `source_ref`, `source_url` (open it there) and `found_by`. A later date in the source moves the renewal on (with a history entry); an earlier one never moves it back.

## The rest

`/auth/*`, `/users`, `/settings` (+ `/settings/system`), `/tokens`, `/integrations/test`, `/notify/test`, `/notify/check`, `/ai/status`, `/ai/models`, `/links/money/accounts`, `/links/money/categories`, `/links/calendar/calendars`, `POST /links/calendar/sync`, `/links/contacts?q`, `/links/documents?q`, `/backup` (admin), `/export.json`, `/export.csv`, `POST /import`.

Pocket Move can copy your renewals and their history out and bring them in (`GET /pocket/portable`; link scopes `move:export` / `move:import`). Imports only add; a second run of the same file adds nothing.

Pocket Insights reads `GET /pocket/records` (`pocket:records`): every renewal and every time one was renewed, cut down to listed fields only (title, kind and group, holder, provider, start and end dates, how often it renews, cost in cents with its currency, status, ids of the Money transaction, calendar event, task, document and contact it links to). Never numbers, renewal or source links, notes or document titles. The allowlist is in `meta.fields`; that scope opens nothing else, and `move:export` does not open this route.

## Pocket Core

Renewals offers `renewals:read` (overview, due, day, search, travel, kinds, holders, renewals, history) and `renewals:write` (`POST /renewals`, `PUT/DELETE /renewals/{id}` and `POST /renewals/{id}/renew` for what that app added). Everything else answers 403 to a link token.

## Pocket Search, Pocket Day and Pocket Hub

Renewals answers the routes every Pocket app can offer (`docs/capabilities.md` in Pocket Core), so Pocket Search, Pocket Day and Pocket Hub find it on their own. Each has its own link scope that opens that one route and nothing else; a signed-in person or a personal token can call them too. Addresses (`url`) are paths in the app (`/r/{id}`). They read only this app's own list: what was found in Wallet, Rentals, Tasks and the other apps is already kept here, so none of them is asked.

| Route | Scope | What |
|---|---|---|
| `GET /pocket/search?q&limit` | `pocket:search` | `{items}`: renewals whose name, holder, provider, number or notes hold `q`, or whose kind does ("insurance", "domain"), archived ones too and last. Each has `id`, `title` ("Car insurance (the Golf)"), `snippet` ("Expires on 2027-03-01 · 320 EUR a year"), `kind` in plain words (passport, ID card, insurance, domain, subscription…; "renewal" for something else), `date` (the end date) and `url` |
| `GET /pocket/day/{date}` | `pocket:day` | `{date, summary, items}`: what runs out or renews that day, what ran out that day and was renewed later, and what was renewed that day (`done`). An item has `title`, `sub` ("Renews today", "Renewed until 2036-05-01"), `kind` (expires, renews, expired, renewed), `amount` and `currency` when a cost is known, `url`. `summary` is "Car insurance renews today, 320 EUR" or "2 renewals due today, 1 done" |
| `GET /pocket/widget` | `pocket:widget` | `{line, metrics, items, url}`: what has run out first, then the next 60 days, with `detail` "in 12 days · 320 EUR". `line` is "Passport expires in 40 days" (empty when nothing is close); `metrics` are Expired, Next 60 days and A year (what everything costs in a year, as on the Overview) |
| `POST /pocket/capture` | `pocket:capture` | `{request_id, kind: "renewal", text, date}` adds a renewal and answers `201 {id, title, url}`. "Domain bjelke.org 2027-03-01" is kept as "Domain bjelke.org" running out on that date; `date` wins over a date in the line, and without either it is kept with no date. The kind is guessed from the words (else "Something else") with its usual term; more lines become the notes. It is the person's own (`source: web`), so the app that passed it on cannot change it. The same `request_id` again answers the same and adds nothing |
| `GET /pocket/waiting?limit` | `pocket:waiting` | `{total, url, items, kinds}`: what waits for you, for Hub's "Needs you" list. First what has run out, longest ago first (`kind: "renewal"`, `detail` "Expired 12 days ago · Insurance", `since` the day it ran out), then what was found in another app and not checked yet (`kind: "found"`, `detail` "Expires on 2027-07-08 · found in Pocket Home", `text` how it was found, `since` when it was added). `total` counts all of them, `items` holds the first `limit` (20 unless asked, at most 50), `url` is `/all?status=expired` (or `/all?status=check` when nothing has run out), `kinds` says what can be done about each kind |
| `POST /pocket/waiting` | `pocket:decide` | `{request_id, kind, id, action, value}` does one thing to one renewal that waits and answers `{line, waiting, url}`. For `renewal`: `renewed` with `value` the new end date (`YYYY-MM-DD`, after today), or `archive`. For `found`: `keep`, or `dismiss`. `404 {"error": "this no longer waits"}` for anything that is not on your list now; `400` with a sentence for a date that is not in the future. The same `request_id` again answers the same and does nothing |

What waits is what the app itself shows as needing you, each renewal once:

- **Found, to check** (`needs_check`, the Overview's tile and `/renewals?status=check`): `found`.
- **Expired** (`status: expired`, the Overview's tile and `/renewals?status=expired`): `renewal`. Two things in that pile are not listed as `renewal`: one that is still to check waits as `found` first and, once kept, as `renewal` (the answer to `keep` then has `waiting: true`); and what renews by itself (`auto_renews` with a term), which the daily check moves on. Coming up, no date and archived do not wait.

Each action is the app's own button, run through the same code, and only on a renewal of the person the request acts for:

- `renewed` is `POST /renewals/{id}/renew` with only the new end date: renewed today, a history entry with what a renewal usually costs, booked in Pocket Money when "Create a transaction by default" is on, `renewals.renewed` on the bus.
- `archive` is the "Archived" tick under Edit (`PUT /renewals/{id}` with `archived: true`): kept with its history, no more reminders.
- `keep` is "It is right" (`POST /renewals/checked` for that one).
- `dismiss` is Delete (`DELETE /renewals/{id}`): it goes, its source item is remembered so scans do not add it again, and `POST /dismissed/restore` ("Allow again" under Find in my apps) lets the next scan bring it back. A renewal marked `needs_check` by hand has no source item to remember, so it is offered `keep` only (`actions: ["keep"]`).

A `pocket:decide` link reaches every waiting renewal of its person, also the ones another app's scan added: the person chose the action. That differs from `renewals:write`, where an app acts on its own and may change only what it added.

It uses Pocket Documents (`documents:read`, `events:read`), Pocket Home (`home:read`, `events:read`), Pocket Garage (`vehicles:read`, `events:read`), Pocket Inventory (`items:read`, `events:read`), Pocket Monitoring (`monitoring:read`, `events:read`), Pocket Money (`accounts:read`, `transactions:read`, `transactions:write`, `events:read`), Pocket Wealth (`wealth:read`, `events:read`), Pocket Pets (`pets:read`, `events:read`), Pocket Wallet (`wallet:read`, `events:read`), Pocket Rentals (`rentals:read`, `events:read`), Pocket Email (`mail:read`), Pocket Travel (`trips:read`), Pocket Calendar (`calendar:read`, `calendar:write`), Pocket Tasks (`tasks:read`, `tasks:write`, `events:read`), Pocket Contacts (`contacts:read`) and Pocket AI inference.

Events, each with `user_email`: `renewals.added`, `renewals.found` (added from another app), `renewals.due` (a reminder day), `renewals.expired`, `renewals.renewed` (also when it renewed by itself).
