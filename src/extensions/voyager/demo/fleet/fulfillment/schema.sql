/* Exported by SSMS "Generate Scripts" -- database [Fulfillment] */
USE [Fulfillment]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE SCHEMA [fulfil]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [fulfil].[Warehouse](
	[WarehouseID] [int] IDENTITY(1,1) NOT NULL,
	[Code] [varchar](10) NOT NULL,
	[Name] [varchar](100) NOT NULL,
	[OpenedAt] [datetimeoffset](7) NOT NULL,
 CONSTRAINT [PK_Warehouse] PRIMARY KEY CLUSTERED
(
	[WarehouseID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY],
 CONSTRAINT [UQ_Warehouse_Code] UNIQUE NONCLUSTERED
(
	[Code] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [fulfil].[Shipment](
	[ShipmentID] [int] IDENTITY(1,1) NOT NULL,
	[WarehouseID] [int] NOT NULL,
	[ShippedAt] [datetimeoffset](7) NOT NULL,
	[Status] [varchar](20) NOT NULL,
	[WeightKg] [decimal](10, 2) NOT NULL,
 CONSTRAINT [PK_Shipment] PRIMARY KEY CLUSTERED
(
	[ShipmentID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [fulfil].[WarehouseStaging](
	[Code] [varchar](10) NOT NULL,
	[Name] [varchar](100) NOT NULL
) ON [PRIMARY]
GO
ALTER TABLE [fulfil].[Warehouse] ADD  CONSTRAINT [DF_Warehouse_OpenedAt]  DEFAULT (sysdatetimeoffset()) FOR [OpenedAt]
GO
ALTER TABLE [fulfil].[Shipment] ADD  CONSTRAINT [DF_Shipment_ShippedAt]  DEFAULT (sysdatetimeoffset()) FOR [ShippedAt]
GO
ALTER TABLE [fulfil].[Shipment] ADD  CONSTRAINT [DF_Shipment_Status]  DEFAULT ('PENDING') FOR [Status]
GO
ALTER TABLE [fulfil].[Shipment]  WITH CHECK ADD  CONSTRAINT [FK_Shipment_Warehouse] FOREIGN KEY([WarehouseID])
REFERENCES [fulfil].[Warehouse] ([WarehouseID])
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [fulfil].[vPendingShipments]
AS
SELECT s.ShipmentID, s.WarehouseID, s.ShippedAt, s.Status, s.WeightKg,
	EOMONTH(s.ShippedAt) AS InvoiceMonthEnd
FROM fulfil.Shipment AS s
WHERE s.Status IN ('PENDING', 'PACKED')
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [fulfil].[usp_UpsertWarehouses]
	@Upserted int OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	BEGIN TRY
		MERGE fulfil.Warehouse AS tgt
		USING fulfil.WarehouseStaging AS src
			ON tgt.Code = src.Code
		WHEN MATCHED AND tgt.Name <> src.Name THEN
			UPDATE SET tgt.Name = src.Name
		WHEN NOT MATCHED BY TARGET THEN
			INSERT (Code, Name, OpenedAt)
			VALUES (src.Code, src.Name, SYSDATETIMEOFFSET());
		SET @Upserted = @@ROWCOUNT;
		DELETE FROM fulfil.WarehouseStaging;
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
CREATE TRIGGER [fulfil].[trg_vPendingShipments_Cancel]
ON [fulfil].[vPendingShipments]
INSTEAD OF DELETE
AS
BEGIN
	SET NOCOUNT ON;
	UPDATE s
	SET s.Status = 'CANCELLED'
	FROM fulfil.Shipment AS s
	INNER JOIN deleted AS d ON d.ShipmentID = s.ShipmentID;
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE FUNCTION [fulfil].[fn_WarehouseLoad]
(
	@AsOf datetimeoffset(7)
)
RETURNS @load TABLE ([WarehouseID] int NOT NULL, [Shipments] int NOT NULL, [WeightKg] decimal(12, 2) NOT NULL)
AS
BEGIN
	INSERT INTO @load (WarehouseID, Shipments, WeightKg)
	SELECT s.WarehouseID, COUNT(*), SUM(s.WeightKg)
	FROM fulfil.Shipment AS s
	WHERE s.Status IN ('PENDING', 'PACKED') AND s.ShippedAt <= EOMONTH(@AsOf)
	GROUP BY s.WarehouseID;
	RETURN;
END
GO
