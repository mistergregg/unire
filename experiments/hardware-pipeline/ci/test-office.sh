#!/bin/sh
# Checks the Office documents add-on inside an image that has it.
set -e
d=$(mktemp -d)
python3 - "$d" <<'PY'
import sys, openpyxl, docx, pptx
d = sys.argv[1]
wb = openpyxl.Workbook(); ws = wb.active
ws.append(["a", 1]); ws.append(["b", 2]); ws["B3"] = "=SUM(B1:B2)"
wb.save(d + "/t.xlsx")
doc = docx.Document(); doc.add_heading("Test", 1); doc.save(d + "/t.docx")
p = pptx.Presentation(); p.slides.add_slide(p.slide_layouts[0]); p.save(d + "/t.pptx")
PY
unire-office recalc "$d/t.xlsx"
python3 -c "import openpyxl,sys; v=openpyxl.load_workbook(sys.argv[1], data_only=True).active['B3'].value; assert v == 3, v" "$d/t.xlsx"
unire-office convert "$d/t.docx" pdf "$d"
test -s "$d/t.pdf"
unire-office preview "$d/t.pptx" "$d/p.png"
test -s "$d/p.png"
echo "office add-on: all checks passed"
