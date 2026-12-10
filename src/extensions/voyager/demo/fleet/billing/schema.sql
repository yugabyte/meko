/* Exported by SSMS "Generate Scripts" -- database [Billing] */
USE [Billing]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Account](
	[AccountID] [int] IDENTITY(1000,1) NOT NULL,
	[AccountNumber] [varchar](20) NOT NULL,
	[Holder] [nvarchar](200) NOT NULL,
	[Currency] [char](3) NOT NULL,
	[OpenedAt] [datetimeoffset](7) NOT NULL,
	[CreditLimit] [money] NOT NULL,
 CONSTRAINT [PK_Account] PRIMARY KEY CLUSTERED
(
	[AccountID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Invoice](
	[InvoiceID] [int] IDENTITY(1,1) NOT NULL,
	[AccountID] [int] NOT NULL,
	[IssuedAt] [datetimeoffset](7) NOT NULL,
	[DueDate] [date] NOT NULL,
	[Amount] [money] NOT NULL,
	[PaidAmount] [money] NOT NULL,
	[Status] [varchar](12) NOT NULL,
 CONSTRAINT [PK_Invoice] PRIMARY KEY CLUSTERED
(
	[InvoiceID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[Payment](
	[PaymentID] [int] IDENTITY(1,1) NOT NULL,
	[AccountID] [int] NOT NULL,
	[ReceivedAt] [datetimeoffset](7) NOT NULL,
	[Amount] [money] NOT NULL,
	[Reference] [varchar](64) NULL,
 CONSTRAINT [PK_Payment] PRIMARY KEY CLUSTERED
(
	[PaymentID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [dbo].[PaymentAllocation](
	[AllocationID] [int] IDENTITY(1,1) NOT NULL,
	[PaymentID] [int] NOT NULL,
	[InvoiceID] [int] NOT NULL,
	[Amount] [money] NOT NULL,
 CONSTRAINT [PK_PaymentAllocation] PRIMARY KEY CLUSTERED
(
	[AllocationID] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
ALTER TABLE [dbo].[Account] ADD  CONSTRAINT [DF_Account_OpenedAt]  DEFAULT (sysdatetimeoffset()) FOR [OpenedAt]
GO
ALTER TABLE [dbo].[Invoice] ADD  CONSTRAINT [DF_Invoice_PaidAmount]  DEFAULT ((0)) FOR [PaidAmount]
GO
ALTER TABLE [dbo].[Invoice] ADD  CONSTRAINT [DF_Invoice_Status]  DEFAULT ('OPEN') FOR [Status]
GO
ALTER TABLE [dbo].[Invoice]  WITH CHECK ADD  CONSTRAINT [FK_Invoice_Account] FOREIGN KEY([AccountID])
REFERENCES [dbo].[Account] ([AccountID])
GO
ALTER TABLE [dbo].[Payment]  WITH CHECK ADD  CONSTRAINT [FK_Payment_Account] FOREIGN KEY([AccountID])
REFERENCES [dbo].[Account] ([AccountID])
GO
ALTER TABLE [dbo].[PaymentAllocation]  WITH CHECK ADD  CONSTRAINT [FK_PaymentAllocation_Payment] FOREIGN KEY([PaymentID])
REFERENCES [dbo].[Payment] ([PaymentID])
GO
ALTER TABLE [dbo].[PaymentAllocation]  WITH CHECK ADD  CONSTRAINT [FK_PaymentAllocation_Invoice] FOREIGN KEY([InvoiceID])
REFERENCES [dbo].[Invoice] ([InvoiceID])
GO
CREATE NONCLUSTERED INDEX [IX_Invoice_Account_Due] ON [dbo].[Invoice]
(
	[AccountID] ASC,
	[DueDate] ASC
)
INCLUDE([Amount],[PaidAmount]) WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, SORT_IN_TEMPDB = OFF, DROP_EXISTING = OFF, ONLINE = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [dbo].[vTopDebtors]
AS
SELECT TOP (10) WITH TIES a.AccountID, a.AccountNumber, a.Holder,
	SUM(i.Amount - i.PaidAmount) AS Outstanding
FROM dbo.Account AS a
INNER JOIN dbo.Invoice AS i ON i.AccountID = a.AccountID
WHERE i.Status <> 'PAID'
GROUP BY a.AccountID, a.AccountNumber, a.Holder
ORDER BY SUM(i.Amount - i.PaidAmount) DESC
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [dbo].[usp_RecordPayment]
	@AccountID int,
	@Amount money,
	@Reference varchar(64),
	@PaymentID int OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	INSERT INTO dbo.Payment (AccountID, ReceivedAt, Amount, Reference)
	VALUES (@AccountID, SYSDATETIMEOFFSET(), @Amount, @Reference);
	SET @PaymentID = SCOPE_IDENTITY();
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
/* Allocates a payment to the oldest open invoices first (FIFO). */
CREATE PROCEDURE [dbo].[usp_AllocatePayment]
	@PaymentID int,
	@Unallocated money OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	DECLARE @AccountID int, @Remaining money;
	SELECT @AccountID = AccountID, @Remaining = Amount FROM dbo.Payment WHERE PaymentID = @PaymentID;

	CREATE TABLE #open (InvoiceID int PRIMARY KEY, Due money, DueDate date);
	INSERT INTO #open (InvoiceID, Due, DueDate)
	SELECT InvoiceID, Amount - PaidAmount, DueDate
	FROM dbo.Invoice
	WHERE AccountID = @AccountID AND Status <> 'PAID';

	DECLARE @InvoiceID int, @Due money, @Apply money;
	DECLARE inv_cursor CURSOR LOCAL FAST_FORWARD FOR
		SELECT InvoiceID, Due FROM #open ORDER BY DueDate, InvoiceID;
	OPEN inv_cursor;
	FETCH NEXT FROM inv_cursor INTO @InvoiceID, @Due;
	WHILE @@FETCH_STATUS = 0 AND @Remaining > 0
	BEGIN
		SET @Apply = CASE WHEN @Due <= @Remaining THEN @Due ELSE @Remaining END;
		INSERT INTO dbo.PaymentAllocation (PaymentID, InvoiceID, Amount) VALUES (@PaymentID, @InvoiceID, @Apply);
		UPDATE dbo.Invoice
		SET PaidAmount = PaidAmount + @Apply,
			Status = CASE WHEN PaidAmount + @Apply >= Amount THEN 'PAID' ELSE 'PARTIAL' END
		WHERE InvoiceID = @InvoiceID;
		SET @Remaining = @Remaining - @Apply;
		FETCH NEXT FROM inv_cursor INTO @InvoiceID, @Due;
	END
	CLOSE inv_cursor;
	DEALLOCATE inv_cursor;
	DROP TABLE #open;
	SET @Unallocated = @Remaining;
END
GO
