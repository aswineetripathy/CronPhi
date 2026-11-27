class_name FourRowView
extends VBoxContainer
## Four in a Row: who is who, the turn and timer, the board.

signal action(a: Dictionary)

var turn_bar: GameCommon.TurnBar
var players: HBoxContainer
var board: BoardView
var note: Label
var you_seat := -1


func _init() -> void:
	add_theme_constant_override("separation", 12)
	players = UI.hbox(8)
	players.alignment = BoxContainer.ALIGNMENT_CENTER
	add_child(players)
	turn_bar = GameCommon.TurnBar.new()
	add_child(turn_bar)
	board = BoardView.new()
	board.size_flags_vertical = Control.SIZE_EXPAND_FILL
	board.column_tapped.connect(func(c): action.emit({"column": c}))
	add_child(board)
	note = UI.label("", 14, UI.bold_font, UI.SOFT)
	note.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	add_child(note)


func update(gs: Dictionary) -> void:
	you_seat = int(gs.get("your_seat", -1))
	var v: Dictionary = gs.get("view", {})
	var turn = gs.get("turn")
	var mine := turn != null and int(turn) == you_seat
	for c in players.get_children():
		c.queue_free()
	for s in gs.get("seats", []):
		var seat := int(s.get("seat", 0))
		var name := "You" if seat == you_seat else str(s.get("nickname", ""))
		var chip := UI.chip(name + " · " + str(s.get("table", "")), BoardView.DISC[clampi(seat, 0, 1)], UI.INK, 14)
		if not bool(s.get("active", true)):
			chip.modulate = Color(1, 1, 1, 0.5)
		players.add_child(chip)
	board.set_state(v, mine)
	if gs.get("finished", false):
		turn_bar.set_turn("Game over", false, 0, 30, false)
	elif turn != null:
		var who := GameCommon.seat_name(gs, int(turn), you_seat)
		turn_bar.set_turn("Your turn: tap a column" if mine else who + "'s turn", mine, int(gs.get("turn_ms", 0)), int(gs.get("turn_seconds", 30)), true)
	var last = v.get("last")
	note.text = ""
	if last is Dictionary and bool(last.get("auto", false)):
		note.text = "Time ran out: " + GameCommon.seat_name(gs, int(last.get("seat", 0)), you_seat) + " dropped in the middle"
