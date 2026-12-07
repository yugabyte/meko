-- Deterministic seed for Shipping (mixed-case emails under a case-insensitive unique constraint).
SET NOCOUNT ON;
DECLARE @n int = 25;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Carrier(Name, ContactEmail, IsActive) SELECT CONCAT(N'Carrier ', i), CASE WHEN i%2=0 THEN CONCAT(N'Ops', i, N'@Carrier.EXAMPLE') ELSE CONCAT(N'ops', i, N'@carrier.example') END, CASE WHEN i=25 THEN 0 ELSE 1 END FROM n;
SET @n = 10;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.CarrierStaging(Name, ContactEmail) SELECT CONCAT(N'Carrier ', i*3), CONCAT(N'OPS', i*3, N'@carrier.example') FROM n;
SET @n = 900;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Shipment(CarrierID, TrackingNo, ShippedAt, DeliveredAt, WeightKg) SELECT i%25+1, CONCAT('TRK', 9000000+i), TODATETIMEOFFSET(DATEADD(minute, i*47, '2024-03-01T06:00:00'), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')), CASE WHEN i%5=0 THEN NULL ELSE TODATETIMEOFFSET(DATEADD(minute, i*47+2880, '2024-03-01T06:00:00'), CHOOSE(i%5+1,'+05:30','-08:00','+00:00','+14:00','-03:45')) END, (i%80)*0.25+0.125 FROM n;
