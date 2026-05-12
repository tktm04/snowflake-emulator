package query

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/blastrain/vitess-sqlparser/sqlparser"
)

// variantAccessWithCast matches Snowflake VARIANT access with cast: COL:field::TYPE or table.COL:field.nested::TYPE(n,m)
var variantAccessWithCast = regexp.MustCompile(`((?:\w+\.)?\w+):(\w+(?:\.\w+)*)::(\w+(?:\([^)]*\))?)`)

// variantAccessNoCast matches Snowflake VARIANT access without cast: COL:field or table.COL:field.nested
var variantAccessNoCast = regexp.MustCompile(`((?:\w+\.)?\w+):(\w+(?:\.\w+)*)`)

// normalizeVariantAccess converts Snowflake VARIANT access syntax to DuckDB JSON functions.
// e.g. CUSTOMER_INFO:studentName::VARCHAR → CAST(json_extract_string(CUSTOMER_INFO, '$.studentName') AS VARCHAR)
// e.g. CUSTOMER_INFO:a.b → json_extract_string(CUSTOMER_INFO, '$.a.b')
func normalizeVariantAccess(sql string) string {
	// First handle with cast (must come before no-cast to avoid partial match)
	sql = variantAccessWithCast.ReplaceAllStringFunc(sql, func(match string) string {
		parts := variantAccessWithCast.FindStringSubmatch(match)
		col, path, typeName := parts[1], parts[2], parts[3]
		// Normalize Snowflake type names in cast (e.g. NUMBER → DECIMAL)
		typeName = normalizeCastType(typeName)
		return fmt.Sprintf("CAST(json_extract_string(%s, '$.%s') AS %s)", col, path, typeName)
	})
	// Then handle without cast
	sql = variantAccessNoCast.ReplaceAllStringFunc(sql, func(match string) string {
		parts := variantAccessNoCast.FindStringSubmatch(match)
		col, path := parts[1], parts[2]
		return fmt.Sprintf("json_extract_string(%s, '$.%s')", col, path)
	})
	return sql
}

// normalizeCastType converts a Snowflake type name to its DuckDB equivalent for use in CAST.
func normalizeCastType(typeName string) string {
	// Extract base type (without precision/scale) for matching
	upper := strings.ToUpper(typeName)
	for _, r := range ddlTypeReplacements {
		upper2 := r.re.ReplaceAllString(upper, r.to)
		if upper2 != upper {
			// Re-apply to original to preserve case of precision part
			return r.re.ReplaceAllString(typeName, r.to)
		}
	}
	return typeName
}

// alterDropConstraintRegex matches `ALTER TABLE ... DROP CONSTRAINT ...` which DuckDB does not support.
var alterDropConstraintRegex = regexp.MustCompile(`(?is)^\s*ALTER\s+TABLE\s+\S+\s+DROP\s+CONSTRAINT\s+\S+\s*;?\s*$`)

// autoincrementClauseRegex matches Snowflake AUTOINCREMENT modifiers (with optional START/INCREMENT/ORDER).
// DuckDB does not parse this syntax; we strip the whole clause so the column becomes a plain numeric column.
var autoincrementClauseRegex = regexp.MustCompile(`(?i)\bAUTOINCREMENT(?:\s+START\s+\d+)?(?:\s+INCREMENT\s+\d+)?(?:\s+(?:NOORDER|ORDER))?`)

// dynamicTableRegex matches Snowflake `CREATE [OR REPLACE] DYNAMIC TABLE name TARGET_LAG = '...' WAREHOUSE = X AS`
// DuckDB has no DYNAMIC TABLE; convert to a regular CREATE OR REPLACE TABLE ... AS that just materializes the SELECT once.
var dynamicTableRegex = regexp.MustCompile(`(?is)CREATE\s+(?:OR\s+REPLACE\s+)?DYNAMIC\s+TABLE\s+(\S+)\s+TARGET_LAG\s*=\s*'[^']*'\s+WAREHOUSE\s*=\s*\S+\s+AS`)

// clusterByRegex matches Snowflake `CLUSTER BY (...)` clause which DuckDB does not support.
var clusterByRegex = regexp.MustCompile(`(?is)\bCLUSTER\s+BY\s*\([^)]*\)`)

// grantRevokeRegex matches `GRANT ... TO ...` and `REVOKE ... FROM ...` 文全体（先頭から ; までを 1 文として扱う）。
// emulator では権限制御を行わないため no-op SELECT に置換する。
// 例: GRANT SELECT ON TABLE foo TO ROLE bar;
//     REVOKE INSERT ON SCHEMA s FROM ROLE r;
var grantRevokeRegex = regexp.MustCompile(`(?is)^\s*(?:GRANT|REVOKE)\s+.*?;?\s*$`)

// useNoopRegex matches `USE WAREHOUSE ...` と `USE ROLE ...` を no-op SELECT に置換するためのパターン。
// USE DATABASE / USE SCHEMA は DuckDB がそれぞれ対応しているのでここでは触らない。
var useNoopRegex = regexp.MustCompile(`(?is)^\s*USE\s+(?:WAREHOUSE|ROLE)\s+\S+\s*;?\s*$`)

// ddlTypeReplacements maps Snowflake DDL type names to DuckDB equivalents.
// Applied before DDL statements are executed against DuckDB.
var ddlTypeReplacements = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`(?i)\bTIMESTAMP_NTZ\b`), "TIMESTAMP"},
	{regexp.MustCompile(`(?i)\bTIMESTAMP_LTZ\b`), "TIMESTAMPTZ"},
	{regexp.MustCompile(`(?i)\bTIMESTAMP_TZ\b`), "TIMESTAMPTZ"},
	{regexp.MustCompile(`(?i)\bVARIANT\b`), "JSON"},
	{regexp.MustCompile(`(?i)\bOBJECT\b`), "JSON"},
	{regexp.MustCompile(`(?i)\bSTRING\b`), "VARCHAR"},
	{regexp.MustCompile(`(?i)\bNUMBER\b`), "DECIMAL"},
}

// normalizeDDLTypes replaces Snowflake-specific type names and functions with DuckDB equivalents in DDL statements.
func normalizeDDLTypes(sql string) string {
	for _, r := range ddlTypeReplacements {
		sql = r.re.ReplaceAllString(sql, r.to)
	}
	// DuckDB uses CURRENT_TIMESTAMP without parentheses
	sql = strings.ReplaceAll(sql, "CURRENT_TIMESTAMP()", "CURRENT_TIMESTAMP")
	sql = strings.ReplaceAll(sql, "current_timestamp()", "CURRENT_TIMESTAMP")
	sql = strings.ReplaceAll(sql, "CURRENT_DATE()", "CURRENT_DATE")
	sql = strings.ReplaceAll(sql, "current_date()", "CURRENT_DATE")
	// Snowflake の AUTOINCREMENT 系修飾子を除去（DuckDB は未対応のためカラムを通常型に縮退）
	sql = autoincrementClauseRegex.ReplaceAllString(sql, "")
	// CLUSTER BY (...) を除去（DuckDB 非対応、emulator では性能特性をエミュレートしない）
	sql = clusterByRegex.ReplaceAllString(sql, "")
	return sql
}

// Translator converts Snowflake SQL to DuckDB-compatible SQL using AST manipulation.
type Translator struct {
	functionMap map[string]FunctionTranslator
}

// FunctionTranslator defines how to translate a specific function.
type FunctionTranslator struct {
	Handler func(fn *sqlparser.FuncExpr) sqlparser.Expr // Custom handler for complex transformations
	Name    string                                      // DuckDB function name (for simple renames)
}

// NewTranslator creates a new SQL translator with registered function mappings.
func NewTranslator() *Translator {
	t := &Translator{
		functionMap: make(map[string]FunctionTranslator),
	}
	t.registerFunctions()
	return t
}

// registerFunctions registers all Snowflake to DuckDB function translations.
func (t *Translator) registerFunctions() {
	// Simple function renames
	t.functionMap["IFF"] = FunctionTranslator{Name: "IF"}
	t.functionMap["NVL"] = FunctionTranslator{Name: "COALESCE"}
	t.functionMap["IFNULL"] = FunctionTranslator{Name: "COALESCE"}
	t.functionMap["LISTAGG"] = FunctionTranslator{Name: "STRING_AGG"}
	t.functionMap["OBJECT_CONSTRUCT"] = FunctionTranslator{Name: "json_object"}
	t.functionMap["FLATTEN"] = FunctionTranslator{Name: "UNNEST"}

	// NVL2: Transform in-place by modifying the FuncExpr
	// NVL2(a, b, c) → IF(a IS NOT NULL, b, c)
	t.functionMap["NVL2"] = FunctionTranslator{
		Handler: func(fn *sqlparser.FuncExpr) sqlparser.Expr {
			if len(fn.Exprs) != 3 {
				return fn
			}
			// Modify the function name
			fn.Name = sqlparser.NewColIdent("IF")
			// Wrap the first argument with IS NOT NULL
			if aliased, ok := fn.Exprs[0].(*sqlparser.AliasedExpr); ok {
				aliased.Expr = &sqlparser.IsExpr{
					Operator: "is not null",
					Expr:     aliased.Expr,
				}
			}
			return fn
		},
	}

	// TO_VARIANT: Marks for post-processing (can't replace node type with Walk)
	t.functionMap["TO_VARIANT"] = FunctionTranslator{
		Handler: func(fn *sqlparser.FuncExpr) sqlparser.Expr {
			// Mark for post-processing by setting a unique marker name
			fn.Name = sqlparser.NewColIdent("__TO_VARIANT__")
			return fn
		},
	}

	// PARSE_JSON: Marks for post-processing
	t.functionMap["PARSE_JSON"] = FunctionTranslator{
		Handler: func(fn *sqlparser.FuncExpr) sqlparser.Expr {
			fn.Name = sqlparser.NewColIdent("__PARSE_JSON__")
			return fn
		},
	}

	// DATEADD: Marks for post-processing
	// DATEADD(part, n, date) → (date + INTERVAL n part)
	t.functionMap["DATEADD"] = FunctionTranslator{
		Handler: func(fn *sqlparser.FuncExpr) sqlparser.Expr {
			fn.Name = sqlparser.NewColIdent("__DATEADD__")
			return fn
		},
	}

	// DATEDIFF: Marks for post-processing
	// DATEDIFF(part, start, end) → DATE_DIFF('part', start, end)
	t.functionMap["DATEDIFF"] = FunctionTranslator{
		Handler: func(fn *sqlparser.FuncExpr) sqlparser.Expr {
			fn.Name = sqlparser.NewColIdent("__DATEDIFF__")
			return fn
		},
	}
}

// Translate converts Snowflake SQL to DuckDB-compatible SQL.
func (t *Translator) Translate(sql string) (string, error) {
	if sql == "" {
		return "", fmt.Errorf("empty SQL statement")
	}

	// Trim whitespace
	sql = strings.TrimSpace(sql)

	// Normalize Snowflake-specific table types: CREATE HYBRID TABLE → CREATE TABLE
	// DuckDB does not support HYBRID TABLE; treat it as a regular table
	if i := strings.Index(strings.ToUpper(sql), "CREATE HYBRID TABLE"); i != -1 {
		sql = sql[:i] + "CREATE TABLE" + sql[i+len("CREATE HYBRID TABLE"):]
	}

	// CREATE [OR REPLACE] DYNAMIC TABLE ... TARGET_LAG = '...' WAREHOUSE = ... AS
	// → CREATE OR REPLACE TABLE name AS （DuckDB に DYNAMIC TABLE 概念がないため通常テーブル化）
	sql = dynamicTableRegex.ReplaceAllString(sql, "CREATE OR REPLACE TABLE $1 AS")

	// DuckDB は ALTER TABLE ... DROP CONSTRAINT 未対応。constraint は本物 Snowflake でも
	// HYBRID TABLE 上で擬似的にしか動かないため、emulator では no-op SELECT に置き換える。
	if alterDropConstraintRegex.MatchString(sql) {
		return "SELECT 'noop' AS status", nil
	}

	// GRANT / REVOKE: emulator は権限を持たないため no-op で OK。
	// migration の流れを止めずに通すだけで充分（CI 用途）。
	if grantRevokeRegex.MatchString(sql) {
		return "SELECT 'noop' AS status", nil
	}

	// USE WAREHOUSE / USE ROLE: emulator にウェアハウス / ロール概念がない。no-op で skip。
	if useNoopRegex.MatchString(sql) {
		return "SELECT 'noop' AS status", nil
	}

	// Convert Snowflake VARIANT access syntax (COL:field::TYPE) before parsing
	sql = normalizeVariantAccess(sql)

	// Skip AST transformation for DDL statements - they don't need function translation
	// and the sqlparser adds unwanted backticks when serializing back to string
	// Also skip SHOW/DESCRIBE/EXPLAIN which cause vitess-sqlparser to panic
	upperSQL := strings.ToUpper(sql)
	if strings.HasPrefix(upperSQL, "CREATE ") ||
		strings.HasPrefix(upperSQL, "DROP ") ||
		strings.HasPrefix(upperSQL, "ALTER ") ||
		strings.HasPrefix(upperSQL, "TRUNCATE ") ||
		strings.HasPrefix(upperSQL, "SHOW ") ||
		strings.HasPrefix(upperSQL, "DESCRIBE ") ||
		strings.HasPrefix(upperSQL, "DESC ") ||
		strings.HasPrefix(upperSQL, "EXPLAIN ") {
		// Normalize Snowflake-specific type names to DuckDB equivalents in DDL
		return normalizeDDLTypes(sql), nil
	}

	// Parse the SQL statement into an AST
	stmt, err := sqlparser.Parse(sql)
	if err != nil {
		// If parsing fails, return original SQL
		// DuckDB might handle some Snowflake syntax directly
		// This provides graceful degradation for unsupported syntax
		return sql, nil
	}

	// Walk the AST and transform functions in-place
	_ = sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		if n, ok := node.(*sqlparser.FuncExpr); ok {
			funcName := strings.ToUpper(n.Name.String())
			if translator, exists := t.functionMap[funcName]; exists {
				if translator.Handler != nil {
					// Apply handler - modifies the node in-place or marks it
					translator.Handler(n)
				} else if translator.Name != "" {
					// Simple function rename - modify in-place
					n.Name = sqlparser.NewColIdent(translator.Name)
				}
			}
		}
		return true, nil
	}, stmt)

	// Convert AST back to string
	result := sqlparser.String(stmt)

	// Apply post-processing for transformations that couldn't be done in-place
	result = t.handleComplexTransformations(result)

	return result, nil
}

// handleComplexTransformations handles transformations that require more than simple renames.
// This handles marked functions and CURRENT_TIMESTAMP/CURRENT_DATE.
func (t *Translator) handleComplexTransformations(sql string) string {
	// Remove "from dual" added by vitess-sqlparser (Oracle-style, not needed in DuckDB)
	sql = removeDualSuffix(sql)

	// Remove parentheses from CURRENT_TIMESTAMP() and CURRENT_DATE()
	sql = strings.ReplaceAll(sql, "current_timestamp()", "CURRENT_TIMESTAMP")
	sql = strings.ReplaceAll(sql, "current_date()", "CURRENT_DATE")

	// Handle TO_VARIANT: __TO_VARIANT__(x) → CAST(x AS JSON)
	sql = t.transformMarkedFunction(sql, "__TO_VARIANT__", func(args string) string {
		return fmt.Sprintf("CAST(%s AS JSON)", args)
	})

	// Handle PARSE_JSON: __PARSE_JSON__(x) → CAST(x AS JSON)
	sql = t.transformMarkedFunction(sql, "__PARSE_JSON__", func(args string) string {
		return fmt.Sprintf("CAST(%s AS JSON)", args)
	})

	// Handle DATEADD: __DATEADD__(part, n, date) → (CAST(date AS DATE) + interval n part)
	sql = t.transformDATEADD(sql)

	// Handle DATEDIFF: __DATEDIFF__(part, start, end) → DATE_DIFF('part', start, end)
	sql = t.transformDATEDIFF(sql)

	return sql
}

// transformMarkedFunction transforms a marked function using a custom transformer.
func (t *Translator) transformMarkedFunction(sql, marker string, transformer func(args string) string) string {
	for {
		idx := strings.Index(sql, marker+"(")
		if idx == -1 {
			break
		}

		// Find the matching closing parenthesis
		start := idx + len(marker) + 1
		depth := 1
		end := start
		for end < len(sql) && depth > 0 {
			switch sql[end] {
			case '(':
				depth++
			case ')':
				depth--
			}
			end++
		}

		if depth == 0 {
			args := sql[start : end-1]
			replacement := transformer(args)
			sql = sql[:idx] + replacement + sql[end:]
		} else {
			break
		}
	}
	return sql
}

// transformDATEADD transforms DATEADD: __DATEADD__(part, n, date) → (CAST(date AS DATE) + interval n part)
func (t *Translator) transformDATEADD(sql string) string {
	return t.transformMarkedFunction(sql, "__DATEADD__", func(args string) string {
		parts := splitFunctionArgs(args, 3)
		if len(parts) != 3 {
			return "__DATEADD__(" + args + ")"
		}
		part := strings.TrimSpace(parts[0])
		n := strings.TrimSpace(parts[1])
		date := strings.TrimSpace(parts[2])
		// Cast date argument to DATE to handle string literals
		return fmt.Sprintf("(CAST(%s AS DATE) + interval %s %s)", date, n, part)
	})
}

// transformDATEDIFF transforms DATEDIFF: __DATEDIFF__(part, start, end) → DATE_DIFF('part', CAST(start AS DATE), CAST(end AS DATE))
func (t *Translator) transformDATEDIFF(sql string) string {
	return t.transformMarkedFunction(sql, "__DATEDIFF__", func(args string) string {
		parts := splitFunctionArgs(args, 3)
		if len(parts) != 3 {
			return "__DATEDIFF__(" + args + ")"
		}
		part := strings.TrimSpace(parts[0])
		startDate := strings.TrimSpace(parts[1])
		endDate := strings.TrimSpace(parts[2])
		// Cast date arguments to DATE to handle string literals
		return fmt.Sprintf("DATE_DIFF('%s', CAST(%s AS DATE), CAST(%s AS DATE))", part, startDate, endDate)
	})
}

// removeDualSuffix removes " from dual" suffix (case-insensitive) without regex.
func removeDualSuffix(sql string) string {
	// Trim trailing whitespace first
	trimmed := strings.TrimRight(sql, " \t\n\r")
	lower := strings.ToLower(trimmed)

	// Check for " from dual" at the end
	suffix := " from dual"
	if strings.HasSuffix(lower, suffix) {
		return trimmed[:len(trimmed)-len(suffix)]
	}
	return sql
}

// splitFunctionArgs splits function arguments respecting parentheses nesting.
// expectedCount is a hint for the expected number of arguments.
func splitFunctionArgs(args string, expectedCount int) []string {
	result := make([]string, 0, expectedCount)
	depth := 0
	start := 0

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				result = append(result, args[start:i])
				start = i + 1
			}
		}
	}

	// Add the last argument
	if start < len(args) {
		result = append(result, args[start:])
	}

	return result
}
