# subscriptions: a sample SQL Server database

This folder is a sample source database for the Voyager Migration Factory. It ships with the
factory. Use it to try the factory with nothing to provide, and use it as a worked example of the
files that a folder of SQL schema files holds.

The factory writes this folder again when it starts, if the files differ from the ones in the
installed version. **Copy the folder before you edit it.**

## What is in a folder

One folder holds one database.

| File | Required | What it is |
|---|---|---|
| `schema.sql` | Yes | The whole database, scripted to one file. |
| `stats.json` | No | The rows and the size of each table, for the plan's size and copy-time estimates. |

This folder also holds `export_stats.sql`, the query that makes `stats.json`, and this README. The
factory does not read them.

### schema.sql

The schema as SQL Server Management Studio (SSMS) scripts it:

1. In Object Explorer, right-click the database, then select **Tasks › Generate Scripts**.
2. Select **Script entire database and all database objects**.
3. Select **Save as script file**, then **Single script file**. Save it as `schema.sql`.

SSMS saves it as Unicode text by default. Unicode and ANSI text both work.

The sample's `schema.sql` is the Subscriptions database: 2 tables with their keys, a default and
a foreign key, 1 view that uses `EOMONTH`, and 1 multi-statement table-valued function. The
built-in rules cover all of it but `EOMONTH` and the multi-statement function, so it assesses as
medium.

### stats.json

Run `export_stats.sql` on your database and save what it prints as `stats.json`. The file has
this shape:

```json
{
  "source": "export_stats.sql",
  "tables": [
    { "table": "subs.Subscription", "rows": 1200, "data_kb": 72, "index_kb": 0 }
  ]
}
```

`table` is `schema.table`. `data_kb` and `index_kb` are the used space of the table's data and of
its other indexes, in KB. The sample's numbers describe a small database: 1,204 rows and 80 KB.

## Schema only

The factory reads only the schema from these files. It assesses, plans, translates, tests and
applies the schema to the target database, and the migration finishes there: it shows as
"schema applied". It does not copy or verify data. For that, submit the database from a live SQL
Server.

A type mapping that the factory has not seen before is tested on made-up values, because there is
no server to read real values from. Each one comes to you for review.

## How to submit a folder

The factory copies the files when you submit, so you can move or edit this folder afterwards.

- **The factory UI:** Submit source databases. Select **The sample database**, or select
  **SQL schema files** and type the folders, one for each line.
- **The CLI:** `meko voyager submit --fleet sample --sample subscriptions`, or
  `meko voyager submit --fleet F FOLDER...` for your own folders.
- **An agent:** the `migration_submit` tool, with `"sample": "subscriptions"` or `"dir": "<folder>"`
  in an item.
