package shared

import "testing"

func TestSplitAmount(t *testing.T) {
	cases := []struct {
		name                  string
		base, paid            int
		pct                   float64
		wantFee, wantProvider int
	}{
		{"guide 20% no coupon", 6000, 6000, 20, 1200, 4800},
		{"guide 15%", 6000, 6000, 15, 900, 5100},
		{"rounds to whole taka", 999, 999, 20, 200, 799},
		{"zero commission", 5000, 5000, 0, 0, 5000},
		// platform coupon: traveller paid 5,400 of 6,000 — the guide still earns on 6,000, the platform absorbs 600
		{"coupon funded by the platform", 6000, 5400, 20, 600, 4800},
		// a coupon bigger than the fee makes the platform side negative (a subsidy), never the guide's
		{"coupon larger than the fee", 6000, 4000, 20, -800, 4800},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fee, provider := SplitAmount(c.base, c.paid, c.pct)
			if fee != c.wantFee || provider != c.wantProvider {
				t.Fatalf("SplitAmount(%d, %d, %v) = (%d, %d), want (%d, %d)", c.base, c.paid, c.pct, fee, provider, c.wantFee, c.wantProvider)
			}
			if fee+provider != c.paid {
				t.Fatalf("fee + provider = %d, must equal the amount paid %d", fee+provider, c.paid)
			}
		})
	}
}

func TestStaffRoleRank(t *testing.T) {
	if !(StaffCEO.Rank() > StaffMaster.Rank() && StaffMaster.Rank() > StaffSuper.Rank()) {
		t.Fatal("rank order must be CEO > master admin > super admin")
	}
	if StaffRole("hacker").Valid() {
		t.Fatal("unknown roles must be invalid")
	}
	a := &Access{Role: StaffSuper, Perms: []string{PermBookingsView}}
	if !a.Has(PermBookingsView) || a.Has(PermPayoutsPay) {
		t.Fatal("super admin permissions are wrong")
	}
	if !(&Access{Role: StaffCEO}).Has(PermPayoutsPay) {
		t.Fatal("the CEO has every permission")
	}
}
