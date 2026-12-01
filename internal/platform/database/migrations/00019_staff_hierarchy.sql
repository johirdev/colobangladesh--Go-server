-- +goose Up
-- ---------------------------------------------------------------------------
-- Staff hierarchy & role-based access for the admin console.
--
--   CEO ──▶ master admins ──▶ super admins (each super admin reports to ONE master admin)
--
-- Staff still sign in through users (role = 'admin', same hardened login / sessions), but WHAT they may
-- do lives here, separately: staff_members (role + reporting line), staff_role_permissions (editable by
-- the CEO; the CEO itself always has everything) and staff_audit_log (every staff change, append-only).
-- An admin account without a staff_members row has NO access.
-- ---------------------------------------------------------------------------
CREATE TABLE staff_members (
    user_id     UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    staff_role  VARCHAR(20) NOT NULL CHECK (staff_role IN ('ceo', 'master_admin', 'super_admin')),
    reports_to  UUID REFERENCES staff_members(user_id) ON DELETE RESTRICT,
    title       VARCHAR(80),
    created_by  UUID REFERENCES users(id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (reports_to IS NULL OR reports_to <> user_id),
    -- a super admin always has a master admin; the CEO reports to nobody
    CHECK (staff_role <> 'super_admin' OR reports_to IS NOT NULL),
    CHECK (staff_role <> 'ceo' OR reports_to IS NULL)
);
CREATE INDEX staff_members_reports_idx ON staff_members (reports_to);
CREATE INDEX staff_members_role_idx ON staff_members (staff_role);

CREATE TABLE staff_role_permissions (
    staff_role  VARCHAR(20) NOT NULL CHECK (staff_role IN ('master_admin', 'super_admin')),
    permission  VARCHAR(60) NOT NULL,
    granted_by  UUID REFERENCES users(id),
    granted_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (staff_role, permission)
);

CREATE TABLE staff_audit_log (
    id          UUID PRIMARY KEY,
    actor_id    UUID REFERENCES users(id),
    target_id   UUID REFERENCES users(id),
    event       VARCHAR(40) NOT NULL,
    before      JSONB,
    after       JSONB,
    ip_address  VARCHAR(64),
    user_agent  VARCHAR(255),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX staff_audit_target_idx ON staff_audit_log (target_id, created_at DESC);
CREATE INDEX staff_audit_created_idx ON staff_audit_log (created_at DESC);

-- Default permissions (the CEO can change them in the console).
INSERT INTO staff_role_permissions (staff_role, permission) VALUES
  -- master admins: run the marketplace (guides, users, hotels, payments) and monitor their super admins
  ('master_admin', 'dashboard.view'), ('master_admin', 'users.view'), ('master_admin', 'users.manage'),
  ('master_admin', 'guides.view'), ('master_admin', 'guides.verify'), ('master_admin', 'gigs.manage'),
  ('master_admin', 'hotels.view'), ('master_admin', 'hotels.manage'),
  ('master_admin', 'bookings.view'), ('master_admin', 'bookings.manage'), ('master_admin', 'trip_plans.view'),
  ('master_admin', 'hotel_bookings.view'), ('master_admin', 'hotel_bookings.manage'),
  ('master_admin', 'payments.view'), ('master_admin', 'payments.manage'),
  ('master_admin', 'reviews.moderate'), ('master_admin', 'chat.support'),
  ('master_admin', 'team.view'), ('master_admin', 'team.targets'), ('master_admin', 'staff.view'),
  -- super admins: serve travellers, guides and hotels through chat / phone
  ('super_admin', 'dashboard.view'), ('super_admin', 'users.view'), ('super_admin', 'guides.view'),
  ('super_admin', 'hotels.view'), ('super_admin', 'bookings.view'), ('super_admin', 'bookings.manage'),
  ('super_admin', 'trip_plans.view'), ('super_admin', 'hotel_bookings.view'), ('super_admin', 'hotel_bookings.manage'),
  ('super_admin', 'chat.support'), ('super_admin', 'team.view');

-- Every existing admin keeps full access as CEO (the CEO can re-assign roles afterwards).
INSERT INTO staff_members (user_id, staff_role, title)
SELECT id, 'ceo', 'Founder' FROM users WHERE role = 'admin' AND deleted_at IS NULL
ON CONFLICT DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS staff_audit_log;
DROP TABLE IF EXISTS staff_role_permissions;
DROP TABLE IF EXISTS staff_members;
