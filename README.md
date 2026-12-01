# CholoBangladesh API

A Go (Gin) backend for a tourist platform. Tourists (`user`) browse and book **verified local guides** (`guide`).

## Quick start

```bash
# 1) Full stack in Docker (Postgres + Redis + API)
docker compose up -d --build
#    API      → http://localhost:8080
#    Swagger  → http://localhost:8080/swagger/index.html
#    Health   → /health (liveness), /ready (DB + Redis)

# 2) Or: databases in Docker, API locally with hot reload (recommended for development)
docker compose stop api               # free port 8080 if the API container was running
docker compose up -d postgres redis   # service names are "postgres" and "redis" (there is no "db")
air                                   # or: go run ./cmd/server
```

**Daily workflow (DB in Docker + API with air):** 
```bash
docker builder prune -a  # Build Cache clear check [ docker system df ]
docker compose up -d postgres redis      # once, at the start of the day
air                                      # rebuilds on save; Ctrl+C to stop
docker compose --profile tools up -d     # optional: Adminer :8081, RedisInsight :5540
```
* air reads `.env` (`DATABASE_URL` → `localhost:5433`, `REDIS_ADDR` → `localhost:6379`), so it talks to the Docker databases.
* Every build regenerates Swagger as well, so new annotations show up right after you save.
* Seed and reset commands work with air too: `go run ./cmd/manage seed`. After `reset-db` or `fresh`, restart air (Ctrl+C, then `air`).

**Troubleshooting (Windows)**
| Problem | Fix |
|---|---|
| `no such service: db` | Use `postgres` / `redis` (see `docker compose config --services`) |
| `bind: address already in use` on :8080 | `docker compose stop api` (the Docker API container and air cannot both use 8080) |
| `http://localhost:8080` hangs but `http://127.0.0.1:8080` works | A stale Docker/WSL port relay is holding `localhost`. Run `docker compose rm -f api`; if it still hangs, restart Docker Desktop (or run `wsl --shutdown`) |
| `failed to parse .air.toml` / `'&&' is not a valid statement separator` | Already fixed in `.air.toml` (air on Windows runs commands through PowerShell 5.1) |

* Postgres is published on **127.0.0.1:5433**, so it does not clash with a local Postgres on 5432.
* Redis is published on 127.0.0.1:6379 and is password protected.
* Migrations run automatically at startup (`MIGRATE_ON_START=true`, SQL files in `internal/platform/database/migrations`).
* The admin account is created from `ADMIN_EMAIL` / `ADMIN_PASSWORD` at startup.
* **Dev mode:** with `SMS_ENABLED=false` / `EMAIL_ENABLED=false`, OTP codes are printed in the server log (`docker compose logs api | grep otp=`) instead of being sent. In production this is refused at startup.

Regenerate Swagger after changing annotations:
```bash
swag init -g cmd/server/main.go -o docs --md docs/markdown --parseInternal --exclude internal/modules/hotel
swag init -g apidoc.go -d internal/modules/hotel,internal/modules/user/dto,pkg/response,pkg/listing --instanceName hotel -o docs/hotel --parseInternal
```
(or `make swagger`). The hotel marketplace has its **own** document: `/swagger-hotel/index.html` (shortcut `/docs/hotel`), generated into `docs/hotel/hotel_swagger.json`.
`cmd/server/main.go` imports `_ "cholobangladesh-server/docs"` so the generated spec is registered.

---

## Viewing the data (Postgres & Redis)

> ⚠️ `http://127.0.0.1:5433` and `http://127.0.0.1:6379` **cannot be opened in a browser**. They are database protocols, not HTTP, so the browser shows `ERR_EMPTY_RESPONSE`. That is normal. Use the tools below.

### Option 1: web UI in the browser (recommended)
```bash
docker compose --profile tools up -d      # starts Adminer + RedisInsight
```

| What | URL | Login |
|---|---|---|
| **Postgres** (Adminer) | http://localhost:8081 | System: `PostgreSQL` · Server: `postgres` · Username: `cholo` · Password: `POSTGRES_PASSWORD` from `.env` · Database: `cholobangladesh` |
| **Redis** (RedisInsight) | http://localhost:5540 | Click the **cholobangladesh** connection; no login needed (it is pre-configured) |

* In Adminer, click a table such as `users`, `user_profiles` or `guide_profiles`, then **Select data**. Use **SQL command** to run your own queries.
* In RedisInsight, browse keys: `rl:*` = rate limits, `cb:user:otp:*` = OTPs (stored hashed), `cb:user:login:*` = lockouts, `cb:user:authstate:*` = auth cache. You can also delete a key by hand to unlock something.
* Inside Docker the host names are `postgres` and `redis`, **not** `localhost`.
* Stop the tools with `docker compose --profile tools stop adminer redisinsight`.

### Option 2: desktop app (DBeaver, pgAdmin, TablePlus, Another Redis Desktop Manager)
| | Host | Port | User | Password | Database |
|---|---|---|---|---|---|
| Postgres | `localhost` | **5433** | `cholo` | `POSTGRES_PASSWORD` | `cholobangladesh` |
| Redis | `localhost` | 6379 | — | `REDIS_PASSWORD` | db `0` |

The VS Code extensions *PostgreSQL* (by Chris Kolkman / Microsoft) and *Database Client* work with the same settings.

### Option 3: terminal
```bash
docker compose exec postgres psql -U cholo -d cholobangladesh
#   \dt                       list tables
#   select u.email, u.phone, u.role, p.full_name from users u join user_profiles p on p.user_id = u.id;
#   \q                        quit

docker compose exec redis sh -c 'redis-cli -a "$REDIS_PASSWORD" --no-auth-warning'
#   keys *                    all keys
#   keys rl:*                 rate-limit counters
#   ttl <key>                 seconds left
```

---

## Seed data — default accounts

```bash
docker compose exec api manage seed        # inside Docker (any shell)
go run ./cmd/manage seed                   # or locally (uses .env)
```
Running it again is safe: accounts that already exist are skipped. **Every seeded account uses the password `Password123`.**

| Role | Name | Login (email) | Login (phone) | Notes |
|---|---|---|---|---|
| admin · **CEO** | Super Admin | `admin@cholobangladesh.com` | — | Staff role **CEO** = full access: every admin module, creates master/super admins, edits role permissions (see [Admin console & staff management](#admin-console--staff-management)) |
| moderator | Content Moderator | `moderator@cholobangladesh.com` | — | Manages divisions, districts, upazilas and tourist spots (`/manage/*`) |
| user | Emma Watson | `emma@example.com` | — | Tourist 🇬🇧 London, onboarding done |
| user | John Carter | `john@example.com` | — | Tourist 🇺🇸 New York |
| user | Tanvir Ahmed | `tanvir@example.com` | — | Local tourist 🇧🇩 Chattogram |
| guide | Rahim Uddin | `rahim.guide@example.com` | `01711000001` | ✅ verified · Sundarbans/Khulna · ৳900/h · ★4.9 |
| guide | Nusrat Jahan | `nusrat.guide@example.com` | `01811000002` | ✅ verified · Sylhet tea gardens · ৳700/h · ★4.8 |
| guide | Arif Hossain | `arif.guide@example.com` | `01911000003` | ✅ verified · Old Dhaka history · ৳600/h · ★4.7 |

Guides can log in with either their email or their phone. All three appear in `GET /api/v1/guides`.

> The bootstrap admin from `.env` (`ADMIN_EMAIL` / `ADMIN_PASSWORD`) is a separate account, created automatically at startup. It exists for production; use the seeded admin for development.
>
> **Staff roles:** every admin account needs a *staff role* (CEO / master admin / super admin) or it can open nothing in the admin console. Seeded admins and the bootstrap admin are made **CEO** automatically, and at every start the API makes sure at least one active CEO exists. All other staff are created by the CEO in **Admin console → Management → Staff & admins** — not by the seed.
> The `moderator` account is *not* staff: it only manages content (`/manage/*`) and cannot open admin routes.

---

## Admin console & staff management

Who runs the platform, what each person may do, and who handled what. Modules: `internal/modules/staff` (hierarchy, permissions, staff audit) and `internal/modules/ops` (activity log, team stats, targets, hotel phone confirmations). Swagger tag **19. Admin · Staff & roles**.

### Hierarchy

```
CEO (management) ── full access, always · the only role that edits role permissions
 └── Master admins ── run the marketplace: guides, users, hotels, payments · monitor their team
      └── Super admins ── serve travellers, guides & hotels by chat / phone · report to ONE master admin
```

Example: 50 super admins and 5 master admins → each master admin gets a team of ~10 (**Org chart** shows the split). A master admin's team can be moved to another master admin in one click (CEO).

| Role (`staff_role`) | Default access | Can create / manage staff? |
|---|---|---|
| `ceo` | **Everything** (not editable) | Anyone, incl. other CEOs · edits role permissions |
| `master_admin` | Dashboard · users (view + suspend) · guides (KYC decisions, gigs) · hotels (approve, commission) · guide & hotel bookings · payments (verify, refunds, payment numbers) · reviews · chat support · team stats + targets · staff list (own team) | Only if the CEO grants `staff.manage` — and then only super admins in their own team |
| `super_admin` | Dashboard · view users / guides / hotels · guide bookings (complete / cancel) · hotel bookings (phone-confirm, cancel) · trip plans · chat support · own stats | No |

Not given to master admins by default: `hotels.payouts` (paying hotels) and `staff.manage`. Super admins cannot see payments, suspend users or open NID documents. The CEO changes any of this in **Roles & permissions** (applies within ~1 minute).

### Permissions (by console module)

| Module | Permissions |
|---|---|
| Overview | `dashboard.view` |
| Users | `users.view`, `users.manage` |
| Guides | `guides.view`, `guides.verify` ⚠, `gigs.manage` |
| Hotels | `hotels.view`, `hotels.manage`, `hotels.payouts` ⚠ |
| Guide bookings | `bookings.view`, `bookings.manage`, `trip_plans.view` |
| Hotel bookings | `hotel_bookings.view`, `hotel_bookings.manage` |
| Payments | `payments.view`, `payments.manage` ⚠ |
| Support | `chat.support`, `reviews.moderate` |
| Content | `content.manage` |
| Team performance | `team.view`, `team.targets` |
| Staff management | `staff.view`, `staff.manage` ⚠ |

⚠ = sensitive (money / personal documents / staff). The list lives in one place — `internal/shared/staff.go` (`PermissionCatalog`). **Adding a module:** add its permissions there, guard its routes with `d.Perm(shared.PermX)` and add `perm: [...]` to its menu item in the frontend (`dashboard-shell.tsx`); it then shows up in the CEO's matrix automatically.

### Rules (enforced by the API, not only the UI)

* Every `/admin/*` route checks a permission (`d.Perm(...)`); routes shared with tourists/guides (e.g. `GET /bookings/{id}`, booking chat) check admins with `d.AdminPerm(...)`. An admin account **without a staff record has no access** (`403 STAFF_PERMISSION_DENIED`).
* You manage only staff **below your rank**; a master admin only the super admins in **their own team**.
* Nobody bans, deletes or demotes **themselves**; the **last active CEO** cannot be banned, deleted or demoted.
* A master admin who still has a team cannot be deleted or demoted — move the team first (`409 STAFF_HAS_TEAM`).
* A super admin must report to an **active master admin** (`422 STAFF_BAD_MANAGER`).
* **Ban** = account suspended + signed out of every device at once. **Delete** = soft delete + signed out; their history stays.
* Only the CEO edits role permissions (`403 STAFF_CEO_ONLY`). Staff writes are rate-limited (60/hour per admin).
* Every staff change is written to `staff_audit_log` with actor, before/after and IP.

### Admin console pages (frontend)

| Menu | Page | Who |
|---|---|---|
| Management → Staff & admins | `/admin/staff` — create, edit role/title/manager, ban/unban, delete, move team | `staff.view` (buttons need `staff.manage`) |
| Management → Org chart | `/admin/staff/org` — CEO → master admins → super admins | `staff.view` |
| Management → Roles & permissions | `/admin/staff/roles` — module × role matrix (editable by the CEO) | `staff.view` |
| Management → Team & targets | `/admin/team` — monthly tours completed / hotels confirmed / cancellations per admin vs. target, activity log | `team.view` (targets: `team.targets`) |
| Management → Staff audit log | `/admin/staff/audit` | `staff.view` |

The sidebar shows only the modules your role allows, plus your role badge and who you report to. Opening a page you may not use shows "No access" instead of failing calls.

### Operations: who handled what

* **Activity log** (`admin_actions`): tour completed, tour cancelled (+ refund), hotel confirmed by phone, hotel problem, hotel stay cancelled (+ refund), admin chat message — each with the admin, time and note. Shown as **"Handled by"** on a booking and in **Team & targets**.
* **Monthly targets** (`admin_targets`): e.g. `admin1@…` → 20 tours / 30 hotel calls a month, with progress bars. The CEO sets anyone's; a master admin sets their team's.
* **Hotel phone confirmation:** on a guide booking (`/admin/bookings/{id}` → "This trip") or a hotel booking, the admin calls the hotel (numbers listed) and records *Hotel confirmed ✓* or *Report a problem*. Confirmed → the traveller sees **"Verified by CholoBangladesh"**, the hotel is notified, and a request the hotel had not answered is accepted for it so the guest can pay.
* **Admin in chat:** admins with `chat.support` can write into a traveller ↔ guide chat; their messages are marked **Admin** (blue) on every side.

### API

| Method & path | Permission |
|---|---|
| `GET /admin/staff/me` | any staff (my role + permissions; drives the menu) |
| `GET /admin/staff` · `/org` · `/roles` · `/audit` · `/{id}` | `staff.view` (scoped to your team unless CEO) |
| `POST /admin/staff` · `PATCH /admin/staff/{id}` · `PATCH /{id}/status` · `DELETE /{id}` · `POST /{id}/move-team` | `staff.manage` + hierarchy rules |
| `PUT /admin/staff/roles/{master_admin\|super_admin}` | CEO only |
| `GET /admin/ops/actions` · `GET /admin/ops/team?month=YYYY-MM` | `team.view` (actions also with `bookings.view` / `hotel_bookings.view`) |
| `PUT /admin/ops/team/{id}/target` | `team.targets` |
| `POST /admin/hotel-bookings/{id}/verify` | `hotel_bookings.manage` |
| `GET /admin/bookings?tourist_id=&guide_id=` · `GET /admin/hotel-bookings?guest_id=` | `bookings.view` / `hotel_bookings.view` |

### Tables (migrations `00017`–`00019`)

| Table | Purpose |
|---|---|
| `staff_members` | One row per staff account: `staff_role`, `reports_to` (master admin of a super admin), `title`, `created_by`. Checks: a super admin always has a manager; a CEO never does. |
| `staff_role_permissions` | `(staff_role, permission)` grants for master / super admins (the CEO is implicit). |
| `staff_audit_log` | Append-only: created, updated, banned, unbanned, deleted, team moved, role permissions changed — actor, target, before/after, IP, user agent. |
| `admin_actions` | Operations log (who completed / cancelled / confirmed what), feeds "Handled by" and team stats. |
| `admin_targets` | Monthly targets per admin. |
| `hotel_bookings.admin_verified_*` | The phone confirmation (who, when, contact at the hotel, note). |

Staff still sign in through `users` (`role = admin`) — the same hardened login, lockout, token versions and session revocation as everyone else — while their hierarchy and permissions live in these separate tables. Permissions are cached in Redis for 60 s and cleared on every change.

### Guide wallet & payouts (module `internal/modules/wallet`, Swagger tag **22. Guide wallet & payouts**)

Fiverr-style escrow — the full flow with diagrams, security layers and API is in **[docs/PAYMENTS.md](docs/PAYMENTS.md)**.

1. Traveller pays → commission frozen → the guide's share is **in escrow** (`guide_earnings`, `pending`).
2. After the tour ends, a **master admin** checks with the traveller and **releases** it to the guide's wallet (or reverses it).
3. The guide adds a **payout account** (bKash / Nagad / Rocket / Upay / bank, password required, encrypted) and **withdraws** (password, ৳500–৳200,000).
4. The master admin sends the money manually and records the **transaction ID**; the guide sees it with the date. Rejecting or cancelling returns the money.

Guide: `/guide` (cover + profile, wallet: available / in escrow / waiting for review / withdrawn, this month, payout account, earnings, withdrawals).
Staff: **Finance → Guide payouts** (`/admin/payouts`) — permissions `payouts.view`, `payouts.review`, `payouts.pay` (master admins by default).
Security: encrypted account numbers, append-only **hash-chained** ledger (tampering is detected and blocks money), signed earnings and withdrawals, password re-confirmation, 24 h cooldown after an account change, duplicate-account and duplicate-transaction-ID checks, audited number reveals.

### Platform commission (module `internal/modules/finance`, Swagger tag **21. Finance**)

CholoBangladesh keeps a share of every paid booking, Fiverr-style. **CEO only by default** (`finance.view`, `finance.commission` can be granted). Console: **Finance → Platform commission** (`/admin/finance`).

| | Guide tours | Hotel stays |
|---|---|---|
| Default | **20 %** | **10 %** |
| When it is fixed | when the traveller's payment is **confirmed** (aamarPay success or an admin verifying a bKash TrxID) | when the **booking request** is made |
| Per-provider override | — | a hotel can have its own negotiated rate (`commission_custom`); "Use platform rate" puts it back |
| On a rate change | applies from the next confirmed payment | every hotel on the platform rate moves; their next requests use it |

* Split: `fee = round(price × % / 100)` on the price **before** a platform coupon; `commission + guide/hotel share = amount paid`. Platform coupons come out of the platform's side.
* Guides see "Your earnings" (estimate before payment, fixed after) on each booking; travellers never see it.

Security:

| Layer | What it does |
|---|---|
| Access | `finance.commission` on the route (CEO by default), reason required, 0–50 %, rate-limited, typed confirmation in the UI |
| History | `commission_rates` is **append-only** — a database trigger rejects UPDATE / DELETE — so who changed the fee, when and why can't be rewritten |
| Signatures | Every rate row is HMAC-SHA256 signed (key derived from `DATA_ENCRYPTION_KEY`). A row whose signature fails is **ignored** (the last valid rate is used) and flagged "Tampered" in the console |
| Frozen money | Each guide booking stores the rate id, %, fee, guide share and an HMAC `money_hash`; admins see `integrity_ok`. Hotel stays keep their existing integrity hash. Rate changes never touch settled bookings |
| Fail-safe | If no valid rate can be read, a confirmed payment still settles at the platform default and an alert is logged |
| Audit | Every change → staff activity log (`commission.changed`, from → to, hotels moved) |

| Method & path | Permission |
|---|---|
| `GET /admin/finance/commission` (current rates + signed history) · `GET /admin/finance/revenue?month=YYYY-MM` | `finance.view` |
| `PUT /admin/finance/commission/{guide\|hotel}` `{percent, reason}` | `finance.commission` |
| `PATCH /admin/hotels/{id}/commission` `{percent}` or `{use_default: true}` | `hotels.manage` |

Tables (migrations `00021`–`00022`): `commission_rates`; commission columns on `bookings`; `hotels.commission_custom`; `hotel_bookings.commission_rate_id`.

### Discount coupons (module `internal/modules/coupon`, Swagger tag **20. Coupons**)

District coupons funded by CholoBangladesh. **CEO only by default** — the CEO can grant `coupons.view` / `coupons.manage` to other roles in *Roles & permissions*. Console: **Marketing → Discount coupons** (`/admin/coupons`).

* A coupon belongs to **one district** and works for **guided tours** (the tour's tourist spot is in the district), **hotel stays** (the hotel is in the district) or **both**.
* Percent (1–90 %, optional ৳ cap) or fixed ৳; minimum booking amount; **start / end time** (after the end the traveller sees *"coupon time expired"*); total uses and uses per traveller; pause / resume; new code; delete.
* Travellers enter the code on their unpaid booking (guide booking page or hotel booking page). Every booking list, booking page, the hotel panel and the invoices show the coupon and the discount; each coupon lists the bookings that used it.

Security, layer by layer:

| Layer | What it does |
|---|---|
| Storage | The code is **never stored** — only `HMAC-SHA256(key derived from DATA_ENCRYPTION_KEY, code)` (`coupons.code_hash`, unique) + a masked hint (`COX•••25`). The plain code is shown to the admin **once**. |
| Frontend | Format check (A–Z 0–9 -, 4–32) and friendly messages only — UX, not security. The browser never sends an amount. |
| API edge | Auth + role `user`, BFF allow-list, route rate limit (20 / 10 min per user), wrong-code counter (5 misses → 15 min block). |
| Rules | Status, start/end (server clock), district, booking kind, minimum, total + per-traveller limits — checked under a row lock on the coupon (no over-use races). Someone else's booking looks like "not found". |
| Price | The server computes the discount and writes it onto the booking (`original_amount`, `discount_amount`, `total_amount = original − discount`). Hotels keep their share; CholoBangladesh's commission absorbs it and the booking's integrity hash is re-signed. |
| Payment | `Recheck` runs again right before online and manual payment; an expired / paused / used-up coupon is removed, the full price is restored and the traveller is told why. |
| Audit | Coupon created / edited / paused / resumed / code rotated / deleted → staff activity log with the admin's name. |

Tables (migration `00020`): `coupons`, `coupon_redemptions` (one applied coupon per booking), discount columns on `bookings` and `hotel_bookings`.

| Method & path | Who |
|---|---|
| `POST /coupons/apply` `{kind: guide\|hotel, booking_id, code}` · `POST /coupons/remove` | traveller (own unpaid booking) |
| `GET /admin/coupons` · `GET /{id}` · `GET /{id}/redemptions` | `coupons.view` |
| `POST /admin/coupons` (returns the code once) · `PATCH /{id}` · `POST /{id}/rotate` · `DELETE /{id}` | `coupons.manage` |

### Troubleshooting

* **`403 STAFF_PERMISSION_DENIED` for an admin:** the account has no staff record or its role lacks the permission → CEO: *Staff & admins* / *Roles & permissions*.
* **Locked out (no CEO):** restart the API — `EnsureCEO` promotes the `ADMIN_EMAIL` account (or, without it, every admin without a staff record) to CEO when no active CEO exists.
* **New `/admin/staff` routes return 404 after pulling:** an old `tmp/main.exe` is still holding port 8080 (air's new build cannot bind) → stop it (`taskkill /PID <pid> /F`, find it with `netstat -ano | findstr :8080`).

---

## Hotel marketplace (B2B + B2C)

Hotels list their property, CholoBangladesh verifies it, travellers book rooms and pay CholoBangladesh, and CholoBangladesh pays the hotel its share.

* **API docs (separate):** http://localhost:8080/swagger-hotel/index.html (shortcut `/docs/hotel`) · file `docs/hotel/hotel_swagger.json`
* **Website:** `/hotels` (search) · `/hotels/{slug}` (details + booking) · each tourist-spot page has a "Where to stay" section
* **Hotel portal:** `/hotel-panel/login` · `/hotel-panel/register` · `/hotel-panel` (dashboard, listing, rooms, bookings, payouts, reviews)
* **Traveller:** `/account/hotel-bookings` · **Admin:** `/admin/hotels`, `/admin/hotel-bookings`, `/admin/hotel-transactions`, `/admin/hotel-payouts`, `/admin/hotel-reviews`

### Demo accounts (created by `manage seed`, password `Password123`)

| Who | Login | Where | What you can try |
|---|---|---|---|
| Hotel · **Ocean Breeze Resort & Spa** (5★, Cox's Bazar) | `oceanbreeze.hotel@example.com` | `/hotel-panel/login` | Full dashboard: past, in-house and upcoming bookings, revenue, payouts, reviews |
| Hotel · Coral Blue Eco Cottage (Saint Martin's) | `coralcottage.hotel@example.com` | `/hotel-panel/login` | Live hotel with a payout |
| Hotel · Sajek Cloud Valley Resort | `cloudvalley.hotel@example.com` | `/hotel-panel/login` | Live hotel, upcoming booking |
| Hotel · Tea Garden Eco Resort Sreemangal | `teagarden.hotel@example.com` | `/hotel-panel/login` | Live |
| Hotel · Jaflong Riverside / Kuakata Sunrise / Sundarbans Mangrove / Bandarban Hilltop / Old Dhaka Heritage / Kaptai Lake View | `riverside.` `sunrise.` `mangrove.` `hilltop.` `heritage.` `lakeview.` + `hotel@example.com` | `/hotel-panel/login` | Live |
| Hotel · Tanguar Haor Houseboat Inn | `haor.hotel@example.com` | `/hotel-panel/login` | **Waiting for verification** → approve it as admin |
| Hotel · Paharpur Vihara Guest House | `paharpur.hotel@example.com` | `/hotel-panel/login` | **Draft** → see the "missing" checklist |
| Traveller | `emma@example.com`, `john@example.com`, `tanvir@example.com` | `/login` | Search, book, pay (aamarPay sandbox), review |
| Admin (CEO) | `admin@cholobangladesh.com` | `/admin/login` | Verify hotels, commission, settlements & payouts, refunds, review moderation, **phone-confirm guests' stays** (`/admin/hotel-bookings` → booking → "Hotel confirmed ✓") |

Usernames of the demo hotels: `oceanbreeze_coxs`, `coralblue_stmartin`, `sajek_cloudvalley`, `teagarden_srimangal`, `jaflong_riverside`, `kuakata_sunrise`, `mangrove_lodge`, `bandarban_hilltop`, `olddhaka_heritage`, `kaptai_lakeview`, `tanguar_boatinn`, `paharpur_guest`.
Demo photos are royalty-free Unsplash images; demo trade-licence files are placeholders (the admin link will not open).

**aamarPay sandbox:** pick any method on the sandbox page and press *Success* — you are sent back to the booking, and the API re-verifies the payment server-to-server.

### Flows

```
Hotel   : e-mail OTP → verify → username + password + hotel name → DRAFT listing
          → photos (≥3), rooms (≥1 with photo), district, address, map, trade licence no. + photo, support phone
          → submit → PENDING → admin approves → LIVE   (reject → fix → submit again · suspend / reinstate)
Booking : tourist picks a date range on the calendar (price per night, sold-out days crossed out) + room
          → REQUEST (rooms held 24 h, phone optional, max 3 open requests per tourist)
          → hotel confirms (or declines with a reason) → pending_payment (24 h to pay)
          → pays CholoBangladesh (aamarPay) → confirmed → hotel checks in → checks out → completed (auto after check-out date)
          → review opens after the last day (1–5 in 0.5 steps, optional ≤5 photos, editable 48 h) → hotel replies once
Money   : guest pays total → CholoBangladesh keeps commission (default 10 %, per hotel) → admin records a payout of
          (total − commission) for stays after check-in → hotel sees it in /hotel-panel/payouts
```

### Security of the hotel module

| Threat | Protection |
|---|---|
| Changing the price / amount | The server prices every stay from the room rates (Thu/Fri = weekend rate); the client never sends an amount |
| Fake "payment success" | aamarPay's redirect is ignored; the result comes from a server-to-server check (tran id, amount, currency, store must match) |
| Double payment / race conditions | Row locks, one-success-per-booking unique index, duplicates kept as `duplicate` → admin refund |
| Overbooking | The room-type row is locked while availability is checked; unpaid holds expire after 30 minutes |
| Editing money in the database | Bookings, payments and payouts carry an **HMAC-SHA256 integrity hash** (key derived from `DATA_ENCRYPTION_KEY`); a changed row shows `integrity_ok: false`, is blocked from payouts and admins are alerted |
| Leaking payout accounts | Account numbers are AES-256-GCM encrypted; only the last 4 digits are returned |
| Trade licence leaks | Stored as a private Cloudinary file; admins get a 10-minute signed link |
| IDOR (reading others' data) | Every portal / tourist query is scoped to the caller's own hotel / bookings (404 otherwise) |
| Wrong account on the hotel portal | `/hotel-auth/login` refuses non-hotel accounts **before** a session is created |
| Abuse / brute force | Per-route rate limits (search, booking, pay, uploads, writes), captcha + lockout on auth, OTP limits |
| Malicious uploads | Content-sniffed JPEG/PNG/WEBP only, size + pixel caps |
| Injection | Parameterised SQL only; sort keys and filters are whitelisted |

Tests: `go test ./internal/modules/hotel/...` (pricing, commission split, rating steps, state machine, tamper detection).

---

## Development OTP (frontend friendly)

In `.env` (development only):
```env
DEV_OTP_CODE=123456     # every OTP is always 123456
DEV_EXPOSE_OTP=true     # the send-otp response also returns the code
```
```json
{ "success": true, "data": { "channel": "email", "destination": "ne****@example.com",
  "expires_in_seconds": 300, "resend_after_seconds": 60, "dev_otp": "123456" } }
```
* The frontend can auto-fill `data.dev_otp` in dev builds. Do not rely on it in production code, because the field is absent there.
* With `SMS_ENABLED=false` / `EMAIL_ENABLED=false` nothing is actually sent; the code is also printed in the log (`docker compose logs api | grep otp=`).
* If `APP_ENV=production` and either option is set, **the server refuses to start**, so it cannot leak by accident.
* Want to test the real flow? Leave `DEV_OTP_CODE` empty and set `DEV_EXPOSE_OTP=false`.
* For **passwordless login, forgot password and contact verification**, `dev_otp` only appears when the account exists (unknown accounts get no code by design).

---

## Reset commands (rate limits, lockouts, database, Redis)

Use `docker compose exec api manage <cmd>` (Docker) or `go run ./cmd/manage <cmd>` (local). The Makefile has shortcuts such as `make seed` and `make fresh`.

| Problem / goal | Command | What it clears |
|---|---|---|
| `RATE_LIMITED` (429) | `manage reset-ratelimit` | All rate-limit counters (`rl:*`) |
| `ACCOUNT_TEMPORARILY_LOCKED`, `OTP_COOLDOWN`, `OTP_LIMIT_REACHED` | `manage reset-locks` | Login lockouts, OTP blocks, resend cooldowns, hourly OTP caps, SMS-per-IP caps |
| Unlock only one account | `manage unlock emma@example.com` or `manage unlock 01711000001` | Lockouts for that email or phone |
| Clear everything in Redis | `manage reset-redis` | OTPs, locks, rate limits, caches. Logins still work because sessions live in Postgres. |
| Empty the database | `manage reset-db` then **`docker compose restart api`** | Drops all tables and re-runs migrations |
| Start over with demo data | `manage fresh` then **`docker compose restart api`** | reset-db + reset-redis + seed |
| Delete everything, including Docker volumes | `docker compose down -v && docker compose up -d --build` then `manage seed` | Postgres and Redis data volumes |

* `reset-db`, `fresh` and `reset-redis` **refuse to run when `APP_ENV=production`** (add `--force` only if you really mean it).
* After `reset-db` or `fresh` you must restart the API. The running server holds cached database connections that still point to the dropped tables, so skipping the restart gives `INTERNAL_ERROR`.
* Git Bash on Windows: always write `manage`, not `/manage`. Git Bash turns `/manage` into a Windows path.

---

## Rate limits & lockouts explained

There are **two different kinds** of 429 errors. Check `error.code` to tell them apart:

**1. `RATE_LIMITED`: too many requests (it counts *requests*, regardless of who sends them)**

| Bucket | Limit (default `.env`) | Key | Applies to |
|---|---|---|---|
| global | `RATE_LIMIT_GLOBAL_PER_MIN=120` / min | IP | Every `/api/v1/*` request |
| auth | `RATE_LIMIT_AUTH_PER_MIN=20` / min | IP | Every `/auth/*` request |
| otp-send | `RATE_LIMIT_OTP_SEND_PER_10MIN=5` / 10 min | IP | All send-otp and forgot-password requests |
| upload | `RATE_LIMIT_UPLOADS_PER_HOUR=20` / hour | user | Avatar and KYC uploads |
| sensitive | 10 / 10 min | user | Change password, delete account |

These are **fixed windows**: when the window ends the counter resets on its own. `retry_after_seconds` tells you how long that takes; for example 148 s means the 10-minute OTP window still has 148 s left. Every response carries `X-RateLimit-Limit` and `X-RateLimit-Remaining` headers. During development all requests come from one IP (localhost), so these limits are reached quickly. Use `manage reset-ratelimit`, or raise the numbers in `.env` and run `docker compose up -d api`.

**2. Account/OTP protection (counts *failures* for one email or phone)**

| Code | When | How long | Setting |
|---|---|---|---|
| `INVALID_CREDENTIALS` + `details.remaining_attempts` | Wrong password | — | — |
| `ACCOUNT_TEMPORARILY_LOCKED` | `USER_MAX_FAILED_ATTEMPTS` (5) wrong passwords within `USER_FAILED_ATTEMPT_WINDOW` (15m) | `USER_BLOCK_TIME` | Also applies after 30 failed logins from one IP in an hour |
| `OTP_INVALID` + `remaining_attempts` | Wrong OTP | — | — |
| `ACCOUNT_TEMPORARILY_LOCKED` | `OTP_MAX_ATTEMPTS` (5) wrong codes | `USER_BLOCK_TIME` | That email or phone cannot request or verify OTPs |
| `OTP_COOLDOWN` | Resend within `OTP_RESEND_COOLDOWN` (60s) | Up to 60 s | — |
| `OTP_LIMIT_REACHED` | More than `OTP_MAX_PER_HOUR` (5) codes to one target, or more than `SMS_MAX_PER_IP_PER_DAY` SMS from one IP | Up to 1 h / 24 h | — |

Passwordless OTP login and password reset also clear the password lockout, because the user has proven they own the email or phone.

**Frontend handling:** on any 429, disable the button and show a countdown from `error.retry_after_seconds`.

---

## Architecture (clean architecture)

```
cmd/server/main.go                 bootstrap, swagger general info, graceful shutdown
internal/
  config/                          env loading + validation (fails fast)
  http/router.go                   gin engine, global middleware, /health /ready /swagger
  http/middleware/                 request-id, logger, recovery, security headers, body limit,
                                   rate limit, JWT auth + session check, role, captcha
  platform/                        adapters to the outside world
    database/  (+ migrations/*.sql)   cache/   mailer/ (SMTP)   sms/ (BulkSMSBD)
    storage/ (Cloudinary)   oauth/ (Google/Apple ID-token)   captcha/ (Turnstile)
  modules/user/
    domain/       entities, business rules (onboarding, age), errors, PORTS (interfaces)
    service/      use cases — depends only on domain ports
    repository/   Postgres (GORM) + Redis implementations of the ports
    dto/          request/response contracts (what the frontend sees)
    handler/      HTTP layer + swagger annotations
    module.go     wiring + routes
  modules/staff/                   admin hierarchy (CEO → master → super admins), role permissions, staff audit
  modules/ops/                     who-handled-what log, team stats, monthly targets
  shared/staff.go                  permission catalog + d.Perm()/d.AdminPerm() route guards
pkg/              reusable: apperror, response, token, password, secure, phone, ratelimit, validation, imageutil
```
Dependency direction: `handler → service → domain ← repository`. To add a new module (booking, tour, ...), create `internal/modules/<name>` with the same layout and pass it to `NewRouter`.

## Data model: why separate tables?

| Table | Purpose |
|---|---|
| `users` | **Identity and auth only**: role, status, email/phone and when each was verified, password hash, token_version. It is read on every login and auth check, so it stays narrow. |
| `user_profiles` | Personal info shared by both roles (1:1): name, avatar, bio, gender, DOB, country, city, language, WhatsApp. |
| `guide_profiles` | Marketplace data only guides have (1:1): headline, about, languages[], service_areas[], specialties[], rates, rating, verification_status. GIN indexes for search. |
| `guide_verifications` | **History** of KYC submissions: NID encrypted with AES-256-GCM, document public IDs (private Cloudinary), admin review fields. Only one pending submission is allowed per guide. |
| `auth_identities` | Linked Google/Apple accounts. |
| `user_sessions` | One row per device. Stores the refresh token SHA-256 and the previous hash, which is used to detect reuse. |
| `audit_logs` | Security events: logins, lockouts, KYC views and decisions, status changes. |
| `staff_members` · `staff_role_permissions` · `staff_audit_log` | Admin staff hierarchy, what each role may do, and every staff change (see [Admin console & staff management](#admin-console--staff-management)). |
| `admin_actions` · `admin_targets` | Who handled which booking / hotel stay, and monthly targets per admin. |

A single `users` table holds both roles (there is no separate guide-account table), so login, tokens and sessions work the same way for everyone. Role-specific data lives in the 1:1 profile tables, which keeps the hot auth table small and avoids many columns that are NULL for tourists.

## Sign-up flows

**Tourist** (no SMS cost): email OTP → verify → complete. Google or Apple sign-in takes one step.
**Guide:** BD mobile OTP → verify → complete → personal profile + avatar → guide profile → NID + selfie → admin approves → listed publicly.

The frontend reads `user.onboarding.next_step` after every login to decide which screen to show. See Swagger for request and response examples and every error code.

## Security layers

| Layer | What it does |
|---|---|
| Network/HTTP | Security headers (CSP, HSTS in prod, nosniff, frame deny), strict CORS, body size limits, server timeouts, `TRUSTED_PROXIES` so a forged `X-Forwarded-For` cannot bypass IP limits |
| Rate limiting (Redis) | Global per IP · auth per IP · OTP-send per IP · uploads per user · sensitive actions per user |
| Bot protection | Optional Cloudflare Turnstile on OTP, login and forgot-password requests (`X-Captcha-Token`) |
| OTP | Stored as an HMAC (never plain), bound to its purpose, single use, 5 min TTL, 60 s resend cooldown, hourly cap per target, `OTP_MAX_ATTEMPTS` wrong tries then the target is blocked for `USER_BLOCK_TIME`. SMS goes to BD numbers only, with a per-IP daily SMS cap (protects against SMS pumping and toll fraud). |
| Login | Lockout after `USER_MAX_FAILED_ATTEMPTS` (in `USER_FAILED_ATTEMPT_WINDOW`) for `USER_BLOCK_TIME`; per-IP block against credential stuffing; constant-time response for unknown users; bcrypt cost 12 |
| Enumeration | OTP login and forgot-password give the same response whether or not the account exists |
| Tokens | 15 min HS256 JWT (issuer, audience and algorithm pinned) + opaque 30 day refresh token, rotated on each use; reuse of an old token revokes the session. Logout, logout-all, password reset and suspension take effect immediately (session blacklist + `token_version`, cached in Redis). |
| Admin access (RBAC) | Every admin route checks the caller's staff permission (CEO / master admin / super admin, editable by the CEO); admins without a staff record get nothing; hierarchy rules (rank, own team, last CEO) enforced in the API; every staff change audited with IP |
| Data | NID encrypted with AES-256-GCM; KYC images stored as private Cloudinary assets that admins see through 10-minute signed URLs (every view is audited); public guide API never shows phone or email |
| Uploads | File type detected from content, image decoded, pixel limit (decompression bombs), size limit |
| Container | distroless, non-root, read-only FS, all capabilities dropped, no-new-privileges, DB and Redis bound to localhost |

## Production checklist
* `APP_ENV=production`, `SMS_ENABLED=true`, `EMAIL_ENABLED=true`, real `CORS_ORIGINS`, `TRUSTED_PROXIES` = your load balancer.
* Generate new `JWT_SECRET`, `OTP_HMAC_SECRET`, `DATA_ENCRYPTION_KEY`, DB and Redis passwords, and keep them in a secret manager.
* `CAPTCHA_ENABLED=true` + `TURNSTILE_SECRET_KEY`; set `GOOGLE_CLIENT_IDS` and `APPLE_CLIENT_IDS`.
* Run behind TLS (nginx/Caddy/Cloudflare). Set `SWAGGER_ENABLED=false` if the docs must not be public.
* Back up Postgres, and back up `DATA_ENCRYPTION_KEY` separately (without it stored NIDs cannot be decrypted).

---

## Marketplace modules (geo → tourist spots → gigs → bookings → payments → reviews)

| Module | Folder | What it does | Who |
|---|---|---|---|
| **meta** | `internal/modules/meta` | `GET /meta/countries`: 250 countries with ISO code, dial code, emoji and flag images (free CDN `flagcdn.com`) for the country dropdown | public |
| **geo** | `internal/modules/geo` | 8 divisions, 64 districts (with lat/lng), 495 upazilas + 65 Dhaka/Chattogram metro thanas. `GET /geo/tree` for cascading dropdowns | public read · admin + moderator write (`/manage/geo`) |
| **spot** | `internal/modules/spot` | Tourist spots: title, Bangla title, subtitle, category, location, description, highlights, best time, Google Maps link, lat/lng, **1–5 upazilas** (one spot can be in 2 thanas, e.g. Sundarbans = Mongla + Shyamnagar), **1–50 images** (URLs or Cloudinary upload), **YouTube videos**. `GET /tourist-spots/map` feeds the Bangladesh hero map | public read · admin + moderator write (`/manage/tourist-spots`) |
| **gig** | `internal/modules/gig` | Verified guides (KYC approved) publish one gig per spot with price (`per_person`/`per_group`), hours, group size, languages, includes/excludes, days, meeting point. **`FREE_GIG_LIMIT` (5) free**, more needs extra slots (admin grants now: `PUT /admin/guides/{id}/gig-quota`; paid purchase later) → `402 GIG_LIMIT_REACHED` | guide · public · admin |
| **booking** | `internal/modules/booking` | Book → guide accepts → tour → guide completes → tourist pays (**default: bKash/Nagad/Rocket number + transaction ID**, admin verifies) | tourist · guide · admin |
| **review** | `internal/modules/review` | 1–5 stars, comment, up to 5 photos after a completed tour; guide reply; admin hide. Ratings roll up to gig, guide and spot | tourist · guide · admin |
| **staff** | `internal/modules/staff` | Admin hierarchy CEO → master admins → super admins, role permissions per console module, ban / delete / move team, staff audit log | staff (by permission) |
| **wallet** | `internal/modules/wallet` | Guide escrow, master-admin release, hash-chained wallet, encrypted payout accounts, withdrawals paid with a transaction ID | guide · staff (by permission) |
| **finance** | `internal/modules/finance` | Platform commission (guide 20 % / hotel 10 % default, CEO-editable, signed append-only history) and platform revenue | staff (by permission) |
| **coupon** | `internal/modules/coupon` | District discount coupons for tours and hotel stays (hashed codes, server-side price, re-checked at payment) | traveller · staff (by permission) |
| **ops** | `internal/modules/ops` | Who handled what (completions, cancellations, hotel phone confirmations, chat help), monthly team stats and targets | staff (by permission) |

All endpoints are documented in Swagger (`/swagger/index.html`, tags 9–22). The money flow (payments → commission → escrow → wallet → payouts) is documented in [docs/PAYMENTS.md](docs/PAYMENTS.md).

**Tourist spot autofill** (`POST /manage/tourist-spots/autofill {"name": "..."}`): returns an unsaved draft. Wikipedia/Wikimedia Commons always works (no key). Optional: `YOUTUBE_API_KEY` (videos), `GOOGLE_SEARCH_API_KEY` + `GOOGLE_SEARCH_CX` (more photos), `AI_AUTOFILL_ENABLED=true` + `ANTHROPIC_API_KEY` (Claude writes subtitle, description, highlights, best time, Bangla title).

**Default data** (`manage seed`): geo data is also loaded automatically on first start. The 20 default tourist spots (`internal/seed/data/tourist_spots.json`) use text/coordinates from Wikipedia, photos from Wikimedia Commons (attribution in `source_url`) and YouTube links; admins/moderators can edit everything. Demo bKash/Nagad numbers (`01700000000`, `01800000000`) **must be replaced** in Admin → payment methods before going live.

**Adding a future module** (food, culture, hotels, transport booking): create `internal/modules/<name>` with the same `domain / dto / repository / service / handler / module.go` layout, reference `district_id` / `spot_id` in its migration, add it to `apphttp.NewRouter(...)` in `cmd/server/main.go`, and give its handlers a new swagger tag.
