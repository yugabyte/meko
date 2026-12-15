/* Exported by SSMS "Generate Scripts" -- database [Inventory] */
USE [Inventory]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Warehouse](
	[WarehouseID] [smallint] IDENTITY(1,1) NOT NULL,
	[Code] [char](4) NOT NULL,
	[Name] [nvarchar](80) NOT NULL,
	[IsActive] [bit] NOT NULL,
 CONSTRAINT [PK_Warehouse] PRIMARY KEY CLUSTERED
(
	[WarehouseID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Product](
	[ProductID] [uniqueidentifier] NOT NULL,
	[SKU] [varchar](40) NOT NULL,
	[Name] [nvarchar](200) NOT NULL,
	[Description] [nvarchar](max) NULL,
	[UnitCost] [money] NOT NULL,
	[ListPrice] [money] NOT NULL,
	[WeightKg] [decimal](9, 3) NULL,
	[Thumbnail] [varbinary](max) NULL,
	[Discontinued] [bit] NOT NULL,
	[CreatedAt] [datetime2](7) NOT NULL,
 CONSTRAINT [PK_Product] PRIMARY KEY CLUSTERED
(
	[ProductID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY],
 CONSTRAINT [UQ_Product_SKU] UNIQUE NONCLUSTERED
(
	[SKU] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY] TEXTIMAGE_ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[StockLevel](
	[WarehouseID] [smallint] NOT NULL,
	[ProductID] [uniqueidentifier] NOT NULL,
	[OnHand] [int] NOT NULL,
	[Reserved] [int] NOT NULL,
	[Available]  AS ([OnHand]-[Reserved]),
	[ReorderPoint] [tinyint] NOT NULL,
	[UpdatedAt] [datetime2](7) NOT NULL,
 CONSTRAINT [PK_StockLevel] PRIMARY KEY CLUSTERED
(
	[WarehouseID] ASC,
	[ProductID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[StockMovement](
	[MovementID] [bigint] IDENTITY(1,1) NOT NULL,
	[WarehouseID] [smallint] NOT NULL,
	[ProductID] [uniqueidentifier] NOT NULL,
	[Quantity] [int] NOT NULL,
	[UnitCost] [smallmoney] NOT NULL,
	[MovedAt] [datetime2](7) NOT NULL,
	[Note] [nvarchar](400) NULL,
 CONSTRAINT [PK_StockMovement] PRIMARY KEY CLUSTERED
(
	[MovementID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
ALTER TABLE [dbo].[Warehouse] ADD  CONSTRAINT [DF_Warehouse_IsActive]  DEFAULT ((1)) FOR [IsActive]
GO
ALTER TABLE [dbo].[Product] ADD  CONSTRAINT [DF_Product_ProductID]  DEFAULT (newid()) FOR [ProductID]
GO
ALTER TABLE [dbo].[Product] ADD  CONSTRAINT [DF_Product_Discontinued]  DEFAULT ((0)) FOR [Discontinued]
GO
ALTER TABLE [dbo].[Product] ADD  CONSTRAINT [DF_Product_CreatedAt]  DEFAULT (sysdatetime()) FOR [CreatedAt]
GO
ALTER TABLE [dbo].[StockLevel] ADD  CONSTRAINT [DF_StockLevel_Reserved]  DEFAULT ((0)) FOR [Reserved]
GO
ALTER TABLE [dbo].[StockLevel] ADD  CONSTRAINT [DF_StockLevel_UpdatedAt]  DEFAULT (sysdatetime()) FOR [UpdatedAt]
GO
ALTER TABLE [dbo].[StockMovement] ADD  CONSTRAINT [DF_StockMovement_MovedAt]  DEFAULT (sysdatetime()) FOR [MovedAt]
GO
ALTER TABLE [dbo].[StockLevel]  WITH CHECK ADD  CONSTRAINT [FK_StockLevel_Warehouse] FOREIGN KEY([WarehouseID])
REFERENCES [dbo].[Warehouse] ([WarehouseID])
GO
ALTER TABLE [dbo].[StockLevel]  WITH CHECK ADD  CONSTRAINT [FK_StockLevel_Product] FOREIGN KEY([ProductID])
REFERENCES [dbo].[Product] ([ProductID])
GO
ALTER TABLE [dbo].[StockMovement]  WITH CHECK ADD  CONSTRAINT [FK_StockMovement_Product] FOREIGN KEY([ProductID])
REFERENCES [dbo].[Product] ([ProductID])
GO
ALTER TABLE [dbo].[Product]  WITH CHECK ADD  CONSTRAINT [CK_Product_Price] CHECK  (([ListPrice]>=[UnitCost]))
GO
CREATE NONCLUSTERED INDEX [IX_Product_Active] ON [dbo].[Product]
(
	[Name] ASC
)
INCLUDE([ListPrice])
WHERE ([Discontinued]=(0))
WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, SORT_IN_TEMPDB = OFF, DROP_EXISTING = OFF, ONLINE = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
GO
CREATE NONCLUSTERED INDEX [IX_StockMovement_Product] ON [dbo].[StockMovement]
(
	[ProductID] ASC,
	[MovedAt] DESC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, SORT_IN_TEMPDB = OFF, DROP_EXISTING = OFF, ONLINE = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE FUNCTION [dbo].[fn_SkuPrefix]
(
	@SKU varchar(40)
)
RETURNS varchar(40)
AS
BEGIN
	DECLARE @pos int = CHARINDEX('-', @SKU);
	IF @pos = 0 OR LEN(ISNULL(@SKU, '')) = 0
		RETURN ISNULL(@SKU, '');
	RETURN LEFT(@SKU, @pos - 1);
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [dbo].[vLowStock]
AS
SELECT w.Code AS WarehouseCode, p.SKU, p.Name, s.OnHand, s.Reserved, s.ReorderPoint
FROM dbo.StockLevel AS s
INNER JOIN dbo.Warehouse AS w ON w.WarehouseID = s.WarehouseID
INNER JOIN dbo.Product AS p ON p.ProductID = s.ProductID
WHERE p.Discontinued = 0 AND (s.OnHand - s.Reserved) <= s.ReorderPoint
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_RecordMovement]
	@WarehouseID smallint,
	@ProductID uniqueidentifier,
	@Quantity int,
	@UnitCost smallmoney
AS
BEGIN
	SET NOCOUNT ON;
	INSERT INTO dbo.StockMovement (WarehouseID, ProductID, Quantity, UnitCost, MovedAt)
	VALUES (@WarehouseID, @ProductID, @Quantity, @UnitCost, SYSDATETIME());

	UPDATE dbo.StockLevel
	SET OnHand = OnHand + @Quantity, UpdatedAt = SYSDATETIME()
	WHERE WarehouseID = @WarehouseID AND ProductID = @ProductID;
END
GO
