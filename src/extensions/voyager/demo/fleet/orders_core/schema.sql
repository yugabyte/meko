/* Exported by SSMS "Generate Scripts" -- database [OrdersCore] */
USE [OrdersCore]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE SCHEMA [sales]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [sales].[Customer](
	[CustomerID] [int] IDENTITY(1,1) NOT NULL,
	[ExternalRef] [varchar](36) NOT NULL,
	[Name] [nvarchar](200) NOT NULL,
	[CountryCode] [char](2) NOT NULL,
	[CreatedAt] [datetimeoffset](7) NOT NULL,
 CONSTRAINT [PK_Customer] PRIMARY KEY CLUSTERED
(
	[CustomerID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY],
 CONSTRAINT [UQ_Customer_ExternalRef] UNIQUE NONCLUSTERED
(
	[ExternalRef] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [sales].[Order](
	[OrderID] [bigint] IDENTITY(1,1) NOT NULL,
	[CustomerID] [int] NOT NULL,
	[OrderedAt] [datetimeoffset](7) NOT NULL,
	[Status] [varchar](20) NOT NULL,
	[TotalAmount] [decimal](14, 2) NOT NULL,
 CONSTRAINT [PK_Order] PRIMARY KEY CLUSTERED
(
	[OrderID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [sales].[OrderLine](
	[OrderID] [bigint] NOT NULL,
	[LineNo] [smallint] NOT NULL,
	[SKU] [varchar](40) NOT NULL,
	[Quantity] [int] NOT NULL,
	[UnitPrice] [decimal](12, 2) NOT NULL,
 CONSTRAINT [PK_OrderLine] PRIMARY KEY CLUSTERED
(
	[OrderID] ASC,
	[LineNo] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [sales].[CustomerStaging](
	[ExternalRef] [varchar](36) NOT NULL,
	[Name] [nvarchar](200) NOT NULL,
	[CountryCode] [char](2) NOT NULL
) ON [PRIMARY]
GO
ALTER TABLE [sales].[Customer] ADD  CONSTRAINT [DF_Customer_CreatedAt]  DEFAULT (sysdatetimeoffset()) FOR [CreatedAt]
GO
ALTER TABLE [sales].[Order] ADD  CONSTRAINT [DF_Order_OrderedAt]  DEFAULT (sysdatetimeoffset()) FOR [OrderedAt]
GO
ALTER TABLE [sales].[Order] ADD  CONSTRAINT [DF_Order_Status]  DEFAULT ('NEW') FOR [Status]
GO
ALTER TABLE [sales].[Order]  WITH CHECK ADD  CONSTRAINT [FK_Order_Customer] FOREIGN KEY([CustomerID])
REFERENCES [sales].[Customer] ([CustomerID])
GO
ALTER TABLE [sales].[OrderLine]  WITH CHECK ADD  CONSTRAINT [FK_OrderLine_Order] FOREIGN KEY([OrderID])
REFERENCES [sales].[Order] ([OrderID])
ON DELETE CASCADE
GO
ALTER TABLE [sales].[OrderLine]  WITH CHECK ADD  CONSTRAINT [CK_OrderLine_Quantity] CHECK  (([Quantity]>(0)))
GO
CREATE NONCLUSTERED INDEX [IX_Order_Customer] ON [sales].[Order]
(
	[CustomerID] ASC,
	[OrderedAt] DESC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, SORT_IN_TEMPDB = OFF, DROP_EXISTING = OFF, ONLINE = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE FUNCTION [sales].[fn_OrdersForCustomer]
(
	@CustomerID int
)
RETURNS TABLE
AS
RETURN
(
	SELECT o.OrderID, o.OrderedAt, o.Status, o.TotalAmount
	FROM sales.[Order] AS o
	WHERE o.CustomerID = @CustomerID
)
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [sales].[vOpenOrders]
AS
SELECT o.OrderID, o.CustomerID, o.OrderedAt, o.Status, o.TotalAmount,
	DATEADD(day, 30, o.OrderedAt) AS PaymentDue,
	EOMONTH(o.OrderedAt) AS BillingMonthEnd
FROM sales.[Order] AS o
WHERE o.Status IN ('NEW', 'PICKING')
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [sales].[usp_UpsertCustomers]
	@Upserted int OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	BEGIN TRY
		MERGE sales.Customer AS tgt
		USING sales.CustomerStaging AS src
			ON tgt.ExternalRef = src.ExternalRef
		WHEN MATCHED AND (tgt.Name <> src.Name OR tgt.CountryCode <> src.CountryCode) THEN
			UPDATE SET tgt.Name = src.Name, tgt.CountryCode = src.CountryCode
		WHEN NOT MATCHED BY TARGET THEN
			INSERT (ExternalRef, Name, CountryCode, CreatedAt)
			VALUES (src.ExternalRef, src.Name, src.CountryCode, SYSDATETIMEOFFSET());
		SET @Upserted = @@ROWCOUNT;
		DELETE FROM sales.CustomerStaging;
	END TRY
	BEGIN CATCH
		SET @Upserted = -1;
		THROW;
	END CATCH
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TRIGGER [sales].[trg_vOpenOrders_Cancel]
ON [sales].[vOpenOrders]
INSTEAD OF DELETE
AS
BEGIN
	SET NOCOUNT ON;
	UPDATE o
	SET o.Status = 'CANCELLED'
	FROM sales.[Order] AS o
	INNER JOIN deleted AS d ON d.OrderID = o.OrderID;
END
GO
