package repository

import (
	"context"

	"cholobangladesh-server/internal/modules/user/domain"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

// overviewList: how many recent rows each section of the admin user page shows.
const overviewList = 8

// statsSQL: every counter in ONE round trip. Each sub-select is driven by an index on the user's id
// (bookings_user_idx, bookings_guide_idx, hotel_bookings_user_idx, reviews_*_user_idx, guide_gigs_guide_idx,
// guide_withdrawals_guide_idx, notifications_unread_idx, user_sessions_user_active_idx, …), so the
// cost depends on this one user's history, not on the size of the platform.
const statsSQL = `
SELECT
	tb.*, gb.*, hb.*,
	(SELECT COUNT(*) FROM coupon_redemptions cr WHERE cr.user_id = @id AND cr.status = 'applied')                    AS coupons_used,
	(SELECT COALESCE(SUM(cr.discount), 0) FROM coupon_redemptions cr WHERE cr.user_id = @id AND cr.status = 'applied') AS coupons_saved,
	(SELECT COUNT(*) FROM reviews r WHERE r.user_id = @id)
		+ (SELECT COUNT(*) FROM hotel_reviews hr WHERE hr.user_id = @id)                                                AS reviews_written,
	(SELECT COUNT(*) FROM guide_gigs g WHERE g.guide_id = @id AND g.deleted_at IS NULL)                                AS gigs_total,
	(SELECT COUNT(*) FROM guide_gigs g WHERE g.guide_id = @id AND g.deleted_at IS NULL AND g.status = 'active')        AS gigs_active,
	(SELECT COUNT(*) FROM reviews r WHERE r.guide_id = @id AND r.is_visible)                                           AS reviews_received,
	(SELECT gp.rating_avg::float8 FROM guide_profiles gp WHERE gp.user_id = @id)                                      AS rating_avg,
	(SELECT w.balance::int8 FROM guide_wallets w WHERE w.guide_id = @id)                                              AS wallet_balance,
	(SELECT COALESCE(SUM(w.amount), 0) FROM guide_withdrawals w WHERE w.guide_id = @id AND w.status = 'paid')          AS withdrawn,
	(SELECT COUNT(*) FROM guide_withdrawals w WHERE w.guide_id = @id AND w.status = 'requested')                       AS withdrawals_pending,
	h.id AS hotel_id, h.name AS hotel_name, h.slug AS hotel_slug,
	(SELECT COUNT(*) FROM conversations c WHERE (c.user_id = @id OR c.guide_id = @id) AND c.kind <> 'legacy')         AS chats,
	(SELECT COUNT(*) FROM conversation_reports r WHERE r.reporter_id = @id)                                           AS reports_filed,
	(SELECT COUNT(*) FROM conversation_reports r JOIN conversations c ON c.id = r.conversation_id
		WHERE (c.user_id = @id OR c.guide_id = @id) AND r.reporter_id <> @id)                                         AS reports_against,
	(SELECT COUNT(*) FROM user_sessions s WHERE s.user_id = @id AND s.revoked_at IS NULL AND s.expires_at > now())    AS active_sessions,
	(SELECT COUNT(*) FROM notifications n WHERE n.user_id = @id AND n.read_at IS NULL)                                AS unread_notifications
FROM
	(SELECT COUNT(*) AS trips_total,
		COUNT(*) FILTER (WHERE status = 'pending')                  AS trips_pending,
		COUNT(*) FILTER (WHERE status = 'accepted')                 AS trips_accepted,
		COUNT(*) FILTER (WHERE status = 'completed')                AS trips_completed,
		COUNT(*) FILTER (WHERE status IN ('cancelled', 'rejected')) AS trips_cancelled,
		COUNT(*) FILTER (WHERE payment_status = 'paid')             AS trips_paid,
		COALESCE(SUM(total_amount) FILTER (WHERE payment_status = 'paid'), 0) AS trips_spent
	FROM bookings WHERE user_id = @id) tb,
	(SELECT COUNT(*) AS tours_total,
		COUNT(*) FILTER (WHERE status = 'pending')                  AS tours_pending,
		COUNT(*) FILTER (WHERE status = 'accepted')                 AS tours_accepted,
		COUNT(*) FILTER (WHERE status = 'completed')                AS tours_completed,
		COUNT(*) FILTER (WHERE status IN ('cancelled', 'rejected')) AS tours_cancelled,
		COALESCE(SUM(COALESCE(guide_amount, total_amount)) FILTER (WHERE payment_status = 'paid'), 0) AS guide_earned,
		COALESCE(SUM(commission_amount) FILTER (WHERE payment_status = 'paid'), 0)                    AS commission_paid
	FROM bookings WHERE guide_id = @id) gb,
	(SELECT COUNT(*) AS stays_total,
		COUNT(*) FILTER (WHERE status IN ('pending', 'accepted', 'confirmed', 'checked_in')) AS stays_active,
		COUNT(*) FILTER (WHERE status = 'completed')                                     AS stays_completed,
		COUNT(*) FILTER (WHERE status IN ('cancelled', 'rejected', 'expired'))           AS stays_cancelled,
		COALESCE(SUM(total_amount) FILTER (WHERE payment_status = 'paid'), 0)            AS stays_spent
	FROM hotel_bookings WHERE user_id = @id) hb
	LEFT JOIN hotels h ON h.owner_id = @id AND h.deleted_at IS NULL`

// AdminOverview loads the counters and the recent-items lists in parallel (separate pooled
// connections; each query is small and index-backed). Read-only.
func (r *postgres) AdminOverview(ctx context.Context, id uuid.UUID) (*domain.AdminOverview, error) {
	out := &domain.AdminOverview{}
	args := map[string]any{"id": id, "n": overviewList}
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(4) // at most 4 pooled connections per page view
	run := func(dst any, sql string) {
		g.Go(func() error { return r.q(ctx).Raw(sql, args).Scan(dst).Error })
	}

	run(&out.Stats, statsSQL)

	// tour bookings as traveller and as guide: two index-ordered scans, merged, newest first
	run(&out.TourBookings, `
		SELECT * FROM (
			(SELECT b.id, b.code, 'traveller' AS as_role, g.title AS gig_title, b.guide_id AS other_id,
				p.full_name AS other_name, b.status, b.payment_status, b.total_amount, b.currency, b.tour_date, b.created_at
			FROM bookings b LEFT JOIN guide_gigs g ON g.id = b.gig_id LEFT JOIN user_profiles p ON p.user_id = b.guide_id
			WHERE b.user_id = @id ORDER BY b.created_at DESC LIMIT @n)
			UNION ALL
			(SELECT b.id, b.code, 'guide', g.title, b.user_id, p.full_name, b.status, b.payment_status,
				COALESCE(b.guide_amount, b.total_amount), b.currency, b.tour_date, b.created_at
			FROM bookings b LEFT JOIN guide_gigs g ON g.id = b.gig_id LEFT JOIN user_profiles p ON p.user_id = b.user_id
			WHERE b.guide_id = @id ORDER BY b.created_at DESC LIMIT @n)
		) x ORDER BY created_at DESC LIMIT @n`)

	run(&out.HotelBookings, `
		SELECT hb.id, hb.code, h.name AS hotel_name, hb.room_name, hb.status, hb.payment_status, hb.total_amount,
			hb.currency, hb.check_in, hb.check_out, hb.created_at
		FROM hotel_bookings hb LEFT JOIN hotels h ON h.id = hb.hotel_id
		WHERE hb.user_id = @id ORDER BY hb.created_at DESC LIMIT @n`)

	run(&out.Reviews, `
		SELECT * FROM (
			(SELECT r.id, 'tour' AS kind, COALESCE(g.title, p.full_name) AS target, r.rating::float8 AS rating, r.comment,
				r.is_visible, r.created_at
			FROM reviews r LEFT JOIN guide_gigs g ON g.id = r.gig_id LEFT JOIN user_profiles p ON p.user_id = r.guide_id
			WHERE r.user_id = @id ORDER BY r.created_at DESC LIMIT @n)
			UNION ALL
			(SELECT r.id, 'hotel', h.name, r.rating::float8, r.comment, r.is_visible, r.created_at
			FROM hotel_reviews r LEFT JOIN hotels h ON h.id = r.hotel_id
			WHERE r.user_id = @id ORDER BY r.created_at DESC LIMIT @n)
		) x ORDER BY created_at DESC LIMIT @n`)

	run(&out.Sessions, `
		SELECT id, user_agent, ip_address, created_at, last_used_at, expires_at
		FROM user_sessions WHERE user_id = @id AND revoked_at IS NULL AND expires_at > now()
		ORDER BY COALESCE(last_used_at, created_at) DESC LIMIT 20`)

	run(&out.Events, `
		SELECT a.event, a.ip_address, a.user_agent, a.actor_id,
			CASE WHEN a.actor_id IS NOT NULL AND a.actor_id <> @id THEN p.full_name END AS actor_name, a.created_at
		FROM audit_logs a LEFT JOIN user_profiles p ON p.user_id = a.actor_id
		WHERE a.user_id = @id ORDER BY a.created_at DESC LIMIT 15`)

	run(&out.Withdrawals, `
		SELECT id, code, amount, status, method, requested_at
		FROM guide_withdrawals WHERE guide_id = @id ORDER BY requested_at DESC LIMIT @n`)

	run(&out.ReportsAgainst, `
		SELECT r.id, r.reason, r.note, r.status, r.reporter_id, p.full_name AS reporter_name, r.created_at
		FROM conversations c
		JOIN conversation_reports r ON r.conversation_id = c.id AND r.reporter_id <> @id
		LEFT JOIN user_profiles p ON p.user_id = r.reporter_id
		WHERE c.user_id = @id OR c.guide_id = @id
		ORDER BY r.created_at DESC LIMIT @n`)

	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}
