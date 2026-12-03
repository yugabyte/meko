# PDFs from different writers

`TestPDFWriters` reads each PDF here and checks it against `text.txt`: every sentence comes out
whole, with its words separated, and each table row stays on one line. `scanned.pdf` is an image of
the page with no text layer, so it must give `ErrNoText`.

Every PDF is the same short text of our own (`page.html`: prose, a two-column section and a small
table), so they can be committed with no license question. Each is made by a different writer:

| File | Writer | How it was made |
|---|---|---|
| `chrome.pdf` | Chrome (Skia) | `chrome --headless=new --no-pdf-header-footer --print-to-pdf=chrome.pdf page.html` |
| `webkit-quartz.pdf` | WebKit through macOS's Quartz PDF context, as Safari's Export as PDF | `swiftc webkit.swift -o webkit && ./webkit page.html webkit-quartz.pdf` |
| `google-docs.pdf` | Google Docs | `page.html` uploaded to Google Drive as a Google Doc, then File > Download > PDF |
| `reportlab.pdf` | ReportLab | `uv run python-writers.py .` |
| `fpdf2.pdf` | fpdf2 | the same script |
| `scanned.pdf` | macOS Quartz, an image only | a screenshot of `page.html` in Chrome, then `sips -s format pdf page.png --out scanned.pdf` |

Not here yet, because the machine that made these didn't have them: Microsoft Word, LibreOffice,
Apple Pages, LaTeX (pdfTeX) and Ghostscript. To add a writer, or one whose PDFs a user found Meko
reading badly, export `page.html` (or the same text, laid out the same way) from it, add the PDF
here and a row above. Check a new PDF holds no personal data first: its metadata (Author, Creator,
Title) and its text.
