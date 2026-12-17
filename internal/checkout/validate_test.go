package checkout

import "testing"

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Toko Budi Jaya!": "toko-budi-jaya",
		"  my_project  ":  "my-project",
		"--A--B--":        "a-b",
		"Kopi & Teh 2026": "kopi-teh-2026",
		"ÀÉÎ":             "",
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalize(t *testing.T) {
	ok := Request{Name: "Budi", Email: " Budi@Mail.TEST ", Phone: "0812-3456 7890", Password: "rahasia123", ProductID: 1, ProjectName: "Toko Budi"}
	sub, errs := ok.Normalize()
	if errs != nil || sub != "toko-budi" || ok.Email != "budi@mail.test" || ok.Phone != "081234567890" {
		t.Fatalf("valid ditolak: sub=%q errs=%v email=%q phone=%q", sub, errs, ok.Email, ok.Phone)
	}

	bad := Request{Name: "B", Email: "bukan-email", Phone: "abc", Password: "123", ProjectName: "ab"}
	_, errs = bad.Normalize()
	for _, f := range []string{"name", "email", "phone", "password", "product_id", "project_name"} {
		if _, ok := errs[f]; !ok {
			t.Errorf("field %s seharusnya error", f)
		}
	}

	reserved := Request{Name: "Budi", Email: "b@x.test", Password: "rahasia123", ProductID: 1, ProjectName: "Admin"}
	if _, errs = reserved.Normalize(); errs["project_name"] == "" {
		t.Error("subdomain 'admin' seharusnya ditolak")
	}
}
