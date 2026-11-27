package rules

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strconv"
)

// Colour Clash (PRD 4.1): an original shedding card game for 2–6 players. Its own name and card art;
// no trademarked names or designs.

const ClashID = "colour_clash"

var clashColours = []string{"red", "yellow", "green", "blue"}

const (
	kSkip    = "skip"
	kReverse = "reverse"
	kDraw2   = "draw2"
	kWild    = "wild"
	kWild4   = "wild4"
)

type Card struct {
	ID     int    `json:"id"`
	Colour string `json:"colour,omitempty"` // empty for Wild and Wild Draw Four
	Kind   string `json:"kind"`             // "0".."9", skip, reverse, draw2, wild, wild4
}

func (c Card) wild() bool   { return c.Kind == kWild || c.Kind == kWild4 }
func (c Card) number() bool { return len(c.Kind) == 1 && c.Kind[0] >= '0' && c.Kind[0] <= '9' }

// NewDeck is the 108-card deck (rule 1): per colour one 0, two each of 1–9, Skip, Reverse and Draw
// Two; plus 4 Wild and 4 Wild Draw Four.
func NewDeck() []Card {
	var d []Card
	add := func(colour, kind string) { d = append(d, Card{ID: len(d), Colour: colour, Kind: kind}) }
	for _, col := range clashColours {
		add(col, "0")
		for n := 1; n <= 9; n++ {
			add(col, strconv.Itoa(n))
			add(col, strconv.Itoa(n))
		}
		for _, k := range []string{kSkip, kReverse, kDraw2} {
			add(col, k)
			add(col, k)
		}
	}
	for range 4 {
		add("", kWild)
	}
	for range 4 {
		add("", kWild4)
	}
	return d
}

type Clash struct{}

func (Clash) ID() string      { return ClashID }
func (Clash) Title() string   { return "Colour Clash" }
func (Clash) MinPlayers() int { return 2 }
func (Clash) MaxPlayers() int { return 6 }

func (Clash) New(players int, rnd *rand.Rand) State {
	s := &ClashState{rnd: rnd, draw: NewDeck(), hands: make([][]Card, players), active: make([]bool, players), dir: 1, result: Result{Winner: -1}}
	s.shuffle(s.draw)
	for i := range players {
		s.active[i] = true
		s.hands[i] = append([]Card(nil), s.draw[len(s.draw)-7:]...)
		s.draw = s.draw[:len(s.draw)-7]
	}
	// Rule 2: turn up the top card; an action or Wild goes back, the pile is shuffled, turn again.
	for {
		top := s.draw[len(s.draw)-1]
		s.draw = s.draw[:len(s.draw)-1]
		if top.number() {
			s.discard = []Card{top}
			s.colour = top.Colour
			break
		}
		s.draw = append(s.draw, top)
		s.shuffle(s.draw)
	}
	s.turn = rnd.IntN(players)
	return s
}

type ClashState struct {
	rnd     *rand.Rand
	draw    []Card // top is the last element
	discard []Card // top is the last element
	hands   [][]Card
	active  []bool
	turn    int
	dir     int    // +1 or -1
	colour  string // colour in play (chosen when a Wild is played)
	drawn   *int   // the card drawn this turn, if it can be played now (rule 6)
	result  Result
	last    *ClashMove
}

type ClashMove struct {
	Seat   int    `json:"seat"`
	Kind   string `json:"kind"` // play, draw, pass, auto_draw, auto_pass
	Card   *Card  `json:"card,omitempty"`
	Colour string `json:"colour,omitempty"`
	// Target is the seat that had to draw or was skipped by the card, if any.
	Target *int `json:"target,omitempty"`
	Drew   int  `json:"drew,omitempty"`
}

type ClashView struct {
	Hand      []Card     `json:"hand"`      // this seat's cards, sorted
	Counts    []int      `json:"counts"`    // cards per seat; -1 for a seat no longer playing
	Top       Card       `json:"top"`       // top of the discard pile
	Colour    string     `json:"colour"`    // colour in play
	Direction int        `json:"direction"` // +1 clockwise (seat order), -1 the other way
	DrawPile  int        `json:"draw_pile"`
	Drawn     *int       `json:"drawn"`    // the just-drawn card this seat may still play
	Playable  []int      `json:"playable"` // card IDs this seat may play now (empty when not its turn)
	CanPass   bool       `json:"can_pass"`
	Last      *ClashMove `json:"last"`
}

func (s *ClashState) shuffle(c []Card) {
	s.rnd.Shuffle(len(c), func(i, j int) { c[i], c[j] = c[j], c[i] })
}

func (s *ClashState) Turn() int {
	if s.result.Finished {
		return -1
	}
	return s.turn
}

func (s *ClashState) Result() Result { return s.result }

func (s *ClashState) top() Card { return s.discard[len(s.discard)-1] }

func (s *ClashState) playable(c Card) bool {
	if c.wild() {
		return true // rule 4: Wild Draw Four can be played at any time
	}
	return c.Colour == s.colour || c.Kind == s.top().Kind
}

func (s *ClashState) activeCount() int {
	n := 0
	for _, a := range s.active {
		if a {
			n++
		}
	}
	return n
}

// next is the next active seat after from, in the direction of play.
func (s *ClashState) next(from int) int {
	n := len(s.active)
	for i := 1; i <= n; i++ {
		c := ((from+s.dir*i)%n + n) % n
		if s.active[c] {
			return c
		}
	}
	return from
}

// drawOne takes the top of the draw pile, refilling it from the discard pile (all but its top
// card, shuffled) when empty (rule 7). ok is false only if no card is left anywhere.
func (s *ClashState) drawOne() (Card, bool) {
	if len(s.draw) == 0 {
		if len(s.discard) <= 1 {
			return Card{}, false
		}
		top := s.top()
		s.draw = append(s.draw, s.discard[:len(s.discard)-1]...)
		s.discard = []Card{top}
		s.shuffle(s.draw)
	}
	c := s.draw[len(s.draw)-1]
	s.draw = s.draw[:len(s.draw)-1]
	return c, true
}

func (s *ClashState) give(seat, n int) int {
	got := 0
	for range n {
		c, ok := s.drawOne()
		if !ok {
			break
		}
		s.hands[seat] = append(s.hands[seat], c)
		got++
	}
	return got
}

func (s *ClashState) Act(seat int, action json.RawMessage) error {
	if s.result.Finished {
		return errFinished()
	}
	if seat != s.turn {
		return errNotYourTurn()
	}
	var a struct {
		Play   *int   `json:"play"`
		Colour string `json:"colour"`
		Draw   bool   `json:"draw"`
		Pass   bool   `json:"pass"`
	}
	if err := json.Unmarshal(action, &a); err != nil {
		return illegal("Choose a card, draw or pass")
	}
	switch {
	case a.Play != nil:
		return s.play(seat, *a.Play, a.Colour)
	case a.Draw:
		if s.drawn != nil {
			return illegal("You've already drawn this turn")
		}
		c, ok := s.drawOne()
		s.last = &ClashMove{Seat: seat, Kind: "draw"}
		if !ok {
			s.turn = s.next(seat) // no card left anywhere: the turn just passes
			return nil
		}
		s.hands[seat] = append(s.hands[seat], c)
		s.last.Drew = 1
		if s.playable(c) {
			id := c.ID
			s.drawn = &id // rule 6: may play it straight away, or pass
		} else {
			s.turn = s.next(seat)
		}
		return nil
	case a.Pass:
		if s.drawn == nil {
			return illegal("Draw a card before passing")
		}
		s.drawn = nil
		s.last = &ClashMove{Seat: seat, Kind: "pass"}
		s.turn = s.next(seat)
		return nil
	}
	return illegal("Choose a card, draw or pass")
}

func (s *ClashState) play(seat, id int, colour string) error {
	i := slices.IndexFunc(s.hands[seat], func(c Card) bool { return c.ID == id })
	if i < 0 {
		return illegal("That card isn't in your hand")
	}
	c := s.hands[seat][i]
	if s.drawn != nil && *s.drawn != id {
		return illegal("You can only play the card you just drew, or pass")
	}
	if !s.playable(c) {
		return illegal("That card doesn't match the colour or the symbol")
	}
	if c.wild() && !slices.Contains(clashColours, colour) {
		return illegal("Choose a colour")
	}
	s.hands[seat] = slices.Delete(s.hands[seat], i, i+1)
	s.discard = append(s.discard, c)
	s.drawn = nil
	if c.wild() {
		s.colour = colour
	} else {
		s.colour = c.Colour
	}
	played := c
	s.last = &ClashMove{Seat: seat, Kind: "play", Card: &played, Colour: s.colour}
	if len(s.hands[seat]) == 0 { // rule 9: first to empty their hand wins
		s.result = Result{Finished: true, Winner: seat}
		return nil
	}
	// Rule 4. No stacking (rule 5): whoever must draw also loses the turn, so they can't answer it.
	switch c.Kind {
	case kSkip:
		t := s.next(seat)
		s.last.Target = &t
		s.turn = s.next(t)
	case kReverse:
		if s.activeCount() == 2 { // with two players it works like Skip
			t := s.next(seat)
			s.last.Target = &t
			s.turn = s.next(t)
		} else {
			s.dir = -s.dir
			s.turn = s.next(seat)
		}
	case kDraw2, kWild4:
		n := 2
		if c.Kind == kWild4 {
			n = 4
		}
		t := s.next(seat)
		s.last.Target = &t
		s.last.Drew = s.give(t, n)
		s.turn = s.next(t)
	default:
		s.turn = s.next(seat)
	}
	return nil
}

// Default is the timeout move (PRD section 4): draw 1 card and the turn passes. A player who has
// already drawn just passes.
func (s *ClashState) Default(seat int) {
	if s.result.Finished || seat != s.turn {
		return
	}
	if s.drawn != nil {
		s.drawn = nil
		s.last = &ClashMove{Seat: seat, Kind: "auto_pass"}
	} else {
		s.last = &ClashMove{Seat: seat, Kind: "auto_draw", Drew: s.give(seat, 1)}
	}
	s.turn = s.next(seat)
}

// Remove: the seat's cards are shuffled back into the draw pile (G-43); one seat left wins.
func (s *ClashState) Remove(seat int) {
	if seat < 0 || seat >= len(s.active) || !s.active[seat] {
		return
	}
	s.draw = append(s.draw, s.hands[seat]...)
	s.hands[seat] = nil
	s.shuffle(s.draw)
	s.active[seat] = false
	if s.result.Finished {
		return
	}
	if s.turn == seat {
		s.drawn = nil
		s.turn = s.next(seat)
	}
	if s.activeCount() == 1 {
		s.result = Result{Finished: true, Winner: s.next(seat)}
	}
}

// colourOrder sorts a hand by colour, then numbers before actions, Wilds last.
func colourOrder(c Card) int {
	if c.wild() {
		return 4
	}
	return slices.Index(clashColours, c.Colour)
}

func kindOrder(c Card) int {
	switch c.Kind {
	case kSkip:
		return 10
	case kReverse:
		return 11
	case kDraw2:
		return 12
	case kWild:
		return 13
	case kWild4:
		return 14
	}
	n, _ := strconv.Atoi(c.Kind)
	return n
}

func (s *ClashState) View(seat int) any {
	v := ClashView{Counts: make([]int, len(s.hands)), Top: s.top(), Colour: s.colour, Direction: s.dir,
		DrawPile: len(s.draw), Last: s.last, Playable: []int{}, Hand: []Card{}}
	for i, h := range s.hands {
		if s.active[i] {
			v.Counts[i] = len(h)
		} else {
			v.Counts[i] = -1
		}
	}
	if seat >= 0 && seat < len(s.hands) {
		v.Hand = append(v.Hand, s.hands[seat]...)
		slices.SortStableFunc(v.Hand, func(a, b Card) int {
			if d := colourOrder(a) - colourOrder(b); d != 0 {
				return d
			}
			if d := kindOrder(a) - kindOrder(b); d != 0 {
				return d
			}
			return a.ID - b.ID
		})
		if seat == s.Turn() {
			v.Drawn = s.drawn
			v.CanPass = s.drawn != nil
			for _, c := range s.hands[seat] {
				if s.playable(c) && (s.drawn == nil || *s.drawn == c.ID) {
					v.Playable = append(v.Playable, c.ID)
				}
			}
		}
	}
	return v
}
