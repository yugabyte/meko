/* Exported by SSMS "Generate Scripts" -- database [Shipping] */
USE [Shipping]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Carrier](
	[CarrierID] [int] IDENTITY(1,1) NOT NULL,
	[Name] [nvarchar](120) NOT NULL,
	[ContactEmail] [nvarchar](320) COLLATE SQL_Latin1_General_CP1_CI_AS NOT NULL,
	[IsActive] [bit] NOT NULL,
 CONSTRAINT [PK_Carrier] PRIMARY KEY CLUSTERED
(
	[CarrierID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY],
 CONSTRAINT [UQ_Carrier_ContactEmail] UNIQUE NONCLUSTERED
(
	[ContactEmail] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Shipment](
	[ShipmentID] [bigint] IDENTITY(1,1) NOT NULL,
	[CarrierID] [int] NOT NULL,
	[TrackingNo] [varchar](40) NOT NULL,
	[ShippedAt] [datetimeoffset](7) NOT NULL,
	[DeliveredAt] [datetimeoffset](7) NULL,
	[WeightKg] [decimal](9, 3) NOT NULL,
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
CREATE TABLE [dbo].[CarrierStaging](
	[Name] [nvarchar](120) NOT NULL,
	[ContactEmail] [nvarchar](320) COLLATE SQL_Latin1_General_CP1_CI_AS NOT NULL
) ON [PRIMARY]
GO
ALTER TABLE [dbo].[Carrier] ADD  CONSTRAINT [DF_Carrier_IsActive]  DEFAULT ((1)) FOR [IsActive]
GO
ALTER TABLE [dbo].[Shipment] ADD  CONSTRAINT [DF_Shipment_ShippedAt]  DEFAULT (sysdatetimeoffset()) FOR [ShippedAt]
GO
ALTER TABLE [dbo].[Shipment]  WITH CHECK ADD  CONSTRAINT [FK_Shipment_Carrier] FOREIGN KEY([CarrierID])
REFERENCES [dbo].[Carrier] ([CarrierID])
GO
CREATE NONCLUSTERED INDEX [IX_Shipment_Carrier] ON [dbo].[Shipment]
(
	[CarrierID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, SORT_IN_TEMPDB = OFF, DROP_EXISTING = OFF, ONLINE = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_SyncCarriers]
	@Changed int OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	BEGIN TRY
		MERGE dbo.Carrier AS tgt
		USING dbo.CarrierStaging AS src
			ON tgt.ContactEmail = src.ContactEmail
		WHEN MATCHED AND tgt.Name <> src.Name THEN
			UPDATE SET tgt.Name = src.Name
		WHEN NOT MATCHED BY TARGET THEN
			INSERT (Name, ContactEmail, IsActive) VALUES (src.Name, src.ContactEmail, 1);
		SET @Changed = @@ROWCOUNT;
		TRUNCATE TABLE dbo.CarrierStaging;
	END TRY
	BEGIN CATCH
		SET @Changed = -1;
		THROW;
	END CATCH
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [dbo].[vInTransit]
AS
SELECT s.ShipmentID, c.Name AS Carrier, s.TrackingNo, s.ShippedAt, s.WeightKg
FROM dbo.Shipment AS s
INNER JOIN dbo.Carrier AS c ON c.CarrierID = s.CarrierID
WHERE s.DeliveredAt IS NULL
GO
