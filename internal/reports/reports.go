// Package reports serves the owner's reports (PRD A-07): daily sales, item sales, voids and
// discounts by staff, average prep time per item and table turn time, as JSON or CSV. Report
// endpoints are exempt from the 300 ms API target (10.1 "non-report endpoints").
package reports

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

// Column kinds decide formatting: money is integer paise in JSON and rupees ("348.00") in CSV.
const (
	kText = iota
	kInt
	kMoney
	kFloat
)

type column struct {
	Name string
	kind int
}

// Report is a table: columns and rows of values.
type Report struct {
	Name     string           `json:"name"`
	From     string           `json:"from"`
	To       string           `json:"to"`
	Timezone string           `json:"timezone"`
	Columns  []string         `json:"columns"`
	Rows     []map[string]any `json:"rows"`
	cols     []column
	values   [][]any
}

func (r *Report) add(vals ...any) {
	r.values = append(r.values, vals)
	row := map[string]any{}
	for i, c := range r.cols {
		row[c.Name] = vals[i]
	}
	r.Rows = append(r.Rows, row)
}

type Service struct{ db *db.DB }

func NewService(d *db.DB) *Service { return &Service{db: d} }

var Names = []string{"daily-sales", "item-sales", "voids-discounts", "prep-times", "table-turns"}

// Range is inclusive local dates [from, to] in the outlet's time zone.
func (s *Service) Run(ctx context.Context, outletID uuid.UUID, name, from, to string) (*Report, error) {
	q := s.db.Q()
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(o.Timezone)
	if err != nil {
		loc = time.UTC
	}
	today := time.Now().In(loc).Format(time.DateOnly)
	if from == "" {
		from = today
	}
	if to == "" {
		to = from
	}
	f, err := time.ParseInLocation(time.DateOnly, from, loc)
	if err != nil {
		return nil, httpx.FieldError("from", "must be a date like 2026-11-26")
	}
	t, err := time.ParseInLocation(time.DateOnly, to, loc)
	if err != nil {
		return nil, httpx.FieldError("to", "must be a date like 2026-11-26")
	}
	if t.Before(f) {
		return nil, httpx.FieldError("to", "must not be before from")
	}
	if t.Sub(f) > 366*24*time.Hour {
		return nil, httpx.FieldError("to", "the range is at most a year")
	}
	end := t.AddDate(0, 0, 1) // exclusive: the start of the day after "to", local time
	r := &Report{Name: name, From: from, To: to, Timezone: o.Timezone, Rows: []map[string]any{}}
	set := func(cols ...column) {
		r.cols = cols
		for _, c := range cols {
			r.Columns = append(r.Columns, c.Name)
		}
	}

	switch name {
	case "daily-sales":
		set(column{"day", kText}, column{"bills", kInt}, column{"subtotal", kMoney}, column{"discounts", kMoney}, column{"tax", kMoney},
			column{"round_off", kMoney}, column{"total", kMoney}, column{"paid", kMoney}, column{"cash", kMoney}, column{"card", kMoney},
			column{"upi", kMoney}, column{"other", kMoney}, column{"unpaid_bills", kInt}, column{"unpaid_amount", kMoney})
		rows, err := q.ReportDailySales(ctx, dbgen.ReportDailySalesParams{OutletID: outletID, Tz: o.Timezone, FromTs: f, ToTs: end})
		if err != nil {
			return nil, err
		}
		pays, err := q.ReportPaymentsByDay(ctx, dbgen.ReportPaymentsByDayParams{OutletID: outletID, Tz: o.Timezone, FromTs: f, ToTs: end})
		if err != nil {
			return nil, err
		}
		byDay := map[string]map[string]int64{}
		for _, p := range pays {
			d := day(p.Day)
			if byDay[d] == nil {
				byDay[d] = map[string]int64{}
			}
			byDay[d][p.Method] = p.Amount
		}
		for _, x := range rows {
			d := day(x.Day)
			m := byDay[d]
			r.add(d, x.Bills, x.Subtotal, x.Discounts, x.Tax, x.RoundOff, x.Total, x.Paid, m["cash"], m["card"], m["upi"], m["other"], x.UnpaidBills, x.UnpaidAmount)
		}
	case "item-sales":
		set(column{"item", kText}, column{"qty", kInt}, column{"gross_revenue", kMoney}, column{"voided_qty", kInt})
		rows, err := q.ReportItemSales(ctx, dbgen.ReportItemSalesParams{OutletID: outletID, FromTs: f, ToTs: end})
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			r.add(x.Name, x.Qty, x.Revenue, x.VoidedQty)
		}
	case "voids-discounts":
		set(column{"type", kText}, column{"staff", kText}, column{"approved_by", kText}, column{"count", kInt}, column{"amount", kMoney})
		voids, err := q.ReportVoidsByStaff(ctx, dbgen.ReportVoidsByStaffParams{OutletID: outletID, FromTs: f, ToTs: end})
		if err != nil {
			return nil, err
		}
		for _, x := range voids {
			r.add("void", x.StaffName, x.ApproverName, x.Voids, x.Value)
		}
		discs, err := q.ReportDiscountsByStaff(ctx, dbgen.ReportDiscountsByStaffParams{OutletID: outletID, FromTs: f, ToTs: end})
		if err != nil {
			return nil, err
		}
		for _, x := range discs {
			r.add("discount", x.StaffName, x.ApproverName, x.Discounts, x.Amount)
		}
	case "prep-times":
		set(column{"item", kText}, column{"items", kInt}, column{"target_minutes", kInt}, column{"avg_cook_seconds", kInt}, column{"avg_ticket_seconds", kInt})
		rows, err := q.ReportPrepTimes(ctx, dbgen.ReportPrepTimesParams{OutletID: outletID, FromTs: f, ToTs: end})
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			r.add(x.Name, x.Items, x.TargetMinutes, x.AvgCookSeconds, x.AvgTicketSeconds)
		}
	case "table-turns":
		set(column{"table", kText}, column{"sittings", kInt}, column{"avg_minutes", kInt}, column{"avg_party", kFloat}, column{"revenue", kMoney})
		rows, err := q.ReportTableTurns(ctx, dbgen.ReportTableTurnsParams{OutletID: outletID, FromTs: f, ToTs: end})
		if err != nil {
			return nil, err
		}
		for _, x := range rows {
			r.add(x.Number, x.Sittings, x.AvgMinutes, x.AvgParty, x.Revenue)
		}
	default:
		return nil, httpx.NotFound("report")
	}
	return r, nil
}

func day(d pgtype.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format(time.DateOnly)
}

func rupees(paise int64) string {
	sign := ""
	if paise < 0 {
		sign, paise = "-", -paise
	}
	return fmt.Sprintf("%s%d.%02d", sign, paise/100, paise%100)
}

// WriteCSV writes the report with money in rupees.
func (r *Report) WriteCSV(w http.ResponseWriter) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(r.Columns); err != nil {
		return err
	}
	for _, vals := range r.values {
		rec := make([]string, len(vals))
		for i, v := range vals {
			switch r.cols[i].kind {
			case kMoney:
				rec[i] = rupees(toInt64(v))
			case kFloat:
				rec[i] = strconv.FormatFloat(v.(float64), 'f', 1, 64)
			default:
				rec[i] = fmt.Sprint(v)
			}
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int32:
		return int64(x)
	case int:
		return int64(x)
	}
	return 0
}

// ---------------------------------------------------------------- HTTP

type Handlers struct{ svc *Service }

func NewHandlers(s *Service) *Handlers { return &Handlers{svc: s} }

func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/admin/reports/{name}", identity.Guard(identity.Admin(), h.report))
}

// report: GET /admin/reports/{daily-sales|item-sales|voids-discounts|prep-times|table-turns}?from=&to=&format=csv
func (h *Handlers) report(w http.ResponseWriter, r *http.Request) error {
	qp := r.URL.Query()
	rep, err := h.svc.Run(r.Context(), identity.FromContext(r.Context()).OutletID, r.PathValue("name"), qp.Get("from"), qp.Get("to"))
	if err != nil {
		return err
	}
	if qp.Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s_%s_%s.csv"`, rep.Name, rep.From, rep.To))
		return rep.WriteCSV(w)
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
	return nil
}
