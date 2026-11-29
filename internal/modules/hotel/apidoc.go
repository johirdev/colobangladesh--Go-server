package hotel

// General API info for the SEPARATE hotel swagger document (B2B hotel portal + B2C booking).
// Generated into docs/hotel with:
//
//	swag init -g apidoc.go -d internal/modules/hotel,internal/modules/user/dto,pkg/response,pkg/listing \
//	    --instanceName hotel -o docs/hotel --parseInternal
//
// and served at /swagger-hotel/index.html (shortcut: /docs/hotel).
//
//	@title			CholoBangladesh Hotel API (B2B + B2C)
//	@version		1.0
//	@description	Hotel marketplace of CholoBangladesh.
//	@description
//	@description	**B2B — hotels:** sign up with e-mail OTP (`/hotel-auth/*`), build the listing (photos, room types with
//	@description	photos, trade licence, map, support team), submit it, and after CholoBangladesh verification the hotel is LIVE.
//	@description	The dashboard shows bookings, arrivals, revenue, commission, earnings and payouts.
//	@description
//	@description	**B2C — travellers:** search by division / district / tourist spot / price / dates, book rooms
//	@description	(rooms are held 30 minutes), pay CholoBangladesh online with aamarPay, review after the stay (editable 48 h).
//	@description
//	@description	**Money flow:** traveller → CholoBangladesh (aamarPay) → hotel payout (total − commission).
//	@description	Prices are computed by the server, money rows are HMAC-signed, payments are verified server-to-server.
//	@description
//	@description	**Auth:** `Authorization: Bearer <access_token>` from `/hotel-auth/login` (hotel) or `/auth/login` (tourist / admin).
//	@description	Refresh: `POST /auth/token/refresh` · Logout: `POST /auth/logout` (main API).
//	@description	Demo accounts: see README.md → "Hotel marketplace".
//	@contact.name	CholoBangladesh Backend
//	@BasePath		/api/v1
//	@schemes		http https
//
//	@securityDefinitions.apikey	BearerAuth
//	@in							header
//	@name						Authorization
//	@description				Type: **Bearer &lt;access_token&gt;**
//
//	@tag.name			H1. Hotel accounts
//	@tag.description	B2B: hotel sign-up with e-mail OTP (3 steps, username + password) and hotel-only login.
//	@tag.name			H2. Hotels · Public
//	@tag.description	B2C: search & filter live hotels, details, room availability with prices, reviews.
//	@tag.name			H3. Hotel bookings · Tourist
//	@tag.description	Book rooms for dates → pay online (aamarPay) → confirmed. Unpaid holds expire after 30 minutes.
//	@tag.name			H4. Hotel reviews
//	@tag.description	Rating 1–5 in 0.5 steps with optional photos; editable for 48 hours.
//	@tag.name			H5. Hotel portal · Listing
//	@tag.description	Hotel accounts: listing, photos, trade licence, support team, payout account, submit for verification.
//	@tag.name			H6. Hotel portal · Rooms
//	@tag.description	Room types: category, guest type (family / couple / bachelor…), capacity, prices, inventory, photos (max 5).
//	@tag.name			H7. Hotel portal · Bookings & money
//	@tag.description	Dashboard, bookings, check-in / check-out / no-show, payouts, settlement, reviews & replies.
//	@tag.name			H8. Admin · Hotels
//	@tag.description	CholoBangladesh admins: verification queue, approve / reject / suspend, commission, featured, stats.
//	@tag.name			H9. Admin · Hotel bookings & money
//	@tag.description	All bookings, payments (with audit trail + integrity), refunds, settlements, payouts, review moderation.
