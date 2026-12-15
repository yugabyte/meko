-- Deterministic seed for OrdersCore (datetimeoffset values span five UTC offsets).
SET NOCOUNT ON;
DECLARE @n int = 150;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT sales.Customer(ExternalRef, Name, CountryCode, CreatedAt) SELECT LOWER(CONVERT(varchar(36), CAST(HASHBYTES('MD5', CONCAT('cust-', i)) AS uniqueidentifier))), CONCAT(N'Customer ', i, CASE WHEN i%13=0 THEN N' GmbH & Co. KG' ELSE N'' END), CHOOSE(i%4+1,'US','IN','DE','NZ'), TODATETIMEOFFSET(DATEADD(minute, i*37, CAST('2023-01-01T08:00:00.1234567' AS datetime2)), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')) FROM n;
SET @n = 40;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT sales.CustomerStaging(ExternalRef, Name, CountryCode) SELECT LOWER(CONVERT(varchar(36), CAST(HASHBYTES('MD5', CONCAT('cust-', i*5)) AS uniqueidentifier))), CONCAT(N'Staged ', i), 'US' FROM n;
SET @n = 600;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT sales.[Order](CustomerID, OrderedAt, Status, TotalAmount) SELECT i%150+1, TODATETIMEOFFSET(DATEADD(minute, i*53, '2024-01-01T00:00:00'), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')), CHOOSE(i%4+1,'NEW','PAID','SHIPPED','CANCELLED'), (i%97)*10.25 FROM n;
SET @n = 1800;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT sales.OrderLine(OrderID, [LineNo], SKU, Quantity, UnitPrice) SELECT (i-1)/3+1, (i-1)%3+1, CONCAT('SKU-', 10000+i%120), i%5+1, (i%40)*1.25+0.99 FROM n;
