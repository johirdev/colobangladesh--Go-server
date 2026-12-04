package repository

import (
	"context"

	"cholobangladesh-server/internal/modules/review/domain"
)

// Latest: newest visible reviews that have a comment, from active accounts. Uses the
// created_at ordering + LIMIT, so it stays cheap however many reviews exist.
func (r *postgres) Latest(ctx context.Context, kind string, limit int) ([]domain.Highlight, error) {
	var out []domain.Highlight
	var sql string
	if kind == "hotel" {
		sql = `SELECT hr.id, 'hotel' AS kind, hr.rating::float8 AS rating, hr.title, hr.comment, hr.created_at,
				(SELECT i.url FROM hotel_review_images i WHERE i.review_id = hr.id ORDER BY i.position LIMIT 1) AS photo,
				p.full_name AS author_name, p.avatar_url AS author_avatar, p.country_code AS author_country,
				h.id AS subject_id, h.name AS subject_name, h.cover_image_url AS subject_image, h.slug AS subject_slug,
				d.name AS place
			FROM hotel_reviews hr
			JOIN users u ON u.id = hr.user_id AND u.deleted_at IS NULL AND u.status = 'active'
			JOIN user_profiles p ON p.user_id = hr.user_id
			JOIN hotels h ON h.id = hr.hotel_id AND h.deleted_at IS NULL AND h.status = 'approved'
			LEFT JOIN districts d ON d.id = h.district_id
			WHERE hr.is_visible AND btrim(hr.comment) <> ''
			ORDER BY hr.created_at DESC LIMIT ?`
	} else {
		sql = `SELECT rv.id, 'guide' AS kind, rv.rating, rv.comment, rv.created_at,
				(SELECT i.url FROM review_images i WHERE i.review_id = rv.id ORDER BY i.position LIMIT 1) AS photo,
				p.full_name AS author_name, p.avatar_url AS author_avatar, p.country_code AS author_country,
				rv.guide_id AS subject_id, gp.full_name AS subject_name, gp.avatar_url AS subject_image,
				g.id AS item_id, g.title AS item_title, s.title AS place
			FROM reviews rv
			JOIN users u ON u.id = rv.user_id AND u.deleted_at IS NULL AND u.status = 'active'
			JOIN user_profiles p ON p.user_id = rv.user_id
			JOIN user_profiles gp ON gp.user_id = rv.guide_id
			JOIN guide_gigs g ON g.id = rv.gig_id
			JOIN tourist_spots s ON s.id = rv.spot_id
			WHERE rv.is_visible AND btrim(rv.comment) <> ''
			ORDER BY rv.created_at DESC LIMIT ?`
	}
	err := r.q(ctx).Raw(sql, limit).Scan(&out).Error
	return out, err
}
