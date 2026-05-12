// Package main provides a SQL migration runner for the Snowflake emulator.
//
// gosnowflake ドライバ経由でエミュレータに接続し、指定ディレクトリ配下の
// *.sql ファイルをファイル名順に流す。Liquibase の `--` 行は無視する。
//
// 主な用途:
//   - エミュレータ起動後、CI で migration changeset をまとめて流して動作確認する
//   - changelog 管理 / rollback / 改変検知などの Liquibase 高度機能は対象外
//     （CI はまっさらなエミュレータに対し fresh で流す前提）
//
// 使い方:
//
//	./run-sql -dsn 'user:pass@localhost:8080/TEST_DB/PUBLIC?account=test&protocol=http' -dir ./migrations
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "github.com/snowflakedb/gosnowflake"
)

func main() {
	var (
		dsn         = flag.String("dsn", "", "Snowflake DSN (gosnowflake 形式). 省略時は環境変数 SNOWFLAKE_DSN を参照")
		dir         = flag.String("dir", "", "実行する SQL ファイルが入ったディレクトリ")
		initSQL     = flag.String("init-sql", "", "-dir 配下の処理前に流す SQL (複数文は ; 区切り)")
		stmtTimeout = flag.Duration("stmt-timeout", 60*time.Second, "1 statement あたりのタイムアウト")
		allowEmpty  = flag.Bool("allow-empty", false, "対象ファイルが 0 件のときエラーにしないか")
	)
	flag.Parse()

	if *dsn == "" {
		*dsn = os.Getenv("SNOWFLAKE_DSN")
	}
	if *dsn == "" {
		flag.Usage()
		log.Fatal("--dsn は必須")
	}
	if *dir == "" && *initSQL == "" {
		flag.Usage()
		log.Fatal("--dir または --init-sql のいずれかを指定")
	}

	db, err := sql.Open("snowflake", *dsn)
	if err != nil {
		log.Fatalf("open connection: %v", err)
	}
	defer db.Close()

	pingCtx, pingCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer pingCancel()
	if err := db.PingContext(pingCtx); err != nil {
		log.Fatalf("ping: %v", err)
	}

	if *initSQL != "" {
		log.Printf("=== init-sql ===")
		for _, s := range splitStatements(*initSQL) {
			ctx, cancel := context.WithTimeout(context.Background(), *stmtTimeout)
			_, err := db.ExecContext(ctx, s)
			cancel()
			if err != nil {
				log.Fatalf("init-sql %q: %v", abbrev(s, 100), err)
			}
		}
	}

	if *dir == "" {
		return
	}
	files, err := filepath.Glob(filepath.Join(*dir, "*.sql"))
	if err != nil {
		log.Fatalf("glob: %v", err)
	}
	sort.Strings(files)

	if len(files) == 0 {
		if *allowEmpty {
			log.Printf("対象 SQL なし: %s", *dir)
			return
		}
		log.Fatalf("対象 SQL なし: %s", *dir)
	}

	for _, f := range files {
		log.Printf("=== %s ===", filepath.Base(f))
		if err := runFile(db, f, *stmtTimeout); err != nil {
			log.Fatalf("%s: %v", filepath.Base(f), err)
		}
	}
	log.Printf("=== %d files applied ===", len(files))
}

// runFile reads a .sql file, strips comments, and executes each statement.
func runFile(db *sql.DB, path string, timeout time.Duration) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	for _, stmt := range splitStatements(string(raw)) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		_, err := db.ExecContext(ctx, stmt)
		cancel()
		if err != nil {
			return fmt.Errorf("exec %q: %w", abbrev(stmt, 100), err)
		}
	}
	return nil
}

// splitStatements splits SQL by semicolons, ignoring `--` comments and blank lines.
// Liquibase changeset metadata (--changeset, --rollback 等) は SQL でないので除外。
func splitStatements(sqlText string) []string {
	// strip `--` comment lines
	lines := strings.Split(sqlText, "\n")
	var kept []string
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		kept = append(kept, line)
	}
	joined := strings.Join(kept, "\n")

	var stmts []string
	for _, s := range strings.Split(joined, ";") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		stmts = append(stmts, s)
	}
	return stmts
}

// abbrev returns s shortened to at most n runes, useful for error messages.
func abbrev(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
