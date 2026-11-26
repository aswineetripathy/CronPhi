package billing

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/go-pdf/fpdf"
)

// Rupees formats paise with Indian digit grouping: 1234567 → "Rs. 12,345.67". The PDF core fonts
// have no ₹ glyph, so the bill uses "Rs.".
func Rupees(paise int64) string {
	sign := ""
	if paise < 0 {
		sign, paise = "-", -paise
	}
	whole, frac := paise/100, paise%100
	s := fmt.Sprint(whole)
	if len(s) > 3 {
		head, tail := s[:len(s)-3], s[len(s)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		s = strings.Join(parts, ",") + "," + tail
	}
	return fmt.Sprintf("%sRs. %s.%02d", sign, s, frac)
}

func rate(bp int32) string {
	if bp%100 == 0 {
		return fmt.Sprintf("%d%%", bp/100)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%02d", bp/100, bp%100), "0") + "%"
}

// WritePDF renders the bill on an A5 page: the final tax invoice once closed, or a clearly marked
// running bill before that (W-41, C-43).
func WritePDF(d Doc, guest bool, w io.Writer) error {
	loc, err := time.LoadLocation(d.Timezone)
	if err != nil {
		loc = time.UTC
	}
	pdf := fpdf.New("P", "mm", "A5", "")
	tr := pdf.UnicodeTranslatorFromDescriptor("")
	pdf.SetMargins(10, 10, 10)
	pdf.SetAutoPageBreak(true, 12)
	pdf.SetTitle(d.OutletName+" bill "+d.Number, true)
	pdf.AddPage()
	const width = 128.0

	pdf.SetFont("Helvetica", "B", 14)
	pdf.CellFormat(width, 7, tr(d.OutletName), "", 1, "C", false, 0, "")
	pdf.SetFont("Helvetica", "", 8)
	if d.Address != "" {
		pdf.MultiCell(width, 4, tr(d.Address), "", "C", false)
	}
	if d.GSTIN != "" {
		pdf.CellFormat(width, 4, "GSTIN: "+d.GSTIN, "", 1, "C", false, 0, "")
	}
	pdf.Ln(2)
	pdf.SetFont("Helvetica", "B", 11)
	title := "RUNNING BILL - NOT A TAX INVOICE"
	if d.Final {
		title = "TAX INVOICE  No. " + d.Number
	}
	if d.Training {
		title = "TRAINING - NOT A BILL  " + d.Number
	}
	pdf.CellFormat(width, 6, title, "", 1, "C", false, 0, "")
	pdf.SetFont("Helvetica", "", 9)
	when := d.OpenedAt
	if d.ClosedAt != nil {
		when = *d.ClosedAt
	}
	pdf.CellFormat(width/2, 5, tr(fmt.Sprintf("Table %s  ·  %d guests", d.Table, d.PartySize)), "", 0, "L", false, 0, "")
	pdf.CellFormat(width/2, 5, when.In(loc).Format("02 Jan 2006 15:04"), "", 1, "R", false, 0, "")
	pdf.Line(10, pdf.GetY()+1, 10+width, pdf.GetY()+1)
	pdf.Ln(3)

	row := func(label, amount string, bold bool) {
		style := ""
		if bold {
			style = "B"
		}
		pdf.SetFont("Helvetica", style, 9)
		y := pdf.GetY()
		pdf.MultiCell(width-32, 5, tr(label), "", "L", false)
		end := pdf.GetY()
		pdf.SetXY(10+width-32, y)
		pdf.CellFormat(32, 5, amount, "", 0, "R", false, 0, "")
		pdf.SetY(end)
	}
	for _, l := range d.Bill.Lines {
		label := fmt.Sprintf("%d x %s", l.Qty, l.Name)
		if len(l.Modifiers) > 0 {
			label += " (" + strings.Join(l.Modifiers, ", ") + ")"
		}
		if l.Voided {
			label += "  [VOID"
			if l.VoidReason != "" {
				label += ": " + l.VoidReason
			}
			label += "]"
		}
		row(label, Rupees(l.Total), false)
	}
	pdf.Line(10, pdf.GetY()+1, 10+width, pdf.GetY()+1)
	pdf.Ln(2)
	row("Subtotal", Rupees(d.Bill.Subtotal), false)
	for _, x := range d.Bill.Discounts {
		row("Discount ("+x.Reason+")", Rupees(-x.Amount), false)
	}
	for _, t := range d.Bill.Taxes {
		row(fmt.Sprintf("%s tax %s on %s", t.Name, rate(t.RateBP), Rupees(t.Taxable)), Rupees(t.Amount), false)
	}
	if d.Bill.RoundOff != 0 {
		row("Round-off", Rupees(d.Bill.RoundOff), false)
	}
	row("TOTAL", Rupees(d.Bill.GrandTotal), true)
	if len(d.Payments) > 0 {
		pdf.Ln(2)
		for _, p := range d.Payments {
			label := "Paid by " + strings.ToUpper(p.Method)
			if p.Reference != "" && !guest {
				label += " (" + p.Reference + ")"
			}
			row(label, Rupees(p.Amount), false)
		}
		row("Balance", Rupees(d.Bill.Balance), true)
	}
	if d.Unpaid {
		pdf.Ln(2)
		pdf.SetFont("Helvetica", "B", 9)
		pdf.CellFormat(width, 5, "UNPAID", "", 1, "C", false, 0, "")
	}
	pdf.Ln(4)
	pdf.SetFont("Helvetica", "", 8)
	pdf.CellFormat(width, 4, "Prices are exclusive of tax; taxes are shown above. No service charge.", "", 1, "C", false, 0, "")
	if d.Final {
		pdf.CellFormat(width, 4, "Thank you!", "", 1, "C", false, 0, "")
	}
	if err := pdf.Error(); err != nil {
		return err
	}
	return pdf.Output(w)
}
