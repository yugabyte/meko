-- Deterministic seed for HRLite (demo data, generated for the Voyager Migration Factory demo).
SET NOCOUNT ON;
DECLARE @n int = 8;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Department(Name, CostCenter, CreatedAt) SELECT CONCAT(N'Dept ', i, CASE WHEN i=3 THEN N' – Zürich' ELSE N'' END), CASE WHEN i%3=0 THEN NULL ELSE CONCAT('CC-', 100+i) END, DATEADD(day, i, '2020-01-01T09:00:00') FROM n;
SET @n = 12;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Position(Title, Grade, MinSalary, MaxSalary) SELECT CONCAT(N'Position ', i), i%7+1, 30000+i*1000, 60000+i*2500.50 FROM n;
SET @n = 200;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.Employee(DepartmentID, FirstName, LastName, Email, HireDate, Salary, IsActive, ModifiedAt)
  SELECT i%8+1, CONCAT(N'First', i), CASE WHEN i%17=0 THEN N'Ñúñez' ELSE CONCAT(N'Last', i) END, CONCAT('emp', i, '@example.com'), DATEADD(day, i*3, '2015-03-01'), 35000+i*123.45, CASE WHEN i%9=0 THEN 0 ELSE 1 END, DATEADD(minute, i*91, '2024-01-01T00:00:00') FROM n;
SET @n = 200;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.EmployeePosition(EmployeeID, PositionID, StartDate, EndDate) SELECT i, i%12+1, DATEADD(day, i*3, '2015-03-01'), CASE WHEN i%4=0 THEN DATEADD(day, i*5, '2018-01-01') END FROM n;
SET @n = 500;
;WITH n AS (SELECT TOP (@n) ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS i FROM sys.all_objects a CROSS JOIN sys.all_objects b) INSERT dbo.TimeOff(EmployeeID, StartDate, Days, Reason, Approved, RequestedAt) SELECT i%200+1, DATEADD(day, i, '2023-01-01'), (i%10)/2.0+0.5, CASE WHEN i%3=0 THEN NULL ELSE CONCAT(N'Reason ', i) END, i%2, DATEADD(hour, i*5, '2022-12-01') FROM n;
