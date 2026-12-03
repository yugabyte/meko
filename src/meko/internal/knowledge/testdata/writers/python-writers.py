# /// script
# dependencies = ["reportlab==4.2.5", "fpdf2==2.8.2"]
# ///
import sys
from reportlab.lib.pagesizes import letter
from reportlab.lib.styles import getSampleStyleSheet
from reportlab.platypus import BaseDocTemplate, Frame, PageTemplate, Paragraph, Table, FrameBreak, Spacer
from fpdf import FPDF

out = sys.argv[1]
prose = "Meko reads every page of this document. The quick brown fox jumps over the lazy dog. Quarterly revenue grew in every region we serve."
left = "The left column explains how the reader finds text."
right = "The right column lists what the reader leaves out."
rows = [["Region", "Quarter", "Revenue"], ["North", "Q1", "120"], ["South", "Q2", "95"]]

# ReportLab: a full-width frame, two column frames, then the table.
ss = getSampleStyleSheet()
doc = BaseDocTemplate(f"{out}/reportlab.pdf", pagesize=letter, invariant=1)
w, h = letter
frames = [Frame(72, h - 230, w - 144, 160, id="top"), Frame(72, h - 330, (w - 144) / 2 - 10, 100, id="l"),
          Frame(w / 2 + 10, h - 330, (w - 144) / 2 - 10, 100, id="r"), Frame(72, 72, w - 144, h - 410, id="bottom")]
doc.addPageTemplates([PageTemplate(frames=frames)])
doc.build([Paragraph("Meko writer test", ss["Title"]), Paragraph(prose, ss["BodyText"]), FrameBreak(),
           Paragraph(left, ss["BodyText"]), FrameBreak(), Paragraph(right, ss["BodyText"]), FrameBreak(),
           Table(rows, style=[("GRID", (0, 0), (-1, -1), 0.5, "grey")])])

# fpdf2: core Helvetica, text columns and a table.
p = FPDF(format="letter")
p.add_page()
p.set_font("Helvetica", "B", 18)
p.cell(0, 12, "Meko writer test", new_x="LMARGIN", new_y="NEXT")
p.set_font("Helvetica", size=12)
p.multi_cell(0, 7, prose, new_x="LMARGIN", new_y="NEXT")
p.ln(4)
with p.text_columns(ncols=2, gutter=10) as cols:
    cols.write(left)
    cols.new_column()
    cols.write(right)
p.ln(8)
with p.table(width=120, col_widths=(40, 40, 40)) as t:
    for r in rows:
        row = t.row()
        for c in r:
            row.cell(c)
p.output(f"{out}/fpdf2.pdf")
