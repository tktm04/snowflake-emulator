# Snowflake DDL Compatibility

## 概要

このドキュメントは `feature/snowflake-ddl-compatibility` ブランチで行った変更をまとめたものです。

Snowflake 固有の DDL 構文・型名を DuckDB が解釈できる形に変換することで、実際の Snowflake マイグレーション SQL（Liquibase 等で管理されたもの）をエミュレータ上でそのまま実行できるようにしています。また、Node.js 向け Snowflake SDK (`snowflake-sdk`) との接続互換性修正とデータ永続化対応も含みます。

---

## 変更一覧（オリジナルからの差分）

| ファイル | 変更の種類 | 内容 |
|---------|-----------|------|
| `pkg/query/translator.go` | 機能追加 | HYBRID TABLE 変換、DDL 型名正規化 |
| `pkg/query/hybrid_table_test.go` | 新規追加 | HYBRID TABLE 変換のユニットテスト |
| `server/types/types.go` | バグ修正 | `rowset` フィールドの `omitempty` を削除 |
| `server/handlers/query.go` | バグ修正 | DML レスポンスに `rowset: []` を追加 |
| `cmd/server/main.go` | 機能追加 | SIGTERM/SIGINT での graceful shutdown |

---

## 変更詳細

### 1. `CREATE HYBRID TABLE` → `CREATE TABLE`（`pkg/query/translator.go`）

**背景:** エミュレータは DDL 文についてはパーサへの副作用を避けるため AST 変換をスキップしていたため、Snowflake 固有の DDL 構文が DuckDB にそのまま渡されてエラーになるケースがあった。

Snowflake の [Hybrid Table](https://docs.snowflake.com/en/user-guide/tables-hybrid) は行指向ストレージを持つ特殊なテーブル種別です。DuckDB にはこの概念がないため、通常の `CREATE TABLE` として扱います。

```sql
-- 変換前
CREATE HYBRID TABLE users (id VARCHAR(64) PRIMARY KEY, ...);

-- 変換後（DuckDB へ渡されるSQL）
CREATE TABLE users (id VARCHAR(64) PRIMARY KEY, ...);
```

**実装箇所:** `Translate()` 関数の冒頭で文字列置換（大文字小文字を問わず対応）。

---

### 2. DDL 内の型名変換（`pkg/query/translator.go`）

`normalizeDDLTypes()` 関数を追加し、DDL 文を DuckDB へ渡す前に以下の型名を変換します。

| Snowflake 型 | DuckDB 型 | 備考 |
|-------------|-----------|------|
| `TIMESTAMP_NTZ` | `TIMESTAMP` | タイムゾーンなし |
| `TIMESTAMP_LTZ` | `TIMESTAMPTZ` | ローカルタイムゾーン |
| `TIMESTAMP_TZ` | `TIMESTAMPTZ` | タイムゾーン付き |
| `VARIANT` | `JSON` | 半構造化データ |
| `OBJECT` | `JSON` | JSON オブジェクト |
| `STRING` | `VARCHAR` | 文字列型エイリアス |
| `NUMBER` | `DECIMAL` | 数値型（精度・スケール指定を含む） |

また、DuckDB では `CURRENT_TIMESTAMP` に括弧が不要なため以下も変換します。

| Snowflake | DuckDB |
|-----------|--------|
| `CURRENT_TIMESTAMP()` | `CURRENT_TIMESTAMP` |
| `CURRENT_DATE()` | `CURRENT_DATE` |

---

### 3. Node.js SDK 互換性修正 — `rowset` フィールドの常時出力

**背景:** Node.js 向け `snowflake-sdk` は `POST /queries/v1/query-request` のレスポンスから `data.rowset.length` にアクセスする。オリジナルの実装では `rowset` に `omitempty` が付いており、結果が 0 行の場合や DML 文（DDL / INSERT 等）の場合にフィールドが省略されていた。

**問題の連鎖:**
1. `rowset` が省略される → SDK 内で `undefined.length` が TypeError になる
2. `context.result` が null のまま → RowStream が `context.refresh()` を呼ぶ
3. `GET /queries/{handle}/result` をポーリング → エミュレータに該当エンドポイントがなく 404
4. `complete` コールバックに `"Request to Snowflake failed"` エラーが渡される

**修正内容:**

`server/types/types.go` — `omitempty` を削除して常に出力されるようにする:
```go
// 変更前
RowSet [][]string `json:"rowset,omitempty"`

// 変更後
RowSet [][]string `json:"rowset"`
```

`server/handlers/query.go` — DML レスポンスにも空スライスをセット:
```go
Data: &types.QuerySuccessData{
    ...
    RowSet: [][]string{},  // 追加
    ...
}
```

---

### 4. graceful shutdown によるデータ永続化（`cmd/server/main.go`）

**背景:** `DB_PATH` 環境変数でファイルベースの DuckDB を指定した場合、プロセスが SIGTERM/SIGKILL で終了すると `db.Close()` が呼ばれず WAL（Write-Ahead Log）がコミットされないため、次回起動時にデータが失われる問題があった。

**修正内容:** シグナルハンドリングを追加し、SIGTERM / SIGINT 受信時に HTTP サーバを graceful shutdown してから `main()` が `return` するように変更。これにより `defer db.Close()` が確実に実行される。

```go
quit := make(chan os.Signal, 1)
signal.Notify(quit, syscall.SIGTERM, syscall.SIGINT)

go func() {
    // サーバ起動
    server.ListenAndServe()
}()

<-quit  // シグナル待機
server.Shutdown(ctx)
// → defer db.Close() が呼ばれ WAL がコミットされる
```

**使い方:**

```bash
# ファイル DB で起動（再起動後もデータが保持される）
DB_PATH=/tmp/snowflake-emulator.db PORT=8082 go run ./cmd/server/

# Ctrl+C または kill で graceful 終了
```

---

## 動作確認

以下の Snowflake マイグレーション SQL（`CREATE HYBRID TABLE` + Snowflake 型）がエミュレータ上で正常に実行できることを確認しました。

```sql
-- users テーブル
CREATE HYBRID TABLE users (
    ID         VARCHAR(64) NOT NULL,
    NAME       VARCHAR(255) NOT NULL,
    ROLE       VARCHAR(64) NOT NULL,
    CREATED_AT TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    UPDATED_AT TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    PRIMARY KEY (ID)
);

-- recordings テーブル（VARIANT、NUMBER、外部キーを含む）
CREATE HYBRID TABLE recordings (
    ID            VARCHAR(64) NOT NULL,
    STAFF_ID      VARCHAR(64) NOT NULL,
    CUSTOMER_INFO VARIANT,
    TITLE         VARCHAR(255) NOT NULL,
    DURATION      NUMBER(10, 2),
    GCS_PATH      VARCHAR(512) NOT NULL,
    STATUS        VARCHAR(32) NOT NULL,
    CALLED_AT     TIMESTAMP_NTZ,
    CREATED_AT    TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    UPDATED_AT    TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    PRIMARY KEY (ID),
    FOREIGN KEY (STAFF_ID) REFERENCES users(ID)
);

-- analysis_results テーブル
CREATE HYBRID TABLE analysis_results (
    ID            VARCHAR(64) NOT NULL,
    RECORDING_ID  VARCHAR(64) NOT NULL,
    VOICE_METRICS VARIANT NOT NULL,
    LLM_SUMMARY   VARIANT NOT NULL,
    CREATED_AT    TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    UPDATED_AT    TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    PRIMARY KEY (ID),
    FOREIGN KEY (RECORDING_ID) REFERENCES recordings(ID)
);
```

また、Node.js バックエンド（`snowflake-sdk` 使用）から以下が正常に動作することを確認しました。

- `GET /users` → `[]`（空テーブルでもエラーなし）
- INSERT 後に `GET /users` → レコードが返る
- エミュレータ再起動後（ファイル DB 使用時）もデータが保持される

---

## 注意事項

- `HYBRID TABLE` は通常の `CREATE TABLE` として扱われます。主な違いは以下の通りです。
  - 外部キー制約は構文として受け付けますが、DuckDB では**強制（enforce）されません**。
  - 行単位のルックアップ高速化などの Hybrid Table 固有の性能特性はエミュレートされません。
- `RENAME COLUMN` は他テーブルの外部キーが参照している場合、DuckDB の依存関係チェックでブロックされます。その場合は最終スキーマで最初からテーブルを作成してください。
- これはあくまでローカル開発・テスト用の互換対応です。本番 Snowflake との挙動の違いに注意してください。
