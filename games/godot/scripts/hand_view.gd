class_name HandView
extends Control
## Your Colour Clash hand: cards side by side, overlapping when there are many, playable ones raised.

signal card_tapped(card: Dictionary)

var cards: Array = []
var playable: Array = []
var my_turn := false
var _faces: Array = []
var card_w := 62.0


func _init() -> void:
	custom_minimum_size = Vector2(0, card_w * 1.45 + 12)
	mouse_filter = Control.MOUSE_FILTER_PASS


func set_hand(hand: Array, can_play: Array, mine: bool) -> void:
	cards = hand
	playable = can_play
	my_turn = mine
	for f in _faces:
		f.queue_free()
	_faces.clear()
	for c in cards:
		var f := CardFace.new(c, card_w)
		var id := int(c.get("id", -1))
		var ok := false
		for p in playable:
			if int(p) == id:
				ok = true
		f.playable = my_turn and ok
		f.dimmed = my_turn and not ok
		f.tapped.connect(func(card): card_tapped.emit(card))
		add_child(f)
		_faces.append(f)
	_place()


func faces() -> Array:
	return _faces


func _notification(what: int) -> void:
	if what == NOTIFICATION_RESIZED:
		_place()


func _place() -> void:
	var n := _faces.size()
	if n == 0:
		return
	var h := card_w * 1.45
	var step := card_w + 6.0
	if n > 1 and step * (n - 1) + card_w > size.x:
		step = max(16.0, (size.x - card_w) / (n - 1))
	var total := step * (n - 1) + card_w
	var x0: float = max(0.0, (size.x - total) / 2.0)
	for i in n:
		var f: CardFace = _faces[i]
		f.position = Vector2(x0 + i * step, 4)
		f.size = Vector2(card_w, h + 8)
