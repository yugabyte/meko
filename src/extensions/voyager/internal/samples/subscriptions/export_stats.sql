/*
  export_stats.sql: prints stats.json for the database you run it in.

  stats.json holds the rows and the size of each table. The factory uses it for the plan's size and
  copy-time estimates. It is optional: without it, the plan says that size and copy time were not
  estimated.

  It needs VIEW DATABASE STATE on the database. It reads the same partition DMV that the factory's
  live extraction reads (sys.dm_db_partition_stats), so the numbers are the same in both paths.

  How to run it:
    SSMS: open this file, choose the database, and run it. Click the one result cell to open the
          whole JSON, then save it as stats.json beside schema.sql.
    sqlcmd: sqlcmd -S <server> -d <database> -E -i export_stats.sql -y 0 -o stats.json
          (-y 0 stops sqlcmd from cutting the long value short. If your sqlcmd writes a column
          header or dashes above the JSON, delete those lines from stats.json.)
*/
SET NOCOUNT ON;

-- One nvarchar(max) value: a FOR JSON result selected directly comes back in rows of about 2,000
-- characters, which sqlcmd writes on separate lines, breaking the JSON.
DECLARE @stats nvarchar(max) = (
    SELECT
        'export_stats.sql' AS [source],
        JSON_QUERY(ISNULL((
            SELECT
                s.name + '.' + t.name AS [table],
                SUM(CASE WHEN p.index_id IN (0, 1) THEN p.row_count ELSE 0 END) AS [rows],
                SUM(CASE WHEN p.index_id IN (0, 1) THEN p.used_page_count ELSE 0 END) * 8 AS [data_kb],
                SUM(CASE WHEN p.index_id > 1 THEN p.used_page_count ELSE 0 END) * 8 AS [index_kb]
            FROM sys.tables AS t
            JOIN sys.schemas AS s ON s.schema_id = t.schema_id
            JOIN sys.dm_db_partition_stats AS p ON p.object_id = t.object_id
            WHERE t.is_ms_shipped = 0
            GROUP BY s.name, t.name
            ORDER BY s.name, t.name
            FOR JSON PATH
        ), '[]')) AS [tables]
    FOR JSON PATH, WITHOUT_ARRAY_WRAPPER
);

SELECT @stats AS [stats_json];
