package billing

import (
	"bytes"
	"net/http"

	"github.com/aswineetripathy/cronphi/internal/ordering"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

type Handlers struct{ svc *Service }

func NewHandlers(s *Service) *Handlers { return &Handlers{svc: s} }

func (h *Handlers) Register(mux *http.ServeMux) {
	floorStaff := identity.Staff(identity.RoleWaiter, identity.RoleManager)
	mux.Handle("POST /api/v1/staff/sessions/{id}/payments", identity.Guard(floorStaff, h.pay))
	mux.Handle("POST /api/v1/staff/sessions/{id}/close", identity.Guard(floorStaff, h.close))
	mux.Handle("GET /api/v1/staff/sessions/{id}/bill", identity.Guard(floorStaff, h.staffBill))
	mux.Handle("GET /api/v1/staff/sessions/{id}/bill.pdf", identity.Guard(floorStaff, h.staffPDF))
	mux.Handle("POST /api/v1/staff/sessions/{id}/discounts", identity.Guard(floorStaff, h.addDiscount))
	mux.Handle("POST /api/v1/staff/sessions/{id}/discounts/{discount_id}/remove", identity.Guard(floorStaff, h.removeDiscount))
	mux.Handle("POST /api/v1/staff/sessions/{id}/split", identity.Guard(floorStaff, h.split))
	mux.Handle("GET /api/v1/guest/sessions/{id}/bill", identity.Guard(identity.Guest(), h.guestBill))
	mux.Handle("GET /api/v1/guest/sessions/{id}/bill.pdf", identity.Guard(identity.Guest(), h.guestPDF))
}

func principal(r *http.Request) *identity.Principal { return identity.FromContext(r.Context()) }

func (h *Handlers) pay(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in PaymentInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	d, err := h.svc.RecordPayment(r.Context(), principal(r).OutletID, id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, d)
	return nil
}

func (h *Handlers) close(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in CloseInput
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	d, err := h.svc.Close(r.Context(), principal(r).OutletID, id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

func (h *Handlers) staffBill(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	d, err := h.svc.Document(r.Context(), principal(r).OutletID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

func (h *Handlers) staffPDF(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	d, err := h.svc.Document(r.Context(), principal(r).OutletID, id)
	if err != nil {
		return err
	}
	return writePDF(w, d, false)
}

func (h *Handlers) guestBill(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	d, err := h.svc.GuestFinalBill(r.Context(), principal(r).OutletID, id, principal(r).DeviceID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

func (h *Handlers) guestPDF(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	d, err := h.svc.GuestFinalBill(r.Context(), principal(r).OutletID, id, principal(r).DeviceID)
	if err != nil {
		return err
	}
	return writePDF(w, d, true)
}

func writePDF(w http.ResponseWriter, d Doc, guest bool) error {
	var buf bytes.Buffer
	if err := WritePDF(d, guest, &buf); err != nil {
		return err
	}
	name := "bill.pdf"
	if d.Number != "" {
		name = "bill-" + safe(d.Number) + ".pdf"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(buf.Bytes())
	return nil
}

func safe(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '-') {
			b[i] = '-'
		}
	}
	return string(b)
}

func (h *Handlers) addDiscount(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in DiscountInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	d, err := h.svc.AddDiscount(r.Context(), principal(r).OutletID, id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, d)
	return nil
}

func (h *Handlers) removeDiscount(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	did, err := httpx.PathUUID(r, "discount_id")
	if err != nil {
		return err
	}
	var a ordering.Approval
	if err := httpx.DecodeOptional(r, &a); err != nil {
		return err
	}
	d, err := h.svc.RemoveDiscount(r.Context(), principal(r).OutletID, id, did, a)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

func (h *Handlers) split(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in SplitInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.Split(r.Context(), principal(r).OutletID, id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
