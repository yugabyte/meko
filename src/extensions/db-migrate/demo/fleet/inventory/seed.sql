-- Deterministic seed for Inventory.
SET NOCOUNT ON;
DECLARE @n int = 6;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Warehouse(Code, Name, IsActive) SELECT CONCAT('W', RIGHT('000'+CAST(i AS varchar), 3)), CONCAT(N'Warehouse ', i), CASE WHEN i=6 THEN 0 ELSE 1 END FROM n;
SET @n = 120;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Product(ProductID, SKU, Name, Description, UnitCost, ListPrice, WeightKg, Thumbnail, Discontinued, CreatedAt)
  SELECT CAST(HASHBYTES('MD5', CONCAT('product-', i)) AS uniqueidentifier), CONCAT('SKU-', 10000+i), CONCAT(N'Product ', i), CASE WHEN i%4=0 THEN NULL ELSE REPLICATE(N'desc ', i%20+1) END,
    CAST(i*1.2345 AS money), CAST(i*1.2345 + 5.6789 AS money), CASE WHEN i%5=0 THEN NULL ELSE i*0.125 END,
    CASE WHEN i%6=0 THEN HASHBYTES('SHA2_256', CONCAT('img', i)) END, CASE WHEN i%11=0 THEN 1 ELSE 0 END, DATEADD(second, i*7919, CAST('2023-05-01T10:00:00.1234567' AS datetime2)) FROM n;
SET @n = 360;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.StockLevel(WarehouseID, ProductID, OnHand, Reserved, ReorderPoint, UpdatedAt)
  SELECT (i-1)/120+1, CAST(HASHBYTES('MD5', CONCAT('product-', (i-1)%120+1)) AS uniqueidentifier), i*3%500, i%7, i%250, DATEADD(minute, i, '2024-02-01T00:00:00') FROM n;
SET @n = 1000;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.StockMovement(WarehouseID, ProductID, Quantity, UnitCost, MovedAt, Note)
  SELECT i%6+1, CAST(HASHBYTES('MD5', CONCAT('product-', i%120+1)) AS uniqueidentifier), CASE WHEN i%3=0 THEN -(i%40) ELSE i%40+1 END, CAST(i%500*0.0123 AS smallmoney), DATEADD(second, i*311, CAST('2024-01-01T00:00:00.0000001' AS datetime2)), CASE WHEN i%2=0 THEN NULL ELSE CONCAT(N'move ', i) END FROM n;
