# Snowflake エミュレータ互換性改善

## 概要

このドキュメントは `feature/snowflake-ddl-compatibility` ブランチで main ブランチに対して行った全変更をまとめたものです。

Node.js 向け Snowflake SDK (`snowflake-sdk`) からエミュレータに接続し、実際の Snowflake マイグレーション SQL やバインドパラメータ付きクエリを実行できるようにするための互換性改善です。

---

## 変更一覧（main からの差分）

| ファイル | 変更の種類 | 内容 |
|---------|-----------|------|
| `pkg/query/translator.go` | 機能追加 | HYBRID TABLE 変換、DDL 型名正規化、VARIANT アクセス構文変換 |
| `pkg/query/hybrid_table_test.go` | 新規追加 | HYBRID TABLE 変換・VARIANT アクセス変換のユニットテスト |
| `server/types/types.go` | バグ修正 + 型修正 | `rowset` の `omitempty` 削除、`Bindings` の型を `BindingValue` に変更 |
| `server/types/types_test.go` | テスト修正 | `Bindings` の型変更に伴うテスト修正 |
| `server/handlers/query.go` | バグ修正 + 機能追加 | `rowset: []` 追加、バインドパラメータ対応 |
| `cmd/server/main.go` | 機能追加 | SIGTERM/SIGINT での graceful shutdown |

### コミット履歴

| コミット | 内容 |
|---------|------|
| `987dd38` | DDL 互換性対応（HYBRID TABLE、型名変換） |
| `77e227e` | Node.js SDK 互換性修正 + データ永続化 |
| `307cde2` | ドキュメント更新 |
| `24859c5` | バインドパラメータ対応 |
| `3917e12` | VARIANT アクセス構文の変換対応 |

---

## 変更詳細

### 1. `CREATE HYBRID TABLE` → `CREATE TABLE`

**ファイル:** `pkg/query/translator.go`

**なぜ必要だったか:** Snowflake の [Hybrid Table](https://docs.snowflake.com/en/user-guide/tables-hybrid) は行指向ストレージを持つ特殊なテーブル種別だが、DuckDB にはこの概念がない。マイグレーション SQL に `CREATE HYBRID TABLE` が含まれていると DuckDB がシンタックスエラーを返していた。

**修正内容:** `Translate()` 関数の冒頭で `CREATE HYBRID TABLE` → `CREATE TABLE` に文字列置換（大文字小文字を問わず対応）。

```sql
-- 変換前
CREATE HYBRID TABLE users (id VARCHAR(64) PRIMARY KEY, ...);

-- 変換後（DuckDB へ渡されるSQL）
CREATE TABLE users (id VARCHAR(64) PRIMARY KEY, ...);
```

---

### 2. DDL 内の型名変換

**ファイル:** `pkg/query/translator.go`

**なぜ必要だったか:** エミュレータは DML（SELECT / INSERT 等）については Snowflake 関数の変換を行っていたが、DDL（CREATE TABLE 等）についてはパーサへの副作用を避けるため AST 変換をスキップしていた。そのため Snowflake 固有の型名（`TIMESTAMP_NTZ`, `VARIANT`, `NUMBER` など）が DuckDB にそのまま渡されてエラーになっていた。

**修正内容:** `normalizeDDLTypes()` 関数を追加し、DDL 文を DuckDB へ渡す前に型名を変換。

| Snowflake 型 | DuckDB 型 | 備考 |
|-------------|-----------|------|
| `TIMESTAMP_NTZ` | `TIMESTAMP` | タイムゾーンなし |
| `TIMESTAMP_LTZ` | `TIMESTAMPTZ` | ローカルタイムゾーン |
| `TIMESTAMP_TZ` | `TIMESTAMPTZ` | タイムゾーン付き |
| `VARIANT` | `JSON` | 半構造化データ |
| `OBJECT` | `JSON` | JSON オブジェクト |
| `STRING` | `VARCHAR` | 文字列型エイリアス |
| `NUMBER` | `DECIMAL` | 数値型（精度・スケール指定を含む） |
| `CURRENT_TIMESTAMP()` | `CURRENT_TIMESTAMP` | DuckDB は括弧不要 |
| `CURRENT_DATE()` | `CURRENT_DATE` | 同上 |

---

### 3. `rowset` フィールドの常時出力

**ファイル:** `server/types/types.go`, `server/handlers/query.go`

**なぜ必要だったか:** Node.js `snowflake-sdk` は `POST /queries/v1/query-request` のレスポンスから `data.rowset.length` にアクセスする。オリジナルの実装では `RowSet` に Go の `omitempty` タグが付いており、結果が 0 行の場合や DML 文の場合に `rowset` フィールドが JSON から省略されていた。

**問題の連鎖:**
1. `rowset` が省略 → SDK 内で `undefined.length` が TypeError
2. `context.result` が null のまま → RowStream が `context.refresh()` を呼ぶ
3. `GET /queries/{handle}/result` をポーリング → エミュレータに該当エンドポイントがなく 404
4. `complete` コールバックに `"Request to Snowflake failed"` エラー

**修正内容:**
- `server/types/types.go`: `RowSet` の `omitempty` を削除 → 常に `"rowset": []` を出力
- `server/handlers/query.go`: DML レスポンスにも `RowSet: [][]string{}` をセット

---

### 4. バインドパラメータ対応

**ファイル:** `server/types/types.go`, `server/types/types_test.go`, `server/handlers/query.go`

**なぜ必要だったか:** エクゼキュータには `QueryWithBindings()` / `ExecuteWithBindings()` が実装済みだったが、gosnowflake プロトコルの query ハンドラーがリクエストの `bindings` フィールドを無視してエクゼキュータに渡していなかった。そのため Node.js SDK からバインドパラメータ付きクエリ（`SELECT * FROM users WHERE ID = :1`）を実行するとパラメータが展開されずにエラーになっていた。

**修正内容:**
- `QueryRequest.Bindings` の型を `map[string]interface{}` → `map[string]*BindingValue` に変更（REST API v2 と同じ型定義を使用）
- `executeQuery` / `executeDML` でバインドありの場合に `QueryWithBindings` / `ExecuteWithBindings` を呼ぶよう分岐を追加
- `convertQueryBindings()` 関数を追加（`types.BindingValue` → `query.BindingValue` 変換）

`:1` 形式と `?` 形式の両方のプレースホルダーに対応。

---

### 5. VARIANT アクセス構文の変換

**ファイル:** `pkg/query/translator.go`, `pkg/query/hybrid_table_test.go`

**なぜ必要だったか:** Snowflake では VARIANT（JSON）カラムのフィールドに `COL:field` 構文でアクセスし、`::TYPE` でキャストする。この構文は DuckDB にはなく、vitess-sqlparser もパースできないため、AST 変換前に文字列置換で DuckDB の JSON 関数に変換する必要があった。

**変換ルール:**

| Snowflake 構文 | DuckDB 変換後 |
|---|---|
| `COL:field::TYPE` | `CAST(json_extract_string(COL, '$.field') AS TYPE)` |
| `COL:field` | `json_extract_string(COL, '$.field')` |
| `table.COL:field::TYPE` | `CAST(json_extract_string(table.COL, '$.field') AS TYPE)` |
| `COL:a.b.c::TYPE` | `CAST(json_extract_string(COL, '$.a.b.c') AS TYPE)` |

キャスト先の型名も正規化される（例: `::NUMBER` → `::DECIMAL`）。

---

### 6. graceful shutdown によるデータ永続化

**ファイル:** `cmd/server/main.go`

**なぜ必要だったか:** `DB_PATH` 環境変数でファイルベースの DuckDB を使う場合、元の実装では `server.ListenAndServe()` が `main()` をブロックし続けるため、SIGTERM/SIGINT を受信するとプロセスが即座に終了し `defer db.Close()` が実行されなかった。DuckDB の WAL（Write-Ahead Log）がコミットされないため、次回起動時にテーブルやデータが消失していた。

**修正内容:** シグナルハンドリングを追加し、SIGTERM / SIGINT 受信時に HTTP サーバを graceful shutdown してから `main()` が正常 return → `defer db.Close()` でWALがコミットされる。

```bash
# ファイル DB で起動（再起動後もデータが保持される）
DB_PATH=/tmp/snowflake-emulator.db PORT=8082 go run ./cmd/server/

# Ctrl+C または kill で graceful 終了（kill -9 は NG）
```

---

## 動作確認済み項目

- Snowflake DDL（`CREATE HYBRID TABLE` + Snowflake 型）がエミュレータ上で実行可能
- Node.js バックエンドから `snowflake-sdk` 経由で接続・クエリ実行が可能
- 0 行の SELECT 結果でもエラーなく `[]` が返る
- バインドパラメータ付きクエリ（`:1` / `?` プレースホルダー）が正常に動作
- VARIANT アクセス構文（`COL:field::TYPE`）が DuckDB JSON 関数に正しく変換される
- ファイル DB 使用時、graceful shutdown 後にデータが保持される

---

## 注意事項

- `HYBRID TABLE` は通常の `CREATE TABLE` として扱われます
  - 外部キー制約は構文として受け付けますが、DuckDB では**強制（enforce）されません**
  - 行単位のルックアップ高速化などの Hybrid Table 固有の性能特性はエミュレートされません
- `RENAME COLUMN` は他テーブルの外部キーが参照している場合、DuckDB の依存関係チェックでブロックされます（最終スキーマで最初から作成して回避）
- `kill -9` での強制終了は WAL がコミットされずデータが消えることがあります（必ず SIGTERM で停止）
- INSERT 文で JSON 文字列内のダブルクォートが `\"` にエスケープされる既知の問題があります（vitess-sqlparser 起因）。バインドパラメータを使っても同様です
- これはあくまでローカル開発・テスト用の互換対応です。本番 Snowflake との挙動の違いに注意してください
