package admin

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

type Handlers struct{ svc *Service }

func NewHandlers(s *Service) *Handlers { return &Handlers{svc: s} }

func (h *Handlers) Register(mux *http.ServeMux) {
	admin := identity.Admin()
	h.registerAudit(mux)
	mux.Handle("GET /api/v1/admin/settings", identity.Guard(admin, h.getSettings))
	mux.Handle("PATCH /api/v1/admin/settings", identity.Guard(admin, h.updateSettings))

	mux.Handle("GET /api/v1/admin/staff", identity.Guard(admin, h.listStaff))
	mux.Handle("POST /api/v1/admin/staff", identity.Guard(admin, h.createStaff))
	mux.Handle("PATCH /api/v1/admin/staff/{id}", identity.Guard(admin, h.updateStaff))
	mux.Handle("POST /api/v1/admin/staff/{id}/reset-pin", identity.Guard(admin, h.resetPIN))
	mux.Handle("POST /api/v1/admin/staff/{id}/reset-password", identity.Guard(admin, h.resetPassword))
	mux.Handle("POST /api/v1/admin/staff/{id}/reset-totp", identity.Guard(admin, h.resetTOTP))

	mux.Handle("GET /api/v1/admin/devices", identity.Guard(admin, h.listDevices))
	mux.Handle("POST /api/v1/admin/devices", identity.Guard(admin, h.registerDevice))
	mux.Handle("POST /api/v1/admin/devices/{id}/revoke", identity.Guard(admin, h.revokeDevice))
}

func outletID(r *http.Request) uuid.UUID { return identity.FromContext(r.Context()).OutletID }

func (h *Handlers) getSettings(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.GetSettings(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) updateSettings(w http.ResponseWriter, r *http.Request) error {
	var p SettingsPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateSettings(r.Context(), outletID(r), p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) listStaff(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.ListStaff(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"staff": out})
	return nil
}

func (h *Handlers) createStaff(w http.ResponseWriter, r *http.Request) error {
	var in StaffInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateStaff(r.Context(), outletID(r), in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) updateStaff(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p StaffPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateStaff(r.Context(), outletID(r), id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) resetPIN(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.ResetPIN(r.Context(), outletID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) resetPassword(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in PasswordInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if err := h.svc.ResetPassword(r.Context(), outletID(r), id, in); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handlers) resetTOTP(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.ResetTOTP(r.Context(), outletID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) listDevices(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.ListDevices(r.Context(), outletID(r))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"devices": out})
	return nil
}

func (h *Handlers) registerDevice(w http.ResponseWriter, r *http.Request) error {
	var in DeviceInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	d, token, err := h.svc.RegisterDevice(r.Context(), outletID(r), in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"device": d, "device_token": token})
	return nil
}

func (h *Handlers) revokeDevice(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.RevokeDevice(r.Context(), outletID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
