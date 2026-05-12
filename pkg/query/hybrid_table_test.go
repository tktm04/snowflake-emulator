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

// TestTranslator_GrantRevokeNoop は GRANT / REVOKE 文が no-op SELECT に置換されることを確認する。
// emulator は権限制御を行わないので、migration 中の権限付与文を通すだけでよい。
func TestTranslator_GrantRevokeNoop(t *testing.T) {
	tr := NewTranslator()
	cases := []string{
		"GRANT SELECT ON TABLE foo TO ROLE analyst",
		"GRANT USAGE ON SCHEMA REPORTING TO ROLE READER;",
		"GRANT SELECT ON ALL TABLES IN SCHEMA REPORTING TO ROLE analyst",
		"REVOKE INSERT ON TABLE foo FROM ROLE analyst",
		"  grant select on table x to role y  ",
	}
	for _, in := range cases {
		got, err := tr.Translate(in)
		if err != nil {
			t.Errorf("Translate(%q) returned error: %v", in, err)
			continue
		}
		if !strings.Contains(strings.ToUpper(got), "SELECT 'NOOP'") {
			t.Errorf("expected GRANT/REVOKE to become no-op SELECT, got: %s (input: %s)", got, in)
		}
	}
}

// TestTranslator_UseWarehouseRoleNoop は USE WAREHOUSE / USE ROLE が no-op になることを確認する。
// USE DATABASE / USE SCHEMA は DuckDB が対応しているのでここでは触らない。
func TestTranslator_UseWarehouseRoleNoop(t *testing.T) {
	tr := NewTranslator()
	tests := []struct {
		input string
		noop  bool
	}{
		{"USE WAREHOUSE my_wh", true},
		{"use warehouse small_wh;", true},
		{"USE ROLE sysadmin", true},
		{"use role securityadmin", true},
		// 触らない系（no-op にしない）
		{"USE SCHEMA AUDIO_RECORDINGS", false},
		{"USE DATABASE TEST_DB", false},
	}
	for _, tt := range tests {
		got, err := tr.Translate(tt.input)
		if err != nil {
			t.Errorf("Translate(%q) returned error: %v", tt.input, err)
			continue
		}
		isNoop := strings.Contains(strings.ToUpper(got), "SELECT 'NOOP'")
		if isNoop != tt.noop {
			t.Errorf("noop mismatch for %q: want noop=%v, got: %s", tt.input, tt.noop, got)
		}
	}
}
