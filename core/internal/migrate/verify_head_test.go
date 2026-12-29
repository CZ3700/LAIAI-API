package migrate

import (
	"testing"
	"testing/fstest"
)

func TestReviewedInventory(t *testing.T) {
	valid := "0001_a\n0002_b\n"
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"ok", valid, true},
		{"missing-tail", "0001_a", false},
		{"renamed", "0001_a\n0002_c", false},
		{"reordered", "0002_b\n0001_a", false},
		{"empty", "", false},
		{"repeated", "0001_a\n0001_a", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fstest.MapFS{
				"versions.txt": {Data: []byte(tc.body)},
				"0001_a.sql":   {Data: []byte("CREATE TABLE a (id int);")},
				"0002_b.sql":   {Data: []byte("CREATE TABLE b (id int);")},
			}
			v, err := reviewedVersions(f)
			if (err == nil) != tc.ok || tc.ok && len(v) != 2 {
				t.Fatalf("versions=%v err=%v", v, err)
			}
		})
	}
}
