-- Deterministic seed for ContosoAnalytics.
SET NOCOUNT ON;
DECLARE @n int = 20;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT rpt.Store(store_code, region, opened_on) SELECT CONCAT('ST', 100+i), CHOOSE(i%4+1, N'North', N'South', N'East', N'West'), DATEADD(month, i, '2019-01-01') FROM n;
SET @n = 1460;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT rpt.DailySales(store_id, sales_date, gross, txn_count, loaded_at) SELECT (i-1)%20+1, DATEADD(day, (i-1)/20, '2024-01-01'), (i%500)*12.34+1, i%300+1, TODATETIMEOFFSET(DATEADD(minute, i, '2024-01-01T02:00:00'), '-05:00') FROM n;
SET @n = 50;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT rpt.DailySalesLanding(store_code, sales_date, gross, txn_count) SELECT CONCAT('ST', 100+i%20+1), DATEADD(day, 80, '2024-01-01'), i*10.5, i FROM n;
SET @n = 200;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT rpt.Rebate(store_id, earned_on, amount, claimed) SELECT i%20+1, DATEADD(day, i, '2024-01-01'), (i%50)*2.5+1, CASE WHEN i%3=0 THEN (i%50)*2.5+1 ELSE 0 END FROM n;
