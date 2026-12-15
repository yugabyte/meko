/* Exported by SSMS "Generate Scripts" -- database [BillingEU] */
USE [BillingEU]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Customer](
	[CustomerNo] [int] IDENTITY(1,1) NOT NULL,
	[LegalName] [nvarchar](250) NOT NULL,
	[VatNumber] [varchar](20) NULL,
	[CreatedOn] [datetimeoffset](7) NOT NULL,
	[Attributes] [sql_variant] NULL,
 CONSTRAINT [PK_Customer] PRIMARY KEY CLUSTERED
(
	[CustomerNo] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Bill](
	[BillNo] [int] IDENTITY(1,1) NOT NULL,
	[CustomerNo] [int] NOT NULL,
	[BilledOn] [datetimeoffset](7) NOT NULL,
	[PayBy] [date] NOT NULL,
	[GrossEur] [money] NOT NULL,
	[SettledEur] [money] NOT NULL,
	[State] [varchar](12) NOT NULL,
 CONSTRAINT [PK_Bill] PRIMARY KEY CLUSTERED
(
	[BillNo] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Receipt](
	[ReceiptNo] [int] IDENTITY(1,1) NOT NULL,
	[CustomerNo] [int] NOT NULL,
	[ReceivedOn] [datetimeoffset](7) NOT NULL,
	[AmountEur] [money] NOT NULL,
 CONSTRAINT [PK_Receipt] PRIMARY KEY CLUSTERED
(
	[ReceiptNo] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Settlement](
	[SettlementNo] [int] IDENTITY(1,1) NOT NULL,
	[ReceiptNo] [int] NOT NULL,
	[BillNo] [int] NOT NULL,
	[AmountEur] [money] NOT NULL,
 CONSTRAINT [PK_Settlement] PRIMARY KEY CLUSTERED
(
	[SettlementNo] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
ALTER TABLE [dbo].[Customer] ADD  CONSTRAINT [DF_Customer_CreatedOn]  DEFAULT (sysdatetimeoffset()) FOR [CreatedOn]
GO
ALTER TABLE [dbo].[Bill] ADD  CONSTRAINT [DF_Bill_SettledEur]  DEFAULT ((0)) FOR [SettledEur]
GO
ALTER TABLE [dbo].[Bill] ADD  CONSTRAINT [DF_Bill_State]  DEFAULT ('OPEN') FOR [State]
GO
ALTER TABLE [dbo].[Bill]  WITH CHECK ADD  CONSTRAINT [FK_Bill_Customer] FOREIGN KEY([CustomerNo])
REFERENCES [dbo].[Customer] ([CustomerNo])
GO
ALTER TABLE [dbo].[Receipt]  WITH CHECK ADD  CONSTRAINT [FK_Receipt_Customer] FOREIGN KEY([CustomerNo])
REFERENCES [dbo].[Customer] ([CustomerNo])
GO
ALTER TABLE [dbo].[Settlement]  WITH CHECK ADD  CONSTRAINT [FK_Settlement_Receipt] FOREIGN KEY([ReceiptNo])
REFERENCES [dbo].[Receipt] ([ReceiptNo])
GO
ALTER TABLE [dbo].[Settlement]  WITH CHECK ADD  CONSTRAINT [FK_Settlement_Bill] FOREIGN KEY([BillNo])
REFERENCES [dbo].[Bill] ([BillNo])
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
/* Settles a receipt against the customer's bills, earliest pay-by date first. */
CREATE PROCEDURE [dbo].[usp_SettleReceipt]
	@ReceiptNo int,
	@Leftover money OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	DECLARE @CustomerNo int, @Left money;
	SELECT @CustomerNo = CustomerNo, @Left = AmountEur FROM dbo.Receipt WHERE ReceiptNo = @ReceiptNo;

	CREATE TABLE #bills (BillNo int PRIMARY KEY, Owed money, PayBy date);
	INSERT INTO #bills (BillNo, Owed, PayBy)
	SELECT BillNo, GrossEur - SettledEur, PayBy
	FROM dbo.Bill
	WHERE CustomerNo = @CustomerNo AND State <> 'SETTLED';

	DECLARE @BillNo int, @Owed money, @Take money;
	DECLARE bill_cur CURSOR LOCAL FAST_FORWARD FOR
		SELECT BillNo, Owed FROM #bills ORDER BY PayBy, BillNo;
	OPEN bill_cur;
	FETCH NEXT FROM bill_cur INTO @BillNo, @Owed;
	WHILE @@FETCH_STATUS = 0 AND @Left > 0
	BEGIN
		SET @Take = CASE WHEN @Owed <= @Left THEN @Owed ELSE @Left END;
		INSERT INTO dbo.Settlement (ReceiptNo, BillNo, AmountEur) VALUES (@ReceiptNo, @BillNo, @Take);
		UPDATE dbo.Bill
		SET SettledEur = SettledEur + @Take,
			State = CASE WHEN SettledEur + @Take >= GrossEur THEN 'SETTLED' ELSE 'PART' END
		WHERE BillNo = @BillNo;
		SET @Left = @Left - @Take;
		FETCH NEXT FROM bill_cur INTO @BillNo, @Owed;
	END
	CLOSE bill_cur;
	DEALLOCATE bill_cur;
	DROP TABLE #bills;
	SET @Leftover = @Left;
END
GO
