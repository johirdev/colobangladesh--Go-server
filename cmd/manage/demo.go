package main

// seed-demo: a "busy marketplace" for demos and load-feel testing.
//
//   - 5–6 verified guides for EVERY published tourist spot (photo avatars, cover, languages, rates)
//   - 1–2 active gigs per guide at that spot, with photos taken from the spot's gallery
//   - ~300 travellers (Bangladeshi + foreign)
//   - bookings in every state (pending, accepted+paid, completed, cancelled, rejected) with a
//     correctly signed commission split, and reviews (+ some guide replies) on completed trips
//   - ratings, counters and gig counts recomputed
//   - DEMO_ACCOUNTS.md: one document with every login (always rebuilt from the database)
//
// Every demo account uses the e-mail domain demoDomain and the password SeedPassword. The command is
// idempotent: when demo accounts already exist it only rebuilds the document.

import (
	"context"
	"crypto/rand"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"cholobangladesh-server/internal/config"
	bookingsvc "cholobangladesh-server/internal/modules/booking/service"
	"cholobangladesh-server/internal/modules/user/domain"
	"cholobangladesh-server/internal/modules/user/repository"
	"cholobangladesh-server/internal/shared"
	"cholobangladesh-server/pkg/password"
	"cholobangladesh-server/pkg/secure"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

const demoDomain = "demo.cholobangladesh.com"

type demoSpot struct {
	ID       uuid.UUID
	Slug     string
	Title    string
	Category string
	Location string
	District string
	Images   pq.StringArray `gorm:"type:text[]"`
}

func seedDemo(ctx context.Context, db *gorm.DB, cfg *config.Config, travellers int, docPath string) error {
	var existing int64
	if err := db.WithContext(ctx).Raw(`SELECT count(*) FROM users WHERE email LIKE ?`, "%@"+demoDomain).Scan(&existing).Error; err != nil {
		return err
	}
	if existing > 0 {
		fmt.Printf("• demo data already present (%d accounts) — rebuilding the accounts document only\n", existing)
		return writeDemoDoc(ctx, db, docPath)
	}

	var spots []demoSpot
	if err := db.WithContext(ctx).Raw(`SELECT s.id, s.slug, s.title, s.category, s.location_name AS location, d.name AS district,
			COALESCE(ARRAY(SELECT i.url FROM tourist_spot_images i WHERE i.spot_id = s.id ORDER BY i.position, i.created_at), '{}') AS images
		FROM tourist_spots s JOIN districts d ON d.id = s.district_id
		WHERE s.status = 'published' AND s.deleted_at IS NULL ORDER BY s.title`).Scan(&spots).Error; err != nil {
		return err
	}
	if len(spots) == 0 {
		return fmt.Errorf("no published tourist spots: run `manage seed` first")
	}

	byDistrict := map[string][]int{}
	for k, sp := range spots {
		byDistrict[sp.District] = append(byDistrict[sp.District], k)
	}

	rng := mrand.New(mrand.NewPCG(2026, 12))
	hash, err := password.NewHasher(cfg.Security.BcryptCost).Hash(SeedPassword)
	if err != nil {
		return err
	}
	repo := repository.NewPostgres(db)
	now := time.Now().UTC()
	phones := newPhoneSeq(ctx, db)

	// ---------------------------------------------------------------- travellers
	type traveller struct {
		ID    uuid.UUID
		Phone string
	}
	var people []traveller
	for n := 1; n <= travellers; n++ {
		bd := n%5 != 0 && n%7 != 0 // ~66 % Bangladeshi
		female := rng.IntN(2) == 0
		var name, country, city, lang string
		if bd {
			name = pick(rng, bdFirst(female)) + " " + pick(rng, bdLast)
			country, city, lang = "BD", pick(rng, bdCities), "bn"
		} else {
			c := foreign[rng.IntN(len(foreign))]
			name = pick(rng, c.first(female)) + " " + pick(rng, c.last)
			country, city, lang = c.code, pick(rng, c.cities), "en"
		}
		email := fmt.Sprintf("traveller%03d@%s", n, demoDomain)
		u := &domain.User{ID: uuid.Must(uuid.NewV7()), Role: domain.RoleUser, Status: domain.StatusActive,
			Email: &email, EmailVerifiedAt: &now, PasswordHash: &hash, TokenVersion: 1}
		var ph string
		if bd {
			ph = phones.next("014")
			u.Phone, u.PhoneVerifiedAt = &ph, &now
		}
		dob := now.AddDate(-(19 + rng.IntN(40)), -rng.IntN(12), -rng.IntN(28))
		prof := &domain.UserProfile{UserID: u.ID, FullName: name, CountryCode: s(country), City: s(city),
			PreferredLanguage: lang, Gender: s(gender(female)), DateOfBirth: &dob, AvatarURL: s(portrait(female, n))}
		if n%3 == 0 {
			prof.Bio = s(pick(rng, travellerBios))
		}
		if ph != "" && n%2 == 0 {
			prof.WhatsappNumber = &ph
		}
		u.Profile = prof
		if err := repo.CreateUser(ctx, u); err != nil {
			return fmt.Errorf("traveller %s: %w", email, err)
		}
		people = append(people, traveller{u.ID, ph})
	}
	fmt.Printf("✔ travellers: %d created\n", len(people))

	// ---------------------------------------------------------------- guides + gigs
	key := bookingsvc.DeriveLedgerKey(cfg.Security.DataEncryptionKey)
	guides, gigs, bookings, reviews := 0, 0, 0, 0
	avatarN := 0
	for si, sp := range spots {
		perSpot := 5 + si%2 // 5 or 6 guides per place
		short := strings.ReplaceAll(sp.Slug, "-", "")
		if len(short) > 20 {
			short = short[:20]
		}
		for gi := 1; gi <= perSpot; gi++ {
			avatarN++
			female := gi%3 == 0
			name := pick(rng, bdFirst(female)) + " " + pick(rng, bdLast)
			email := fmt.Sprintf("%s.guide%d@%s", short, gi, demoDomain)
			ph := phones.next("013")
			years := 2 + rng.IntN(14)
			daily := (25 + rng.IntN(56)) * 100 // 2,500–8,000
			langs := guideLangs(rng)
			u := &domain.User{ID: uuid.Must(uuid.NewV7()), Role: domain.RoleGuide, Status: domain.StatusActive,
				Email: &email, EmailVerifiedAt: &now, Phone: &ph, PhoneVerifiedAt: &now, PasswordHash: &hash, TokenVersion: 1}
			dob := now.AddDate(-(23 + rng.IntN(25)), -rng.IntN(12), -rng.IntN(28))
			u.Profile = &domain.UserProfile{UserID: u.ID, FullName: name, CountryCode: s("BD"), City: s(sp.District),
				PreferredLanguage: "bn", Gender: s(gender(female)), DateOfBirth: &dob, WhatsappNumber: &ph,
				AvatarURL: s(portrait(female, 40+avatarN)), Address: s(sp.Location)}
			g := &domain.GuideProfile{
				Headline: s(fmt.Sprintf(pick(rng, headlines[cat(sp.Category)]), sp.Title)),
				About: s(fmt.Sprintf("I'm %s, a local guide based in %s with %d years of experience around %s. %s",
					strings.Fields(name)[0], sp.District, years, sp.Title, pick(rng, aboutTails))),
				Languages: langs, ServiceAreas: pq.StringArray{sp.Slug, strings.ToLower(strings.ReplaceAll(sp.District, " ", "-"))},
				Specialties: specialties[cat(sp.Category)], ExperienceYears: years,
				HourlyRate: i(daily / 8 / 50 * 50), DailyRate: i(daily), MaxGroupSize: 6 + rng.IntN(15),
				Currency: "BDT", IsAvailable: gi != perSpot || si%4 != 0, // a few guides are "away"
				VerificationStatus: domain.VerificationApproved, VerifiedAt: &now,
			}
			if gi%2 == 1 {
				g.LicenseNumber = s(fmt.Sprintf("BTB-%d-%04d", 2012+rng.IntN(12), 1000+rng.IntN(9000)))
			}
			g.UserID = u.ID
			u.GuideProfile = g
			if err := repo.CreateUser(ctx, u); err != nil {
				return fmt.Errorf("guide %s: %w", email, err)
			}
			if err := db.WithContext(ctx).Exec(`UPDATE guide_profiles SET cover_preset = ? WHERE user_id = ?`,
				coverPreset[cat(sp.Category)], u.ID).Error; err != nil {
				return err
			}
			guides++

			// gig 1 at the guide's own place; about half also run a gig at another place in the same
			// district (one gig per guide per place is a database rule)
			gigSpots := []demoSpot{sp}
			if rng.IntN(2) == 0 {
				for _, o := range byDistrict[sp.District] {
					if o != si {
						gigSpots = append(gigSpots, spots[o])
						break
					}
				}
			}
			if len(gigSpots) > 1 {
				if err := db.WithContext(ctx).Exec(`UPDATE guide_profiles SET service_areas = array_append(service_areas, ?) WHERE user_id = ?`,
					gigSpots[1].Slug, u.ID).Error; err != nil {
					return err
				}
			}
			for k, sp := range gigSpots {
				tpls := gigTemplates[cat(sp.Category)]
				t := tpls[(gi+k+rng.IntN(len(tpls)))%len(tpls)]
				gigID := uuid.Must(uuid.NewV7())
				price := t.price + rng.IntN(6)*100
				group := min(t.group+rng.IntN(4), g.MaxGroupSize)
				cover := ""
				if len(sp.Images) > 0 {
					cover = sp.Images[(gi+k)%len(sp.Images)]
				}
				created := now.AddDate(0, 0, -(120 + rng.IntN(200)))
				if err := db.WithContext(ctx).Exec(`INSERT INTO guide_gigs (id, guide_id, spot_id, title, description, price, currency, pricing_type,
					duration_hours, max_group_size, languages, includes, excludes, available_days, meeting_point, cancellation_policy,
					cover_image_url, status, created_at, updated_at)
					VALUES (?, ?, ?, ?, ?, ?, 'BDT', ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), 'active', ?, ?)`,
					gigID, u.ID, sp.ID, fmt.Sprintf(t.title, sp.Title), fmt.Sprintf(t.desc, sp.Title, sp.Location), price, t.pricing,
					t.hours, group, langs, pq.StringArray(t.includes), pq.StringArray(t.excludes), pq.StringArray(days(rng)),
					sp.Location, pick(rng, policies), cover, created, created).Error; err != nil {
					return fmt.Errorf("gig for %s: %w", email, err)
				}
				for p := 0; p < min(4, len(sp.Images)); p++ {
					if err := db.WithContext(ctx).Exec(`INSERT INTO guide_gig_images (id, gig_id, url, position, created_at) VALUES (?, ?, ?, ?, ?)`,
						uuid.Must(uuid.NewV7()), gigID, sp.Images[(gi+k+p)%len(sp.Images)], p, created).Error; err != nil {
						return err
					}
				}
				gigs++

				// ---- bookings + reviews for this gig
				for b := 0; b < 3+rng.IntN(6); b++ {
					tr := people[rng.IntN(len(people))]
					made, reviewed, err := demoBooking(ctx, db, rng, key, now, demoGig2{gigID, u.ID, sp.ID, price, t.pricing, group, t.hours},
						tr.ID, tr.Phone)
					if err != nil {
						return err
					}
					bookings += made
					reviews += reviewed
				}
			}
		}
	}
	fmt.Printf("✔ guides: %d (5–6 per place across %d places), gigs: %d, bookings: %d, reviews: %d\n",
		guides, len(spots), gigs, bookings, reviews)

	if err := refreshDemoCounters(ctx, db); err != nil {
		return err
	}
	fmt.Println("✔ ratings, booking counters and gig counts recomputed")
	return writeDemoDoc(ctx, db, docPath)
}

type demoGig2 struct {
	gigID, guideID, spotID uuid.UUID
	price                  int
	pricing                string
	group                  int
	hours                  float64
}

// demoBooking inserts one booking in a realistic state and, for most completed trips, a review.
func demoBooking(ctx context.Context, db *gorm.DB, rng *mrand.Rand, key []byte, now time.Time, g demoGig2, userID uuid.UUID, phone string) (int, int, error) {
	size := 1 + rng.IntN(max(1, min(g.group, 6)))
	total := g.price
	if g.pricing == "per_person" {
		total = g.price * size
	}
	day := func(offset int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, offset)
	}
	nights := 0
	if g.hours > 12 {
		nights = 1
	}
	id := uuid.Must(uuid.NewV7())
	var (
		status, pay                          = "pending", "unpaid"
		tour                                 time.Time
		created                              time.Time
		accepted, paid, completed, cancelled *time.Time
		reason                               *string
		cancelledBy, completedBy             *uuid.UUID
	)
	at := func(t time.Time, h int) *time.Time { v := t.Add(time.Duration(h) * time.Hour); return &v }
	r := rng.IntN(100)
	switch {
	case r < 55: // completed
		tour = day(-(7 + rng.IntN(300)))
		created = tour.AddDate(0, 0, -(3 + rng.IntN(25))).Add(time.Duration(8+rng.IntN(12)) * time.Hour)
		accepted, paid = at(created, 2+rng.IntN(10)), at(created, 20+rng.IntN(30))
		completed = at(tour.AddDate(0, 0, nights), 18)
		status, pay, completedBy = "completed", "paid", &g.guideID
	case r < 70: // accepted & paid, upcoming
		tour = day(3 + rng.IntN(60))
		created = now.Add(-time.Duration(24+rng.IntN(240)) * time.Hour)
		accepted, paid = at(created, 1+rng.IntN(6)), at(created, 8+rng.IntN(16))
		status, pay = "accepted", "paid"
	case r < 85: // waiting for the guide
		tour = day(5 + rng.IntN(45))
		created = now.Add(-time.Duration(1+rng.IntN(60)) * time.Hour)
	case r < 95: // cancelled by the traveller
		tour = day(-60 + rng.IntN(90))
		created = tour.AddDate(0, 0, -(5 + rng.IntN(20)))
		cancelled, cancelledBy, status = at(created, 24+rng.IntN(72)), &userID, "cancelled"
		reason = s(pick(rng, cancelReasons))
	default: // rejected by the guide
		tour = day(-30 + rng.IntN(60))
		created = tour.AddDate(0, 0, -(4 + rng.IntN(15)))
		status, reason = "rejected", s(pick(rng, rejectReasons))
	}
	end := tour.AddDate(0, 0, nights)
	updated := created
	for _, t := range []*time.Time{accepted, paid, completed, cancelled} {
		if t != nil && t.After(updated) {
			updated = *t
		}
	}
	var contact *string
	if phone != "" {
		contact = &phone
	}
	var note *string
	if rng.IntN(3) == 0 {
		note = s(pick(rng, bookingNotes))
	}

	var pct *float64
	var commission, guideAmt *int
	var settled *time.Time
	var moneyHash *string
	if pay == "paid" {
		p := shared.DefaultGuideCommission
		c, gAmt := shared.SplitAmount(total, total, p)
		st := paid.UTC().Truncate(time.Microsecond)
		h := secure.HMACHex(key, "guide_booking_split", id.String(), strconv.Itoa(total), strconv.Itoa(c), strconv.Itoa(gAmt),
			strconv.FormatFloat(p, 'f', 2, 64), "", st.Format(time.RFC3339Nano))
		pct, commission, guideAmt, settled, moneyHash = &p, &c, &gAmt, &st, &h
	}

	err := db.WithContext(ctx).Exec(`INSERT INTO bookings (id, code, gig_id, guide_id, user_id, spot_id, tour_date, end_date, group_size,
		pricing_type, unit_price, total_amount, currency, status, payment_status, note, contact_phone, status_reason,
		accepted_at, completed_at, cancelled_at, cancelled_by, paid_at, completed_by,
		commission_percent, commission_amount, guide_amount, settled_at, money_hash, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'BDT', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, bookingCode(), g.gigID, g.guideID, userID, g.spotID, tour, end, size, g.pricing, g.price, total, status, pay,
		note, contact, reason, accepted, completed, cancelled, cancelledBy, paid, completedBy,
		pct, commission, guideAmt, settled, moneyHash, created, updated).Error
	if err != nil {
		return 0, 0, fmt.Errorf("booking: %w", err)
	}
	if status != "completed" || rng.IntN(100) >= 85 {
		return 1, 0, nil
	}

	rating := 5
	switch x := rng.IntN(100); {
	case x < 55:
	case x < 90:
		rating = 4
	case x < 98:
		rating = 3
	default:
		rating = 2
	}
	reviewed := completed.Add(time.Duration(4+rng.IntN(96)) * time.Hour)
	var reply *string
	var repliedAt *time.Time
	if rng.IntN(10) < 4 {
		reply, repliedAt = s(pick(rng, guideReplies)), at(reviewed, 3+rng.IntN(40))
	}
	err = db.WithContext(ctx).Exec(`INSERT INTO reviews (id, booking_id, gig_id, guide_id, spot_id, user_id, rating, comment, guide_reply,
		replied_at, is_visible, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, TRUE, ?, ?)`,
		uuid.Must(uuid.NewV7()), id, g.gigID, g.guideID, g.spotID, userID, rating, pick(rng, reviewTexts[rating]), reply, repliedAt,
		reviewed, reviewed).Error
	if err != nil {
		return 1, 0, fmt.Errorf("review: %w", err)
	}
	return 1, 1, nil
}

// refreshDemoCounters recomputes the denormalised numbers the listings show.
func refreshDemoCounters(ctx context.Context, db *gorm.DB) error {
	for _, q := range []string{
		`UPDATE guide_gigs g SET
			rating_avg = COALESCE((SELECT ROUND(AVG(rating)::numeric, 2) FROM reviews r WHERE r.gig_id = g.id AND r.is_visible), 0),
			rating_count = (SELECT count(*) FROM reviews r WHERE r.gig_id = g.id AND r.is_visible),
			booking_count = (SELECT count(*) FROM bookings b WHERE b.gig_id = g.id AND b.status IN ('accepted', 'completed')),
			completed_count = (SELECT count(*) FROM bookings b WHERE b.gig_id = g.id AND b.status = 'completed')`,
		`UPDATE guide_profiles p SET
			rating_avg = COALESCE((SELECT ROUND(AVG(rating)::numeric, 2) FROM reviews r WHERE r.guide_id = p.user_id AND r.is_visible), 0),
			rating_count = (SELECT count(*) FROM reviews r WHERE r.guide_id = p.user_id AND r.is_visible),
			total_tours = (SELECT count(*) FROM bookings b WHERE b.guide_id = p.user_id AND b.status = 'completed')`,
		`UPDATE tourist_spots s SET
			rating_avg = COALESCE((SELECT ROUND(AVG(rating)::numeric, 2) FROM reviews r WHERE r.spot_id = s.id AND r.is_visible), 0),
			rating_count = (SELECT count(*) FROM reviews r WHERE r.spot_id = s.id AND r.is_visible),
			gig_count = (SELECT count(*) FROM guide_gigs g WHERE g.spot_id = s.id AND g.status = 'active' AND g.deleted_at IS NULL)`,
	} {
		if err := db.WithContext(ctx).Exec(q).Error; err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------- the accounts document

func writeDemoDoc(ctx context.Context, db *gorm.DB, path string) error {
	type row struct {
		Spot, District, Name, Email, Username, Phone, Places string
		Gigs                                                 int
		Rating                                               float64
		Reviews, Tours                                       int
	}
	var gs []row
	if err := db.WithContext(ctx).Raw(`SELECT s.title AS spot, d.name AS district, p.full_name AS name, u.email, COALESCE(u.username, '') AS username,
			COALESCE(u.phone, '') AS phone, gp.rating_avg AS rating, gp.rating_count AS reviews, gp.total_tours AS tours,
			(SELECT count(*) FROM guide_gigs g WHERE g.guide_id = u.id AND g.deleted_at IS NULL) AS gigs,
			(SELECT string_agg(gs.title, ' + ' ORDER BY gs.slug <> s.slug, gs.title) FROM guide_gigs g JOIN tourist_spots gs ON gs.id = g.spot_id
				WHERE g.guide_id = u.id AND g.deleted_at IS NULL) AS places
		FROM users u JOIN user_profiles p ON p.user_id = u.id JOIN guide_profiles gp ON gp.user_id = u.id
		JOIN tourist_spots s ON s.slug = gp.service_areas[1] JOIN districts d ON d.id = s.district_id
		WHERE u.email LIKE ? AND u.role = 'guide' AND u.deleted_at IS NULL
		ORDER BY s.title, u.email`, "%@"+demoDomain).Scan(&gs).Error; err != nil {
		return err
	}
	type trow struct {
		Name, Email, Username, Phone, Country string
		Bookings, Reviews                     int
	}
	var ts []trow
	if err := db.WithContext(ctx).Raw(`SELECT p.full_name AS name, u.email, COALESCE(u.username, '') AS username, COALESCE(u.phone, '') AS phone,
			COALESCE(p.country_code, '') AS country,
			(SELECT count(*) FROM bookings b WHERE b.user_id = u.id) AS bookings,
			(SELECT count(*) FROM reviews r WHERE r.user_id = u.id) AS reviews
		FROM users u JOIN user_profiles p ON p.user_id = u.id
		WHERE u.email LIKE ? AND u.role = 'user' AND u.deleted_at IS NULL ORDER BY u.email`, "%@"+demoDomain).Scan(&ts).Error; err != nil {
		return err
	}

	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	w("# CholoBangladesh — demo accounts")
	w("")
	w("> Development data only. Generated by `go run ./cmd/manage seed-demo` on %s — re-running the command rebuilds this file from the database.", time.Now().Format("2 Jan 2006 15:04"))
	w("")
	w("**Password for every account below: `%s`**", SeedPassword)
	w("")
	w("Sign in at http://localhost:3000/login with the e-mail (guides can also use their phone number).")
	w("")
	w("## Staff")
	w("")
	w("| Role | E-mail | Opens |")
	w("|---|---|---|")
	w("| Admin (CEO) | admin@cholobangladesh.com | /admin |")
	w("| Moderator | moderator@cholobangladesh.com | /admin (content) |")
	w("")
	w("## Original demo accounts")
	w("")
	w("| Role | Name | E-mail |")
	w("|---|---|---|")
	for _, su := range seedUsers {
		if su.Role == domain.RoleUser || su.Role == domain.RoleGuide {
			w("| %s | %s | %s |", roleName(string(su.Role)), su.FullName, su.Email)
		}
	}
	w("")

	// guides grouped by place
	places := map[string][]row{}
	var order []string
	for _, g := range gs {
		key := g.Spot + " (" + g.District + ")"
		if _, ok := places[key]; !ok {
			order = append(order, key)
		}
		places[key] = append(places[key], g)
	}
	sort.Strings(order)
	w("## Guides — %d, grouped by their home place", len(gs))
	w("")
	w("Every guide is verified and has a photo, languages, rates and an active gig (with photos) at their home place; about half also run a second gig at another place in the same district (\"Gigs at\"). Guide dashboard: /guide")
	w("")
	for _, p := range order {
		w("### %s", p)
		w("")
		w("| Name | E-mail | Username | Phone | Gigs at | Rating | Tours |")
		w("|---|---|---|---|---|---|---|")
		for _, g := range places[p] {
			rating := "—"
			if g.Reviews > 0 {
				rating = fmt.Sprintf("%.1f ★ (%d)", g.Rating, g.Reviews)
			}
			w("| %s | %s | @%s | %s | %s | %s | %d |", g.Name, g.Email, g.Username, localPhone(g.Phone), g.Places, rating, g.Tours)
		}
		w("")
	}
	w("## Travellers — %d", len(ts))
	w("")
	w("Travellers book tours, pay, chat with guides and write reviews. Dashboard: /account")
	w("")
	w("| # | Name | E-mail | Username | Phone | Country | Bookings | Reviews |")
	w("|---|---|---|---|---|---|---|---|")
	for n, t := range ts {
		ph := localPhone(t.Phone)
		if ph == "" {
			ph = "—"
		}
		w("| %d | %s | %s | @%s | %s | %s | %d | %d |", n+1, t.Name, t.Email, t.Username, ph, t.Country, t.Bookings, t.Reviews)
	}
	w("")
	w("## Good accounts to try")
	w("")
	w("- **Traveller with history:** pick any traveller with several bookings above — their /account shows upcoming, completed (reviewable) and cancelled trips.")
	w("- **Busy guide:** any guide with many tours — /guide shows requests to accept, paid upcoming trips, earnings and reviews to reply to.")
	w("- **Admin:** admin@cholobangladesh.com → /admin/users to search any of these people by name, e-mail, @username or phone.")

	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return err
	}
	fmt.Printf("✔ accounts document: %s (%d guides, %d travellers)\n", path, len(gs), len(ts))
	return nil
}

func roleName(r string) string {
	if r == "user" {
		return "Traveller"
	}
	return "Guide"
}

// +8801712345678 → 01712345678
func localPhone(p string) string {
	if strings.HasPrefix(p, "+880") {
		return "0" + p[4:]
	}
	return p
}

// ---------------------------------------------------------------------------- helpers

type phoneSeq struct {
	used map[string]bool
	n    map[string]int
}

func newPhoneSeq(ctx context.Context, db *gorm.DB) *phoneSeq {
	ps := &phoneSeq{used: map[string]bool{}, n: map[string]int{}}
	var all []string
	db.WithContext(ctx).Raw(`SELECT phone FROM users WHERE phone IS NOT NULL`).Scan(&all)
	for _, p := range all {
		ps.used[p] = true
	}
	return ps
}

// next returns an unused +880 number with the operator prefix ("013", "014").
func (p *phoneSeq) next(prefix string) string {
	for {
		p.n[prefix]++
		num := fmt.Sprintf("+880%s%08d", prefix[1:], 10000000+p.n[prefix]*137)
		if !p.used[num] {
			p.used[num] = true
			return num
		}
	}
}

const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func bookingCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for k := range b {
		b[k] = codeAlphabet[int(b[k])%len(codeAlphabet)]
	}
	return "CB" + string(b)
}

func pick(r *mrand.Rand, list []string) string { return list[r.IntN(len(list))] }

func gender(female bool) string {
	if female {
		return "female"
	}
	return "male"
}

// portrait: a real-looking photo avatar (randomuser.me, free for demos).
func portrait(female bool, n int) string {
	kind := "men"
	if female {
		kind = "women"
	}
	return fmt.Sprintf("https://randomuser.me/api/portraits/%s/%d.jpg", kind, n%100)
}

func guideLangs(r *mrand.Rand) pq.StringArray {
	l := pq.StringArray{"bn", "en"}
	for _, x := range []string{"hi", "ar", "zh", "ja", "fr", "de", "es"} {
		if r.IntN(9) == 0 {
			l = append(l, x)
		}
	}
	return l
}

func days(r *mrand.Rand) []string {
	if r.IntN(3) == 0 {
		return []string{} // every day
	}
	all := []string{"sat", "sun", "mon", "tue", "wed", "thu", "fri"}
	var out []string
	for _, d := range all {
		if r.IntN(4) != 0 {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		out = []string{"fri", "sat"}
	}
	return out
}

// cat folds the spot categories into the template families below.
func cat(c string) string {
	switch c {
	case "beach", "island":
		return "sea"
	case "forest", "wetland":
		return "nature"
	case "hill", "waterfall", "lake":
		return "hills"
	case "river":
		return "river"
	default: // heritage, religious, …
		return "heritage"
	}
}

var coverPreset = map[string]string{"sea": "sea-beach", "nature": "mangrove", "hills": "hills", "river": "river-boat", "heritage": "paddy-field"}

var specialties = map[string]pq.StringArray{
	"sea":      {"beach", "photography", "food"},
	"nature":   {"nature_wildlife", "river_cruise", "photography"},
	"hills":    {"adventure_trekking", "tribal_culture", "photography"},
	"river":    {"river_cruise", "nature_wildlife", "tea_garden"},
	"heritage": {"history_culture", "religious_heritage", "city_tour"},
}

var headlines = map[string][]string{
	"sea":      {"Your local friend at %s — beaches, seafood & sunsets", "Licensed coastal guide for %s", "Sunrise walks, boat trips & hidden spots of %s"},
	"nature":   {"Wildlife & boat safaris in %s", "Eco-guide for %s — birds, boats and forest trails", "Safe, slow and green trips through %s"},
	"hills":    {"Trekking & tribal villages around %s", "Hill tracts guide — %s, waterfalls and viewpoints", "Adventure guide for %s (permits handled)"},
	"river":    {"Boat rides & village life at %s", "Born near %s — rivers, tea gardens and local food", "Your boatman-guide for %s"},
	"heritage": {"History comes alive at %s", "Archaeology & culture guide for %s", "Stories, temples and old towns — %s"},
}

var aboutTails = []string{
	"I keep groups small, plan around prayer times and weather, and always carry first aid.",
	"Families, solo women travellers and photographers are always welcome — I adjust the pace for you.",
	"I speak with local communities in their own dialect, so you see the real life, not just the postcard.",
	"Every trip includes clean water, safety briefing and honest prices — no hidden commissions.",
	"I studied tourism management and still love showing first-time visitors my home.",
}

type gigTpl struct {
	title, desc        string
	price              int
	pricing            string
	hours              float64
	group              int
	includes, excludes []string
}

var gigTemplates = map[string][]gigTpl{
	"sea": {
		{"Sunrise beach walk & seafood breakfast at %s", "Meet before dawn for the sunrise over %[1]s, walk the quiet shore, learn about fishing boats and finish with a fresh seafood breakfast near %[2]s.", 900, "per_person", 3, 8, []string{"Guide", "Breakfast", "Photos"}, []string{"Hotel", "Transport"}},
		{"Full-day %s explorer with local boat ride", "A relaxed full day around %[1]s: hidden beaches, a local boat ride, the fish market and the best sunset point. Meeting point: %[2]s.", 4500, "per_group", 8, 6, []string{"Boat ride", "Lunch", "Bottled water"}, []string{"Hotel"}},
		{"%s photography tour — golden hour specials", "For photographers and Instagrammers: I know the angles, the light and the people of %[1]s. Includes sunset session and editing tips. Starts at %[2]s.", 2500, "per_group", 4, 5, []string{"Guide", "Tea and snacks"}, []string{"Camera gear"}},
	},
	"nature": {
		{"Boat safari through %s", "A guided boat trip into %[1]s with wildlife spotting, a short forest walk and a village tea stop. We start at %[2]s.", 1500, "per_person", 6, 10, []string{"Boat", "Entry ticket", "Tea and snacks"}, []string{"Lunch"}},
		{"Birdwatching morning at %s", "Early start for the best bird activity in %[1]s. Binoculars provided, checklist included. Meeting point: %[2]s.", 1200, "per_person", 4, 6, []string{"Binoculars", "Guide", "Breakfast pack"}, []string{"Transport"}},
		{"Overnight eco-camp near %s", "Two days, one night close to %[1]s: boat, trails, local dinner and a night under the stars. Pickup at %[2]s.", 7500, "per_group", 30, 6, []string{"Tent", "Meals", "Boat", "Permits"}, []string{"Personal items"}},
	},
	"hills": {
		{"Guided trek to %s", "A guided trek to %[1]s with water stops, a lunch in a tribal village and the best viewpoints. Permits handled. Meeting at %[2]s.", 3500, "per_group", 8, 8, []string{"Permits", "Lunch", "Guide"}, []string{"Jeep rental"}},
		{"%s sunrise & tribal village tour", "Catch the sunrise over the hills of %[1]s, then visit a Marma/Tripura village, try local food and handicrafts. Starts at %[2]s.", 1800, "per_person", 6, 10, []string{"Breakfast", "Village visit"}, []string{"Transport"}},
		{"2-day %s adventure with homestay", "Two days in the hills: trekking around %[1]s, a night in a tribal homestay and a campfire dinner. Pickup at %[2]s.", 9000, "per_group", 32, 6, []string{"Homestay", "All meals", "Permits", "Guide"}, []string{"Jeep rental"}},
	},
	"river": {
		{"Boat day on %s", "A wooden boat on the clear water of %[1]s, stone beds, village walk and a riverside lunch. Meeting point: %[2]s.", 4000, "per_group", 8, 8, []string{"Boat", "Lunch", "Guide"}, []string{"Car rental"}},
		{"%s, tea gardens & Khasi village", "From %[1]s to the tea estates and a Khasi punji with betel-leaf gardens. Includes tea tasting. Starts at %[2]s.", 1300, "per_person", 7, 10, []string{"Tea tasting", "Guide"}, []string{"Lunch"}},
	},
	"heritage": {
		{"Guided history walk at %s", "The full story of %[1]s — architecture, legends and what most visitors miss — in a relaxed walk. Meet at %[2]s.", 800, "per_person", 3, 12, []string{"Entry ticket", "Guide"}, []string{"Food"}},
		{"%s + nearby heritage sites day trip", "A full day: %[1]s in depth, then two nearby heritage sites and a local lunch. Pickup at %[2]s.", 4000, "per_group", 8, 6, []string{"Car with driver", "Entry tickets", "Lunch"}, []string{"Hotel"}},
		{"Photography & culture tour of %s", "Best light, best angles and the people around %[1]s. Ideal for photographers and families. Meeting point: %[2]s.", 1100, "per_person", 4, 8, []string{"Guide", "Tea"}, []string{"Camera gear"}},
	},
}

var policies = []string{
	"Free cancellation up to 24 hours before the tour.",
	"Free cancellation up to 48 hours before; 50% after that.",
	"Free cancellation up to 72 hours before the tour starts.",
}

var bookingNotes = []string{
	"We have two kids (6 and 9).", "Vegetarian food please.", "First time in Bangladesh — very excited!",
	"Can you pick us up from the bus stand?", "My mother walks slowly, please keep a gentle pace.",
	"We want lots of photos.", "Celebrating our anniversary.", "Please share what to wear.",
}

var cancelReasons = []string{"Change of plans", "Flight rescheduled", "Weather forecast was bad", "Family emergency", "Booked by mistake"}
var rejectReasons = []string{"Fully booked on that date", "Not available on that day — sorry!", "Group too large for this trip"}

var reviewTexts = map[int][]string{
	5: {
		"Absolutely the best day of our trip. Knowledgeable, kind and always on time.",
		"Amazing guide! Took us to places we would never have found ourselves.",
		"Very safe and well organised. My kids loved every minute.",
		"Felt like travelling with a friend. Great food stops too!",
		"Highly recommended — honest prices, beautiful spots and great photos.",
		"অসাধারণ অভিজ্ঞতা! গাইড খুব আন্তরিক এবং সব কিছু সুন্দরভাবে গুছিয়ে রেখেছিলেন।",
		"খুব ভালো লেগেছে, আবার আসবো ইনশাআল্লাহ।",
	},
	4: {
		"Great tour, a bit rushed at the end but overall very good.",
		"Good guide with lots of stories. Lunch could be better.",
		"Lovely trip, started a little late because of traffic.",
		"Very friendly and helpful. Would book again.",
		"ভালো ছিল, তবে সময় একটু কম মনে হয়েছে।",
	},
	3: {"It was okay. The place is beautiful but the plan changed a few times.", "Average experience, the guide was nice but not very talkative."},
	2: {"Not what was described, we waited a long time at the meeting point."},
}

var guideReplies = []string{
	"Thank you so much! It was a pleasure to host you. Come back soon!",
	"Thanks for the kind words — see you on the next trip!",
	"Sorry about the delay, I will make sure it doesn't happen again. Thank you for the feedback.",
	"ধন্যবাদ! আপনাদের সাথে ঘুরে খুব ভালো লেগেছে।",
}

var travellerBios = []string{
	"Love mountains, tea and slow travel.", "Weekend explorer with a camera.", "Foodie. Will travel for biryani.",
	"Backpacker — 30 countries and counting.", "Travelling with family whenever we can.",
}

var bdLast = []string{"Hossain", "Rahman", "Islam", "Ahmed", "Chowdhury", "Khan", "Uddin", "Akter", "Sarker", "Das", "Roy", "Barua",
	"Talukder", "Mia", "Sheikh", "Molla", "Bhuiyan", "Siddique", "Karim", "Haque", "Mahmud", "Kabir", "Chakma", "Marma"}

var bdMale = []string{"Rakib", "Sabbir", "Tanvir", "Mahmud", "Arif", "Fahim", "Imran", "Nayeem", "Rashed", "Shakil", "Jahid", "Rifat",
	"Sohel", "Mizan", "Babul", "Kamal", "Shuvo", "Anik", "Riyad", "Tushar", "Polash", "Hasan", "Sumon", "Biplob"}

var bdFemale = []string{"Nusrat", "Farzana", "Sadia", "Tania", "Mitu", "Sumaiya", "Riya", "Jannat", "Lamia", "Tasnim", "Shirin",
	"Mim", "Ayesha", "Rupa", "Nadia", "Sharmin"}

func bdFirst(female bool) []string {
	if female {
		return bdFemale
	}
	return bdMale
}

var bdCities = []string{"Dhaka", "Chattogram", "Sylhet", "Khulna", "Rajshahi", "Barishal", "Rangpur", "Mymensingh", "Cumilla", "Gazipur"}

type foreignCountry struct {
	code               string
	male, female, last []string
	cities             []string
}

func (c foreignCountry) first(female bool) []string {
	if female {
		return c.female
	}
	return c.male
}

var foreign = []foreignCountry{
	{"GB", []string{"James", "Oliver", "Harry", "George"}, []string{"Emily", "Sophie", "Olivia", "Amelia"}, []string{"Smith", "Taylor", "Brown", "Wilson"}, []string{"London", "Manchester", "Birmingham"}},
	{"US", []string{"Michael", "Daniel", "Ethan", "Noah"}, []string{"Emma", "Ava", "Mia", "Hannah"}, []string{"Johnson", "Miller", "Davis", "Garcia"}, []string{"New York", "Chicago", "Seattle"}},
	{"DE", []string{"Lukas", "Felix", "Jonas"}, []string{"Lena", "Anna", "Clara"}, []string{"Müller", "Schmidt", "Fischer"}, []string{"Berlin", "Munich", "Hamburg"}},
	{"JP", []string{"Haruto", "Sota", "Ren"}, []string{"Yui", "Sakura", "Aoi"}, []string{"Sato", "Suzuki", "Tanaka"}, []string{"Tokyo", "Osaka", "Kyoto"}},
	{"IN", []string{"Arjun", "Rohan", "Vikram"}, []string{"Priya", "Ananya", "Kavya"}, []string{"Sharma", "Gupta", "Banerjee"}, []string{"Kolkata", "Delhi", "Mumbai"}},
	{"AU", []string{"Jack", "William", "Liam"}, []string{"Charlotte", "Isla", "Grace"}, []string{"Martin", "Thompson", "White"}, []string{"Sydney", "Melbourne"}},
	{"FR", []string{"Louis", "Hugo", "Arthur"}, []string{"Chloé", "Léa", "Manon"}, []string{"Martin", "Bernard", "Dubois"}, []string{"Paris", "Lyon"}},
	{"MY", []string{"Aiman", "Hafiz"}, []string{"Nur", "Siti"}, []string{"Abdullah", "Ismail"}, []string{"Kuala Lumpur", "Penang"}},
}

// clearDemo removes every demo account and everything hanging off it (bookings, payments, gigs, …).
func clearDemo(ctx context.Context, db *gorm.DB) error {
	like := "%@" + demoDomain
	const d = `(SELECT id FROM users WHERE email LIKE @like)`
	const b = `(SELECT id FROM bookings WHERE guide_id IN ` + d + ` OR user_id IN ` + d + `)`
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, q := range []string{
			`DELETE FROM payments WHERE booking_id IN ` + b + ` OR payer_id IN ` + d,
			`DELETE FROM gateway_payments WHERE booking_id IN ` + b + ` OR guide_id IN ` + d + ` OR payer_id IN ` + d,
			`DELETE FROM guide_earnings WHERE booking_id IN ` + b + ` OR guide_id IN ` + d,
			`DELETE FROM wallet_ledger WHERE guide_id IN ` + d,
			`DELETE FROM guide_withdrawals WHERE guide_id IN ` + d,
			`DELETE FROM coupon_redemptions WHERE user_id IN ` + d,
			`DELETE FROM hotel_payments WHERE payer_id IN ` + d,
			`DELETE FROM hotel_bookings WHERE user_id IN ` + d,
			`DELETE FROM bookings WHERE id IN ` + b,
			`DELETE FROM guide_gigs WHERE guide_id IN ` + d,
			`DELETE FROM users WHERE email LIKE @like`,
		} {
			res := tx.Exec(q, map[string]any{"like": like})
			if res.Error != nil {
				return res.Error
			}
			if strings.HasPrefix(q, "DELETE FROM users") {
				fmt.Printf("✔ %d demo accounts removed (with their gigs, bookings, reviews and payments)\n", res.RowsAffected)
			}
		}
		return refreshDemoCounters(ctx, tx)
	})
}
