/* Exported by SSMS "Generate Scripts" -- database [ContosoAnalytics] */
USE [ContosoAnalytics]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE SCHEMA [rpt]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [rpt].[Store](
	[store_id] [int] IDENTITY(1,1) NOT NULL,
	[store_code] [varchar](12) NOT NULL,
	[region] [nvarchar](60) NOT NULL,
	[opened_on] [date] NOT NULL,
 CONSTRAINT [pk_store] PRIMARY KEY CLUSTERED
(
	[store_id] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [rpt].[DailySales](
	[store_id] [int] NOT NULL,
	[sales_date] [date] NOT NULL,
	[gross] [decimal](14, 2) NOT NULL,
	[txn_count] [int] NOT NULL,
	[loaded_at] [datetimeoffset](7) NOT NULL,
 CONSTRAINT [pk_daily_sales] PRIMARY KEY CLUSTERED
(
	[store_id] ASC,
	[sales_date] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [rpt].[DailySalesLanding](
	[store_code] [varchar](12) NOT NULL,
	[sales_date] [date] NOT NULL,
	[gross] [decimal](14, 2) NOT NULL,
	[txn_count] [int] NOT NULL
) ON [PRIMARY]
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE TABLE [rpt].[Rebate](
	[rebate_id] [int] IDENTITY(1,1) NOT NULL,
	[store_id] [int] NOT NULL,
	[earned_on] [date] NOT NULL,
	[amount] [decimal](12, 2) NOT NULL,
	[claimed] [decimal](12, 2) NOT NULL,
 CONSTRAINT [pk_rebate] PRIMARY KEY CLUSTERED
(
	[rebate_id] ASC
)WITH (PAD_INDEX = OFF, STATISTICS_NORECOMPUTE = OFF, IGNORE_DUP_KEY = OFF, ALLOW_ROW_LOCKS = ON, ALLOW_PAGE_LOCKS = ON) ON [PRIMARY]
) ON [PRIMARY]
GO
ALTER TABLE [rpt].[DailySales] ADD  CONSTRAINT [df_daily_sales_loaded_at]  DEFAULT (sysdatetimeoffset()) FOR [loaded_at]
GO
ALTER TABLE [rpt].[Rebate] ADD  CONSTRAINT [df_rebate_claimed]  DEFAULT ((0)) FOR [claimed]
GO
ALTER TABLE [rpt].[DailySales]  WITH CHECK ADD  CONSTRAINT [fk_daily_sales_store] FOREIGN KEY([store_id])
REFERENCES [rpt].[Store] ([store_id])
GO
ALTER TABLE [rpt].[Rebate]  WITH CHECK ADD  CONSTRAINT [fk_rebate_store] FOREIGN KEY([store_id])
REFERENCES [rpt].[Store] ([store_id])
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE VIEW [rpt].[v_region_trend]
AS
SELECT s.region, d.sales_date,
	SUM(d.gross) AS gross,
	AVG(SUM(d.gross)) OVER (PARTITION BY s.region ORDER BY d.sales_date ROWS BETWEEN 6 PRECEDING AND CURRENT ROW) AS gross_7d_avg,
	STRING_AGG(s.store_code, ',') AS stores
FROM rpt.DailySales AS d
INNER JOIN rpt.Store AS s ON s.store_id = d.store_id
GROUP BY s.region, d.sales_date
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [rpt].[load_daily_sales]
	@rows_loaded int OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	BEGIN TRY
		MERGE rpt.DailySales AS t
		USING (SELECT st.store_id, l.sales_date, l.gross, l.txn_count
		       FROM rpt.DailySalesLanding AS l
		       INNER JOIN rpt.Store AS st ON st.store_code = l.store_code) AS s
			ON t.store_id = s.store_id AND t.sales_date = s.sales_date
		WHEN MATCHED THEN
			UPDATE SET t.gross = s.gross, t.txn_count = s.txn_count, t.loaded_at = SYSDATETIMEOFFSET()
		WHEN NOT MATCHED BY TARGET THEN
			INSERT (store_id, sales_date, gross, txn_count, loaded_at)
			VALUES (s.store_id, s.sales_date, s.gross, s.txn_count, SYSDATETIMEOFFSET());
		SET @rows_loaded = @@ROWCOUNT;
		DELETE FROM rpt.DailySalesLanding;
	END TRY
	BEGIN CATCH
		SET @rows_loaded = -1;
		THROW;
	END CATCH
END
GO
SET ANSI_NULLS ON
GO
SET QUOTED_IDENTIFIER ON
GO
CREATE PROCEDURE [rpt].[claim_rebates]
	@store_id int,
	@budget decimal(12, 2),
	@unspent decimal(12, 2) OUTPUT
AS
BEGIN
	SET NOCOUNT ON;
	DECLARE @left decimal(12, 2) = @budget;
	CREATE TABLE #open_rebates (rebate_id int PRIMARY KEY, open_amount decimal(12, 2), earned_on date);
	INSERT INTO #open_rebates (rebate_id, open_amount, earned_on)
	SELECT rebate_id, amount - claimed, earned_on FROM rpt.Rebate
	WHERE store_id = @store_id AND claimed < amount;

	DECLARE @rid int, @open decimal(12, 2), @take decimal(12, 2);
	DECLARE c CURSOR LOCAL FAST_FORWARD FOR
		SELECT rebate_id, open_amount FROM #open_rebates ORDER BY earned_on, rebate_id;
	OPEN c;
	FETCH NEXT FROM c INTO @rid, @open;
	WHILE @@FETCH_STATUS = 0 AND @left > 0
	BEGIN
		SET @take = CASE WHEN @open <= @left THEN @open ELSE @left END;
		UPDATE rpt.Rebate SET claimed = claimed + @take WHERE rebate_id = @rid;
		SET @left = @left - @take;
		FETCH NEXT FROM c INTO @rid, @open;
	END
	CLOSE c;
	DEALLOCATE c;
	DROP TABLE #open_rebates;
	SET @unspent = @left;
END
GO
