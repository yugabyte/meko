/* Exported by SSMS "Generate Scripts" -- database [Subscriptions] */
USE [Subscriptions]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE SCHEMA [subs]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [subs].[Plan](
	[PlanID] [int] IDENTITY(1,1) NOT NULL,
	[Name] [nvarchar](50) NOT NULL,
	[MonthlyPrice] [decimal](8, 2) NOT NULL,
	[Active] [bit] NOT NULL,
 CONSTRAINT [PK_Plan] PRIMARY KEY CLUSTERED
(
	[PlanID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [subs].[Subscription](
	[SubscriptionID] [int] IDENTITY(1,1) NOT NULL,
	[PlanID] [int] NOT NULL,
	[CustomerRef] [varchar](20) NOT NULL,
	[StartedOn] [date] NOT NULL,
	[RenewsOn] [date] NOT NULL,
 CONSTRAINT [PK_Subscription] PRIMARY KEY CLUSTERED
(
	[SubscriptionID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
ALTER TABLE [subs].[Plan] ADD  CONSTRAINT [DF_Plan_Active]  DEFAULT ((1)) FOR [Active]
GO
ALTER TABLE [subs].[Subscription]  WITH CHECK ADD  CONSTRAINT [FK_Subscription_Plan] FOREIGN KEY([PlanID])
REFERENCES [subs].[Plan] ([PlanID])
GO
ALTER TABLE [subs].[Subscription] CHECK CONSTRAINT [FK_Subscription_Plan]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [subs].[vRenewalsThisMonth]
AS
SELECT s.SubscriptionID, s.CustomerRef, s.RenewsOn
FROM subs.Subscription AS s
WHERE s.RenewsOn <= EOMONTH(GETDATE())
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE FUNCTION [subs].[fn_RenewalsDue]
(
	@AsOf date
)
RETURNS @due TABLE
(
	[SubscriptionID] int NOT NULL,
	[CustomerRef] varchar(20) NOT NULL,
	[Amount] decimal(8, 2) NOT NULL
)
AS
BEGIN
	INSERT INTO @due (SubscriptionID, CustomerRef, Amount)
	SELECT s.SubscriptionID, s.CustomerRef, p.MonthlyPrice
	FROM subs.Subscription AS s
	INNER JOIN subs.[Plan] AS p ON p.PlanID = s.PlanID
	WHERE p.Active = 1 AND s.RenewsOn <= EOMONTH(@AsOf);
	RETURN;
END
GO
