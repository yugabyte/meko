package mf

import (
	"strings"
	"testing"
)

func TestMaskURLHidesPasswords(t *testing.T) {
	for _, c := range []struct{ in, secret string }{
		{"sqlserver://sa:secret@host:1433", "secret"},
		{"sqlserver://sa:p%2fss@host:1433", "p%2fss"},
		{"sqlserver://sa:p%2Fss@host:1433", "p%2Fss"},
		{"sqlserver://sa:p!ss@host:1433", "p!ss"},
		{"sqlserver://sa:pa ss@host:1433", "pa ss"},
		{"sqlserver://sa@host:1433?password=secret&database=x", "secret"},
		{"sqlserver://sa@host:1433?PassWord=secret", "secret"},
		{"sqlserver://sa@host:1433?pwd=secret", "secret"},
		{"sqlserver://sa:secret@host:1433/%zz", "secret"}, // doesn't parse
	} {
		got := MaskURL(c.in)
		if strings.Contains(got, c.secret) || strings.Contains(got, strings.ReplaceAll(c.secret, " ", "%20")) {
			t.Errorf("MaskURL(%q) = %q shows the password", c.in, got)
		}
	}
	if got := MaskURL("sqlserver://sa:secret@host:1433?database=x"); got != "sqlserver://sa:xxxxx@host:1433?database=x" {
		t.Errorf("MaskURL kept too little: %q", got)
	}
}
