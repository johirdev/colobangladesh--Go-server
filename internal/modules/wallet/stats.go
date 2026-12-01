package wallet

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// statsRange: bucket size and how many buckets to show.
var statsRange = map[string]struct {
	unit, step string
	n          int
	label      string
}{
	"day":   {"day", "1 day", 7, "Mon 2"},
	"week":  {"week", "1 week", 12, "2 Jan"},
	"month": {"month", "1 month", 12, "Jan"},
	"year":  {"year", "1 year", 5, "2006"},
}

// Stats: bookings and earnings per day / week / month / year for the guide's dashboard charts.
// Buckets are computed in Dhaka time with generate_series, so empty periods show as 0 (no gaps).
func (s *Service) Stats(ctx context.Context, guide uuid.UUID, rng string) (*StatsResponse, error) {
	r, ok := statsRange[rng]
	if !ok {
		rng, r = "month", statsRange["month"]
	}
	var rows []struct {
		Start    time.Time
		Bookings int64
		Paid     int64
		Earnings int64
	}
	// the unit / step / n values come from the fixed map above (never from the request)
	err := s.db.WithContext(ctx).Raw(`
		WITH b AS (
			SELECT generate_series(date_trunc('`+r.unit+`', now() AT TIME ZONE 'Asia/Dhaka') - interval '`+r.step+`' * ?,
			                       date_trunc('`+r.unit+`', now() AT TIME ZONE 'Asia/Dhaka'), interval '`+r.step+`') AS start
		)
		SELECT b.start,
			(SELECT COUNT(*) FROM bookings x WHERE x.guide_id = ?
				AND x.created_at AT TIME ZONE 'Asia/Dhaka' >= b.start AND x.created_at AT TIME ZONE 'Asia/Dhaka' < b.start + interval '`+r.step+`') AS bookings,
			(SELECT COUNT(*) FROM bookings x WHERE x.guide_id = ? AND x.payment_status = 'paid' AND x.settled_at IS NOT NULL
				AND x.settled_at AT TIME ZONE 'Asia/Dhaka' >= b.start AND x.settled_at AT TIME ZONE 'Asia/Dhaka' < b.start + interval '`+r.step+`') AS paid,
			(SELECT COALESCE(SUM(x.guide_amount), 0) FROM bookings x WHERE x.guide_id = ? AND x.payment_status = 'paid' AND x.settled_at IS NOT NULL
				AND x.settled_at AT TIME ZONE 'Asia/Dhaka' >= b.start AND x.settled_at AT TIME ZONE 'Asia/Dhaka' < b.start + interval '`+r.step+`') AS earnings
		FROM b ORDER BY b.start`, r.n-1, guide, guide, guide).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	res := &StatsResponse{Range: rng, Buckets: make([]StatsBucket, 0, len(rows))}
	for _, x := range rows {
		res.Buckets = append(res.Buckets, StatsBucket{Start: x.Start.Format(time.DateOnly), Label: x.Start.Format(r.label),
			Bookings: x.Bookings, Paid: x.Paid, Earnings: x.Earnings})
	}
	s.db.WithContext(ctx).Raw(`SELECT COUNT(*) FILTER (WHERE status = 'pending'), COUNT(*) FILTER (WHERE status = 'accepted'),
		COUNT(*) FILTER (WHERE status = 'completed'), COUNT(*) FILTER (WHERE status IN ('cancelled', 'rejected')), COUNT(*)
		FROM bookings WHERE guide_id = ?`, guide).Row().Scan(&res.Totals.Pending, &res.Totals.Accepted, &res.Totals.Completed,
		&res.Totals.Cancelled, &res.Totals.Total)
	return res, nil
}
