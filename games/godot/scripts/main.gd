extends Control
## The game client (Play Game PRD): connects to the game server with the guest's ticket, and draws
## the home, create/join, lobby and game screens. All rules live on the server; this only shows
## what it is sent (a full state after every change) and sends taps.
##
## In the browser the guest app hands over the ticket through `window.cronphiGame` (same-origin
## iframe, JavaScriptBridge). Outside a browser (headless smoke tests) it reads CRONPHI_TICKET and
## CRONPHI_WS from the environment.

const GAMES := [
	{"id": "colour_clash", "title": "Colour Clash", "blurb": "2–6 players · about 10 minutes · match the colour or the symbol"},
	{"id": "four_in_a_row", "title": "Four in a Row", "blurb": "2 players · 2–4 minutes · line up four discs"},
]

var net: Net
var sfx: Sfx
var host = null  # JavaScriptObject: window.cronphiGame
var _host_cb = null  # keeps the JS callback alive
var ws_url := ""

var pid := ""
var nickname := ""
var table := ""
var room := {}
var game := {}
var had_room := false
var connected_once := false
var stop_reconnecting := false
var retry_in := 1.0
var failures := 0

var screen := ""
var targets := {}
var banner_text := ""
var create_game := "colour_clash"
var leave_armed := false

var top_title: Label
var sound_btn: Button
var leave_btn: Button
var content: VBoxContainer
var scroll: ScrollContainer
var toast: PanelContainer
var toast_label: Label
var reconnecting: PanelContainer
var form_error: Label
var clash: ClashView
var fourrow: FourRowView
var result_card: PanelContainer
var probe_dirty := true
var probe_busy := false


func _ready() -> void:
	theme = UI.make_theme()
	set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	net = Net.new()
	add_child(net)
	net.opened.connect(_on_open)
	net.message.connect(_on_message)
	net.closed.connect(_on_closed)
	sfx = Sfx.new()
	add_child(sfx)
	_build_frame()
	_read_host()
	var probe_timer := Timer.new()
	probe_timer.wait_time = 0.25
	probe_timer.autostart = true
	probe_timer.timeout.connect(_write_probe)
	add_child(probe_timer)
	_show_connecting()
	_connect()
	_notify({"type": "ready"})


# ---------------------------------------------------------------- the page around the screens

func _draw() -> void:
	# The guest app's background: dusty pink with large soft shapes.
	var s := size
	draw_rect(Rect2(Vector2.ZERO, s), UI.PINK)
	draw_circle(Vector2(s.x * 1.02, -s.y * 0.02), min(s.x * 0.62, 260.0), UI.PEACH)
	draw_circle(Vector2(-s.x * 0.16, s.y * 0.34), min(s.x * 0.42, 170.0), UI.SUN)
	draw_circle(Vector2(s.x * 1.15, s.y * 0.86), min(s.x * 0.52, 220.0), UI.PINK_DEEP)


func _notification(what: int) -> void:
	if what == NOTIFICATION_RESIZED:
		queue_redraw()
		probe_dirty = true


func _build_frame() -> void:
	var page := MarginContainer.new()
	page.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	for side in ["left", "right"]:
		page.add_theme_constant_override("margin_" + side, 16)
	page.add_theme_constant_override("margin_top", 10)
	page.add_theme_constant_override("margin_bottom", 12)
	add_child(page)
	var col := UI.vbox(10)
	page.add_child(col)

	var top := UI.hbox(8)
	col.add_child(top)
	top_title = UI.label("Games", 15, UI.heavy_font, UI.SOFT)
	top_title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	top_title.autowrap_mode = TextServer.AUTOWRAP_OFF
	top_title.clip_text = true
	top_title.text_overrun_behavior = TextServer.OVERRUN_TRIM_ELLIPSIS
	top.add_child(top_title)
	leave_btn = UI.button("Leave room", "paper", 13)
	leave_btn.custom_minimum_size = Vector2(0, 44)
	leave_btn.visible = false
	leave_btn.pressed.connect(_on_leave)
	top.add_child(leave_btn)
	sound_btn = UI.button("Sound off", "paper", 13)
	sound_btn.custom_minimum_size = Vector2(0, 44)
	sound_btn.pressed.connect(_toggle_sound)
	top.add_child(sound_btn)
	# No AudioWorklet (plain HTTP): loader.js started the engine without sound, so don't offer it.
	if OS.has_feature("web") and bool(JavaScriptBridge.get_interface("window").cronphiNoAudio):
		sound_btn.visible = false

	reconnecting = UI.card(UI.MUSTARD, 16, 2)
	reconnecting.add_child(UI.label("Reconnecting… your seat is kept for a minute", 14, UI.bold_font))
	reconnecting.visible = false
	col.add_child(reconnecting)

	scroll = ScrollContainer.new()
	scroll.size_flags_vertical = Control.SIZE_EXPAND_FILL
	scroll.horizontal_scroll_mode = ScrollContainer.SCROLL_MODE_DISABLED
	col.add_child(scroll)
	content = UI.vbox(14)
	content.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	content.size_flags_vertical = Control.SIZE_EXPAND_FILL
	scroll.add_child(content)

	toast = UI.card(UI.INK, 16, 0)
	toast_label = UI.label("", 15, UI.bold_font, UI.CREAM)
	toast.add_child(toast_label)
	toast.visible = false
	toast.set_anchors_and_offsets_preset(Control.PRESET_CENTER_BOTTOM)
	toast.offset_left = -170
	toast.offset_right = 170
	toast.offset_top = -90
	toast.offset_bottom = -24
	add_child(toast)


func _toggle_sound() -> void:
	sfx.enabled = not sfx.enabled
	sound_btn.text = "Sound on" if sfx.enabled else "Sound off"
	sfx.play("tap")


func _show_toast(text: String) -> void:
	toast_label.text = text
	toast.visible = true
	sfx.play("error")
	var stamp := Time.get_ticks_msec()
	toast.set_meta("stamp", stamp)
	get_tree().create_timer(3.2).timeout.connect(func():
		if toast.get_meta("stamp", 0) == stamp:
			toast.visible = false)


func _clear() -> void:
	for c in content.get_children():
		content.remove_child(c)
		if c != clash and c != fourrow:
			c.queue_free()
	targets.clear()
	form_error = null
	probe_dirty = true
	scroll.scroll_vertical = 0


func _target(key: String, c: Control) -> void:
	targets[key] = c


# ---------------------------------------------------------------- the host page (guest app)

func _read_host() -> void:
	if OS.has_feature("web"):
		# No JavaScriptBridge.eval: the game page's CSP rightly forbids evaluating strings.
		host = JavaScriptBridge.get_interface("cronphiGame")
		var origin = str(JavaScriptBridge.get_interface("location").origin)
		ws_url = origin.replace("https://", "wss://").replace("http://", "ws://") + "/games/ws"
		if host != null:
			_host_cb = JavaScriptBridge.create_callback(_on_host_message)
			host.setGameCallback(_host_cb)
	else:
		ws_url = OS.get_environment("CRONPHI_WS")


func _ticket() -> String:
	if host != null:
		return str(host.ticket)
	return OS.get_environment("CRONPHI_TICKET")


func _notify(m: Dictionary) -> void:
	if host != null:
		host.notify(JSON.stringify(m))


func _on_host_message(args: Array) -> void:
	var m = JSON.parse_string(str(args[0])) if args.size() > 0 else null
	if not (m is Dictionary):
		return
	match str(m.get("type", "")):
		"checked_out":  # the table paid and closed (G-52); the server removes us too
			stop_reconnecting = true
			net.close()
			_show_message("Your table has checked out", "Thanks for playing! Your bill is on the order screen.", false)
		"ticket":  # a fresh ticket after the old one was refused
			stop_reconnecting = false
			_connect()


# ---------------------------------------------------------------- connection

func _connect() -> void:
	if ws_url == "" or _ticket() == "":
		_show_message("Games are unavailable right now", "Please try again in a moment.", false)
		return
	net.open(ws_url)


func _on_open() -> void:
	connected_once = true
	failures = 0
	retry_in = 1.0
	net.send({"t": "hello", "ticket": _ticket()})


func _on_closed(code: int, _reason: String) -> void:
	if stop_reconnecting:
		return
	match code:
		4009:  # the same guest opened games in another tab (PRD 7.3)
			_show_message("Opened in another tab", "Games are open in another tab or window.", true, "Play here")
			return
		4003:  # the ticket was refused (expired): ask the guest app for a new one
			if host != null:
				host.requestTicket()
			else:
				_show_message("Games are unavailable right now", "Please try again in a moment.", true)
			return
	failures += 1
	reconnecting.visible = had_room
	if not connected_once and failures >= 3:
		_show_message("Games are unavailable right now", "We'll keep trying. Your order isn't affected.", true)
	get_tree().create_timer(retry_in).timeout.connect(func():
		if not stop_reconnecting and not net.is_open():
			_connect())
	retry_in = min(retry_in * 2.0, 8.0)


func _send(m: Dictionary) -> void:
	if not net.is_open():
		_show_toast("Not connected; trying again…")
		return
	sfx.play("tap")
	net.send(m)


# ---------------------------------------------------------------- messages from the server

func _on_message(m: Dictionary) -> void:
	match str(m.get("t", "")):
		"welcome":
			pid = str(m.get("player_id", ""))
			nickname = str(m.get("nickname", ""))
			table = str(m.get("table", ""))
			reconnecting.visible = false
			if bool(m.get("in_room", false)):
				return  # the room's state follows
			if had_room:  # we were in a room and it's gone: the game server restarted (PRD 7.3)
				had_room = false
				room = {}
				game = {}
				banner_text = "Games were restarted. Please create a new room."
			_show_home()
		"room.state":
			var was := str(room.get("state", ""))
			room = m.get("room", {})
			had_room = true
			_notify({"type": "room", "in_room": true})
			var st := str(room.get("state", ""))
			if st == "lobby":
				game = {}
				_show_lobby()
			elif st == "playing" or st == "finished":
				if not game.is_empty():
					_show_game()
				elif was != st:
					_show_lobby()
		"game.state":
			var before := game
			game = m
			_on_game_changed(before)
			_show_game()
		"error":
			_on_error(m)
		"room.closed", "kicked":
			had_room = false
			room = {}
			game = {}
			_notify({"type": "room", "in_room": false})
			banner_text = str(m.get("message", "Room closed"))
			if str(m.get("reason", "")) == "checked_out":
				stop_reconnecting = true
				net.close()
				_show_message("Your table has checked out", "Thanks for playing! Your bill is on the order screen.", false)
			else:
				_show_home()
		"pong":
			pass


func _on_error(m: Dictionary) -> void:
	var code := str(m.get("code", ""))
	var text := str(m.get("message", "Something went wrong"))
	if code == "stale_version":
		return  # the next state is on its way (PRD 6.3)
	if form_error != null and is_instance_valid(form_error) and (screen == "create" or screen == "join"):
		form_error.text = text
		form_error.visible = true
		sfx.play("error")
		probe_dirty = true
	else:
		_show_toast(text)


func _on_game_changed(before: Dictionary) -> void:
	var you := int(game.get("your_seat", -1))
	var turn = game.get("turn")
	var was_turn = before.get("turn") if not before.is_empty() else null
	if game.get("finished", false) and not before.get("finished", false):
		if game.get("winner") != null and int(game.get("winner")) == you:
			sfx.play("win")
		_notify({"type": "game_over"})
	elif turn != null and int(turn) == you and (was_turn == null or int(was_turn) != you):
		sfx.play("turn")


# ---------------------------------------------------------------- screens

func _set_screen(id: String, title: String) -> void:
	var changed := id != screen
	screen = id
	top_title.text = title
	leave_btn.visible = not room.is_empty()
	# Game updates re-enter this screen; only a real change of screen disarms "Tap again to leave".
	if changed or not leave_btn.visible:
		leave_btn.text = "Leave room"
		leave_armed = false
	probe_dirty = true


func _show_connecting() -> void:
	_clear()
	_set_screen("connecting", "Games")
	content.add_child(UI.heading("Getting the games ready…", 30))


func _show_message(title: String, body: String, retry: bool, retry_text := "Try again") -> void:
	_clear()
	room = {}
	game = {}
	_set_screen("message", "Games")
	content.add_child(UI.heading(title, 30))
	content.add_child(UI.label(body, 16, null, UI.SOFT))
	if retry:
		var b := UI.button(retry_text, "green")
		_target("retry", b)
		b.pressed.connect(func():
			stop_reconnecting = false
			_show_connecting()
			_connect())
		content.add_child(b)


func _show_home() -> void:
	_clear()
	_set_screen("home", "Games")
	if banner_text != "":
		var note := UI.card(UI.PAPER, 16, 2)
		note.add_child(UI.label(banner_text, 15, UI.bold_font))
		content.add_child(note)
		banner_text = ""
	content.add_child(UI.label("Playing as " + nickname + " · Table " + table, 14, UI.bold_font, UI.SOFT))
	content.add_child(UI.heading("Play while you wait.", 36))
	content.add_child(UI.label("Start a room and read its name and PIN out to friends at any table, or join theirs.", 16, null, UI.SOFT))
	var create := UI.button("Create a room", "green", 18)
	_target("create", create)
	create.custom_minimum_size = Vector2(0, 58)
	create.pressed.connect(_show_create)
	content.add_child(create)
	var join := UI.button("Join a room", "mustard", 18)
	_target("join", join)
	join.custom_minimum_size = Vector2(0, 58)
	join.pressed.connect(_show_join)
	content.add_child(join)


func _random_pin() -> String:
	while true:
		var p := "%04d" % (randi() % 10000)
		if _pin_problem(p) == "":
			return p
	return "4827"


## The same PIN rules as the server (G-21), so mistakes show at once.
func _pin_problem(p: String) -> String:
	if p.length() != 4 or not p.is_valid_int() or p.begins_with("-") or p.begins_with("+"):
		return "Choose a 4-digit PIN"
	if p == "1234" or p == p[0].repeat(4):
		return "That PIN is too easy to guess"
	return ""


func _name_problem(n: String) -> String:
	var clean := " ".join(n.strip_edges().split(" ", false))
	if clean.length() < 3 or clean.length() > 16:
		return "Room names are 3–16 letters, digits or spaces"
	return ""


func _show_create() -> void:
	_clear()
	_set_screen("create", "Create a room")
	content.add_child(UI.heading("Create a room", 32))
	content.add_child(UI.label("Pick a game", 15, UI.heavy_font))
	var picks := UI.vbox(10)
	content.add_child(picks)
	for g in GAMES:
		var gid: String = g.id
		var b := UI.button("", "mustard" if create_game == gid else "paper")
		b.custom_minimum_size = Vector2(0, 72)
		b.alignment = HORIZONTAL_ALIGNMENT_LEFT
		var inner := UI.vbox(2)
		inner.mouse_filter = Control.MOUSE_FILTER_IGNORE
		inner.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
		inner.offset_left = 18
		inner.offset_top = 10
		var t := UI.label(("● " if create_game == gid else "○ ") + str(g.title), 18, UI.heavy_font)
		t.mouse_filter = Control.MOUSE_FILTER_IGNORE
		var d := UI.label(str(g.blurb), 13, null, UI.SOFT)
		d.mouse_filter = Control.MOUSE_FILTER_IGNORE
		inner.add_child(t)
		inner.add_child(d)
		b.add_child(inner)
		b.pressed.connect(func():
			create_game = gid
			_show_create())
		_target("game_" + gid, b)
		picks.add_child(b)
	content.add_child(UI.label("Room name", 15, UI.heavy_font))
	var name_field := UI.field("e.g. Table Five", 16) as LineEdit
	_target("room_name", name_field)
	content.add_child(name_field)
	content.add_child(UI.label("Room PIN (4 digits)", 15, UI.heavy_font))
	var pin_row := UI.hbox(10)
	var pin_field := UI.field("", 4) as LineEdit
	_target("room_pin", pin_field)
	pin_field.text = _random_pin()
	pin_field.virtual_keyboard_type = LineEdit.KEYBOARD_TYPE_NUMBER
	pin_field.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	pin_row.add_child(pin_field)
	var again := UI.button("New PIN", "paper", 14)
	again.pressed.connect(func(): pin_field.text = _random_pin())
	pin_row.add_child(again)
	content.add_child(pin_row)
	content.add_child(UI.label("Don't use your table PIN: friends at other tables will know this one.", 14, UI.bold_font, UI.SOFT))
	form_error = UI.label("", 15, UI.bold_font, UI.DANGER)
	form_error.visible = false
	content.add_child(form_error)
	var go := UI.button("Create room", "green", 18)
	_target("submit", go)
	go.custom_minimum_size = Vector2(0, 56)
	go.pressed.connect(func():
		var problem := _name_problem(name_field.text)
		if problem == "":
			problem = _pin_problem(pin_field.text.strip_edges())
		if problem != "":
			form_error.text = problem
			form_error.visible = true
			probe_dirty = true
			return
		_send({"t": "room.create", "game": create_game, "name": name_field.text.strip_edges(), "pin": pin_field.text.strip_edges()}))
	content.add_child(go)
	var back := UI.button("Back", "paper")
	_target("back", back)
	back.pressed.connect(_show_home)
	content.add_child(back)


func _show_join() -> void:
	_clear()
	_set_screen("join", "Join a room")
	content.add_child(UI.heading("Join a room", 32))
	content.add_child(UI.label("Ask the host for the room name and its 4-digit PIN.", 16, null, UI.SOFT))
	content.add_child(UI.label("Room name", 15, UI.heavy_font))
	var name_field := UI.field("Room name", 16) as LineEdit
	_target("room_name", name_field)
	content.add_child(name_field)
	content.add_child(UI.label("Room PIN", 15, UI.heavy_font))
	var pin_field := UI.field("4 digits", 4) as LineEdit
	_target("room_pin", pin_field)
	pin_field.virtual_keyboard_type = LineEdit.KEYBOARD_TYPE_NUMBER
	content.add_child(pin_field)
	form_error = UI.label("", 15, UI.bold_font, UI.DANGER)
	form_error.visible = false
	content.add_child(form_error)
	var go := UI.button("Join room", "green", 18)
	_target("submit", go)
	go.custom_minimum_size = Vector2(0, 56)
	go.pressed.connect(func():
		if name_field.text.strip_edges().length() < 3 or pin_field.text.strip_edges().length() != 4:
			form_error.text = "Enter the room name and its 4-digit PIN"
			form_error.visible = true
			probe_dirty = true
			return
		_send({"t": "room.join", "name": name_field.text.strip_edges(), "pin": pin_field.text.strip_edges()}))
	content.add_child(go)
	var back := UI.button("Back", "paper")
	_target("back", back)
	back.pressed.connect(_show_home)
	content.add_child(back)


func _is_host() -> bool:
	return str(room.get("host", "")) == pid


func _show_lobby() -> void:
	_clear()
	_set_screen("lobby", str(room.get("game_title", "")))
	var host_view := _is_host()
	var players: Array = room.get("players", [])
	var min_p := int(room.get("min_players", 2))
	var max_p := int(room.get("max_players", 2))
	var head := UI.card(UI.CREAM, 24, 4)
	var hv := UI.vbox(4)
	head.add_child(hv)
	hv.add_child(UI.label("Room", 13, UI.heavy_font, UI.SOFT))
	hv.add_child(UI.heading(str(room.get("name", "")), 34))
	if host_view and room.has("pin"):
		hv.add_child(UI.label("PIN", 13, UI.heavy_font, UI.SOFT))
		var spaced := ""
		for ch in str(room.get("pin", "")):
			spaced += ch + " "
		var pin := UI.heading(spaced.strip_edges(), 44)
		_target("pin", pin)
		hv.add_child(pin)
		hv.add_child(UI.label("Read the room name and PIN out to your friends.", 14, UI.bold_font, UI.SOFT))
	content.add_child(head)
	if host_view and room.get("joins_locked", false):
		var warn := UI.card(UI.MUSTARD, 16, 2)
		warn.add_child(UI.label("Too many wrong PINs were tried, so joining is paused for 5 minutes.", 14, UI.bold_font))
		content.add_child(warn)
	content.add_child(UI.label("Players (%d of %d)" % [players.size(), max_p], 15, UI.heavy_font))
	var list := UI.vbox(8)
	content.add_child(list)
	var i := 0
	for p in players:
		var row := UI.card(UI.PAPER, 18, 2)
		var h := UI.hbox(10)
		row.add_child(h)
		var dot := Control.new()
		dot.custom_minimum_size = Vector2(34, 34)
		var colours := [UI.CORAL, UI.MUSTARD, UI.GREEN, UI.PEACH, UI.PINK_DEEP, UI.SUN]
		var dot_colour: Color = colours[i % colours.size()]
		var initial := str(p.get("nickname", "?")).substr(0, 1).to_upper()
		dot.draw.connect(func():
			dot.draw_circle(Vector2(17, 17), 16, dot_colour)
			dot.draw_arc(Vector2(17, 17), 16, 0, TAU, 28, UI.INK, 2.0, true)
			var f := UI.heavy_font
			var w := f.get_string_size(initial, HORIZONTAL_ALIGNMENT_LEFT, -1, 16).x
			dot.draw_string(f, Vector2(17 - w / 2, 23), initial, HORIZONTAL_ALIGNMENT_LEFT, -1, 16, UI.CREAM if dot_colour == UI.GREEN else UI.INK))
		h.add_child(dot)
		var who := UI.vbox(0)
		who.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		var nm := str(p.get("nickname", "")) + (" (you)" if str(p.get("id", "")) == pid else "")
		who.add_child(UI.label(nm, 16, UI.heavy_font))
		who.add_child(UI.label("Table " + str(p.get("table", "")), 13, null, UI.SOFT))
		h.add_child(who)
		if p.get("host", false):
			h.add_child(UI.chip("Host", UI.MUSTARD))
		if not p.get("connected", true):
			h.add_child(UI.chip("Away", UI.PAPER, UI.SOFT))
		if host_view and str(p.get("id", "")) != pid and str(room.get("state", "")) == "lobby":
			var pid_x := str(p.get("id", ""))
			var kick := UI.button("Remove", "paper", 13)
			_target("remove_" + str(p.get("nickname", "")), kick)
			kick.custom_minimum_size = Vector2(0, 44)
			kick.pressed.connect(func(): _send({"t": "room.kick", "player_id": pid_x}))
			h.add_child(kick)
		list.add_child(row)
		i += 1
	if str(room.get("state", "")) == "lobby":
		if host_view:
			var start := UI.button("Start game", "green", 18)
			_target("start", start)
			start.custom_minimum_size = Vector2(0, 56)
			if players.size() < min_p:
				start.disabled = true
				var need := min_p - players.size()
				start.text = "Waiting for %d more %s" % [need, "player" if need == 1 else "players"]
			start.pressed.connect(func(): _send({"t": "room.start"}))
			content.add_child(start)
		else:
			var host_name := ""
			for p in players:
				if p.get("host", false):
					host_name = str(p.get("nickname", ""))
			content.add_child(UI.label("Waiting for " + host_name + " to start the game…", 16, UI.bold_font, UI.SOFT))


func _show_game() -> void:
	var gid := str(game.get("game", ""))
	var view: Control
	if gid == "four_in_a_row":
		if fourrow == null:
			fourrow = FourRowView.new()
			fourrow.size_flags_vertical = Control.SIZE_EXPAND_FILL
			fourrow.action.connect(_on_action)
		view = fourrow
	else:
		if clash == null:
			clash = ClashView.new()
			clash.size_flags_vertical = Control.SIZE_EXPAND_FILL
			clash.action.connect(_on_action)
		view = clash
	if screen != "game" or view.get_parent() != content:
		_clear()
		content.add_child(view)
	_set_screen("game", str(room.get("name", "")) + " · " + str(room.get("game_title", "Game")))
	view.update(game)
	if result_card != null and is_instance_valid(result_card):
		result_card.queue_free()
		result_card = null
	if game.get("finished", false):
		result_card = _result()
		content.add_child(result_card)
		content.move_child(result_card, 0)
	if view == fourrow:
		for c in 7:
			targets["column_%d" % c] = [fourrow.board, c]
	else:
		targets["draw_pile"] = clash.pile
		var faces := clash.hand.faces()
		for f in faces:
			var card: Dictionary = f.card
			targets["card_%d" % int(card.get("id", -1))] = f
		var keep := clash.choice_row.get_node_or_null("keep")
		if keep != null:
			targets["keep"] = keep
		for col in ["red", "yellow", "green", "blue"]:
			var b := clash.picker.find_child("colour_" + col, true, false)
			if b != null and clash.picker.visible:
				targets["colour_" + col] = b
	probe_dirty = true


func _result() -> PanelContainer:
	var you := int(game.get("your_seat", -1))
	var c := UI.card(UI.GREEN, 24, 4)
	var v := UI.vbox(10)
	c.add_child(v)
	var title := "It's a draw!"
	if game.get("winner") != null:
		var w := int(game.get("winner"))
		title = "You win!" if w == you else GameCommon.seat_name(game, w, you) + " wins!"
	var h := UI.heading(title, 34)
	h.add_theme_color_override("font_color", UI.CREAM)
	v.add_child(h)
	if _is_host():
		var again := UI.button("Play again", "mustard", 17)
		_target("play_again", again)
		again.pressed.connect(func(): _send({"t": "room.rematch"}))
		v.add_child(again)
		var close := UI.button("Close room", "cream", 15)
		_target("close_room", close)
		close.pressed.connect(func(): _send({"t": "room.close"}))
		v.add_child(close)
	else:
		v.add_child(UI.label("Waiting for the host to play again…", 15, UI.bold_font, UI.CREAM))
	return c


func _on_action(a: Dictionary) -> void:
	if a.has("play"):
		sfx.play("card")
	_send({"t": "game.action", "version": int(game.get("version", 0)), "action": a})


func _on_leave() -> void:
	# A second tap confirms, so a stray tap mid-game doesn't give up the seat.
	if not leave_armed and str(room.get("state", "")) == "playing":
		leave_armed = true
		leave_btn.text = "Tap again to leave"
		get_tree().create_timer(3.0).timeout.connect(func():
			if leave_armed:
				leave_armed = false
				leave_btn.text = "Leave room")
		return
	leave_armed = false
	_send({"t": "room.leave"})
	had_room = false
	room = {}
	game = {}
	_notify({"type": "room", "in_room": false})
	_show_home()


# ---------------------------------------------------------------- test probe

## A read-only snapshot for the browser tests (window.cronphiGameProbe, a JSON string): the screen,
## and where its controls are, as fractions of the canvas. It exposes nothing a player can't see.
func _write_probe() -> void:
	if not OS.has_feature("web") or not probe_dirty or probe_busy:
		return
	probe_dirty = false
	# Measure after containers have laid out what was just built (sorting is deferred a frame).
	probe_busy = true
	await get_tree().process_frame
	await get_tree().process_frame
	probe_busy = false
	var vp := get_viewport_rect().size
	var rects := {}
	var values := {}
	var all := targets.duplicate()
	if leave_btn.visible:
		all["leave"] = leave_btn
	for k in all:
		var t = all[k]
		var r: Rect2
		if t is Array:
			var ctl: Control = t[0]
			if not is_instance_valid(ctl) or not ctl.is_visible_in_tree():
				continue
			# Measured now, not when the view was built: layout settles a frame or two later.
			var local: Rect2 = ctl.call("column_rect", int(t[1]))
			r = Rect2(ctl.get_global_rect().position + local.position, local.size)
		else:
			var ctl2: Control = t
			if not is_instance_valid(ctl2) or not ctl2.is_visible_in_tree():
				continue
			r = ctl2.get_global_rect()
			if ctl2 is LineEdit:
				values[k] = (ctl2 as LineEdit).text
		rects[k] = [r.position.x / vp.x, r.position.y / vp.y, r.size.x / vp.x, r.size.y / vp.y]
	var data := {
		"screen": screen,
		"room": str(room.get("name", "")),
		"room_state": str(room.get("state", "")),
		"players": room.get("players", []).map(func(p): return str(p.get("nickname", ""))),
		"version": int(game.get("version", 0)),
		"finished": bool(game.get("finished", false)),
		"my_turn": game.get("turn") != null and int(game.get("turn")) == int(game.get("your_seat", -1)) and not bool(game.get("finished", false)),
		"winner_me": game.get("winner") != null and int(game.get("winner")) == int(game.get("your_seat", -1)),
		"error": form_error.text if form_error != null and is_instance_valid(form_error) and form_error.visible else "",
		"toast": toast_label.text if toast.visible else "",
		"targets": rects,
		"values": values,
	}
	JavaScriptBridge.get_interface("window").cronphiGameProbe = JSON.stringify(data)
	# Layout settles over a couple of frames; keep the snapshot fresh while targets exist.
	if not targets.is_empty():
		get_tree().create_timer(0.5).timeout.connect(func(): probe_dirty = true)
