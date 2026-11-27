class_name GameCommon
extends RefCounted
## Bits both game screens share: the turn line with its 30-second timer, and seat names.


static func seat_name(gs: Dictionary, seat: int, you_seat: int) -> String:
	if seat == you_seat:
		return "You"
	for s in gs.get("seats", []):
		if int(s.get("seat", -1)) == seat:
			return str(s.get("nickname", "Player"))
	return "Player"


## A turn banner: "Your turn" / "Ravi's turn", and a bar that empties over the turn.
class TurnBar:
	extends PanelContainer

	var label: Label
	var bar: Control
	var deadline_ms := 0
	var total_ms := 30000
	var mine := false

	func _init() -> void:
		add_theme_stylebox_override("panel", UI.box(UI.PAPER, 18, 3))
		var v := UI.vbox(6)
		add_child(v)
		label = UI.label("", 17, UI.heavy_font)
		v.add_child(label)
		bar = Control.new()
		bar.custom_minimum_size = Vector2(0, 10)
		bar.draw.connect(_draw_bar)
		v.add_child(bar)

	func set_turn(text: String, is_mine: bool, ms_left: int, seconds: int, running: bool) -> void:
		label.text = text
		mine = is_mine
		total_ms = max(1, seconds * 1000)
		deadline_ms = Time.get_ticks_msec() + ms_left if running else 0
		var s := UI.box(UI.MUSTARD if is_mine else UI.PAPER, 18, 3)
		add_theme_stylebox_override("panel", s)
		set_process(running)
		bar.queue_redraw()

	func left_ms() -> int:
		return max(0, deadline_ms - Time.get_ticks_msec())

	func _process(_d: float) -> void:
		bar.queue_redraw()
		if left_ms() == 0:
			set_process(false)

	func _draw_bar() -> void:
		var r := Rect2(Vector2.ZERO, bar.size)
		var bg := StyleBoxFlat.new()
		bg.bg_color = Color(UI.INK, 0.15)
		bg.set_corner_radius_all(5)
		bar.draw_style_box(bg, r)
		if deadline_ms == 0:
			return
		var frac := clampf(float(left_ms()) / total_ms, 0.0, 1.0)
		var fg := StyleBoxFlat.new()
		fg.bg_color = UI.CORAL if frac < 0.25 else (UI.INK if mine else UI.GREEN)
		fg.set_corner_radius_all(5)
		bar.draw_style_box(fg, Rect2(r.position, Vector2(r.size.x * frac, r.size.y)))
