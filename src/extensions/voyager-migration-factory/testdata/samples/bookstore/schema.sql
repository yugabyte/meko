/* Exported by SSMS "Generate Scripts" -- database [Bookstore] */
USE [Bookstore]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Author](
	[AuthorID] [int] IDENTITY(1,1) NOT NULL,
	[Name] [nvarchar](200) NOT NULL,
	[Country] [nvarchar](60) NULL,
	[CreatedAt] [datetime] NOT NULL,
 CONSTRAINT [PK_Author] PRIMARY KEY CLUSTERED
(
	[AuthorID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Book](
	[BookID] [int] IDENTITY(1,1) NOT NULL,
	[AuthorID] [int] NOT NULL,
	[ISBN] [varchar](13) NOT NULL,
	[Title] [nvarchar](300) NOT NULL,
	[Price] [decimal](10, 2) NOT NULL,
	[InPrint] [bit] NOT NULL,
	[PublishedOn] [date] NULL,
	[ModifiedAt] [datetime] NOT NULL,
 CONSTRAINT [PK_Book] PRIMARY KEY CLUSTERED
(
	[BookID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY],
 CONSTRAINT [UQ_Book_ISBN] UNIQUE NONCLUSTERED
(
	[ISBN] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Sale](
	[SaleID] [bigint] IDENTITY(1,1) NOT NULL,
	[BookID] [int] NOT NULL,
	[Quantity] [int] NOT NULL,
	[UnitPrice] [decimal](10, 2) NOT NULL,
	[SoldAt] [datetime] NOT NULL,
 CONSTRAINT [PK_Sale] PRIMARY KEY CLUSTERED
(
	[SaleID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
ALTER TABLE [dbo].[Author] ADD  CONSTRAINT [DF_Author_CreatedAt]  DEFAULT (getdate()) FOR [CreatedAt]
GO
ALTER TABLE [dbo].[Book] ADD  CONSTRAINT [DF_Book_InPrint]  DEFAULT ((1)) FOR [InPrint]
GO
ALTER TABLE [dbo].[Book] ADD  CONSTRAINT [DF_Book_ModifiedAt]  DEFAULT (getdate()) FOR [ModifiedAt]
GO
ALTER TABLE [dbo].[Sale] ADD  CONSTRAINT [DF_Sale_SoldAt]  DEFAULT (getdate()) FOR [SoldAt]
GO
ALTER TABLE [dbo].[Book]  WITH CHECK ADD  CONSTRAINT [FK_Book_Author] FOREIGN KEY([AuthorID])
REFERENCES [dbo].[Author] ([AuthorID])
GO
ALTER TABLE [dbo].[Book] CHECK CONSTRAINT [FK_Book_Author]
GO
ALTER TABLE [dbo].[Sale]  WITH CHECK ADD  CONSTRAINT [FK_Sale_Book] FOREIGN KEY([BookID])
REFERENCES [dbo].[Book] ([BookID])
GO
ALTER TABLE [dbo].[Sale] CHECK CONSTRAINT [FK_Sale_Book]
GO
ALTER TABLE [dbo].[Book]  WITH CHECK ADD  CONSTRAINT [CK_Book_Price] CHECK  (([Price]>=(0)))
GO
ALTER TABLE [dbo].[Sale]  WITH CHECK ADD  CONSTRAINT [CK_Sale_Quantity] CHECK  (([Quantity]>(0)))
GO
CREATE NONCLUSTERED INDEX [IX_Sale_BookID] ON [dbo].[Sale]
(
	[BookID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, SORT_IN_TEMPDB = OFF, DROP_EXISTING = OFF, ONLINE = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [dbo].[vBookSales]
AS
SELECT b.BookID, b.Title, a.Name AS AuthorName, SUM(s.Quantity) AS CopiesSold, SUM(s.Quantity * s.UnitPrice) AS Revenue
FROM dbo.Book AS b
INNER JOIN dbo.Author AS a ON a.AuthorID = b.AuthorID
INNER JOIN dbo.Sale AS s ON s.BookID = b.BookID
GROUP BY b.BookID, b.Title, a.Name
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_GetBooksByAuthor]
	@AuthorID int
AS
BEGIN
	SET NOCOUNT ON;
	SELECT BookID, ISBN, Title, Price, PublishedOn
	FROM dbo.Book
	WHERE AuthorID = @AuthorID AND InPrint = 1
	ORDER BY Title;
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
/* Insert a book, or update its title, price and print status if the ISBN already exists. */
CREATE PROCEDURE [dbo].[usp_UpsertBook]
	@AuthorID int,
	@ISBN varchar(13),
	@Title nvarchar(300),
	@Price decimal(10, 2),
	@InPrint bit
AS
BEGIN
	SET NOCOUNT ON;
	MERGE dbo.Book AS target
	USING (SELECT @AuthorID AS AuthorID, @ISBN AS ISBN, @Title AS Title, @Price AS Price, @InPrint AS InPrint) AS source
	ON target.ISBN = source.ISBN
	WHEN MATCHED THEN
		UPDATE SET Title = source.Title, Price = source.Price, InPrint = source.InPrint, ModifiedAt = GETDATE()
	WHEN NOT MATCHED THEN
		INSERT (AuthorID, ISBN, Title, Price, InPrint, ModifiedAt)
		VALUES (source.AuthorID, source.ISBN, source.Title, source.Price, source.InPrint, GETDATE());
END
GO
