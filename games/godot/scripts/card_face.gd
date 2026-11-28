class_name CardFace
extends Control
## One Colour Clash card, drawn in code: original art in the app's style (outlined, rounded, with a
## lip), never another game's design. Each colour also has its own corner shape (circle, triangle,
## square, diamond) so the cards can be told apart without relying on colour.

signal tapped(card: Dictionary)

var card: Dictionary = {}  # {id, colour, kind}; empty = the back of a card
var playable := false  # raised and outlined when it can be played now
var dimmed := false  # not playable on your turn
var count_text := ""  # drawn on a card back (the draw pile)


func _init(c: Dictionary = {}, w: float = 66.0) -> void:
	card = c
	custom_minimum_size = Vector2(w, w * 1.45)
	mouse_filter = Control.MOUSE_FILTER_STOP


func _gui_input(event: InputEvent) -> void:
	var press := false
	if event is InputEventMouseButton and event.button_index == MOUSE_BUTTON_LEFT and event.pressed:
		press = true
	elif event is InputEventScreenTouch and event.pressed:
		press = true
	if press:
		accept_event()
		tapped.emit(card)


func bg_colour() -> Color:
	if card.is_empty():
		return UI.INK
	var k: String = card.get("kind", "")
	if k == "wild" or k == "wild4":
		return UI.INK
	return UI.colour_of(card.get("colour", ""))


func _draw() -> void:
	var r := Rect2(Vector2.ZERO, size)
	var lift := -8.0 if playable else 0.0
	r.position.y += lift + 8.0
	r.size.y -= 8.0
	var radius := int(size.x * 0.16)
	var s := UI.box(bg_colour(), radius, 3)
	if playable:
		s.border_color = UI.MUSTARD
		s.set_border_width_all(3)
		s.border_width_bottom = 6
	draw_style_box(s, r)
	var inner := r.grow_individual(-6, -6, -6, -9)
	if card.is_empty():
		_draw_back(inner)
	else:
		_draw_front(inner)
	if dimmed:
		var shade := UI.box(Color(UI.PINK, 0.55), radius, 3, Color(0, 0, 0, 0))
		shade.border_color = Color(0, 0, 0, 0)
		draw_style_box(shade, r)


func _draw_back(inner: Rect2) -> void:
	# A cream ring and a mustard zigzag: the draw pile.
	var ring := StyleBoxFlat.new()
	ring.draw_center = false
	ring.border_color = UI.CREAM
	ring.set_border_width_all(2)
	ring.set_corner_radius_all(int(inner.size.x * 0.12))
	ring.anti_aliasing = true
	draw_style_box(ring, inner)
	var c := inner.get_center()
	var w := inner.size.x * 0.32
	var pts := PackedVector2Array([c + Vector2(-w, w * 0.6), c + Vector2(-w * 0.2, w * 0.1), c + Vector2(w * 0.2, w * 0.1), c + Vector2(w, -w * 0.6)])
	draw_polyline(pts, UI.MUSTARD, 3.0, true)
	if count_text != "":
		var f := UI.heavy_font
		var fs := int(size.x * 0.22)
		draw_string(f, Vector2(inner.position.x, inner.end.y - 6), count_text, HORIZONTAL_ALIGNMENT_CENTER, inner.size.x, fs, UI.CREAM)


func _draw_front(inner: Rect2) -> void:
	var k: String = card.get("kind", "")
	var colour: String = card.get("colour", "")
	var light := colour == "yellow"
	var corner_fg := UI.INK if light else UI.CREAM
	var small := int(size.x * 0.22)
	# Corner: the value, and the colour's shape.
	draw_string(UI.heavy_font, inner.position + Vector2(2, small), _short(k), HORIZONTAL_ALIGNMENT_LEFT, -1, small, corner_fg)
	if colour != "":
		_shape(colour, inner.position + Vector2(inner.size.x - small * 0.55, small * 0.6), small * 0.32, corner_fg)
	# Centre: a cream panel with the value in dark ink (readable on every colour).
	var c := inner.get_center() + Vector2(0, small * 0.25)
	var pw := inner.size.x * 0.78
	var panel := Rect2(c - Vector2(pw / 2, pw * 0.62), Vector2(pw, pw * 1.24))
	var ps := StyleBoxFlat.new()
	ps.bg_color = UI.CREAM
	ps.set_corner_radius_all(int(pw * 0.5))
	ps.anti_aliasing = true
	draw_style_box(ps, panel)
	var big := int(size.x * 0.5)
	match k:
		"skip":
			draw_arc(c, pw * 0.26, 0, TAU, 32, UI.INK, 3.5, true)
			draw_line(c + Vector2(-pw * 0.18, pw * 0.18), c + Vector2(pw * 0.18, -pw * 0.18), UI.INK, 3.5, true)
		"reverse":
			var a := pw * 0.22
			draw_line(c + Vector2(-a, -a * 0.45), c + Vector2(a, -a * 0.45), UI.INK, 3.5, true)
			draw_line(c + Vector2(a, -a * 0.45), c + Vector2(a * 0.45, -a * 0.95), UI.INK, 3.5, true)
			draw_line(c + Vector2(a, a * 0.45), c + Vector2(-a, a * 0.45), UI.INK, 3.5, true)
			draw_line(c + Vector2(-a, a * 0.45), c + Vector2(-a * 0.45, a * 0.95), UI.INK, 3.5, true)
		"draw2":
			_centre_text(c, "+2", big, UI.INK)
		"wild", "wild4":
			var rr := pw * 0.3
			var cols := [UI.CARD_RED, UI.CARD_YELLOW, UI.CARD_GREEN, UI.CARD_BLUE]
			for i in 4:
				var pts := PackedVector2Array([c])
				for j in 9:
					pts.append(c + Vector2.from_angle(-PI / 2 + TAU * (i + j / 8.0) / 4.0) * rr)
				draw_colored_polygon(pts, cols[i])
			draw_arc(c, rr, 0, TAU, 36, UI.INK, 2.5, true)
			if k == "wild4":
				_centre_text(c + Vector2(0, rr + small * 0.9), "+4", small, UI.INK)
		_:
			_centre_text(c, k, big, UI.INK)


func _centre_text(c: Vector2, text: String, fs: int, colour: Color) -> void:
	var f := UI.display_font
	var w := f.get_string_size(text, HORIZONTAL_ALIGNMENT_LEFT, -1, fs).x
	draw_string(f, c + Vector2(-w / 2, fs * 0.34), text, HORIZONTAL_ALIGNMENT_LEFT, -1, fs, colour)


func _short(k: String) -> String:
	match k:
		"skip":
			return "⊘" if UI.heavy_font.has_char("⊘".unicode_at(0)) else "S"
		"reverse":
			return "R"
		"draw2":
			return "+2"
		"wild":
			return "W"
		"wild4":
			return "+4"
	return k


func _shape(colour: String, at: Vector2, r: float, c: Color) -> void:
	match colour:
		"red":
			draw_circle(at, r, c)
		"yellow":
			draw_colored_polygon(PackedVector2Array([at + Vector2(0, -r * 1.1), at + Vector2(r, r * 0.8), at + Vector2(-r, r * 0.8)]), c)
		"green":
			draw_rect(Rect2(at - Vector2(r, r) * 0.85, Vector2(r, r) * 1.7), c)
		"blue":
			draw_colored_polygon(PackedVector2Array([at + Vector2(0, -r * 1.15), at + Vector2(r, 0), at + Vector2(0, r * 1.15), at + Vector2(-r, 0)]), c)


## A short name for a card, for messages ("Red 7", "Blue Skip", "Wild Draw Four").
static func describe(c: Dictionary) -> String:
	var k: String = c.get("kind", "")
	var col := UI.colour_label(c.get("colour", ""))
	match k:
		"skip":
			return col + " Skip"
		"reverse":
			return col + " Reverse"
		"draw2":
			return col + " Draw Two"
		"wild":
			return "Wild"
		"wild4":
			return "Wild Draw Four"
	return col + " " + k
