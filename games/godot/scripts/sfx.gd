class_name Sfx
extends Node
## Small sound effects, generated at start (no audio files to download). Off until the player taps
## the sound button: browsers block sound before a tap anyway (G-46).

var enabled := false
var _player: AudioStreamPlayer
var _sounds := {}


func _ready() -> void:
	_player = AudioStreamPlayer.new()
	_player.volume_db = -8.0
	add_child(_player)
	_sounds["tap"] = _tone([660.0], 0.06)
	_sounds["card"] = _tone([520.0, 780.0], 0.08)
	_sounds["turn"] = _tone([587.0, 880.0], 0.12)
	_sounds["win"] = _tone([523.0, 659.0, 784.0, 1046.0], 0.12)
	_sounds["error"] = _tone([220.0, 180.0], 0.1)


func play(sound: String) -> void:
	if not enabled or not _sounds.has(sound):
		return
	_player.stream = _sounds[sound]
	_player.play()


## A short melody: one note per frequency, each with a soft attack and decay.
func _tone(freqs: Array, note_len: float) -> AudioStreamWAV:
	var rate := 22050
	var data := PackedByteArray()
	for f in freqs:
		var n := int(rate * note_len)
		for i in n:
			var t := float(i) / rate
			var env: float = min(1.0, i / (rate * 0.005)) * (1.0 - float(i) / n)
			var v := int(clampf(sin(TAU * float(f) * t) * env * 0.5, -1.0, 1.0) * 32767.0)
			data.append(v & 0xff)
			data.append((v >> 8) & 0xff)
	var s := AudioStreamWAV.new()
	s.format = AudioStreamWAV.FORMAT_16_BITS
	s.mix_rate = rate
	s.stereo = false
	s.data = data
	return s
