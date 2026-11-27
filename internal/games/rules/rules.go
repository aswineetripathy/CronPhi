// Package rules holds the game rules. The game server runs them; clients only draw what they are
// sent and send taps (Play Game PRD section 1). A new game is one new file here (PRD 4.3).
package rules

import (
	crand "crypto/rand"
	"encoding/binary"
	"encoding/json"
	"math/rand/v2"
)

// Game describes a game and starts new ones.
type Game interface {
	ID() string
	Title() string
	MinPlayers() int
	MaxPlayers() int
	// New starts a game for seats 0..players-1; rnd shuffles and picks who starts.
	New(players int, rnd *rand.Rand) State
}

// State is one running game. Seats are 0..players-1 in join order; the room maps players to seats.
type State interface {
	// Turn is the seat to move, or -1 when the game is over.
	Turn() int
	// Act applies the seat's move or returns a *MoveError (the state is unchanged then).
	Act(seat int, action json.RawMessage) error
	// Default makes the seat's move when its 30-second turn runs out or its player is away (G-42, G-43).
	Default(seat int)
	// Remove takes a seat out of the game (left, timed out, or checked out). With one seat left,
	// that seat wins (PRD 6.1).
	Remove(seat int)
	Result() Result
	// View is what the seat may see (never other players' hidden cards).
	View(seat int) any
}

type Result struct {
	Finished bool `json:"finished"`
	Winner   int  `json:"winner"` // seat, or -1
	Draw     bool `json:"draw"`
}

// MoveError is a move the rules reject; Code goes to the client in an "error" message.
type MoveError struct {
	Code    string
	Message string
}

func (e *MoveError) Error() string { return e.Message }

func errNotYourTurn() error { return &MoveError{"not_your_turn", "It's not your turn"} }
func errFinished() error    { return &MoveError{"game_over", "The game is over"} }
func illegal(msg string) error {
	return &MoveError{"illegal_move", msg}
}

// Games are the games at launch (PRD section 4), by ID.
var Games = map[string]Game{
	ClashID:   Clash{},
	FourRowID: FourRow{},
}

// NewRand is a shuffler seeded from crypto/rand (PRD 7.2: cards are shuffled with crypto/rand).
// Tests pass a fixed-seed *rand.Rand instead, so every rule can be replayed.
func NewRand() *rand.Rand {
	var seed [32]byte
	if _, err := crand.Read(seed[:]); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return rand.New(rand.NewChaCha8(seed))
}

// Seeded is a deterministic shuffler for tests.
func Seeded(n uint64) *rand.Rand {
	var seed [32]byte
	binary.LittleEndian.PutUint64(seed[:], n)
	return rand.New(rand.NewChaCha8(seed))
}
