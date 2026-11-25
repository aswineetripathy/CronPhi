package floor

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/go-pdf/fpdf"
	"github.com/google/uuid"
	qrcode "github.com/skip2/go-qrcode"

	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
)

// QRPNG renders a table's QR code link as a PNG.
func (s *Service) QRPNG(ctx context.Context, outletID, tableID uuid.UUID, size int) ([]byte, Table, error) {
	t, err := s.GetTable(ctx, outletID, tableID)
	if err != nil {
		return nil, t, err
	}
	png, err := qrcode.Encode(t.QRURL, qrcode.Medium, size)
	return png, t, err
}

// QRCardsPDF writes printable A4 sheets of table cards (6 per page), one per table, for all tables
// or only ids when given (A-03).
func (s *Service) QRCardsPDF(ctx context.Context, outletID uuid.UUID, ids []uuid.UUID, w io.Writer) error {
	q := s.db.Q()
	o, _, err := outletDomain(ctx, q, outletID)
	if err != nil {
		return err
	}
	tables, err := s.ListTables(ctx, outletID)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		want := map[uuid.UUID]bool{}
		for _, id := range ids {
			want[id] = true
		}
		filtered := tables[:0]
		for _, t := range tables {
			if want[t.ID] {
				filtered = append(filtered, t)
			}
		}
		tables = filtered
	}
	return renderCards(o, tables, w)
}

func renderCards(o dbgen.Outlet, tables []Table, w io.Writer) error {
	const (
		cols, rows   = 2, 3
		cardW, cardH = 90.0, 88.0
		gapX, gapY   = 10.0, 6.0
		left, top    = 10.0, 10.0
		qrSize       = 52.0
	)
	pdf := fpdf.New("P", "mm", "A4", "")
	pdf.SetTitle(o.Name+" table QR codes", true)
	pdf.SetAutoPageBreak(false, 0)
	tr := pdf.UnicodeTranslatorFromDescriptor("") // UTF-8 → cp1252 for the core fonts
	if len(tables) == 0 {
		pdf.AddPage()
		pdf.SetFont("Helvetica", "", 14)
		pdf.Text(left, top+10, "No tables yet.")
	}
	for i, t := range tables {
		if i%(cols*rows) == 0 {
			pdf.AddPage()
		}
		slot := i % (cols * rows)
		x := left + float64(slot%cols)*(cardW+gapX)
		y := top + float64(slot/cols)*(cardH+gapY)

		pdf.SetDrawColor(180, 180, 180)
		pdf.SetLineWidth(0.3)
		pdf.Rect(x, y, cardW, cardH, "D")

		pdf.SetFont("Helvetica", "", 10)
		pdf.SetTextColor(90, 90, 90)
		pdf.SetXY(x, y+4)
		pdf.CellFormat(cardW, 5, tr(o.Name), "", 0, "C", false, 0, "")

		pdf.SetFont("Helvetica", "B", 22)
		pdf.SetTextColor(0, 0, 0)
		pdf.SetXY(x, y+10)
		pdf.CellFormat(cardW, 10, tr("Table "+t.Number), "", 0, "C", false, 0, "")

		pdf.SetFont("Helvetica", "", 10)
		pdf.SetXY(x, y+19)
		pdf.CellFormat(cardW, 5, tr(t.AreaName), "", 0, "C", false, 0, "")

		png, err := qrcode.Encode(t.QRURL, qrcode.Medium, 600)
		if err != nil {
			return err
		}
		name := fmt.Sprintf("qr-%s", t.ID)
		opt := fpdf.ImageOptions{ImageType: "PNG"}
		pdf.RegisterImageOptionsReader(name, opt, bytes.NewReader(png))
		pdf.ImageOptions(name, x+(cardW-qrSize)/2, y+25, qrSize, qrSize, false, opt, 0, "")

		pdf.SetFont("Helvetica", "B", 11)
		pdf.SetXY(x, y+cardH-10)
		pdf.CellFormat(cardW, 5, "Scan to see the menu and order", "", 0, "C", false, 0, "")
		pdf.SetFont("Helvetica", "", 7)
		pdf.SetTextColor(110, 110, 110)
		pdf.SetXY(x, y+cardH-5.5)
		pdf.CellFormat(cardW, 4, t.QRURL, "", 0, "C", false, 0, "")
	}
	if err := pdf.Error(); err != nil {
		return err
	}
	return pdf.Output(w)
}
