class_name Net
extends Node
## The WebSocket link to the game server (Play Game PRD 6.3). Browsers block raw TCP/UDP, so this
## is a plain WebSocketPeer with JSON text frames; the server holds all the rules.

signal opened
signal message(m: Dictionary)
signal closed(code: int, reason: String)

var _ws := WebSocketPeer.new()
var _state := WebSocketPeer.STATE_CLOSED


func _ready() -> void:
	set_process(false)


func open(url: String) -> void:
	_ws = WebSocketPeer.new()
	_ws.inbound_buffer_size = 1 << 18
	var err := _ws.connect_to_url(url)
	if err != OK:
		closed.emit(-1, "Could not connect")
		return
	_state = WebSocketPeer.STATE_CONNECTING
	set_process(true)


func is_open() -> bool:
	return _ws.get_ready_state() == WebSocketPeer.STATE_OPEN


func send(m: Dictionary) -> void:
	if is_open():
		_ws.send_text(JSON.stringify(m))


func close() -> void:
	if _ws.get_ready_state() == WebSocketPeer.STATE_OPEN or _ws.get_ready_state() == WebSocketPeer.STATE_CONNECTING:
		_ws.close(1000, "bye")


func _process(_delta: float) -> void:
	_ws.poll()
	var s := _ws.get_ready_state()
	if s == WebSocketPeer.STATE_OPEN:
		if _state != s:
			_state = s
			opened.emit()
		while _ws.get_available_packet_count() > 0:
			var parsed = JSON.parse_string(_ws.get_packet().get_string_from_utf8())
			if parsed is Dictionary:
				if parsed.get("t", "") == "ping":
					send({"t": "pong"})
				else:
					message.emit(parsed)
	elif s == WebSocketPeer.STATE_CLOSED:
		if _state != s:
			_state = s
			set_process(false)
			closed.emit(_ws.get_close_code(), _ws.get_close_reason())
	else:
		_state = s
