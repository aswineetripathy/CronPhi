package menu

import (
	"net/http"

	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/identity"
)

type Handlers struct{ svc *Service }

func NewHandlers(s *Service) *Handlers { return &Handlers{svc: s} }

func (h *Handlers) Register(mux *http.ServeMux) {
	admin := identity.Admin()
	anyone := identity.AnyOf(identity.Staff(), identity.KDS(), identity.Guest())
	// Waiters, managers and chefs (staff login or the KDS device) may 86 an item (W-34).
	floor := identity.AnyOf(identity.Staff(identity.RoleWaiter, identity.RoleManager, identity.RoleChef, identity.RoleAdmin), identity.KDS())

	mux.Handle("GET /api/v1/menu", identity.Guard(anyone, h.getMenu))
	mux.Handle("PATCH /api/v1/staff/menu-items/{id}/availability", identity.Guard(floor, h.setAvailability))

	mux.Handle("GET /api/v1/admin/menu", identity.Guard(admin, h.adminMenu))

	mux.Handle("GET /api/v1/admin/tax-classes", identity.Guard(admin, h.listTaxClasses))
	mux.Handle("POST /api/v1/admin/tax-classes", identity.Guard(admin, h.createTaxClass))
	mux.Handle("PATCH /api/v1/admin/tax-classes/{id}", identity.Guard(admin, h.updateTaxClass))
	mux.Handle("DELETE /api/v1/admin/tax-classes/{id}", identity.Guard(admin, h.archiveTaxClass))

	mux.Handle("GET /api/v1/admin/menu/categories", identity.Guard(admin, h.listCategories))
	mux.Handle("POST /api/v1/admin/menu/categories", identity.Guard(admin, h.createCategory))
	mux.Handle("PATCH /api/v1/admin/menu/categories/{id}", identity.Guard(admin, h.updateCategory))
	mux.Handle("DELETE /api/v1/admin/menu/categories/{id}", identity.Guard(admin, h.archiveCategory))

	mux.Handle("POST /api/v1/admin/menu/items", identity.Guard(admin, h.createItem))
	mux.Handle("GET /api/v1/admin/menu/items/{id}", identity.Guard(admin, h.getItem))
	mux.Handle("PATCH /api/v1/admin/menu/items/{id}", identity.Guard(admin, h.updateItem))
	mux.Handle("DELETE /api/v1/admin/menu/items/{id}", identity.Guard(admin, h.archiveItem))

	mux.Handle("POST /api/v1/admin/menu/items/{id}/modifier-groups", identity.Guard(admin, h.createGroup))
	mux.Handle("PATCH /api/v1/admin/menu/modifier-groups/{id}", identity.Guard(admin, h.updateGroup))
	mux.Handle("DELETE /api/v1/admin/menu/modifier-groups/{id}", identity.Guard(admin, h.archiveGroup))

	mux.Handle("POST /api/v1/admin/menu/modifier-groups/{id}/modifiers", identity.Guard(admin, h.createModifier))
	mux.Handle("PATCH /api/v1/admin/menu/modifiers/{id}", identity.Guard(admin, h.updateModifier))
	mux.Handle("DELETE /api/v1/admin/menu/modifiers/{id}", identity.Guard(admin, h.archiveModifier))
}

func outletOf(r *http.Request) identity.Principal { return *identity.FromContext(r.Context()) }

func (h *Handlers) getMenu(w http.ResponseWriter, r *http.Request) error {
	p := outletOf(r)
	m, err := h.svc.GetMenu(r.Context(), p.OutletID, false)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, m)
	return nil
}

func (h *Handlers) adminMenu(w http.ResponseWriter, r *http.Request) error {
	m, err := h.svc.GetMenu(r.Context(), outletOf(r).OutletID, true)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, m)
	return nil
}

type availabilityRequest struct {
	Available *bool `json:"available" validate:"required"`
}

func (h *Handlers) setAvailability(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req availabilityRequest
	if err := httpx.Decode(r, &req); err != nil {
		return err
	}
	it, err := h.svc.SetAvailability(r.Context(), outletOf(r).OutletID, id, *req.Available)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, it)
	return nil
}

// ---- tax classes

func (h *Handlers) listTaxClasses(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.ListTaxClasses(r.Context(), outletOf(r).OutletID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"tax_classes": out})
	return nil
}

func (h *Handlers) createTaxClass(w http.ResponseWriter, r *http.Request) error {
	var in TaxClassInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateTaxClass(r.Context(), outletOf(r).OutletID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) updateTaxClass(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p TaxClassPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateTaxClass(r.Context(), outletOf(r).OutletID, id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) archiveTaxClass(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.ArchiveTaxClass(r.Context(), outletOf(r).OutletID, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- categories

func (h *Handlers) listCategories(w http.ResponseWriter, r *http.Request) error {
	out, err := h.svc.ListCategories(r.Context(), outletOf(r).OutletID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"categories": out})
	return nil
}

func (h *Handlers) createCategory(w http.ResponseWriter, r *http.Request) error {
	var in CategoryInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateCategory(r.Context(), outletOf(r).OutletID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) updateCategory(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p CategoryPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateCategory(r.Context(), outletOf(r).OutletID, id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) archiveCategory(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.ArchiveCategory(r.Context(), outletOf(r).OutletID, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- items

func (h *Handlers) createItem(w http.ResponseWriter, r *http.Request) error {
	var in ItemInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateItem(r.Context(), outletOf(r).OutletID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) getItem(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	out, err := h.svc.GetItem(r.Context(), outletOf(r).OutletID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) updateItem(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p ItemPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateItem(r.Context(), outletOf(r).OutletID, id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) archiveItem(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.ArchiveItem(r.Context(), outletOf(r).OutletID, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- modifier groups

func (h *Handlers) createGroup(w http.ResponseWriter, r *http.Request) error {
	itemID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in GroupInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateGroup(r.Context(), outletOf(r).OutletID, itemID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) updateGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p GroupPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateGroup(r.Context(), outletOf(r).OutletID, id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) archiveGroup(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.ArchiveGroup(r.Context(), outletOf(r).OutletID, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---- modifiers

func (h *Handlers) createModifier(w http.ResponseWriter, r *http.Request) error {
	groupID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var in ModifierInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := h.svc.CreateModifier(r.Context(), outletOf(r).OutletID, groupID, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func (h *Handlers) updateModifier(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var p ModifierPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	out, err := h.svc.UpdateModifier(r.Context(), outletOf(r).OutletID, id, p)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (h *Handlers) archiveModifier(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.svc.ArchiveModifier(r.Context(), outletOf(r).OutletID, id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
