package menu

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/aswineetripathy/cronphi/internal/audit"
	"github.com/aswineetripathy/cronphi/internal/events"
	"github.com/aswineetripathy/cronphi/internal/platform/db"
	"github.com/aswineetripathy/cronphi/internal/platform/db/dbgen"
	"github.com/aswineetripathy/cronphi/internal/platform/httpx"
	"github.com/aswineetripathy/cronphi/internal/platform/outlet"
)

type Service struct {
	db  *db.DB
	now func() time.Time

	// The guest/staff menu is the same for everyone at an outlet and is fetched by every phone at
	// once when service starts, so it is cached per outlet. Writes on this instance invalidate it
	// immediately; writes on other instances invalidate it through the event tailer (InvalidateOn)
	// before the event reaches any client. The TTL bounds staleness of time-based category windows.
	// Ordering never trusts it: prices and availability are re-checked from the database.
	mu    sync.Mutex
	cache map[uuid.UUID]cachedMenu
	gen   uint64 // bumped on every invalidation; a build that raced one is not stored
	group singleflight.Group
}

type cachedMenu struct {
	menu *Menu
	at   time.Time
}

const menuCacheTTL = 30 * time.Second

func NewService(d *db.DB) *Service {
	return &Service{db: d, now: time.Now, cache: map[uuid.UUID]cachedMenu{}}
}

// InvalidateOn reacts to an outbox event from any instance (wired to the tailer).
func (s *Service) InvalidateOn(eventType string, outletID uuid.UUID) {
	if strings.HasPrefix(eventType, "menu") {
		s.bump(outletID)
	}
}

// Every menu write emits menu.updated to staff, kitchen and all guests so open menus refresh.
func emitMenuUpdated(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, entity string, id uuid.UUID, action string) error {
	return events.Emit(ctx, q, outletID, "menu.updated",
		map[string]any{"entity": entity, "id": id, "action": action},
		events.StaffTopic(outletID), events.KitchenTopic(outletID), events.GuestsTopic(outletID))
}

func emitAvailability(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, it dbgen.MenuItem) error {
	return events.Emit(ctx, q, outletID, "menu_item.availability_changed",
		map[string]any{"item_id": it.ID, "available": it.Available, "price_version": it.PriceVersion},
		events.StaffTopic(outletID), events.GuestsTopic(outletID), events.KitchenTopic(outletID))
}

func notFound(what string, err error) error {
	if db.IsNotFound(err) {
		return httpx.NotFound(what)
	}
	return err
}

// ---------------------------------------------------------------- full menu

// Menu returns the whole live menu, nested category → item → group → modifier.
type Menu struct {
	Currency    string         `json:"currency"`
	GeneratedAt time.Time      `json:"generated_at"`
	TaxClasses  []TaxClass     `json:"tax_classes,omitempty"`
	Categories  []MenuCategory `json:"categories"`
	// DietaryTags guests can put on a round or a line (C-24).
	DietaryTags []string `json:"dietary_tags"`
}

type MenuCategory struct {
	Category
	AvailableNow bool       `json:"available_now"`
	Items        []MenuItem `json:"items"`
}

type MenuItem struct {
	Item
	// AvailableNow combines the 86 flag with the category's time window in the outlet's time zone.
	AvailableNow bool `json:"available_now"`
}

// GetMenu assembles the menu. Staff views include tax classes; guest views never show tax (C-15).
func (s *Service) GetMenu(ctx context.Context, outletID uuid.UUID, includeTax bool) (*Menu, error) {
	if includeTax {
		return s.buildMenu(ctx, outletID, true) // admin view: always fresh
	}
	s.mu.Lock()
	c, ok := s.cache[outletID]
	gen := s.gen
	s.mu.Unlock()
	if ok && s.now().Sub(c.at) < menuCacheTTL {
		return c.menu, nil
	}
	// Concurrent misses share one build, but only within one generation: a request that arrives
	// after an invalidation must not join a build that read the database before it.
	v, err, _ := s.group.Do(outletID.String()+"/"+strconv.FormatUint(gen, 10), func() (any, error) {
		m, err := s.buildMenu(context.WithoutCancel(ctx), outletID, false)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		// Don't store a menu built before an invalidation that raced with the build.
		if s.gen == gen {
			s.cache[outletID] = cachedMenu{menu: m, at: s.now()}
		}
		s.mu.Unlock()
		return m, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*Menu), nil
}

func (s *Service) buildMenu(ctx context.Context, outletID uuid.UUID, includeTax bool) (*Menu, error) {
	q := s.db.Q()
	o, err := q.GetOutlet(ctx, outletID)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(o.Timezone)
	if err != nil {
		loc = time.UTC
	}
	cats, err := q.ListCategories(ctx, outletID)
	if err != nil {
		return nil, err
	}
	items, err := q.ListItems(ctx, outletID)
	if err != nil {
		return nil, err
	}
	groups, err := q.ListModifierGroups(ctx, outletID)
	if err != nil {
		return nil, err
	}
	mods, err := q.ListModifiers(ctx, outletID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	local := now.In(loc)

	modsByGroup := map[uuid.UUID][]Modifier{}
	for _, m := range mods {
		modsByGroup[m.GroupID] = append(modsByGroup[m.GroupID], modifierView(m))
	}
	groupsByItem := map[uuid.UUID][]ModifierGroup{}
	for _, g := range groups {
		gv := groupView(g)
		if ms := modsByGroup[g.ID]; ms != nil {
			gv.Modifiers = ms
		}
		groupsByItem[g.ItemID] = append(groupsByItem[g.ItemID], gv)
	}
	itemsByCat := map[uuid.UUID][]dbgen.MenuItem{}
	for _, it := range items {
		itemsByCat[it.CategoryID] = append(itemsByCat[it.CategoryID], it)
	}

	st, err := outlet.ParseSettings(o.Settings)
	if err != nil {
		return nil, err
	}
	m := &Menu{Currency: o.Currency, GeneratedAt: now.UTC(), Categories: []MenuCategory{}, DietaryTags: st.DietaryTags}
	if m.DietaryTags == nil {
		m.DietaryTags = []string{}
	}
	if includeTax {
		tcs, err := q.ListTaxClasses(ctx, outletID)
		if err != nil {
			return nil, err
		}
		m.TaxClasses = make([]TaxClass, len(tcs))
		for i, t := range tcs {
			m.TaxClasses[i] = taxClassView(t)
		}
	}
	for _, c := range cats {
		open := inWindow(c.AvailableFrom, c.AvailableTo, local)
		mc := MenuCategory{Category: categoryView(c), AvailableNow: open, Items: []MenuItem{}}
		for _, it := range itemsByCat[c.ID] {
			iv := itemView(it)
			if gs := groupsByItem[it.ID]; gs != nil {
				iv.Groups = gs
			}
			mc.Items = append(mc.Items, MenuItem{Item: iv, AvailableNow: open && it.Available})
		}
		m.Categories = append(m.Categories, mc)
	}
	return m, nil
}

// ---------------------------------------------------------------- tax classes

func (s *Service) ListTaxClasses(ctx context.Context, outletID uuid.UUID) ([]TaxClass, error) {
	rows, err := s.db.Q().ListTaxClasses(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]TaxClass, len(rows))
	for i, r := range rows {
		out[i] = taxClassView(r)
	}
	return out, nil
}

func (s *Service) CreateTaxClass(ctx context.Context, outletID uuid.UUID, in TaxClassInput) (TaxClass, error) {
	var out dbgen.TaxClass
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		var err error
		out, err = q.CreateTaxClass(ctx, dbgen.CreateTaxClassParams{OutletID: outletID, Name: in.Name, RateBp: in.RateBP})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("name_taken", "A tax class with this name already exists")
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "tax_class.created", Entity: "tax_class", EntityID: out.ID, After: taxClassView(out)})
	})
	return taxClassView(out), err
}

func (s *Service) UpdateTaxClass(ctx context.Context, outletID, id uuid.UUID, p TaxClassPatch) (TaxClass, error) {
	defer s.bump(outletID)
	var out dbgen.TaxClass
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetTaxClass(ctx, dbgen.GetTaxClassParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("tax class", err)
		}
		in := TaxClassInput{Name: cur.Name, RateBP: cur.RateBp}
		if err := p.Name.Apply("name", &in.Name); err != nil {
			return err
		}
		if err := p.RateBP.Apply("rate_bp", &in.RateBP); err != nil {
			return err
		}
		if err := httpx.Validate(&in); err != nil {
			return err
		}
		out, err = q.UpdateTaxClass(ctx, dbgen.UpdateTaxClassParams{OutletID: outletID, ID: id, Name: in.Name, RateBp: in.RateBP})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("name_taken", "A tax class with this name already exists")
		}
		if err != nil {
			return err
		}
		// Rates apply to items when their round is confirmed; open bills keep the frozen rate (8.1 rule 2).
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "tax_class.updated", Entity: "tax_class", EntityID: id, Before: taxClassView(cur), After: taxClassView(out)})
	})
	return taxClassView(out), err
}

func (s *Service) ArchiveTaxClass(ctx context.Context, outletID, id uuid.UUID) error {
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetTaxClass(ctx, dbgen.GetTaxClassParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("tax class", err)
		}
		n, err := q.CountItemsUsingTaxClass(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return httpx.Conflict("tax_class_in_use", "Move the items using this tax class first").WithDetails(map[string]any{"items": n})
		}
		if _, err := q.ArchiveTaxClass(ctx, dbgen.ArchiveTaxClassParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		return audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "tax_class.archived", Entity: "tax_class", EntityID: id, Before: taxClassView(cur)})
	})
}

// ---------------------------------------------------------------- categories

func (s *Service) ListCategories(ctx context.Context, outletID uuid.UUID) ([]Category, error) {
	rows, err := s.db.Q().ListCategories(ctx, outletID)
	if err != nil {
		return nil, err
	}
	out := make([]Category, len(rows))
	for i, r := range rows {
		out[i] = categoryView(r)
	}
	return out, nil
}

func (s *Service) CreateCategory(ctx context.Context, outletID uuid.UUID, in CategoryInput) (Category, error) {
	defer s.bump(outletID)
	from, to, err := categoryWindow(in)
	if err != nil {
		return Category{}, err
	}
	var out dbgen.MenuCategory
	err = s.db.Tx(ctx, func(q *dbgen.Queries) error {
		var err error
		out, err = q.CreateCategory(ctx, dbgen.CreateCategoryParams{OutletID: outletID, Name: in.Name, Sort: in.Sort, AvailableFrom: from, AvailableTo: to})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("name_taken", "A category with this name already exists")
		}
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "menu_category.created", Entity: "menu_category", EntityID: out.ID, After: categoryView(out)}); err != nil {
			return err
		}
		return emitMenuUpdated(ctx, q, outletID, "category", out.ID, "created")
	})
	return categoryView(out), err
}

func (s *Service) UpdateCategory(ctx context.Context, outletID, id uuid.UUID, p CategoryPatch) (Category, error) {
	defer s.bump(outletID)
	var out dbgen.MenuCategory
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetCategory(ctx, dbgen.GetCategoryParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("category", err)
		}
		cv := categoryView(cur)
		in := CategoryInput{Name: cur.Name, Sort: cur.Sort, AvailableFrom: cv.AvailableFrom, AvailableTo: cv.AvailableTo}
		if err := p.Name.Apply("name", &in.Name); err != nil {
			return err
		}
		if err := p.Sort.Apply("sort", &in.Sort); err != nil {
			return err
		}
		p.AvailableFrom.ApplyNullable(&in.AvailableFrom)
		p.AvailableTo.ApplyNullable(&in.AvailableTo)
		if err := httpx.Validate(&in); err != nil {
			return err
		}
		from, to, err := categoryWindow(in)
		if err != nil {
			return err
		}
		out, err = q.UpdateCategory(ctx, dbgen.UpdateCategoryParams{OutletID: outletID, ID: id, Name: in.Name, Sort: in.Sort, AvailableFrom: from, AvailableTo: to})
		if db.IsUniqueViolation(err) {
			return httpx.Conflict("name_taken", "A category with this name already exists")
		}
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "menu_category.updated", Entity: "menu_category", EntityID: id, Before: cv, After: categoryView(out)}); err != nil {
			return err
		}
		return emitMenuUpdated(ctx, q, outletID, "category", id, "updated")
	})
	return categoryView(out), err
}

func (s *Service) ArchiveCategory(ctx context.Context, outletID, id uuid.UUID) error {
	defer s.bump(outletID)
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetCategory(ctx, dbgen.GetCategoryParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("category", err)
		}
		n, err := q.CountItemsInCategory(ctx, id)
		if err != nil {
			return err
		}
		if n > 0 {
			return httpx.Conflict("category_not_empty", "Move or delete the items in this category first").WithDetails(map[string]any{"items": n})
		}
		if _, err := q.ArchiveCategory(ctx, dbgen.ArchiveCategoryParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "menu_category.archived", Entity: "menu_category", EntityID: id, Before: categoryView(cur)}); err != nil {
			return err
		}
		return emitMenuUpdated(ctx, q, outletID, "category", id, "archived")
	})
}

// ---------------------------------------------------------------- items

// checkItemRefs verifies the category and tax class belong to this outlet and are live.
func checkItemRefs(ctx context.Context, q *dbgen.Queries, outletID uuid.UUID, in ItemInput) error {
	if _, err := q.GetCategory(ctx, dbgen.GetCategoryParams{OutletID: outletID, ID: in.CategoryID}); err != nil {
		if db.IsNotFound(err) {
			return httpx.Unprocessable("invalid_reference", "Category does not exist").WithDetails(map[string]any{"field": "category_id"})
		}
		return err
	}
	if _, err := q.GetTaxClass(ctx, dbgen.GetTaxClassParams{OutletID: outletID, ID: in.TaxClassID}); err != nil {
		if db.IsNotFound(err) {
			return httpx.Unprocessable("invalid_reference", "Tax class does not exist").WithDetails(map[string]any{"field": "tax_class_id"})
		}
		return err
	}
	return nil
}

// GetItem returns one item with its modifier groups and modifiers.
func (s *Service) GetItem(ctx context.Context, outletID, id uuid.UUID) (Item, error) {
	return s.loadItem(ctx, s.db.Q(), outletID, id)
}

func (s *Service) loadItem(ctx context.Context, q *dbgen.Queries, outletID, id uuid.UUID) (Item, error) {
	it, err := q.GetItem(ctx, dbgen.GetItemParams{OutletID: outletID, ID: id})
	if err != nil {
		return Item{}, notFound("menu item", err)
	}
	iv := itemView(it)
	groups, err := q.ListModifierGroupsForItem(ctx, dbgen.ListModifierGroupsForItemParams{OutletID: outletID, ItemID: id})
	if err != nil {
		return Item{}, err
	}
	for _, g := range groups {
		gv := groupView(g)
		mods, err := q.ListModifiersForGroup(ctx, dbgen.ListModifiersForGroupParams{OutletID: outletID, GroupID: g.ID})
		if err != nil {
			return Item{}, err
		}
		for _, m := range mods {
			gv.Modifiers = append(gv.Modifiers, modifierView(m))
		}
		iv.Groups = append(iv.Groups, gv)
	}
	return iv, nil
}

func (s *Service) CreateItem(ctx context.Context, outletID uuid.UUID, in ItemInput) (Item, error) {
	defer s.bump(outletID)
	var out Item
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if err := checkItemRefs(ctx, q, outletID, in); err != nil {
			return err
		}
		available := in.Available == nil || *in.Available
		if in.PrepMinutes == 0 {
			in.PrepMinutes = DefaultPrepMinutes
		}
		it, err := q.CreateItem(ctx, dbgen.CreateItemParams{
			OutletID: outletID, CategoryID: in.CategoryID, Name: in.Name, Description: in.Description, Price: in.Price,
			TaxClassID: in.TaxClassID, Diet: in.Diet, SpiceLevel: in.SpiceLevel, PrepMinutes: in.PrepMinutes,
			ImageUrl: in.ImageURL, Available: available, Sort: in.Sort,
		})
		if err != nil {
			return err
		}
		out = itemView(it)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "menu_item.created", Entity: "menu_item", EntityID: it.ID, After: out}); err != nil {
			return err
		}
		return emitMenuUpdated(ctx, q, outletID, "item", it.ID, "created")
	})
	return out, err
}

func (s *Service) UpdateItem(ctx context.Context, outletID, id uuid.UUID, p ItemPatch) (Item, error) {
	defer s.bump(outletID)
	var out Item
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetItemForUpdate(ctx, dbgen.GetItemForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("menu item", err)
		}
		avail := cur.Available
		in := ItemInput{
			CategoryID: cur.CategoryID, Name: cur.Name, Description: cur.Description, Price: cur.Price,
			TaxClassID: cur.TaxClassID, Diet: cur.Diet, SpiceLevel: cur.SpiceLevel, PrepMinutes: cur.PrepMinutes,
			ImageURL: cur.ImageUrl, Available: &avail, Sort: cur.Sort,
		}
		for _, apply := range []func() error{
			func() error { return p.CategoryID.Apply("category_id", &in.CategoryID) },
			func() error { return p.Name.Apply("name", &in.Name) },
			func() error { return p.Description.Apply("description", &in.Description) },
			func() error { return p.Price.Apply("price", &in.Price) },
			func() error { return p.TaxClassID.Apply("tax_class_id", &in.TaxClassID) },
			func() error { return p.Diet.Apply("diet", &in.Diet) },
			func() error { return p.SpiceLevel.Apply("spice_level", &in.SpiceLevel) },
			func() error { return p.PrepMinutes.Apply("prep_minutes", &in.PrepMinutes) },
			func() error { return p.ImageURL.Apply("image_url", &in.ImageURL) },
			func() error { return p.Available.Apply("available", &avail) },
			func() error { return p.Sort.Apply("sort", &in.Sort) },
		} {
			if err := apply(); err != nil {
				return err
			}
		}
		if err := httpx.Validate(&in); err != nil {
			return err
		}
		if in.PrepMinutes == 0 {
			return httpx.FieldError("prep_minutes", "must be at least 1")
		}
		if err := checkItemRefs(ctx, q, outletID, in); err != nil {
			return err
		}
		it, err := q.UpdateItem(ctx, dbgen.UpdateItemParams{
			OutletID: outletID, ID: id, CategoryID: in.CategoryID, Name: in.Name, Description: in.Description,
			Price: in.Price, TaxClassID: in.TaxClassID, Diet: in.Diet, SpiceLevel: in.SpiceLevel,
			PrepMinutes: in.PrepMinutes, ImageUrl: in.ImageURL, Available: avail, Sort: in.Sort,
		})
		if err != nil {
			return err
		}
		out = itemView(it)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "menu_item.updated", Entity: "menu_item", EntityID: id, Before: itemView(cur), After: out}); err != nil {
			return err
		}
		if cur.Available != it.Available {
			if err := emitAvailability(ctx, q, outletID, it); err != nil {
				return err
			}
		}
		if err := emitMenuUpdated(ctx, q, outletID, "item", id, "updated"); err != nil {
			return err
		}
		out, err = s.loadItem(ctx, q, outletID, id)
		return err
	})
	return out, err
}

func (s *Service) ArchiveItem(ctx context.Context, outletID, id uuid.UUID) error {
	defer s.bump(outletID)
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetItemForUpdate(ctx, dbgen.GetItemForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("menu item", err)
		}
		// Archive, never delete: confirmed order items reference it and keep their own snapshots.
		if _, err := q.ArchiveItem(ctx, dbgen.ArchiveItemParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "menu_item.archived", Entity: "menu_item", EntityID: id, Before: itemView(cur)}); err != nil {
			return err
		}
		return emitMenuUpdated(ctx, q, outletID, "item", id, "archived")
	})
}

// SetAvailability 86s or un-86s an item (waiter, chef, KDS) and pushes it to every open menu (W-34, C-11).
func (s *Service) SetAvailability(ctx context.Context, outletID, id uuid.UUID, available bool) (Item, error) {
	defer s.bump(outletID)
	var out Item
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetItemForUpdate(ctx, dbgen.GetItemForUpdateParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("menu item", err)
		}
		it, err := q.SetItemAvailability(ctx, dbgen.SetItemAvailabilityParams{OutletID: outletID, ID: id, Available: available})
		if err != nil {
			return err
		}
		out = itemView(it)
		if cur.Available == available {
			return nil // no change, nothing to announce
		}
		action := "menu_item.86d"
		if available {
			action = "menu_item.un86d"
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: action, Entity: "menu_item", EntityID: id,
			Before: map[string]any{"available": cur.Available}, After: map[string]any{"available": available}}); err != nil {
			return err
		}
		return emitAvailability(ctx, q, outletID, it)
	})
	return out, err
}

// ---------------------------------------------------------------- modifier groups & modifiers

// Group or modifier changes alter what a cart line may contain or cost, so the item's
// price_version moves and carts re-quote (C-35).
func touchItem(ctx context.Context, q *dbgen.Queries, outletID, itemID uuid.UUID) error {
	if err := q.BumpItemPriceVersion(ctx, dbgen.BumpItemPriceVersionParams{OutletID: outletID, ID: itemID}); err != nil {
		return err
	}
	return emitMenuUpdated(ctx, q, outletID, "item", itemID, "updated")
}

func (s *Service) CreateGroup(ctx context.Context, outletID, itemID uuid.UUID, in GroupInput) (ModifierGroup, error) {
	defer s.bump(outletID)
	var out ModifierGroup
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		if _, err := q.GetItemForUpdate(ctx, dbgen.GetItemForUpdateParams{OutletID: outletID, ID: itemID}); err != nil {
			return notFound("menu item", err)
		}
		g, err := q.CreateModifierGroup(ctx, dbgen.CreateModifierGroupParams{OutletID: outletID, ItemID: itemID, Name: in.Name, MinSelect: in.Min, MaxSelect: in.Max, Sort: in.Sort})
		if err != nil {
			return err
		}
		out = groupView(g)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "modifier_group.created", Entity: "modifier_group", EntityID: g.ID, After: out}); err != nil {
			return err
		}
		return touchItem(ctx, q, outletID, itemID)
	})
	return out, err
}

func (s *Service) UpdateGroup(ctx context.Context, outletID, id uuid.UUID, p GroupPatch) (ModifierGroup, error) {
	defer s.bump(outletID)
	var out ModifierGroup
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetModifierGroup(ctx, dbgen.GetModifierGroupParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("modifier group", err)
		}
		in := GroupInput{Name: cur.Name, Min: cur.MinSelect, Max: cur.MaxSelect, Sort: cur.Sort}
		if err := p.Name.Apply("name", &in.Name); err != nil {
			return err
		}
		if err := p.Min.Apply("min", &in.Min); err != nil {
			return err
		}
		if err := p.Max.Apply("max", &in.Max); err != nil {
			return err
		}
		if err := p.Sort.Apply("sort", &in.Sort); err != nil {
			return err
		}
		if err := httpx.Validate(&in); err != nil {
			return err
		}
		g, err := q.UpdateModifierGroup(ctx, dbgen.UpdateModifierGroupParams{OutletID: outletID, ID: id, Name: in.Name, MinSelect: in.Min, MaxSelect: in.Max, Sort: in.Sort})
		if err != nil {
			return err
		}
		out = groupView(g)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "modifier_group.updated", Entity: "modifier_group", EntityID: id, Before: groupView(cur), After: out}); err != nil {
			return err
		}
		return touchItem(ctx, q, outletID, cur.ItemID)
	})
	return out, err
}

func (s *Service) ArchiveGroup(ctx context.Context, outletID, id uuid.UUID) error {
	defer s.bump(outletID)
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetModifierGroup(ctx, dbgen.GetModifierGroupParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("modifier group", err)
		}
		if _, err := q.ArchiveModifierGroup(ctx, dbgen.ArchiveModifierGroupParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "modifier_group.archived", Entity: "modifier_group", EntityID: id, Before: groupView(cur)}); err != nil {
			return err
		}
		return touchItem(ctx, q, outletID, cur.ItemID)
	})
}

func (s *Service) CreateModifier(ctx context.Context, outletID, groupID uuid.UUID, in ModifierInput) (Modifier, error) {
	defer s.bump(outletID)
	var out Modifier
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		g, err := q.GetModifierGroup(ctx, dbgen.GetModifierGroupParams{OutletID: outletID, ID: groupID})
		if err != nil {
			return notFound("modifier group", err)
		}
		m, err := q.CreateModifier(ctx, dbgen.CreateModifierParams{OutletID: outletID, GroupID: groupID, Name: in.Name, PriceDelta: in.PriceDelta, Available: in.Available == nil || *in.Available, Sort: in.Sort})
		if err != nil {
			return err
		}
		out = modifierView(m)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "modifier.created", Entity: "modifier", EntityID: m.ID, After: out}); err != nil {
			return err
		}
		return touchItem(ctx, q, outletID, g.ItemID)
	})
	return out, err
}

func (s *Service) UpdateModifier(ctx context.Context, outletID, id uuid.UUID, p ModifierPatch) (Modifier, error) {
	defer s.bump(outletID)
	var out Modifier
	err := s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetModifier(ctx, dbgen.GetModifierParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("modifier", err)
		}
		g, err := q.GetModifierGroup(ctx, dbgen.GetModifierGroupParams{OutletID: outletID, ID: cur.GroupID})
		if err != nil {
			return notFound("modifier group", err)
		}
		avail := cur.Available
		in := ModifierInput{Name: cur.Name, PriceDelta: cur.PriceDelta, Available: &avail, Sort: cur.Sort}
		if err := p.Name.Apply("name", &in.Name); err != nil {
			return err
		}
		if err := p.PriceDelta.Apply("price_delta", &in.PriceDelta); err != nil {
			return err
		}
		if err := p.Available.Apply("available", &avail); err != nil {
			return err
		}
		if err := p.Sort.Apply("sort", &in.Sort); err != nil {
			return err
		}
		if err := httpx.Validate(&in); err != nil {
			return err
		}
		m, err := q.UpdateModifier(ctx, dbgen.UpdateModifierParams{OutletID: outletID, ID: id, Name: in.Name, PriceDelta: in.PriceDelta, Available: avail, Sort: in.Sort})
		if err != nil {
			return err
		}
		out = modifierView(m)
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "modifier.updated", Entity: "modifier", EntityID: id, Before: modifierView(cur), After: out}); err != nil {
			return err
		}
		return touchItem(ctx, q, outletID, g.ItemID)
	})
	return out, err
}

func (s *Service) ArchiveModifier(ctx context.Context, outletID, id uuid.UUID) error {
	defer s.bump(outletID)
	return s.db.Tx(ctx, func(q *dbgen.Queries) error {
		cur, err := q.GetModifier(ctx, dbgen.GetModifierParams{OutletID: outletID, ID: id})
		if err != nil {
			return notFound("modifier", err)
		}
		g, err := q.GetModifierGroup(ctx, dbgen.GetModifierGroupParams{OutletID: outletID, ID: cur.GroupID})
		if err != nil {
			return notFound("modifier group", err)
		}
		if _, err := q.ArchiveModifier(ctx, dbgen.ArchiveModifierParams{OutletID: outletID, ID: id}); err != nil {
			return err
		}
		if err := audit.Record(ctx, q, audit.Entry{OutletID: outletID, Action: "modifier.archived", Entity: "modifier", EntityID: id, Before: modifierView(cur)}); err != nil {
			return err
		}
		return touchItem(ctx, q, outletID, g.ItemID)
	})
}

// bump invalidates this instance's cached menu after a write (whether or not it committed).
// Invalidate drops the outlet's cached menu (a change outside the menu tables, e.g. settings).
func (s *Service) Invalidate(outletID uuid.UUID) { s.bump(outletID) }

func (s *Service) bump(outletID uuid.UUID) {
	s.mu.Lock()
	s.gen++
	delete(s.cache, outletID)
	s.mu.Unlock()
}
