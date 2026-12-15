-- Deterministic seed for BillingEU (sql_variant attributes of mixed base types).
SET NOCOUNT ON;
DECLARE @n int = 60;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Customer(LegalName, VatNumber, CreatedOn, Attributes) SELECT CONCAT(N'Kunde ', i, CASE WHEN i%7=0 THEN N' SARL – Lyon' ELSE N'' END), CASE WHEN i%5=0 THEN NULL ELSE CONCAT('DE', 100000000+i) END, TODATETIMEOFFSET(DATEADD(day, i, '2022-01-01T10:00:00'), CHOOSE(i%3+1,'+01:00','+02:00','+00:00')),
  CASE i%4 WHEN 0 THEN NULL WHEN 1 THEN CAST(i AS sql_variant) WHEN 2 THEN CAST(CONCAT(N'tier-', i) AS sql_variant) ELSE CAST(CAST(i*1.5 AS decimal(9,2)) AS sql_variant) END FROM n;
SET @n = 500;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Bill(CustomerNo, BilledOn, PayBy, GrossEur, SettledEur, State) SELECT i%60+1, TODATETIMEOFFSET(DATEADD(hour, i*9, '2024-01-01T00:00:00'), CHOOSE(i%3+1,'+01:00','+02:00','+00:00')), DATEADD(day, 14+i%30, '2024-01-01'), CAST(i%250*4.4444 AS money), 0, 'OPEN' FROM n;
SET @n = 300;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Receipt(CustomerNo, ReceivedOn, AmountEur) SELECT i%60+1, TODATETIMEOFFSET(DATEADD(hour, i*13, '2024-01-02T00:00:00'), '+01:00'), CAST(i%100*2.2222 AS money) FROM n;
SET @n = 400;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Settlement(ReceiptNo, BillNo, AmountEur) SELECT i%300+1, i%500+1, CAST(i%40*0.5555 AS money) FROM n;
