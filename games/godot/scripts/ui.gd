class_name UI
extends RefCounted
## The guest app's design language in Godot: dusty pink, cocoa ink, chunky soft-serif headlines
## (Fraunces), Montserrat for everything else, outlined cards and pill buttons with a solid lip.
## Every text/background pair matches the web app's WCAG AA-checked palette.

const PINK := Color("#f4b8ae")
const PINK_DEEP := Color("#ee9f95")
const PEACH := Color("#f2a27c")
const SUN := Color("#f7c66b")
const MUSTARD := Color("#f6b62b")
const CORAL := Color("#ef7356")
const GREEN := Color("#2f5e38")
const CREAM := Color("#fbe9cc")
const PAPER := Color("#fff4e2")
const INK := Color("#47211d")
const SOFT := Color("#6c372f")
const OK := Color("#245030")
const OK_BG := Color("#d9ead0")
const DANGER := Color("#9e2418")
const DANGER_BG := Color("#fbd3c6")

# Colour Clash card colours: deep enough for cream symbols (contrast >= 3:1 for large text).
const CARD_RED := Color("#c63c2b")
const CARD_YELLOW := Color("#e2a012")
const CARD_GREEN := Color("#2f7a45")
const CARD_BLUE := Color("#2f63a8")

static var display_font: FontVariation
static var body_font: FontVariation
static var bold_font: FontVariation
static var heavy_font: FontVariation


static func _variation(base: Font, axes: Dictionary) -> FontVariation:
	var ts := TextServerManager.get_primary_interface()
	var f := FontVariation.new()
	f.base_font = base
	var coords := {}
	for k in axes:
		coords[ts.name_to_tag(k)] = axes[k]
	f.variation_opentype = coords
	return f


## Builds the fonts and the theme; call once at start.
static func make_theme() -> Theme:
	var fraunces: FontFile = load("res://fonts/fraunces-soft.woff2")
	var montserrat: FontFile = load("res://fonts/montserrat.woff2")
	display_font = _variation(fraunces, {"wght": 860, "SOFT": 100})
	body_font = _variation(montserrat, {"wght": 520})
	bold_font = _variation(montserrat, {"wght": 700})
	heavy_font = _variation(montserrat, {"wght": 800})

	var t := Theme.new()
	t.default_font = body_font
	t.default_font_size = 16

	for kind in ["Button", "MenuButton", "OptionButton"]:
		t.set_stylebox("normal", kind, box(CREAM, 999, 3))
		t.set_stylebox("hover", kind, box(PAPER, 999, 3))
		t.set_stylebox("pressed", kind, pressed_box(CREAM, 999))
		t.set_stylebox("disabled", kind, box(Color(CREAM, 0.6), 999, 3, Color(INK, 0.45)))
		t.set_stylebox("focus", kind, focus_box(999))
		t.set_font(&"font", kind, bold_font)
		t.set_font_size(&"font_size", kind, 16)
		for c in ["font_color", "font_hover_color", "font_pressed_color", "font_focus_color", "font_hover_pressed_color"]:
			t.set_color(c, kind, INK)
		t.set_color("font_disabled_color", kind, Color(INK, 0.55))

	t.set_color("font_color", "Label", INK)
	t.set_font_size("font_size", "Label", 16)

	var le := StyleBoxFlat.new()
	le.bg_color = PAPER
	le.border_color = INK
	le.set_border_width_all(2)
	le.set_corner_radius_all(16)
	le.content_margin_left = 16
	le.content_margin_right = 16
	le.content_margin_top = 12
	le.content_margin_bottom = 12
	le.anti_aliasing = true
	t.set_stylebox("normal", "LineEdit", le)
	var le_focus := le.duplicate() as StyleBoxFlat
	le_focus.border_width_bottom = 4
	t.set_stylebox("focus", "LineEdit", le_focus)
	t.set_color("font_color", "LineEdit", INK)
	t.set_color("font_placeholder_color", "LineEdit", SOFT)
	t.set_color("caret_color", "LineEdit", INK)
	t.set_color("selection_color", "LineEdit", Color(MUSTARD, 0.6))
	t.set_font_size("font_size", "LineEdit", 18)
	t.set_font(&"font", "LineEdit", bold_font)

	t.set_stylebox("panel", "PanelContainer", box(CREAM, 22, 4))
	t.set_stylebox("panel", "TooltipPanel", box(PAPER, 10, 0))
	return t


## A rounded box with the cocoa outline and a solid lip underneath (the web app's offset shadow).
static func box(bg: Color, radius: int = 20, lip: int = 4, border: Color = INK) -> StyleBoxFlat:
	var s := StyleBoxFlat.new()
	s.bg_color = bg
	s.border_color = border
	s.set_border_width_all(2)
	s.border_width_bottom = 2 + lip
	s.set_corner_radius_all(radius)
	s.corner_detail = 10
	s.anti_aliasing = true
	s.content_margin_left = 18
	s.content_margin_right = 18
	s.content_margin_top = 11
	s.content_margin_bottom = 11
	return s


static func pressed_box(bg: Color, radius: int) -> StyleBoxFlat:
	var s := box(bg, radius, 1)
	s.content_margin_top = 13  # the label moves down as the lip shrinks
	s.content_margin_bottom = 9
	return s


static func focus_box(radius: int) -> StyleBoxFlat:
	var s := StyleBoxFlat.new()
	s.draw_center = false
	s.border_color = INK
	s.set_border_width_all(3)
	s.set_corner_radius_all(radius)
	s.expand_margin_left = 4
	s.expand_margin_right = 4
	s.expand_margin_top = 4
	s.expand_margin_bottom = 4
	return s


## A pill button. kind: "cream", "green" (primary), "mustard", "coral".
static func button(text: String, kind: String = "cream", size: int = 16) -> Button:
	var b := Button.new()
	b.text = text
	b.custom_minimum_size = Vector2(0, 50)
	b.focus_mode = Control.FOCUS_ALL
	b.add_theme_font_size_override("font_size", size)
	var bg := CREAM
	var fg := INK
	match kind:
		"green":
			bg = GREEN
			fg = CREAM
		"mustard":
			bg = MUSTARD
		"coral":
			bg = CORAL
		"paper":
			bg = PAPER
	if kind != "cream":
		b.add_theme_stylebox_override("normal", box(bg, 999, 3))
		b.add_theme_stylebox_override("hover", box(bg.lightened(0.06), 999, 3))
		b.add_theme_stylebox_override("pressed", pressed_box(bg, 999))
		for c in ["font_color", "font_hover_color", "font_pressed_color", "font_focus_color", "font_hover_pressed_color"]:
			b.add_theme_color_override(c, fg)
	return b


static func label(text: String, size: int = 16, font: Font = null, color: Color = INK) -> Label:
	var l := Label.new()
	l.text = text
	l.add_theme_font_size_override("font_size", size)
	if font != null:
		l.add_theme_font_override("font", font)
	l.add_theme_color_override("font_color", color)
	l.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	return l


## A chunky soft-serif headline, like the web app's h1.
static func heading(text: String, size: int = 34) -> Label:
	var l := label(text, size, display_font)
	l.add_theme_constant_override("line_spacing", -4)
	return l


static func card(bg: Color = CREAM, radius: int = 22, lip: int = 4) -> PanelContainer:
	var p := PanelContainer.new()
	var s := box(bg, radius, lip)
	s.content_margin_left = 16
	s.content_margin_right = 16
	s.content_margin_top = 14
	s.content_margin_bottom = 14
	p.add_theme_stylebox_override("panel", s)
	return p


## A small outlined pill with text (status chips, "Host", "1 card").
static func chip(text: String, bg: Color = PAPER, fg: Color = INK, size: int = 13) -> PanelContainer:
	var p := PanelContainer.new()
	var s := box(bg, 999, 0)
	s.content_margin_left = 10
	s.content_margin_right = 10
	s.content_margin_top = 2
	s.content_margin_bottom = 2
	p.add_theme_stylebox_override("panel", s)
	var l := label(text, size, heavy_font, fg)
	l.autowrap_mode = TextServer.AUTOWRAP_OFF
	p.add_child(l)
	return p


static func field(placeholder: String, max_len: int = 0) -> LineEdit:
	var e := LineEdit.new()
	e.placeholder_text = placeholder
	e.custom_minimum_size = Vector2(0, 54)
	if max_len > 0:
		e.max_length = max_len
	e.select_all_on_focus = true
	return e


static func vbox(sep: int = 14) -> VBoxContainer:
	var v := VBoxContainer.new()
	v.add_theme_constant_override("separation", sep)
	return v


static func hbox(sep: int = 10) -> HBoxContainer:
	var h := HBoxContainer.new()
	h.add_theme_constant_override("separation", sep)
	return h


static func colour_of(colour: String) -> Color:
	match colour:
		"red":
			return CARD_RED
		"yellow":
			return CARD_YELLOW
		"green":
			return CARD_GREEN
		"blue":
			return CARD_BLUE
	return INK


static func colour_label(colour: String) -> String:
	return colour.capitalize() if colour != "" else "Any"
