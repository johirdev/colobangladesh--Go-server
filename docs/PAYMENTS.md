# CholoBangladesh — money flow (payments, commission, escrow, payouts)

Everything a traveller pays goes to **CholoBangladesh first**. The platform keeps its commission and pays the guide or hotel
its share **after the service happened** — the same model as Fiverr.

Swagger: `/swagger/index.html` (tags 16 Payments, 20 Coupons, 21 Finance, 22 Guide wallet & payouts) ·
hotel API: `/swagger-hotel/index.html` (tag H9).

---

## 1. Guide tours

```
 TRAVELLER                      CHOLOBANGLADESH                                   GUIDE
 ─────────                      ───────────────                                   ─────
 books a tour ───────────────▶ guide accepts
 (optional coupon)              │
 pays ৳6,000 ────────────────▶ payment CONFIRMED (aamarPay success / admin verifies bKash TrxID)
                                │  commission frozen: 20 % → fee ৳1,200 · guide ৳4,800   (signed money_hash)
                                ▼
                         guide_earnings  'pending'  ── IN ESCROW ──────────────▶ sees "In escrow ৳4,800"
                                │
            tour end date passes / tour marked completed
                                ▼
                         "Waiting for review" (Admin → Finance → Guide payouts → Release earnings)
                         MASTER ADMIN calls / messages the traveller
                                ├─ Release (note) ──▶ wallet_ledger +4,800 ─────▶ "Available ৳4,800"
                                └─ Reverse (reason) ─▶ nothing credited (refund, no-show, dispute)
                                                                                  │
                                                         adds payout account ◀────┤ (bKash / Nagad / Rocket / Upay / bank,
                                                         (password)                │  password, encrypted)
                                                                                  │
                         withdrawal 'requested' ◀── requests ৳2,000 (password) ──┘
                         wallet_ledger −2,000 (held)
                                │
                         MASTER ADMIN: Show number (audited) → sends money manually from the company account
                                ├─ Mark paid + TRANSACTION ID ─────────────────▶ "Paid · Trx 9KD7AB2X1Q" + notification
                                └─ Reject (reason) ─▶ wallet_ledger +2,000 ────▶ money back in "Available"
                         (the guide can Cancel while it is 'requested' → money back)
```

| Step | Who | Where | API |
|---|---|---|---|
| Pay | traveller | booking page | `POST /bookings/{id}/pay` (aamarPay) or `POST /bookings/{id}/payments` (bKash TrxID) |
| Verify manual payment | admin (`payments.manage`) | Admin → Payments | `POST /admin/payments/{id}/verify` |
| Commission frozen | automatic | — | at payment confirmation (rate from `/admin/finance/commission`) |
| Escrow entry | automatic | guide dashboard | created on read + every 10 min |
| Release / reverse | master admin (`payouts.review`) | Admin → Finance → Guide payouts | `POST /admin/payouts/earnings/{id}/release` · `…/reverse` |
| Payout account | guide | `/guide` → Payout account | `PUT /wallet/me/payout-account` |
| Withdraw / cancel | guide | `/guide` → Withdraw | `POST /wallet/me/withdrawals` · `POST /wallet/me/withdrawals/{id}/cancel` |
| Pay / reject | master admin (`payouts.pay`) | Admin → Finance → Guide payouts | `GET …/withdrawals/{id}/account` · `POST …/paid` · `POST …/reject` |

Rules: release only after the tour ended (or was completed) and while the booking is still paid · minimum withdrawal ৳500,
maximum ৳200,000 per request · one open request at a time · withdrawals pause 24 h after the payout account changes.

## 2. Hotel stays

```
 traveller requests rooms ─▶ hotel accepts (or a master admin confirms by phone) ─▶ traveller pays (aamarPay)
   commission frozen at request time: hotel's own rate or the platform hotel rate (default 10 %)
   ─▶ stay ─▶ check-out ─▶ Admin → Hotels → settlement ─▶ payout to the hotel (transaction reference)
```

Hotel payouts use the existing hotel settlement (`/admin/hotels/{id}/settlement`, `POST /admin/hotels/{id}/payouts`,
permission `hotels.payouts`, CEO by default).

## 3. Platform coupons

A district coupon lowers what the traveller pays. **CholoBangladesh pays for it**: the guide's / hotel's share is
calculated on the full price, the platform commission absorbs the discount (`commission + share = amount paid`).

## 4. Security layers

| Layer | Protection |
|---|---|
| Transport & edge | HTTPS, BFF allow-list (only listed routes reach the API), CORS, body limits, rate limits per user and IP (wallet actions 10/h, payout desk 200/h) |
| Authentication | Short-lived JWT + rotating refresh tokens; **password re-confirmation** for payout account changes and every withdrawal (wrong passwords count towards the login lockout) |
| Authorisation | Role checks + staff permissions on every route (`payouts.view` / `payouts.review` / `payouts.pay`, master admins by default; `finance.*`, CEO by default); a guide only ever sees their own wallet |
| Payout accounts | Numbers **AES-256-GCM encrypted**; only the last 4 digits are shown; an HMAC of the number flags the same account on several guides; revealing a full number is recorded in the activity log; a change pauses withdrawals for 24 h and notifies the guide |
| Wallet ledger | **Append-only** (database trigger rejects UPDATE / DELETE) and **hash-chained**: each entry's HMAC includes the previous entry, so any edit, deletion or insertion breaks the chain. Every balance change happens in one function under a row lock; the cached balance must match the chain head or money cannot move (`WALLET_INTEGRITY`) |
| Money records | Commission rates, booking splits, earnings and withdrawals are HMAC-signed; a record that fails its check is not used and is flagged in the admin console |
| Double payments | A transaction ID can be recorded only once per method (unique index); one open withdrawal per guide; idempotent settlement |
| Audit | Releases, reversals, payouts, rejections, account reveals, commission changes → staff activity log with the admin's name, time and note |
| Keys | All keys are derived from `DATA_ENCRYPTION_KEY` with separate labels (`guide-wallet/v1`, `payout-account-hash/v1`, `guide-ledger/v1`, `commission-rates/v1`, `hotel-ledger/v1`). Back the key up safely — without it encrypted account numbers cannot be read |

## 5. Automating payouts later

The manual step is isolated in `wallet.Service.MarkPaid`. To automate (bKash B2C / bank API):

1. call the provider from a job that reads `guide_withdrawals WHERE status = 'requested'`,
2. on success call `MarkPaid(…, transaction_id)` with the provider's reference (same checks, same signatures),
3. on failure call `Reject(…)` — the money returns to the wallet automatically.

Release of earnings can be automated the same way (e.g. auto-release 48 h after the tour if the traveller raised no issue)
by calling `Release` from a scheduled job.

## 6. Tables

| Table | Purpose |
|---|---|
| `bookings` (commission columns) | frozen split: `commission_percent`, `commission_amount`, `guide_amount`, `commission_rate_id`, `settled_at`, `money_hash` |
| `commission_rates` | append-only, signed platform rates (guide / hotel) |
| `guide_earnings` | one escrow row per paid tour: pending → released / reversed (signed) |
| `guide_wallets` | cached balance + chain head per guide (lock row) |
| `wallet_ledger` | append-only, hash-chained wallet movements |
| `guide_payout_accounts` | encrypted payout account per guide |
| `guide_withdrawals` | withdrawal requests with an encrypted account snapshot and the transaction ID (signed) |
