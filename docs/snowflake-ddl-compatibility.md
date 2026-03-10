# Snowflake DDL Compatibility

## 概要

このドキュメントは `pkg/query/translator.go` に追加した Snowflake DDL 互換性対応についてまとめたものです。

Snowflake 固有の DDL 構文・型名を DuckDB が解釈できる形に変換することで、実際の Snowflake マイグレーション SQL（Liquibase 等で管理されたもの）をエミュレータ上でそのまま実行できるようにしています。

---

## 背景

エミュレータは DML（SELECT / INSERT 等）については Snowflake 関数の変換（`IFF → IF` など）を行っていましたが、DDL（CREATE TABLE 等）についてはパーサへの副作用を避けるため AST 変換をスキップしていました。そのため、Snowflake 固有の DDL 構文が DuckDB にそのまま渡されてエラーになるケースがありました。

---

## 変更内容

### 1. `CREATE HYBRID TABLE` → `CREATE TABLE`

Snowflake の [Hybrid Table](https://docs.snowflake.com/en/user-guide/tables-hybrid) は行指向ストレージを持つ特殊なテーブル種別です。DuckDB にはこの概念がないため、通常の `CREATE TABLE` として扱います。

```sql
-- 変換前
CREATE HYBRID TABLE users (id VARCHAR(64) PRIMARY KEY, ...);

-- 変換後（DuckDB へ渡されるSQL）
CREATE TABLE users (id VARCHAR(64) PRIMARY KEY, ...);
```

**実装箇所:** `Translate()` 関数の冒頭で文字列置換（大文字小文字を問わず対応）。

---

### 2. DDL 内の型名変換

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
    CREATED_AT    TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    UPDATED_AT    TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    PRIMARY KEY (ID),
    FOREIGN KEY (STAFF_ID) REFERENCES users(ID)
);

-- analysis_results テーブル
CREATE HYBRID TABLE analysis_results (
    ID           VARCHAR(64) NOT NULL,
    RECORDING_ID VARCHAR(64) NOT NULL,
    VOICE_METRICS VARIANT NOT NULL,
    LLM_SUMMARY  VARIANT NOT NULL,
    CREATED_AT   TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    UPDATED_AT   TIMESTAMP_NTZ NOT NULL DEFAULT CURRENT_TIMESTAMP(),
    PRIMARY KEY (ID),
    FOREIGN KEY (RECORDING_ID) REFERENCES recordings(ID)
);

-- ALTER TABLE（型変換の確認）
ALTER TABLE recordings ADD COLUMN CALLED_AT TIMESTAMP_NTZ;
```

---

## 注意事項

- `HYBRID TABLE` は通常の `CREATE TABLE` として扱われます。主な違いは以下の通りです。
  - 外部キー制約は構文として受け付けますが、DuckDB では**強制（enforce）されません**。
  - 行単位のルックアップ高速化などの Hybrid Table 固有の性能特性はエミュレートされません。
- これはあくまでローカル開発・テスト用の互換対応です。本番 Snowflake との挙動の違いに注意してください。

---

## 変更ファイル

- `pkg/query/translator.go` — `normalizeDDLTypes()` 関数の追加、`Translate()` 関数への組み込み
- `pkg/query/hybrid_table_test.go` — `CREATE HYBRID TABLE` 変換のユニットテスト追加
