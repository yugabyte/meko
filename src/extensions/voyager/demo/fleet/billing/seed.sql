-- Deterministic seed for Billing (money with 4 decimals, datetimeoffset across offsets).
SET NOCOUNT ON;
DECLARE @n int = 80;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Account(AccountNumber, Holder, Currency, OpenedAt, CreditLimit) SELECT CONCAT('ACC-', 500000+i), CONCAT(N'Holder ', i), CHOOSE(i%3+1,'USD','EUR','INR'), TODATETIMEOFFSET(DATEADD(day, i, '2021-06-01T12:00:00'), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')), CAST(1000+i*25.1234 AS money) FROM n;
SET @n = 800;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Invoice(AccountID, IssuedAt, DueDate, Amount, PaidAmount, Status) SELECT 1000+i%80, TODATETIMEOFFSET(DATEADD(hour, i*7, '2024-01-01T00:00:00'), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')), DATEADD(day, 30+i%60, '2024-01-01'), CAST(i%300*3.3333+0.0001 AS money), CASE WHEN i%3=0 THEN CAST(i%300*3.3333+0.0001 AS money) ELSE 0 END, CASE WHEN i%3=0 THEN 'PAID' ELSE 'OPEN' END FROM n;
SET @n = 500;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Payment(AccountID, ReceivedAt, Amount, Reference) SELECT 1000+i%80, TODATETIMEOFFSET(DATEADD(hour, i*11, '2024-01-02T00:00:00'), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')), CAST(i%200*1.6667 AS money), CASE WHEN i%4=0 THEN NULL ELSE CONCAT('REF', i) END FROM n;
SET @n = 700;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.PaymentAllocation(PaymentID, InvoiceID, Amount) SELECT i%500+1, i%800+1, CAST(i%50*0.3333 AS money) FROM n;
