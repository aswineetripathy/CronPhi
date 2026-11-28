package server

import (
	"encoding/json"
	"fmt"
)

// Messages (Play Game PRD 6.3): JSON text frames, each with a type "t".

type inbound struct {
	T       string          `json:"t"`
	Ticket  string          `json:"ticket"`
	Game    string          `json:"game"`
	Name    string          `json:"name"`
	PIN     string          `json:"pin"`
	Player  string          `json:"player_id"`
	Version int             `json:"version"`
	Action  json.RawMessage `json:"action"`
}

type errorMsg struct {
	T       string         `json:"t"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func errMsg(code, message string) errorMsg { return errorMsg{T: "error", Code: code, Message: message} }

// Player-facing wording (PRD G-22, G-23, G-31, G-62).
var (
	eRoomNotFound = errMsg("room_not_found", "Room not found")
	eRoomFull     = errMsg("room_full", "Room is full")
	eStarted      = errMsg("game_started", "Game already started")
	eNameTaken    = errMsg("name_taken", "That name is taken, try another")
	eNameBlocked  = errMsg("name_blocked", "Please choose another name")
	eTooMany      = errMsg("too_many_rooms", "Too many games running, try again in a minute")
	eGamesOff     = errMsg("games_off", "Games are turned off right now")
	eInRoom       = errMsg("already_in_room", "Leave your current room first")
	eNotInRoom    = errMsg("not_in_room", "You're not in a room")
	eNotHost      = errMsg("not_host", "Only the host can do that")
	eNotEnough    = errMsg("not_enough_players", "Waiting for more players")
	eNotPlaying   = errMsg("not_playing", "The game isn't running")
	eStale        = errMsg("stale_version", "The game moved on; try again")
	ePinLocked    = errMsg("pin_locked", "Too many wrong PINs. Try again in 5 minutes.")
	eJoinsLocked  = errMsg("joins_locked", "This room isn't letting anyone join for a few minutes")
	eUnknownGame  = errMsg("unknown_game", "Choose a game")
	eTooFast      = errMsg("too_fast", "Slow down a little")
	eBadMessage   = errMsg("bad_message", "Something went wrong; please try again")
	eNoSuchPlayer = errMsg("no_such_player", "That player isn't in the room")
)

func eWrongPIN(left int) errorMsg {
	m := errMsg("wrong_pin", fmt.Sprintf("Wrong PIN (%d %s left)", left, plural(left, "try", "tries")))
	m.Details = map[string]any{"tries_left": left}
	return m
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Why a room closed or a player was removed (PRD G-52, G-60, section 6.1).
var closeReasons = map[string]string{
	"host_closed": "The host closed the room",
	"empty":       "Room closed",
	"idle":        "Room closed after 5 minutes without a move",
	"expired":     "Room closed (rooms last 45 minutes)",
	"removed":     "The host removed you from the room",
	"checked_out": "Your table has checked out",
	"timed_out":   "You were away too long and left the room",
	"left":        "You left the room",
}

type welcomeMsg struct {
	T        string `json:"t"`
	PlayerID string `json:"player_id"`
	Nickname string `json:"nickname"`
	Table    string `json:"table"`
	// InRoom: this device is still in a room (its state follows). False after a game-server
	// restart, so a client that thought it was in a room can say so (PRD 7.3).
	InRoom bool `json:"in_room"`
}

type playerView struct {
	ID        string `json:"id"`
	Nickname  string `json:"nickname"`
	Table     string `json:"table"`
	Host      bool   `json:"host"`
	Connected bool   `json:"connected"`
}

type roomView struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Game        string       `json:"game"`
	GameTitle   string       `json:"game_title"`
	State       string       `json:"state"` // lobby, playing, finished
	MinPlayers  int          `json:"min_players"`
	MaxPlayers  int          `json:"max_players"`
	Host        string       `json:"host"`
	PIN         string       `json:"pin,omitempty"` // only on the host's own copy (PRD 6.3)
	Players     []playerView `json:"players"`
	JoinsLocked bool         `json:"joins_locked"`
}

type roomStateMsg struct {
	T    string   `json:"t"`
	Room roomView `json:"room"`
	You  string   `json:"you"`
}

// seatView names a seat of the running game; Active is false once its player left.
type seatView struct {
	Seat     int    `json:"seat"`
	ID       string `json:"id"`
	Nickname string `json:"nickname"`
	Table    string `json:"table"`
	Active   bool   `json:"active"`
}

type gameStateMsg struct {
	T           string     `json:"t"`
	Version     int        `json:"version"`
	Game        string     `json:"game"`
	Seats       []seatView `json:"seats"`
	YourSeat    int        `json:"your_seat"`
	Turn        *int       `json:"turn"`    // seat, or null when finished
	TurnMS      int64      `json:"turn_ms"` // time left on the turn timer
	TurnSeconds int        `json:"turn_seconds"`
	View        any        `json:"view"`
	Finished    bool       `json:"finished"`
	Winner      *int       `json:"winner"` // seat
	Draw        bool       `json:"draw"`
}

type closedMsg struct {
	T       string `json:"t"` // room.closed or kicked
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func closed(t, reason string) closedMsg {
	return closedMsg{T: t, Reason: reason, Message: closeReasons[reason]}
}
