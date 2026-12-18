package admin

import "testing"

func ip(v int) *int         { return &v }
func fp(v float64) *float64 { return &v }
func sp(v string) *string   { return &v }

func TestProductUpdateValidate(t *testing.T) {
	ok := ProductUpdate{Name: sp("VPS Hemat"), CPUCores: ip(2), PriceMonthly: fp(50000), MaxDatabases: ip(0)}
	if errs := ok.Validate(); len(errs) != 0 {
		t.Fatalf("seharusnya valid, dapat %v", errs)
	}
	bad := ProductUpdate{Name: sp("x"), CPUCores: ip(0), MaxDatabases: ip(300), PriceMonthly: fp(-5)}
	errs := bad.Validate()
	for _, f := range []string{"name", "cpu_cores", "max_databases", "price_monthly"} {
		if errs[f] == "" {
			t.Errorf("field %s seharusnya ditolak", f)
		}
	}
	if errs := (ProductUpdate{PriceMonthly: fp(45000.5)}).Validate(); errs["price_monthly"] == "" {
		t.Error("harga pecahan seharusnya ditolak")
	}
}

func TestPageNormalize(t *testing.T) {
	cases := []struct{ in, want Page }{
		{Page{0, 0}, Page{1, 20}},
		{Page{3, 500}, Page{3, 100}},
		{Page{-1, 10}, Page{1, 10}},
	}
	for _, c := range cases {
		if got := c.in.Normalize(); got != c.want {
			t.Errorf("Normalize(%v) = %v, want %v", c.in, got, c.want)
		}
	}
	if off := (Page{3, 20}).offset(); off != 40 {
		t.Errorf("offset = %d, want 40", off)
	}
}

func TestEscapeLike(t *testing.T) {
	if got := escapeLike(`50%_a\b`); got != `50\%\_a\\b` {
		t.Errorf("escapeLike = %q", got)
	}
}
