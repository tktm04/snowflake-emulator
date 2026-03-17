package query

import (
	"strings"
	"testing"
)

func TestTranslator_VariantAccess(t *testing.T) {
	tr := NewTranslator()
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			"with cast",
			"SELECT CUSTOMER_INFO:studentName::VARCHAR AS name FROM recordings",
			"json_extract_string",
		},
		{
			"without cast",
			"SELECT CUSTOMER_INFO:studentName AS name FROM recordings",
			"json_extract_string",
		},
		{
			"table qualified",
			"SELECT r.CUSTOMER_INFO:studentName::VARCHAR AS name FROM recordings r",
			"json_extract_string(r.CUSTOMER_INFO",
		},
		{
			"nested path",
			"SELECT data:a.b.c::VARCHAR AS val FROM t",
			"json_extract_string(data, '$.a.b.c')",
		},
		{
			"NUMBER cast normalized to DECIMAL",
			"SELECT data:count::NUMBER AS cnt FROM t",
			"json_extract_string(data, '$.count')",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := tr.Translate(tt.input)
			if !strings.Contains(got, tt.want) {
				t.Errorf("expected to contain %q, got: %s", tt.want, got)
			}
			// Must not contain the original colon syntax
			if strings.Contains(got, ":studentName") || strings.Contains(got, ":a.b") || strings.Contains(got, ":count") {
				t.Errorf("original VARIANT syntax still present: %s", got)
			}
			t.Logf("OK: %s", got)
		})
	}
}

func TestTranslator_HybridTable(t *testing.T) {
	tr := NewTranslator()
	tests := []struct{ input, want string }{
		{
			"CREATE HYBRID TABLE users (ID VARCHAR(64) NOT NULL, PRIMARY KEY (ID))",
			"CREATE TABLE",
		},
		{
			"create hybrid table recordings (ID VARCHAR(64))",
			"CREATE TABLE",
		},
		{
			"CREATE TABLE normal (ID VARCHAR(64))",
			"CREATE TABLE",
		},
	}
	for _, tt := range tests {
		got, _ := tr.Translate(tt.input)
		if strings.Contains(strings.ToUpper(got), "HYBRID") {
			t.Errorf("HYBRID keyword still present: %s", got)
		}
		if !strings.HasPrefix(strings.ToUpper(got), tt.want) {
			t.Errorf("expected prefix %q, got: %s", tt.want, got)
		}
		t.Logf("OK: %s", got)
	}
}
