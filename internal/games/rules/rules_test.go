package rules

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func act(t *testing.T, s State, seat int, a string) {
	t.Helper()
	if err := s.Act(seat, json.RawMessage(a)); err != nil {
		t.Fatalf("seat %d %s: %v", seat, a, err)
	}
}

func refused(t *testing.T, s State, seat int, a, code string) {
	t.Helper()
	err := s.Act(seat, json.RawMessage(a))
	var me *MoveError
	if !errors.As(err, &me) || me.Code != code {
		t.Fatalf("seat %d %s: want %s, got %v", seat, a, code, err)
	}
}

// ---------------------------------------------------------------- Four in a Row

func newFR(t *testing.T, first int) *FourRowState {
	t.Helper()
	for seed := uint64(0); ; seed++ {
		s := FourRow{}.New(2, Seeded(seed)).(*FourRowState)
		if s.turn == first {
			return s
		}
	}
}

func TestFourRowVerticalWinAndTurns(t *testing.T) {
	s := newFR(t, 0)
	refused(t, s, 1, `{"column":0}`, "not_your_turn")
	for i := range 3 {
		act(t, s, 0, `{"column":3}`)
		act(t, s, 1, fmt.Sprintf(`{"column":%d}`, i))
	}
	act(t, s, 0, `{"column":3}`)
	r := s.Result()
	if !r.Finished || r.Winner != 0 || len(s.View(0).(FourRowView).Line) != 4 {
		t.Fatalf("vertical four should win: %+v", r)
	}
	refused(t, s, 1, `{"column":1}`, "game_over")
	if s.Turn() != -1 {
		t.Fatal("no turn after the end")
	}
}

func TestFourRowDiagonalsAndHorizontal(t *testing.T) {
	// "/" diagonal for seat 0 at (0,0),(1,1),(2,2),(3,3).
	s := newFR(t, 0)
	for _, mv := range []struct{ seat, col int }{
		{0, 0}, {1, 1}, {0, 1}, {1, 2}, {0, 2}, {1, 3}, {0, 2}, {1, 3}, {0, 3}, {1, 6}, {0, 3},
	} {
		act(t, s, mv.seat, fmt.Sprintf(`{"column":%d}`, mv.col))
	}
	if r := s.Result(); !r.Finished || r.Winner != 0 {
		t.Fatalf("diagonal: %+v", r)
	}
	// "\" diagonal for seat 1 at (3,0),(2,1),(1,2),(0,3).
	s = newFR(t, 0)
	for _, mv := range []struct{ seat, col int }{
		{0, 0}, {1, 3}, {0, 0}, {1, 2}, {0, 0}, {1, 0}, {0, 1}, {1, 1}, {0, 6}, {1, 2}, {0, 6}, {1, 6}, {0, 5}, {1, 1},
	} {
		act(t, s, mv.seat, fmt.Sprintf(`{"column":%d}`, mv.col))
	}
	if r := s.Result(); !r.Finished || r.Winner != 1 {
		t.Fatalf("anti-diagonal: %+v %v", r, s.board)
	}
	// Horizontal, with the winning disc dropped into the middle of the line.
	s = newFR(t, 1)
	for _, mv := range []struct{ seat, col int }{{1, 0}, {0, 0}, {1, 1}, {0, 1}, {1, 3}, {0, 3}, {1, 2}} {
		act(t, s, mv.seat, fmt.Sprintf(`{"column":%d}`, mv.col))
	}
	if r := s.Result(); !r.Finished || r.Winner != 1 || len(s.line) != 4 {
		t.Fatalf("horizontal: %+v", r)
	}
}

func TestFourRowFullColumnBadInputAndDraw(t *testing.T) {
	s := newFR(t, 0)
	for range 3 {
		act(t, s, 0, `{"column":0}`)
		act(t, s, 1, `{"column":0}`)
	}
	refused(t, s, 0, `{"column":0}`, "illegal_move")
	for _, bad := range []string{`{"column":7}`, `{"column":-1}`, `{}`, `nope`} {
		refused(t, s, 0, bad, "illegal_move")
	}
	// Fill the board so no line forms: columns in pairs with alternating starts.
	s = newFR(t, 0)
	order := []int{0, 1, 0, 1, 0, 1, 1, 0, 1, 0, 1, 0, 2, 3, 2, 3, 2, 3, 3, 2, 3, 2, 3, 2, 4, 5, 4, 5, 4, 5, 5, 4, 5, 4, 5, 4, 6, 6, 6, 6, 6, 6}
	for i, c := range order {
		act(t, s, i%2, fmt.Sprintf(`{"column":%d}`, c))
	}
	if r := s.Result(); !r.Finished || !r.Draw || r.Winner != -1 {
		t.Fatalf("full board with no line should draw: %+v", r)
	}
}

func TestFourRowDefaultMoveAndLeaving(t *testing.T) {
	s := newFR(t, 0)
	s.Default(1) // not their turn: nothing happens
	if s.last != nil {
		t.Fatal("default move out of turn")
	}
	for _, want := range []int{3, 3, 3, 3, 3, 3, 2} { // nearest the centre; the centre fills up
		seat := s.turn
		s.Default(seat)
		if s.last.Column != want || !s.last.Auto {
			t.Fatalf("default went to %d, want %d", s.last.Column, want)
		}
		if s.result.Finished {
			break
		}
	}
	s = newFR(t, 0)
	s.Remove(0)
	if r := s.Result(); !r.Finished || r.Winner != 1 {
		t.Fatalf("the remaining player wins: %+v", r)
	}
}

// ---------------------------------------------------------------- Colour Clash

func TestClashDeckAndDeal(t *testing.T) {
	d := NewDeck()
	if len(d) != 108 {
		t.Fatalf("deck has %d cards", len(d))
	}
	count := map[string]int{}
	for i, c := range d {
		if c.ID != i {
			t.Fatal("card IDs are their index")
		}
		count[c.Colour+"/"+c.Kind]++
	}
	for _, col := range clashColours {
		if count[col+"/0"] != 1 || count[col+"/5"] != 2 || count[col+"/skip"] != 2 || count[col+"/reverse"] != 2 || count[col+"/draw2"] != 2 {
			t.Fatalf("colour %s: %v", col, count)
		}
	}
	if count["/wild"] != 4 || count["/wild4"] != 4 {
		t.Fatal("4 Wild and 4 Wild Draw Four")
	}
	for seed := range uint64(200) {
		s := Clash{}.New(6, Seeded(seed)).(*ClashState)
		total := len(s.draw) + len(s.discard)
		for _, h := range s.hands {
			if len(h) != 7 {
				t.Fatal("7 cards each")
			}
			total += len(h)
		}
		if total != 108 || !s.top().number() || s.colour != s.top().Colour || len(s.discard) != 1 {
			t.Fatalf("seed %d: the starting card is a number card and every card is somewhere (%d)", seed, total)
		}
	}
}

// clash builds a position: hands, top card, colour, turn.
func clash(hands [][]Card, top Card, turn int) *ClashState {
	s := &ClashState{rnd: Seeded(1), hands: hands, active: make([]bool, len(hands)), dir: 1, turn: turn,
		discard: []Card{top}, colour: top.Colour, result: Result{Winner: -1}}
	for i := range s.active {
		s.active[i] = true
	}
	used := map[int]bool{top.ID: true}
	for _, h := range hands {
		for _, c := range h {
			used[c.ID] = true
		}
	}
	for _, c := range NewDeck() {
		if !used[c.ID] {
			s.draw = append(s.draw, c)
		}
	}
	return s
}

func card(id int, colour, kind string) Card { return Card{ID: 1000 + id, Colour: colour, Kind: kind} }

func TestClashMatchingAndWin(t *testing.T) {
	s := clash([][]Card{
		{card(1, "red", "7"), card(2, "blue", "7"), card(3, "green", "3"), card(4, "", "wild")},
		{card(5, "yellow", "1"), card(6, "red", "2")},
	}, card(0, "red", "5"), 0)
	refused(t, s, 0, `{"play":1003}`, "illegal_move") // green 3 on red 5
	refused(t, s, 1, `{"play":1006}`, "not_your_turn")
	refused(t, s, 0, `{"play":9999}`, "illegal_move")
	act(t, s, 0, `{"play":1001}`) // red 7 on red 5 (colour)
	if s.turn != 1 || s.colour != "red" {
		t.Fatal("turn passes")
	}
	act(t, s, 1, `{"play":1006}`) // red 2
	act(t, s, 0, `{"play":1004,"colour":"green"}`)
	refused(t, s, 1, `{"play":1005}`, "illegal_move") // yellow on green
	s.draw = append(s.draw, card(7, "yellow", "4"))   // known draw: not playable on green
	act(t, s, 1, `{"draw":true}`)
	if s.turn != 0 {
		t.Fatal("an unplayable draw ends the turn")
	}
	// Number match across colours: green 3 on the Wild's green, then blue 7 can't follow (3 ≠ 7, blue ≠ green).
	act(t, s, 0, `{"play":1003}`)
	if s.Result().Finished {
		t.Fatal("seat 0 still holds the blue 7")
	}
	s.turn = 0 // give seat 0 another go to try the mismatch
	refused(t, s, 0, `{"play":1002}`, "illegal_move")
	s.discard = append(s.discard, card(8, "yellow", "7"))
	s.colour = "yellow"
	act(t, s, 0, `{"play":1002}`) // blue 7 on yellow 7: number match; last card wins
	if r := s.Result(); !r.Finished || r.Winner != 0 || s.Turn() != -1 {
		t.Fatalf("emptying your hand wins: %+v", r)
	}
	refused(t, s, 1, `{"draw":true}`, "game_over")
}

func TestClashSymbolMatchAndWildNeedsColour(t *testing.T) {
	s := clash([][]Card{{card(1, "blue", "skip"), card(2, "", "wild4"), card(3, "green", "9")}, {card(4, "red", "1"), card(5, "red", "2")}}, card(0, "red", "skip"), 0)
	act(t, s, 0, `{"play":1001}`) // blue Skip on red Skip (symbol)
	if s.colour != "blue" || s.turn != 0 {
		t.Fatalf("skip with two players: the same player goes again (colour %s, turn %d)", s.colour, s.turn)
	}
	refused(t, s, 0, `{"play":1002}`, "illegal_move")                 // Wild Draw Four without a colour
	refused(t, s, 0, `{"play":1002,"colour":"pink"}`, "illegal_move") // not a colour
	act(t, s, 0, `{"play":1002,"colour":"red"}`)
	if s.colour != "red" || len(s.hands[1]) != 6 || s.turn != 0 || *s.last.Target != 1 || s.last.Drew != 4 {
		t.Fatalf("wild draw four: next draws 4 and loses the turn (hand %d, turn %d)", len(s.hands[1]), s.turn)
	}
}

func TestClashActionsWithMorePlayers(t *testing.T) {
	h := func(cs ...Card) []Card { return cs }
	s := clash([][]Card{
		h(card(1, "red", "skip"), card(9, "red", "9"), card(13, "blue", "9")),
		h(card(2, "red", "1"), card(10, "red", "8")),
		h(card(3, "red", "reverse"), card(11, "red", "7")),
		h(card(4, "red", "draw2"), card(12, "red", "6")),
	}, card(0, "red", "5"), 0)
	act(t, s, 0, `{"play":1001}`) // Skip: seat 1 loses the turn
	if s.turn != 2 || *s.last.Target != 1 {
		t.Fatalf("skip: turn %d", s.turn)
	}
	act(t, s, 2, `{"play":1003}`) // Reverse with 4 players: direction changes, seat 1 is next
	if s.dir != -1 || s.turn != 1 {
		t.Fatalf("reverse: dir %d turn %d", s.dir, s.turn)
	}
	act(t, s, 1, `{"play":1002}`) // red 1, going the other way: seat 0 next
	if s.turn != 0 {
		t.Fatalf("after reverse the order runs backwards, turn %d", s.turn)
	}
	act(t, s, 0, `{"play":1009}`) // seat 3 next (wrapping backwards)
	if s.turn != 3 {
		t.Fatalf("wraps backwards, turn %d", s.turn)
	}
	before := len(s.hands[2])
	act(t, s, 3, `{"play":1004}`) // Draw Two: seat 2 draws 2 and loses the turn; seat 1 plays
	if len(s.hands[2]) != before+2 || s.turn != 1 {
		t.Fatalf("draw two: seat 2 has %d, turn %d", len(s.hands[2]), s.turn)
	}
	// No stacking: seat 2 can't answer the Draw Two because the turn already moved on.
	refused(t, s, 2, `{"play":1011}`, "not_your_turn")
}

func TestClashDrawThenPlayOrPass(t *testing.T) {
	s := clash([][]Card{{card(1, "blue", "1")}, {card(2, "yellow", "2")}}, card(0, "red", "5"), 0)
	refused(t, s, 0, `{"pass":true}`, "illegal_move") // pass only after drawing
	// Put a playable card on top of the draw pile: it may be played straight away.
	s.draw = append(s.draw, card(50, "red", "8"))
	act(t, s, 0, `{"draw":true}`)
	if s.turn != 0 || s.drawn == nil || *s.drawn != 1050 {
		t.Fatal("a playable drawn card keeps the turn")
	}
	v := s.View(0).(ClashView)
	if !v.CanPass || len(v.Playable) != 1 || v.Playable[0] != 1050 {
		t.Fatalf("only the drawn card is playable now: %+v", v.Playable)
	}
	refused(t, s, 0, `{"draw":true}`, "illegal_move") // one draw per turn
	act(t, s, 0, `{"pass":true}`)
	if s.turn != 1 || s.drawn != nil {
		t.Fatal("pass ends the turn")
	}
	// An unplayable drawn card ends the turn at once.
	s.draw = append(s.draw, card(51, "green", "3"))
	act(t, s, 1, `{"draw":true}`)
	if s.turn != 0 || s.drawn != nil {
		t.Fatal("an unplayable draw passes the turn")
	}
}

func TestClashRefillDrawPile(t *testing.T) {
	s := clash([][]Card{{card(1, "red", "1")}, {card(2, "red", "2")}}, card(0, "red", "5"), 0)
	s.discard = []Card{card(60, "blue", "1"), card(61, "blue", "2"), card(62, "red", "5")}
	s.draw = nil
	act(t, s, 0, `{"draw":true}`)
	if len(s.discard) != 1 || s.top().ID != 1062 || len(s.draw) != 1 {
		t.Fatalf("refill keeps the top card: discard %d draw %d", len(s.discard), len(s.draw))
	}
	// Nothing left anywhere: drawing just passes the turn.
	s = clash([][]Card{{card(1, "green", "1")}, {card(2, "green", "2")}}, card(0, "red", "5"), 0)
	s.draw = nil
	act(t, s, 0, `{"draw":true}`)
	if s.turn != 1 {
		t.Fatal("no cards anywhere: the turn passes")
	}
}

func TestClashTimeoutLeavingAndOneCardBadge(t *testing.T) {
	s := clash([][]Card{{card(1, "green", "1"), card(4, "red", "4")}, {card(2, "green", "2")}, {card(3, "green", "3")}}, card(0, "red", "5"), 0)
	s.Default(0) // draw 1, turn passes, even if the drawn card could be played
	if len(s.hands[0]) != 3 || s.turn != 1 || s.last.Kind != "auto_draw" {
		t.Fatalf("timeout: hand %d turn %d", len(s.hands[0]), s.turn)
	}
	v := s.View(2).(ClashView)
	if v.Counts[1] != 1 || len(v.Hand) != 1 || len(v.Playable) != 0 {
		t.Fatalf("everyone sees the 1-card count; only your own hand: %+v", v)
	}
	// Seat 1 leaves on its turn: its card goes back into the draw pile; the turn moves on.
	pile := len(s.draw)
	s.Remove(1)
	if s.turn != 2 || len(s.draw) != pile+1 || s.View(0).(ClashView).Counts[1] != -1 || s.Result().Finished {
		t.Fatalf("remove: turn %d draw %d", s.turn, len(s.draw))
	}
	s.Remove(2)
	if r := s.Result(); !r.Finished || r.Winner != 0 {
		t.Fatalf("the last player left wins: %+v", r)
	}
}

func TestClashHandsStayPrivate(t *testing.T) {
	s := Clash{}.New(3, Seeded(7)).(*ClashState)
	b, _ := json.Marshal(s.View(1))
	var v ClashView
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	mine := map[int]bool{}
	for _, c := range s.hands[1] {
		mine[c.ID] = true
	}
	if len(v.Hand) != len(mine) {
		t.Fatalf("seat 1 sees %d cards, holds %d", len(v.Hand), len(mine))
	}
	for _, c := range v.Hand {
		if !mine[c.ID] {
			t.Fatalf("seat 1's hand shows card %d it doesn't hold", c.ID)
		}
	}
	// Every card ID anywhere in seat 1's view is its own or the open top card.
	var raw any
	_ = json.Unmarshal(b, &raw)
	var walk func(x any)
	walk = func(x any) {
		switch x := x.(type) {
		case map[string]any:
			if id, ok := x["id"].(float64); ok && !mine[int(id)] && int(id) != s.top().ID {
				t.Fatalf("seat 1's view reveals card %d", int(id))
			}
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(raw)
	if v.Counts[0] != 7 || v.Counts[2] != 7 {
		t.Fatalf("others are shown only as counts: %v", v.Counts)
	}
}

// A whole random game always ends with exactly the deck's 108 cards accounted for.
func TestClashRandomGamesConserveCards(t *testing.T) {
	for seed := range uint64(300) {
		players := 2 + int(seed%5)
		s := Clash{}.New(players, Seeded(seed)).(*ClashState)
		rnd := Seeded(seed + 1000)
		for steps := 0; s.Turn() >= 0 && steps < 3000; steps++ {
			seat := s.Turn()
			v := s.View(seat).(ClashView)
			switch {
			case len(v.Playable) > 0 && rnd.IntN(5) > 0:
				id := v.Playable[rnd.IntN(len(v.Playable))]
				act(t, s, seat, fmt.Sprintf(`{"play":%d,"colour":"%s"}`, id, clashColours[rnd.IntN(4)]))
			case v.CanPass:
				act(t, s, seat, `{"pass":true}`)
			case rnd.IntN(20) == 0:
				s.Default(seat)
			default:
				act(t, s, seat, `{"draw":true}`)
			}
			total := len(s.draw) + len(s.discard)
			for _, h := range s.hands {
				total += len(h)
			}
			if total != 108 {
				t.Fatalf("seed %d: %d cards", seed, total)
			}
		}
	}
}
