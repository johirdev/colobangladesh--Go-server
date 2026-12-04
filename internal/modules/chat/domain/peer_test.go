package domain

import (
	"testing"

	"github.com/google/uuid"
)

func TestPairIsCanonical(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	x1, y1 := Pair(a, b)
	x2, y2 := Pair(b, a)
	if x1 != x2 || y1 != y2 {
		t.Fatalf("Pair must not depend on argument order: (%s,%s) vs (%s,%s)", x1, y1, x2, y2)
	}
	if x1.String() >= y1.String() { // uuid text order == byte order == PostgreSQL uuid order
		t.Fatalf("Pair must put the smaller id first")
	}
}

func TestKindFor(t *testing.T) {
	cases := map[string]string{"user": ConvUser, "guide": ConvGuide, "admin": "", "moderator": "", "": ""}
	for role, want := range cases {
		if got := KindFor(role); got != want {
			t.Errorf("KindFor(%q) = %q, want %q", role, got, want)
		}
	}
	if (&Conversation{Kind: ConvLegacy}).Live() {
		t.Error("legacy traveller ↔ guide chats must be closed")
	}
}
