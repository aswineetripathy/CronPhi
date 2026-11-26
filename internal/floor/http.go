package floor

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
	"github.com/aswineetripathy/cronphi/internal/platform/ratelimit"
)

type Handlers struct {
	svc                  *Service
	seatRequestsByDevice *ratelimit.Limiter
}

func NewHandlers(s *Service) *Handlers {
	// 10.2: 10 seat requests per device per hour.
	return &Handlers{svc: s, seatRequestsByDevice: ratelimit.New(10, time.Hour)}
}

func (h *Handlers) Register(mux *http.ServeMux) {
	admin := identity.Admin()
	h.registerAssignments(mux)
	mux.Handle("GET /api/v1/guest/tables/{qr_code}", identity.Guard(identity.Guest(), h.guestTable))

	mux.Handle("GET /api/v1/admin/areas", identity.Guard(admin, h.listAreas))
	mux.Handle("POST /api/v1/admin/areas", identity.Guard(admin, h.createArea))
	mux.Handle("PATCH /api/v1/admin/areas/{id}", identity.Guard(admin, h.updateArea))
	mux.Handle("DELETE /api/v1/admin/areas/{id}", identity.Guard(admin, h.archiveArea))

	mux.Handle("GET /api/v1/admin/tables", identity.Guard(admin, h.listTables))
	mux.Handle("POST /api/v1/admin/tables", identity.Guard(admin, h.createTable))
	mux.Handle("GET /api/v1/admin/tables/qr-cards.pdf", identity.Guard(admin, h.qrCards))
	mux.Handle("GET /api/v1/admin/tables/{id}", identity.Guard(admin, h.getTable))
	mux.Handle("PATCH /api/v1/admin/tables/{id}", identity.Guard(admin, h.updateTable))
	mux.Handle("DELETE /api/v1/admin/tables/{id}", identity.Guard(admin, h.archiveTable))
	mux.Handle("POST /api/v1/admin/tables/{id}/qr/regenerate", identity.Guard(admin, h.regenerateQR))
	mux.Handle("GET /api/v1/admin/tables/{id}/qr.png", identity.Guard(admin, h.qrPNG))
}

func outletID(r *http.Request) uuid.UUID { return identity.FromContext(r.Context()).OutletID }

func (h *Handlers) guestTable(w http.ResponseWriter, r *http.Request) error {
	code := r.PathValue("qr_code")
	if len(code) != QRCodeLength {
		return httpx.NotFound("table")
	}
	t, err := h.svc.GuestTableByCode(r.Context(), outletID(r), code)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, t)
	return nil
}

// ---- areas

func (h *Handlers) listAreas(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.ListAreas(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"areas": out})
	return nil
}

func (h *Handlers) createArea(w http.ResponseWriter, r *http.Request) error {
	var in AreaInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateArea(r.Context(), outletID(r), in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) updateArea(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p AreaPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateArea(r.Context(), outletID(r), id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) archiveArea(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.ArchiveArea(r.Context(), outletID(r), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- tables

func (h *Handlers) listTables(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.ListTables(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tables": out})
	return nil
}

func (h *Handlers) getTable(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.GetTable(r.Context(), outletID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) createTable(w http.ResponseWriter, r *http.Request) error {
	var in TableInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateTable(r.Context(), outletID(r), in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) updateTable(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p TablePatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateTable(r.Context(), outletID(r), id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) archiveTable(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.ArchiveTable(r.Context(), outletID(r), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handlers) regenerateQR(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.RegenerateQR(r.Context(), outletID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) qrPNG(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	size := 512
	if v := r.URL.Query().Get("size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 128 || n > 2048 {
			return httpx.FieldError("size", "must be between 128 and 2048")
		}
		size = n
	}
	png, t, err := h.svc.QRPNG(r.Context(), outletID(r), id, size)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `inline; filename="table-`+safeName(t.Number)+`.png"`)
	_, _ = w.Write(png)
	return nil
}

func (h *Handlers) qrCards(w http.ResponseWriter, r *http.Request) error {
	var ids []uuid.UUID
	if v := r.URL.Query().Get("ids"); v != "" {
		for _, s := range strings.Split(v, ",") {
			id, err := uuid.Parse(strings.TrimSpace(s))
			if err != nil {
				return httpx.FieldError("ids", "must be a comma-separated list of table ids")
			}
			ids = append(ids, id)
		}
	}
	var buf bytes.Buffer
	if err := h.svc.QRCardsPDF(r.Context(), outletID(r), ids, &buf); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="table-qr-cards.pdf"`)
	_, _ = w.Write(buf.Bytes())
	return nil
}

func safeName(s string) string {
	var b strings.Builder
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------- phase 1: guests

// RegisterFloor adds the guest seating and waiter floor routes.
func (h *Handlers) RegisterFloor(mux *http.ServeMux) {
	guest := identity.Guest()
	// Waiters and managers run the floor (managers can do everything a waiter can).
	floorStaff := identity.Staff(identity.RoleWaiter, identity.RoleManager)

	mux.Handle("GET /api/v1/guest/tables", identity.Guard(guest, h.guestTables))
	mux.Handle("POST /api/v1/guest/seat-requests", identity.Guard(guest, h.createSeatRequest))
	mux.Handle("GET /api/v1/guest/seat-requests/{id}", identity.Guard(guest, h.getSeatRequest))
	mux.Handle("POST /api/v1/guest/sessions/{id}/join", identity.Guard(guest, h.join))
	mux.Handle("PUT /api/v1/guest/sessions/{id}/allergies", identity.Guard(guest, h.setAllergies))

	mux.Handle("GET /api/v1/staff/floor", identity.Guard(floorStaff, h.floor))
	mux.Handle("POST /api/v1/staff/seat-requests/{id}/confirm", identity.Guard(floorStaff, h.confirmSeatRequest))
	mux.Handle("POST /api/v1/staff/seat-requests/{id}/reject", identity.Guard(floorStaff, h.rejectSeatRequest))
	mux.Handle("POST /api/v1/staff/seat-requests/{id}/move", identity.Guard(floorStaff, h.moveSeatRequest))
	mux.Handle("PATCH /api/v1/staff/tables/{id}/state", identity.Guard(floorStaff, h.changeState))
	mux.Handle("POST /api/v1/staff/sessions/{id}/pin/regenerate", identity.Guard(floorStaff, h.regeneratePIN))
	mux.Handle("POST /api/v1/staff/sessions/{id}/devices/{device_id}/unlock", identity.Guard(floorStaff, h.unlockDevice))
	mux.Handle("POST /api/v1/staff/sessions/{id}/devices/{device_id}/remove", identity.Guard(floorStaff, h.removeDevice))
	mux.Handle("PUT /api/v1/staff/sessions/{id}/allergies", identity.Guard(floorStaff, h.setAllergies))

	// Phase 5 (P1): move / merge tables (W-35), call waiter / request bill (C-42).
	mux.Handle("POST /api/v1/staff/sessions/{id}/move", identity.Guard(floorStaff, h.moveSession))
	mux.Handle("POST /api/v1/staff/sessions/{id}/merge", identity.Guard(floorStaff, h.mergeSessions))
	mux.Handle("POST /api/v1/staff/sessions/{id}/bill-requested", identity.Guard(floorStaff, h.billRequested))
	mux.Handle("POST /api/v1/staff/service-requests/{id}/resolve", identity.Guard(floorStaff, h.resolveServiceRequest))
	mux.Handle("POST /api/v1/guest/sessions/{id}/service-requests", identity.Guard(guest, h.requestService))
}

func (h *Handlers) moveSession(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in MoveSessionInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.MoveSession(r.Context(), outletID(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) mergeSessions(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in MergeInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.MergeSessions(r.Context(), outletID(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) billRequested(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in BillRequestInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.SetBillRequested(r.Context(), outletID(r), id, *in.Requested)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) resolveServiceRequest(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.ResolveServiceRequest(r.Context(), outletID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// requestService: 201 for a new request, 200 when a tap within 60 s was merged into the open one.
func (h *Handlers) requestService(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in ServiceRequestInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, merged, err := h.svc.RequestService(r.Context(), outletID(r), id, deviceID(r), in)
	if err != nil {
		return err
	}
	status := http.StatusCreated
	if merged {
		status = http.StatusOK
	}
	httpx.WriteJSON(w, status, map[string]any{"request": out, "merged": merged})
	return nil
}

func deviceID(r *http.Request) uuid.UUID { return identity.FromContext(r.Context()).DeviceID }

func (h *Handlers) guestTables(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.GuestTables(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"areas": out})
	return nil
}

func (h *Handlers) createSeatRequest(w http.ResponseWriter, r *http.Request) error {
	if ok, retry := h.seatRequestsByDevice.Allow(deviceID(r).String()); !ok {
		return httpx.TooManyRequests(retry)
	}
	var in SeatRequestInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateSeatRequest(r.Context(), outletID(r), deviceID(r), in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) getSeatRequest(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.GetSeatRequestForDevice(r.Context(), outletID(r), deviceID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) join(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.Join(r.Context(), outletID(r), deviceID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) setAllergies(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in AllergiesInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.SetAllergies(r.Context(), outletID(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// ---------------------------------------------------------------- phase 1: waiters

func (h *Handlers) floor(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.Floor(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) confirmSeatRequest(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in ConfirmInput
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	out, err := h.svc.ConfirmSeatRequest(r.Context(), outletID(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) rejectSeatRequest(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in RejectInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.RejectSeatRequest(r.Context(), outletID(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) moveSeatRequest(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in MoveInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.MoveSeatRequest(r.Context(), outletID(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) changeState(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in StateInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.ChangeState(r.Context(), outletID(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) regeneratePIN(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.RegeneratePIN(r.Context(), outletID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) unlockDevice(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	dev, err := httpx.PathUUID(r, "device_id")
	if err != nil {
		return err
	}
	if err := h.svc.UnlockDevice(r.Context(), outletID(r), id, dev); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handlers) removeDevice(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	dev, err := httpx.PathUUID(r, "device_id")
	if err != nil {
		return err
	}
	if err := h.svc.RemoveDevice(r.Context(), outletID(r), id, dev); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
