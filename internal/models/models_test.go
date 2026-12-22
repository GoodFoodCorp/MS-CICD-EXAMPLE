package models

import "testing"

func TestGenerateSlug(t *testing.T) {
	cases := map[string]string{
		"Admin":             "admin",
		"Chef  de  Cuisine": "chef-de-cuisine",
		"  --Rôle #1!-- ":   "rle-1",
		"a--b":              "a-b",
		"":                  "",
	}
	for in, want := range cases {
		if got := GenerateSlug(in); got != want {
			t.Errorf("GenerateSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRoleBeforeCreate(t *testing.T) {
	r := &Role{Name: "Chef Cuisine"}
	if err := r.BeforeCreate(nil); err != nil || r.Slug != "chef-cuisine" {
		t.Fatalf("slug derived from name, got %q (%v)", r.Slug, err)
	}
	r = &Role{Name: "x", Slug: "MiXed"}
	_ = r.BeforeCreate(nil)
	if r.Slug != "mixed" {
		t.Fatalf("explicit slug lower-cased, got %q", r.Slug)
	}
}

func TestUserBeforeCreateAssignsUUID(t *testing.T) {
	a, b := &User{}, &User{}
	_ = a.BeforeCreate(nil)
	_ = b.BeforeCreate(nil)
	if len(a.ID) != 36 || a.ID == b.ID {
		t.Fatalf("expected distinct UUIDs, got %q %q", a.ID, b.ID)
	}
}
