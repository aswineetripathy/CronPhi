package floor

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

type Handlers struct{ svc *Service }

func NewHandlers(s *Service) *Handlers { return &Handlers{svc: s} }

func (h *Handlers) Register(mux *http.ServeMux) {
	admin := identity.Admin()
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
