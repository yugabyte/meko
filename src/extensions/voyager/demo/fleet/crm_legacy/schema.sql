/* Exported by SSMS "Generate Scripts" -- database [CRMLegacy] */
USE [CRMLegacy]
GO
CREATE ASSEMBLY [CrmText]
FROM 0x4D5A90000300000004000000FFFF0000B800000000000000400000000000000000000000000000000000
WITH PERMISSION_SET = SAFE
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Organization](
	[OrgID] [int] IDENTITY(1,1) NOT NULL,
	[Name] [nvarchar](200) NOT NULL,
	[OrgNode] [hierarchyid] NOT NULL,
	[OrgLevel]  AS ([OrgNode].[GetLevel]()),
	[Profile] [xml] NULL,
 CONSTRAINT [PK_Organization] PRIMARY KEY CLUSTERED
(
	[OrgID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY] TEXTIMAGE_ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Contact](
	[ContactID] [int] IDENTITY(1,1) NOT NULL,
	[OrgID] [int] NOT NULL,
	[FullName] [nvarchar](200) NOT NULL,
	[Email] [nvarchar](320) NULL,
	[Phone] [varchar](30) NULL,
	[Notes] [ntext] NULL,
	[LastTouched] [smalldatetime] NULL,
 CONSTRAINT [PK_Contact] PRIMARY KEY CLUSTERED
(
	[ContactID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY] TEXTIMAGE_ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Activity](
	[ActivityID] [bigint] IDENTITY(1,1) NOT NULL,
	[ContactID] [int] NOT NULL,
	[Kind] [varchar](20) NOT NULL,
	[Payload] [xml] NULL,
	[OccurredAt] [datetime] NOT NULL,
 CONSTRAINT [PK_Activity] PRIMARY KEY CLUSTERED
(
	[ActivityID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY] TEXTIMAGE_ON [PRIMARY]
GO
ALTER TABLE [dbo].[Activity] ADD  CONSTRAINT [DF_Activity_OccurredAt]  DEFAULT (getdate()) FOR [OccurredAt]
GO
ALTER TABLE [dbo].[Contact]  WITH CHECK ADD  CONSTRAINT [FK_Contact_Organization] FOREIGN KEY([OrgID])
REFERENCES [dbo].[Organization] ([OrgID])
GO
ALTER TABLE [dbo].[Activity]  WITH CHECK ADD  CONSTRAINT [FK_Activity_Contact] FOREIGN KEY([ContactID])
REFERENCES [dbo].[Contact] ([ContactID])
GO
CREATE SYNONYM [dbo].[RemoteLeads] FOR [SALESLINK].[Marketing].[dbo].[Leads]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE FUNCTION [dbo].[fn_NormalizeName](@input [nvarchar](4000))
RETURNS [nvarchar](4000) WITH EXECUTE AS CALLER
AS
EXTERNAL NAME [CrmText].[CrmText.Functions].[NormalizeName]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [dbo].[vContactsWithBilling]
AS
SELECT c.ContactID, c.FullName, c.Email, b.AccountNumber, b.CreditLimit
FROM dbo.Contact AS c
LEFT JOIN Billing.dbo.Account AS b ON b.Holder = c.FullName
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_SearchContacts]
	@Column sysname,
	@Term nvarchar(200)
AS
BEGIN
	SET NOCOUNT ON;
	DECLARE @sql nvarchar(max) =
		N'SELECT ContactID, FullName, Email FROM dbo.Contact WHERE ' + QUOTENAME(@Column) + N' LIKE @p';
	EXEC sp_executesql @sql, N'@p nvarchar(210)', @p = N'%' + @Term + N'%';
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_ImportActivityXml]
	@ContactID int,
	@Doc xml
AS
BEGIN
	SET NOCOUNT ON;
	INSERT INTO dbo.Activity (ContactID, Kind, Payload, OccurredAt)
	SELECT @ContactID,
		x.a.value('@kind', 'varchar(20)'),
		x.a.query('.'),
		x.a.value('@at', 'datetime')
	FROM @Doc.nodes('/activities/activity') AS x(a);
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_OrgSubtree]
	@OrgID int
AS
BEGIN
	SET NOCOUNT ON;
	DECLARE @root hierarchyid;
	SELECT @root = OrgNode FROM dbo.Organization WHERE OrgID = @OrgID;
	SELECT o.OrgID, o.Name, o.OrgNode.ToString() AS Path, o.OrgLevel
	FROM dbo.Organization AS o
	WHERE o.OrgNode.IsDescendantOf(@root) = 1
	ORDER BY o.OrgNode;
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_PullRemoteLeads]
AS
BEGIN
	SET NOCOUNT ON;
	INSERT INTO dbo.Contact (OrgID, FullName, Email)
	SELECT 1, l.FullName, l.Email
	FROM [SALESLINK].[Marketing].[dbo].[Leads] AS l
	WHERE l.Email IS NOT NULL;
END
GO
