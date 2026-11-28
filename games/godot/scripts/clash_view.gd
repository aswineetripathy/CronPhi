class_name ClashView
extends VBoxContainer
## Colour Clash: other players, the discard and draw piles, your hand, the colour picker.

signal action(a: Dictionary)

var opponents: HFlowContainer
var turn_bar: GameCommon.TurnBar
var table_row: HBoxContainer
var top_card: CardFace
var pile: CardFace
var colour_chip: PanelContainer
var colour_label: Label
var last_label: Label
var hand: HandView
var choice_row: HBoxContainer
var picker: PanelContainer
var pending_wild := -1
var gs := {}
var you_seat := -1
var my_turn := false
var drew := false


func _init() -> void:
	add_theme_constant_override("separation", 10)
	opponents = HFlowContainer.new()
	opponents.add_theme_constant_override("h_separation", 6)
	opponents.add_theme_constant_override("v_separation", 6)
	opponents.alignment = FlowContainer.ALIGNMENT_CENTER
	add_child(opponents)
	turn_bar = GameCommon.TurnBar.new()
	add_child(turn_bar)

	table_row = UI.hbox(18)
	table_row.alignment = BoxContainer.ALIGNMENT_CENTER
	table_row.size_flags_vertical = Control.SIZE_EXPAND_FILL
	add_child(table_row)
	pile = CardFace.new({}, 74.0)
	pile.size_flags_vertical = Control.SIZE_SHRINK_CENTER  # keep card proportions in the tall row
	pile.tapped.connect(func(_c): _draw_card())
	table_row.add_child(pile)
	top_card = CardFace.new({"kind": "0", "colour": "red"}, 92.0)
	top_card.mouse_filter = Control.MOUSE_FILTER_IGNORE
	top_card.size_flags_vertical = Control.SIZE_SHRINK_CENTER
	table_row.add_child(top_card)
	var info := UI.vbox(6)
	info.alignment = BoxContainer.ALIGNMENT_CENTER
	colour_chip = UI.chip("Red", UI.CARD_RED, UI.CREAM, 14)
	colour_label = colour_chip.get_child(0)
	info.add_child(UI.label("Colour", 12, UI.bold_font, UI.SOFT))
	info.add_child(colour_chip)
	table_row.add_child(info)

	last_label = UI.label("", 14, UI.bold_font, UI.SOFT)
	last_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	add_child(last_label)

	choice_row = UI.hbox(10)
	choice_row.alignment = BoxContainer.ALIGNMENT_CENTER
	add_child(choice_row)

	hand = HandView.new()
	hand.card_tapped.connect(_on_card)
	add_child(hand)

	picker = _make_picker()
	picker.visible = false
	add_child(picker)


func _make_picker() -> PanelContainer:
	var p := UI.card(UI.PAPER, 22, 4)
	var v := UI.vbox(10)
	p.add_child(v)
	v.add_child(UI.label("Choose the next colour", 17, UI.heavy_font))
	var g := GridContainer.new()
	g.columns = 2
	g.add_theme_constant_override("h_separation", 10)
	g.add_theme_constant_override("v_separation", 10)
	v.add_child(g)
	for col in ["red", "yellow", "green", "blue"]:
		var b := UI.button(UI.colour_label(col), "cream")
		var bg := UI.colour_of(col)
		var fg := UI.INK if col == "yellow" else UI.CREAM
		b.add_theme_stylebox_override("normal", UI.box(bg, 999, 3))
		b.add_theme_stylebox_override("hover", UI.box(bg.lightened(0.08), 999, 3))
		b.add_theme_stylebox_override("pressed", UI.pressed_box(bg, 999))
		for c in ["font_color", "font_hover_color", "font_pressed_color", "font_focus_color", "font_hover_pressed_color"]:
			b.add_theme_color_override(c, fg)
		b.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		b.name = "colour_" + col
		b.pressed.connect(func(): _pick(col))
		g.add_child(b)
	var cancel := UI.button("Cancel", "cream", 14)
	cancel.pressed.connect(func():
		pending_wild = -1
		picker.visible = false)
	v.add_child(cancel)
	return p


func update(state: Dictionary) -> void:
	gs = state
	you_seat = int(gs.get("your_seat", -1))
	var v: Dictionary = gs.get("view", {})
	var turn = gs.get("turn")
	my_turn = turn != null and int(turn) == you_seat and not gs.get("finished", false)
	drew = v.get("drawn") != null
	# Other players: name, table, cards left, "1 card" badge, turn highlight.
	for c in opponents.get_children():
		opponents.remove_child(c)
		c.queue_free()
	var counts: Array = v.get("counts", [])
	for s in gs.get("seats", []):
		var seat := int(s.get("seat", 0))
		if seat == you_seat:
			continue
		var n := int(counts[seat]) if seat < counts.size() else 0
		var active := bool(s.get("active", true)) and n >= 0
		var text := str(s.get("nickname", "")) + " · " + str(s.get("table", ""))
		if active:
			text += " · " + str(n) + (" card" if n == 1 else " cards")
		else:
			text += " · left"
		var bg := UI.MUSTARD if (turn != null and int(turn) == seat) else UI.PAPER
		if active and n == 1:
			bg = UI.CORAL  # rule 8: "1 card" shown to everyone
		var chip := UI.chip(text, bg, UI.INK, 13)
		if not active:
			chip.modulate = Color(1, 1, 1, 0.5)
		opponents.add_child(chip)
	# Piles and colour.
	top_card.card = v.get("top", {})
	top_card.queue_redraw()
	pile.count_text = str(int(v.get("draw_pile", 0)))
	pile.playable = my_turn and not drew
	pile.queue_redraw()
	var colour: String = v.get("colour", "")
	colour_label.text = UI.colour_label(colour)
	colour_label.add_theme_color_override("font_color", UI.INK if colour == "yellow" else UI.CREAM)
	colour_chip.add_theme_stylebox_override("panel", _chip_box(UI.colour_of(colour)))
	# Turn line.
	var you_count := int(counts[you_seat]) if you_seat >= 0 and you_seat < counts.size() else 0
	if gs.get("finished", false):
		turn_bar.set_turn("Game over", false, 0, 30, false)
	elif turn != null:
		var t := ""
		if my_turn:
			t = "Play the drawn card, or keep it" if drew else "Your turn: play a card or draw"
		else:
			t = GameCommon.seat_name(gs, int(turn), you_seat) + "'s turn"
		turn_bar.set_turn(t, my_turn, int(gs.get("turn_ms", 0)), int(gs.get("turn_seconds", 30)), true)
	last_label.text = _describe_last(v.get("last"))
	if you_count == 1 and not gs.get("finished", false):
		last_label.text += ("\n" if last_label.text != "" else "") + "One card left!"
	# Choices after drawing a playable card (rule 6).
	for c in choice_row.get_children():
		choice_row.remove_child(c)  # free the name "keep" for the new button now
		c.queue_free()
	if my_turn and v.get("can_pass", false):
		var keep := UI.button("Keep it", "cream", 15)
		keep.name = "keep"
		keep.pressed.connect(func(): action.emit({"pass": true}))
		choice_row.add_child(keep)
	hand.set_hand(v.get("hand", []), v.get("playable", []), my_turn)
	if not my_turn:
		picker.visible = false
		pending_wild = -1


func _chip_box(bg: Color) -> StyleBoxFlat:
	var s := UI.box(bg, 999, 0)
	s.content_margin_left = 12
	s.content_margin_right = 12
	s.content_margin_top = 3
	s.content_margin_bottom = 3
	return s


func _on_card(card: Dictionary) -> void:
	if not my_turn:
		return
	var id := int(card.get("id", -1))
	var ok := false
	for p in gs.get("view", {}).get("playable", []):
		if int(p) == id:
			ok = true
	if not ok:
		return
	var k: String = card.get("kind", "")
	if k == "wild" or k == "wild4":
		pending_wild = id
		picker.visible = true
		return
	action.emit({"play": id})


func _pick(col: String) -> void:
	if pending_wild >= 0:
		action.emit({"play": pending_wild, "colour": col})
	pending_wild = -1
	picker.visible = false


func _draw_card() -> void:
	if my_turn and not drew:
		action.emit({"draw": true})


func _describe_last(last) -> String:
	if not (last is Dictionary):
		return ""
	var who := GameCommon.seat_name(gs, int(last.get("seat", 0)), you_seat)
	var target := ""
	if last.get("target") != null:
		target = GameCommon.seat_name(gs, int(last.get("target")), you_seat)
	match str(last.get("kind", "")):
		"play":
			var c: Dictionary = last.get("card", {})
			var k: String = c.get("kind", "")
			var s := who + " played " + CardFace.describe(c)
			if k == "wild" or k == "wild4":
				s += " (" + UI.colour_label(str(last.get("colour", ""))) + ")"
			if k == "draw2" or k == "wild4":
				s += ": " + target + (" draw " if target == "You" else " draws ") + str(int(last.get("drew", 0)))
			elif target != "":
				s += ": " + target + (" miss a turn" if target == "You" else " misses a turn")
			return s
		"draw":
			return who + (" drew a card" if who != "You" else " drew a card")
		"pass":
			return who + (" kept the card" if who != "You" else " kept the card")
		"auto_draw":
			return "Time ran out: " + who + (" drew a card")
		"auto_pass":
			return "Time ran out: " + who + " kept the card"
	return ""
