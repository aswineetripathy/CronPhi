class_name BoardView
extends Control
## The Four in a Row board: 7 columns × 6 rows, drawn in code. Tap anywhere in a column to drop.

signal column_tapped(column: int)

const COLS := 7
const ROWS := 6
const DISC := [UI.CORAL, UI.MUSTARD]  # seat 0, seat 1

var board: Array = []  # [column][row], row 0 at the bottom; -1 empty
var line: Array = []  # winning cells [[c, r], …]
var last := {}  # {seat, column, row}
var open: Array = []  # columns that can take a disc
var my_turn := false
var hover := -1
var drop := 1.0  # 0 → 1 while the last disc falls


func _init() -> void:
	mouse_filter = Control.MOUSE_FILTER_STOP
	custom_minimum_size = Vector2(300, 260)


func set_state(v: Dictionary, mine: bool) -> void:
	var prev: Dictionary = last
	board = v.get("board", [])
	line = v.get("line", [])
	last = v.get("last", {}) if v.get("last") is Dictionary else {}
	# JSON numbers arrive as floats, and Array.has() compares types strictly: keep ints.
	open = []
	for c in v.get("open", []):
		open.append(int(c))
	my_turn = mine
	if not last.is_empty() and (prev.is_empty() or prev.get("column") != last.get("column") or prev.get("row") != last.get("row") or prev.get("seat") != last.get("seat")):
		drop = 0.0
		var tw := create_tween()
		tw.tween_property(self, "drop", 1.0, 0.28).set_trans(Tween.TRANS_QUAD).set_ease(Tween.EASE_IN)
		tw.tween_callback(queue_redraw)
	queue_redraw()


func _process(_d: float) -> void:
	if drop < 1.0:
		queue_redraw()


func _layout() -> Dictionary:
	var cell: float = min(size.x / COLS, (size.y - 10.0) / ROWS)
	var w := cell * COLS
	var h := cell * ROWS
	var origin := Vector2((size.x - w) / 2.0, 4.0)
	return {"cell": cell, "origin": origin, "w": w, "h": h}


func column_at(x: float) -> int:
	var l := _layout()
	var c := int(floor((x - l.origin.x) / l.cell))
	return c if c >= 0 and c < COLS else -1


## Where column c sits, in this control's coordinates (for the test probe).
func column_rect(c: int) -> Rect2:
	var l := _layout()
	return Rect2(l.origin + Vector2(c * l.cell, 0), Vector2(l.cell, l.h))


func _gui_input(event: InputEvent) -> void:
	if event is InputEventMouseMotion:
		var c := column_at(event.position.x)
		if c != hover:
			hover = c
			queue_redraw()
	var press := false
	var pos := Vector2.ZERO
	if event is InputEventMouseButton and event.button_index == MOUSE_BUTTON_LEFT and event.pressed:
		press = true
		pos = event.position
	elif event is InputEventScreenTouch and event.pressed:
		press = true
		pos = event.position
	if press:
		accept_event()
		var c := column_at(pos.x)
		if c >= 0 and my_turn and open.has(c):
			column_tapped.emit(c)


func _notification(what: int) -> void:
	if what == NOTIFICATION_MOUSE_EXIT and hover != -1:
		hover = -1
		queue_redraw()


func _draw() -> void:
	var l := _layout()
	var cell: float = l.cell
	var o: Vector2 = l.origin
	var frame := UI.box(UI.GREEN, int(cell * 0.35), 5)
	draw_style_box(frame, Rect2(o - Vector2(6, 6), Vector2(l.w + 12, l.h + 12)))
	if my_turn and hover >= 0 and open.has(hover):
		var hs := StyleBoxFlat.new()
		hs.bg_color = Color(UI.CREAM, 0.18)
		hs.set_corner_radius_all(int(cell * 0.3))
		draw_style_box(hs, Rect2(o + Vector2(hover * cell, 0), Vector2(cell, l.h)))
	var rad := cell * 0.38
	var falling := not last.is_empty() and drop < 1.0
	for c in COLS:
		for r in ROWS:
			var centre := o + Vector2((c + 0.5) * cell, (ROWS - r - 0.5) * cell)
			var who := -1
			if c < board.size() and r < (board[c] as Array).size():
				who = int(board[c][r])
			draw_circle(centre, rad, UI.CREAM)
			if who < 0:
				continue
			if falling and int(last.get("column", -1)) == c and int(last.get("row", -1)) == r:
				continue  # drawn falling below
			_disc(centre, rad, who)
	if falling:
		var c2 := int(last.get("column", 0))
		var r2 := int(last.get("row", 0))
		var to := o + Vector2((c2 + 0.5) * cell, (ROWS - r2 - 0.5) * cell)
		var from := Vector2(to.x, o.y - cell * 0.5)
		_disc(from.lerp(to, drop), rad, int(last.get("seat", 0)))
	for cellpos in line:
		var centre2 := o + Vector2((float(cellpos[0]) + 0.5) * cell, (ROWS - float(cellpos[1]) - 0.5) * cell)
		draw_arc(centre2, rad * 0.55, 0, TAU, 28, UI.INK, 4.0, true)
	if not falling and not last.is_empty() and line.is_empty():
		var lc := o + Vector2((float(last.get("column", 0)) + 0.5) * cell, (ROWS - float(last.get("row", 0)) - 0.5) * cell)
		draw_circle(lc, rad * 0.16, UI.INK)


func _disc(centre: Vector2, rad: float, seat: int) -> void:
	draw_circle(centre, rad, DISC[clampi(seat, 0, 1)])
	draw_arc(centre, rad, 0, TAU, 32, UI.INK, 2.5, true)
	draw_arc(centre, rad * 0.62, PI * 1.1, PI * 1.6, 12, Color(1, 1, 1, 0.45), 2.0, true)
