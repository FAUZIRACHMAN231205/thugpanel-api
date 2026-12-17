package hostingdb

import "testing"

func TestValidIdent(t *testing.T) {
	ok := []string{"u1001_web", "u1001_a", "u12345_db2026"}
	bad := []string{"", "root", "u1001_", "u1001_Web", "u1001_web`; DROP DATABASE x; --", "u1001_web'@'%", "u1_web", "u1001_abcdefghijklmnopq"}
	for _, s := range ok {
		if !ValidIdent(s) {
			t.Errorf("%q seharusnya valid", s)
		}
	}
	for _, s := range bad {
		if ValidIdent(s) {
			t.Errorf("%q seharusnya ditolak", s)
		}
	}
}
