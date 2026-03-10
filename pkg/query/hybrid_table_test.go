package query

import (
	"strings"
	"testing"
)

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
