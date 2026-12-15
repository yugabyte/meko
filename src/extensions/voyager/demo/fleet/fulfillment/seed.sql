-- Deterministic seed for Fulfillment (datetimeoffset values span five UTC offsets).
SET NOCOUNT ON;
DECLARE @n int = 12;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT fulfil.Warehouse(Code, Name, OpenedAt) SELECT CONCAT('WH-', 100+i), CONCAT(N'Warehouse ', i, CASE WHEN i%5=0 THEN N' Süd' ELSE N'' END), TODATETIMEOFFSET(DATEADD(day, i*41, CAST('2019-03-01T06:30:00.7654321' AS datetime2)), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')) FROM n;
SET @n = 6;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT fulfil.WarehouseStaging(Code, Name) SELECT CONCAT('WH-', 108+i), CONCAT(N'Staged warehouse ', i) FROM n;
SET @n = 900;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT fulfil.Shipment(WarehouseID, ShippedAt, Status, WeightKg) SELECT i%12+1, TODATETIMEOFFSET(DATEADD(minute, i*71, CAST('2024-02-01T00:00:00.1000000' AS datetime2)), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')), CHOOSE(i%4+1,'PENDING','PACKED','SHIPPED','CANCELLED'), (i%250)*0.75+0.5 FROM n;
